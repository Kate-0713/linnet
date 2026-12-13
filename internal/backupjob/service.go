// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package backupjob

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/backup"
	"github.com/kate-0713/linnet/internal/backupjob/backupjobdb"
	"github.com/kate-0713/linnet/internal/secretbox"
	"github.com/kate-0713/linnet/internal/validate"
)

// ErrBusy means a backup is already running.
var ErrBusy = errors.New("backupjob: a backup is already running")

// DB is what the service needs: queries plus transactions.
type DB interface {
	backupjobdb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Service keeps the schedule and runs backups.
type Service struct {
	db        DB
	q         *backupjobdb.Queries
	box       *secretbox.Box
	dataDir   string
	version   string
	secretKey []byte
	location  func(context.Context) (*time.Location, error)
	log       *slog.Logger
	now       func() time.Time
	// create writes the archive (backup.Create); tests may replace it.
	create func(ctx context.Context, w io.Writer) error

	running sync.Mutex
	// base is cancelled by Stop; wg tracks background runs.
	base   context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// Config is what the service is built from.
type Config struct {
	DataDir   string
	Version   string
	SecretKey []byte // LINNET_SECRET_KEY: encrypts archives
	// Location is the instance time zone (settings.Location).
	Location func(context.Context) (*time.Location, error)
	Log      *slog.Logger
	Now      func() time.Time
}

// NewService returns a Service.
func NewService(db DB, box *secretbox.Box, cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s := &Service{
		db: db, q: backupjobdb.New(db), box: box, dataDir: cfg.DataDir, version: cfg.Version,
		secretKey: cfg.SecretKey, location: cfg.Location, log: cfg.Log, now: cfg.Now,
	}
	s.base, s.cancel = context.WithCancel(context.Background())
	s.create = func(ctx context.Context, w io.Writer) error {
		_, err := backup.Create(ctx, s.dataDir, s.version, w)
		return err
	}
	return s
}

// Schedule is the backup settings. The S3 secret key is never returned.
type Schedule struct {
	Enabled    bool
	Frequency  string // daily, weekly
	Weekday    time.Weekday
	TimeOfDay  string // HH:MM, instance time zone
	Keep       int
	DirEnabled bool
	Dir        string
	DirEncrypt bool
	S3Enabled  bool
	S3         S3 // SecretKey left empty
	S3HasKey   bool
	UpdatedAt  time.Time
}

// Input is the settings to save. S3SecretKey nil keeps the stored one,
// unless the endpoint or access key changes (then it's required again, so
// a stored secret never goes to a server it wasn't entered for).
type Input struct {
	Enabled     bool
	Frequency   string
	Weekday     int
	TimeOfDay   string
	Keep        int
	DirEnabled  bool
	Dir         string
	DirEncrypt  bool
	S3Enabled   bool
	S3          S3
	S3SecretKey *string
}

const s3Context = "backup:s3"

func toSchedule(r backupjobdb.BackupSchedule) Schedule {
	return Schedule{
		Enabled: r.Enabled, Frequency: r.Frequency, Weekday: time.Weekday(r.Weekday), TimeOfDay: r.TimeOfDay,
		Keep: int(r.Keep), DirEnabled: r.DirEnabled, Dir: r.Dir, DirEncrypt: r.DirEncrypt, S3Enabled: r.S3Enabled,
		S3: S3{
			Endpoint: r.S3Endpoint, Region: r.S3Region, Bucket: r.S3Bucket, Prefix: r.S3Prefix, AccessKey: r.S3AccessKey,
		},
		S3HasKey: len(r.S3SecretKey) > 0, UpdatedAt: r.UpdatedAt,
	}
}

// Get returns the settings.
func (s *Service) Get(ctx context.Context) (Schedule, error) {
	r, err := s.q.GetSchedule(ctx)
	if err != nil {
		return Schedule{}, err
	}
	return toSchedule(r), nil
}

func (s *Service) check(in *Input) validate.FieldErrors {
	f := validate.FieldErrors{}
	if in.Frequency == "" {
		in.Frequency = "daily"
	}
	if in.Frequency != "daily" && in.Frequency != "weekly" {
		f.Add("frequency", "must be daily or weekly")
	}
	if in.Weekday < 0 || in.Weekday > 6 {
		f.Add("weekday", "must be 0 (Sunday) to 6 (Saturday)")
	}
	if in.TimeOfDay == "" {
		in.TimeOfDay = "02:15"
	}
	if _, _, err := ParseTimeOfDay(in.TimeOfDay); err != nil {
		f.Add("time_of_day", "must be a time like 02:15")
	}
	if in.Keep == 0 {
		in.Keep = 14
	}
	if in.Keep < 1 || in.Keep > 365 {
		f.Add("keep", "must be between 1 and 365")
	}
	in.Dir = strings.TrimSpace(in.Dir)
	if in.DirEnabled || in.Dir != "" {
		if err := checkDir(in.Dir, s.dataDir); err != nil {
			f.Add("dir", err.Error())
		}
	}
	in.S3.Endpoint = strings.TrimRight(strings.TrimSpace(in.S3.Endpoint), "/")
	in.S3.Region = strings.TrimSpace(in.S3.Region)
	in.S3.Bucket = strings.TrimSpace(in.S3.Bucket)
	in.S3.AccessKey = strings.TrimSpace(in.S3.AccessKey)
	in.S3.Prefix = strings.TrimLeft(strings.TrimSpace(in.S3.Prefix), "/")
	if in.S3.Prefix != "" && !strings.HasSuffix(in.S3.Prefix, "/") {
		in.S3.Prefix += "/"
	}
	if in.S3Enabled {
		if _, err := checkEndpoint(in.S3.Endpoint); err != nil {
			f.Add("s3_endpoint", err.Error())
		}
		if !validate.NonBlank(in.S3.Bucket, 63) || strings.ContainsAny(in.S3.Bucket, "/ ") {
			f.Add("s3_bucket", "is required")
		}
		if !validate.NonBlank(in.S3.AccessKey, 300) {
			f.Add("s3_access_key", "is required")
		}
		if len(in.S3.Prefix) > 300 || strings.Contains(in.S3.Prefix, "..") {
			f.Add("s3_prefix", "must be a folder name like linnet/")
		}
		if len(in.S3.Region) > 100 {
			f.Add("s3_region", "is too long")
		}
	}
	if in.S3SecretKey != nil && (*in.S3SecretKey == "" || len(*in.S3SecretKey) > 300) {
		f.Add("s3_secret_key", "is required")
	}
	if in.Enabled && !in.DirEnabled && !in.S3Enabled {
		f.Add("enabled", "choose where backups go: a directory, a bucket, or both")
	}
	if (in.S3Enabled || in.DirEncrypt && in.DirEnabled) && len(s.secretKey) == 0 {
		f.Add("enabled", "encrypted backups need LINNET_SECRET_KEY")
	}
	return f
}

// Save changes the settings.
func (s *Service) Save(ctx context.Context, actor audit.Actor, in Input) (Schedule, error) {
	if f := s.check(&in); len(f) > 0 {
		return Schedule{}, f
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.GetSchedule(ctx)
		if err != nil {
			return err
		}
		moved := cur.S3Endpoint != in.S3.Endpoint || cur.S3AccessKey != in.S3.AccessKey
		hasKey := len(cur.S3SecretKey) > 0 && !moved
		if in.S3Enabled && in.S3SecretKey == nil && !hasKey {
			if moved && len(cur.S3SecretKey) > 0 {
				return validate.FieldErrors{"s3_secret_key": "is required when the endpoint or access key changes"}
			}
			return validate.FieldErrors{"s3_secret_key": "is required"}
		}
		if err := q.SaveSchedule(ctx, backupjobdb.SaveScheduleParams{
			Enabled: in.Enabled, Frequency: in.Frequency, Weekday: int64(in.Weekday), TimeOfDay: in.TimeOfDay,
			Keep: int64(in.Keep), DirEnabled: in.DirEnabled, Dir: in.Dir, DirEncrypt: in.DirEncrypt,
			S3Enabled: in.S3Enabled, S3Endpoint: in.S3.Endpoint, S3Region: in.S3.Region, S3Bucket: in.S3.Bucket,
			S3Prefix: in.S3.Prefix, S3AccessKey: in.S3.AccessKey,
		}); err != nil {
			return err
		}
		switch {
		case in.S3SecretKey != nil:
			err = q.SetS3Secret(ctx, s.box.Seal([]byte(*in.S3SecretKey), s3Context))
		case moved:
			err = q.SetS3Secret(ctx, nil)
		}
		if err != nil {
			return err
		}
		// Turning the schedule on starts from now: no instant catch-up run.
		if in.Enabled && (!cur.Enabled || cur.LastScheduledAt == nil) {
			now := s.now()
			if err := q.SetLastScheduled(ctx, &now); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "settings.backups_changed", TargetType: "instance",
			Details: map[string]any{
				"enabled": in.Enabled, "frequency": in.Frequency, "weekday": in.Weekday, "time_of_day": in.TimeOfDay,
				"keep": in.Keep, "dir_enabled": in.DirEnabled, "dir": in.Dir, "dir_encrypt": in.DirEncrypt,
				"s3_enabled": in.S3Enabled, "s3_endpoint": in.S3.Endpoint, "s3_bucket": in.S3.Bucket,
				"s3_prefix": in.S3.Prefix, "s3_secret_changed": in.S3SecretKey != nil,
			},
		})
	})
	if err != nil {
		return Schedule{}, err
	}
	return s.Get(ctx)
}

// destinations returns the enabled destinations.
func (s *Service) destinations(r backupjobdb.BackupSchedule) ([]destination, []bool, error) {
	var ds []destination
	var enc []bool
	if r.DirEnabled {
		ds, enc = append(ds, dirDest{dir: r.Dir}), append(enc, r.DirEncrypt)
	}
	if r.S3Enabled {
		secret, err := s.box.Open(r.S3SecretKey, s3Context)
		if err != nil {
			return nil, nil, errors.New("the S3 secret key can't be read: enter it again")
		}
		d, err := newS3(S3{
			Endpoint: r.S3Endpoint, Region: r.S3Region, Bucket: r.S3Bucket, Prefix: r.S3Prefix,
			AccessKey: r.S3AccessKey, SecretKey: string(secret),
		})
		if err != nil {
			return nil, nil, err
		}
		ds, enc = append(ds, d), append(enc, true) // off the machine: always encrypted
	}
	return ds, enc, nil
}

// Test checks each enabled destination by writing and deleting a small
// file. It returns one line per destination.
func (s *Service) Test(ctx context.Context) ([]string, bool, error) {
	r, err := s.q.GetSchedule(ctx)
	if err != nil {
		return nil, false, err
	}
	ds, _, err := s.destinations(r)
	if err != nil {
		return []string{err.Error()}, false, nil
	}
	if len(ds) == 0 {
		return []string{"No destination is turned on."}, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ok := true
	var out []string
	for _, d := range ds {
		if err := d.Test(ctx); err != nil {
			ok = false
			out = append(out, d.Name()+": "+err.Error())
		} else {
			out = append(out, d.Name()+": OK")
		}
	}
	return out, ok, nil
}

// Run is one backup run, for the admin page.
type Run struct {
	ID         uuid.UUID
	Trigger    string
	StartedAt  time.Time
	FinishedAt *time.Time
	OK         bool
	File       string
	Size       int64
	Detail     string
}

// Runs lists recent runs, newest first.
func (s *Service) Runs(ctx context.Context) ([]Run, error) {
	rows, err := s.q.RecentRuns(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Run, len(rows))
	for i, r := range rows {
		out[i] = Run{ID: r.ID, Trigger: r.Trigger, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, OK: r.Ok, File: r.File, Size: r.Size, Detail: r.Detail}
	}
	return out, nil
}

// LastSuccess is when the newest successful run finished (zero if none).
func (s *Service) LastSuccess(ctx context.Context) (time.Time, error) {
	v, err := s.q.LastSuccess(ctx)
	if err != nil || v == "" {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, v)
}

// Start runs a backup now, in the background. ErrBusy if one is running.
func (s *Service) Start(trigger string) error {
	if !s.running.TryLock() {
		return ErrBusy
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer s.running.Unlock()
		ctx, cancel := context.WithTimeout(s.base, 6*time.Hour)
		defer cancel()
		if _, err := s.run(ctx, trigger); err != nil {
			s.log.Error("backup", "err", err)
		}
	}()
	return nil
}

// Stop cancels a background run and waits for it to record how it ended,
// for shutdown.
func (s *Service) Stop() {
	s.cancel()
	s.wg.Wait()
}

// RunNow runs a backup and waits for it (tests and the scheduler).
func (s *Service) RunNow(ctx context.Context, trigger string) (Run, error) {
	if !s.running.TryLock() {
		return Run{}, ErrBusy
	}
	defer s.running.Unlock()
	s.wg.Add(1)
	defer s.wg.Done()
	return s.run(ctx, trigger)
}

func (s *Service) run(ctx context.Context, trigger string) (Run, error) {
	run := Run{ID: uuid.Must(uuid.NewV7()), Trigger: trigger, StartedAt: s.now()}
	if err := s.q.StartRun(ctx, backupjobdb.StartRunParams{ID: run.ID, Trigger: trigger, StartedAt: run.StartedAt}); err != nil {
		return run, err
	}
	detail, ok := s.attempt(ctx, &run)
	run.OK, run.Detail = ok, clip(strings.Join(detail, "\n"), 2000)
	fin := s.now()
	run.FinishedAt = &fin
	// A new context: a cancelled run still records how it ended.
	rec, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.q.FinishRun(rec, backupjobdb.FinishRunParams{
		ID: run.ID, FinishedAt: run.FinishedAt, Ok: run.OK, File: run.File, Size: run.Size, Detail: run.Detail,
	}); err != nil {
		return run, err
	}
	_ = s.q.PruneRuns(rec)
	if ok {
		s.log.Info("backup written", "file", run.File, "size", run.Size)
	} else {
		s.log.Warn("backup failed", "detail", run.Detail)
	}
	return run, nil
}

// attempt makes the archive and delivers it; it returns one line per step
// that matters and whether everything worked.
func (s *Service) attempt(ctx context.Context, run *Run) ([]string, bool) {
	r, err := s.q.GetSchedule(ctx)
	if err != nil {
		return []string{"couldn't read the settings: " + err.Error()}, false
	}
	ds, enc, err := s.destinations(r)
	if err != nil {
		return []string{err.Error()}, false
	}
	if len(ds) == 0 {
		return []string{"No destination is turned on."}, false
	}
	plain, err := s.archive(ctx)
	if err != nil {
		return []string{"couldn't make the archive: " + err.Error()}, false
	}
	defer os.Remove(plain)
	var sealed string
	if slices.Contains(enc, true) {
		if sealed, err = s.encrypt(plain); err != nil {
			return []string{"couldn't encrypt the archive: " + err.Error()}, false
		}
		defer os.Remove(sealed)
	}
	base := "linnet-backup-" + run.StartedAt.UTC().Format("20060102T150405Z") + ".tar.gz"
	run.File = base

	keep := int(r.Keep)
	ok := true
	var lines []string
	for i, d := range ds {
		file, name := plain, base
		if enc[i] {
			file, name = sealed, base+backup.EncryptedExt
		}
		fi, err := os.Stat(file)
		if err != nil {
			return append(lines, err.Error()), false
		}
		if enc[i] || run.Size == 0 {
			run.Size = fi.Size()
		}
		dctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
		err = d.Put(dctx, name, file, fi.Size())
		if err != nil {
			cancel()
			ok = false
			lines = append(lines, d.Name()+": "+err.Error())
			continue
		}
		n, err := prune(dctx, d, keep)
		cancel()
		switch {
		case err != nil:
			ok = false
			lines = append(lines, fmt.Sprintf("%s: written as %s, but removing old backups failed: %v", d.Name(), name, err))
		case n > 0:
			lines = append(lines, fmt.Sprintf("%s: written as %s; %d older removed", d.Name(), name, n))
		default:
			lines = append(lines, fmt.Sprintf("%s: written as %s", d.Name(), name))
		}
	}
	return lines, ok
}

// archive writes a backup to a private temporary file in the data
// directory (the same disk as the database, so there's room).
func (s *Service) archive(ctx context.Context) (string, error) {
	f, err := os.CreateTemp(s.dataDir, ".backup-out-")
	if err != nil {
		return "", err
	}
	name := f.Name()
	err = s.create(ctx, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

func (s *Service) encrypt(plain string) (string, error) {
	in, err := os.Open(plain) //nolint:gosec // our own archive
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.CreateTemp(s.dataDir, ".backup-out-")
	if err != nil {
		return "", err
	}
	name := out.Name()
	ew, err := backup.Encrypt(out, s.secretKey)
	if err == nil {
		_, err = io.Copy(ew, in)
		if cerr := ew.Close(); err == nil {
			err = cerr
		}
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// Scheduler runs due backups, checking every minute until ctx ends.
func (s *Service) Scheduler(ctx context.Context) {
	if err := s.q.AbandonRuns(ctx, ptr(s.now())); err != nil {
		s.log.Error("backups: close abandoned runs", "err", err)
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if err := s.tick(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("backups: schedule", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) tick(ctx context.Context) error {
	r, err := s.q.GetSchedule(ctx)
	if err != nil || !r.Enabled {
		return err
	}
	h, m, err := ParseTimeOfDay(r.TimeOfDay)
	if err != nil {
		return err
	}
	loc, err := s.location(ctx)
	if err != nil {
		return err
	}
	w := When{Weekly: r.Frequency == "weekly", Weekday: time.Weekday(r.Weekday), Hour: h, Minute: m}
	last := r.UpdatedAt
	if r.LastScheduledAt != nil {
		last = *r.LastScheduledAt
	}
	due, ok := w.Due(last, s.now(), loc)
	if !ok {
		return nil
	}
	if err := s.q.SetLastScheduled(ctx, &due); err != nil {
		return err
	}
	_, err = s.RunNow(ctx, "schedule")
	if errors.Is(err, ErrBusy) {
		return nil // a manual run is going: it counts
	}
	return err
}

func ptr[T any](v T) *T { return &v }

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
