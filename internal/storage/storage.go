// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package storage decides where attachments live (ADR 31): the data
// directory or an S3-compatible bucket, and moves them between the two
// when a system admin asks, without stopping Linnet.
package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/secretbox"
	"github.com/kate-0713/linnet/internal/storage/storagedb"
	"github.com/kate-0713/linnet/internal/validate"
)

// Backends.
const (
	FS = "fs"
	S3 = "s3"
)

// Errors.
var (
	ErrMoving = errors.New("storage: attachments are being moved")
)

// DB is what the service needs: queries plus transactions.
type DB interface {
	storagedb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Service keeps the storage settings and the store tickets use.
type Service struct {
	db      DB
	q       *storagedb.Queries
	box     *secretbox.Box
	secret  []byte
	dataDir string
	log     *slog.Logger
	now     func() time.Time

	sw      *attachments.Switch
	closing atomic.Bool
	mu      sync.Mutex
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	// stores builds a store; tests may replace it.
	stores func(r storagedb.AttachmentStorage, backend string) (attachments.Store, error)
}

const secretContext = "attachments:s3"

// New returns the service. secret is LINNET_SECRET_KEY.
func New(db DB, box *secretbox.Box, secret []byte, dataDir string, log *slog.Logger) *Service {
	s := &Service{db: db, q: storagedb.New(db), box: box, secret: secret, dataDir: dataDir, log: log, now: time.Now}
	s.stores = s.build
	return s
}

// SetClock replaces the clock (tests).
func (s *Service) SetClock(now func() time.Time) { s.now = now }

func (s *Service) build(r storagedb.AttachmentStorage, backend string) (attachments.Store, error) {
	if backend == FS {
		dir, err := filepath.Abs(filepath.Join(s.dataDir, "attachments"))
		if err != nil {
			return nil, err
		}
		return attachments.NewFS(dir)
	}
	if len(r.S3SecretKey) == 0 {
		return nil, errors.New("the S3 secret key isn't set")
	}
	key, err := s.box.Open(r.S3SecretKey, secretContext)
	if err != nil {
		return nil, errors.New("the S3 secret key can't be read: enter it again")
	}
	return attachments.NewS3(attachments.S3Config{
		Endpoint: r.S3Endpoint, Region: r.S3Region, Bucket: r.S3Bucket, Prefix: r.S3Prefix,
		AccessKey: r.S3AccessKey, SecretKey: string(key),
	}, s.secret, filepath.Join(s.dataDir, "attachments-staging"))
}

// Open returns the store tickets use, and resumes a move that a restart
// interrupted. Call once, at start.
func (s *Service) Open(ctx context.Context) (*attachments.Switch, error) {
	r, err := s.q.Get(ctx)
	if err != nil {
		return nil, err
	}
	cur, err := s.stores(r, r.Backend)
	if err != nil {
		return nil, fmt.Errorf("attachments store (%s): %w", r.Backend, err)
	}
	s.sw = attachments.NewSwitch(cur)
	if r.MoveState == "moving" {
		if err := s.begin(r); err != nil {
			s.fail(err)
		}
	}
	return s.sw, nil
}

// Status is where attachments are, for the admin page.
type Status struct {
	Backend   string
	S3        attachments.S3Config // SecretKey left empty
	HasSecret bool
	Move      Move
}

// Move is the latest move.
type Move struct {
	State      string // idle, moving, failed, done
	To         string
	Done       int64
	Total      int64
	Missing    int64
	Error      string
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// Get returns the status.
func (s *Service) Get(ctx context.Context) (Status, error) {
	r, err := s.q.Get(ctx)
	if err != nil {
		return Status{}, err
	}
	return Status{
		Backend: r.Backend,
		S3: attachments.S3Config{
			Endpoint: r.S3Endpoint, Region: r.S3Region, Bucket: r.S3Bucket, Prefix: r.S3Prefix, AccessKey: r.S3AccessKey,
		},
		HasSecret: len(r.S3SecretKey) > 0,
		Move: Move{
			State: r.MoveState, To: r.MoveTo, Done: r.MoveDone, Total: r.MoveTotal, Missing: r.MoveMissing,
			Error: r.MoveError, StartedAt: r.MoveStartedAt, FinishedAt: r.MoveFinishedAt,
		},
	}, nil
}

// S3Input is the bucket settings. SecretKey nil keeps the stored one,
// unless the endpoint or access key changes.
type S3Input struct {
	Endpoint, Region, Bucket, Prefix, AccessKey string
	SecretKey                                   *string
}

// SaveS3 changes the bucket settings. While files are in the bucket, only
// the credentials may change: the files stay where they are.
func (s *Service) SaveS3(ctx context.Context, actor audit.Actor, in S3Input) (Status, error) {
	f := validate.FieldErrors{}
	in.Endpoint = strings.TrimRight(strings.TrimSpace(in.Endpoint), "/")
	in.Region, in.Bucket, in.AccessKey = strings.TrimSpace(in.Region), strings.TrimSpace(in.Bucket), strings.TrimSpace(in.AccessKey)
	in.Prefix = strings.TrimLeft(strings.TrimSpace(in.Prefix), "/")
	if in.Prefix != "" && !strings.HasSuffix(in.Prefix, "/") {
		in.Prefix += "/"
	}
	if _, err := attachments.CheckEndpoint(in.Endpoint); err != nil {
		f.Add("s3_endpoint", err.Error())
	}
	if !validate.NonBlank(in.Bucket, 63) || strings.ContainsAny(in.Bucket, "/ ") {
		f.Add("s3_bucket", "is required")
	}
	if !validate.NonBlank(in.AccessKey, 300) {
		f.Add("s3_access_key", "is required")
	}
	if len(in.Prefix) > 300 || strings.Contains(in.Prefix, "..") {
		f.Add("s3_prefix", "must be a folder name like linnet/attachments/")
	}
	if len(in.Region) > 100 {
		f.Add("s3_region", "is too long")
	}
	if in.SecretKey != nil && (*in.SecretKey == "" || len(*in.SecretKey) > 300) {
		f.Add("s3_secret_key", "is required")
	}
	if len(f) > 0 {
		return Status{}, f
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.Get(ctx)
		if err != nil {
			return err
		}
		if cur.MoveState == "moving" {
			return ErrMoving
		}
		if cur.Backend == S3 && (cur.S3Endpoint != in.Endpoint || cur.S3Bucket != in.Bucket || cur.S3Prefix != in.Prefix || cur.S3Region != in.Region) {
			return validate.FieldErrors{"s3_bucket": "attachments are in this bucket: move them back to the server before using another"}
		}
		moved := cur.S3Endpoint != in.Endpoint || cur.S3AccessKey != in.AccessKey
		if in.SecretKey == nil && (len(cur.S3SecretKey) == 0 || moved) {
			msg := "is required"
			if moved && len(cur.S3SecretKey) > 0 {
				msg = "is required when the endpoint or access key changes"
			}
			return validate.FieldErrors{"s3_secret_key": msg}
		}
		if err := q.SaveS3(ctx, storagedb.SaveS3Params{
			S3Endpoint: in.Endpoint, S3Region: in.Region, S3Bucket: in.Bucket, S3Prefix: in.Prefix, S3AccessKey: in.AccessKey,
		}); err != nil {
			return err
		}
		if in.SecretKey != nil {
			if err := q.SetSecret(ctx, s.box.Seal([]byte(*in.SecretKey), secretContext)); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "settings.attachment_storage_changed", TargetType: "instance",
			Details: map[string]any{"s3_endpoint": in.Endpoint, "s3_bucket": in.Bucket, "s3_prefix": in.Prefix, "s3_secret_changed": in.SecretKey != nil},
		})
	})
	if err != nil {
		return Status{}, err
	}
	// Credentials changed while files are in the bucket: use them now.
	if r, err := s.q.Get(ctx); err == nil && r.Backend == S3 && s.sw != nil {
		if st, err := s.stores(r, S3); err == nil {
			s.sw.Begin(st)
			s.sw.Commit()
		}
	}
	return s.Get(ctx)
}

// Test writes, reads back and deletes a small encrypted file in the bucket
// (the saved settings).
func (s *Service) Test(ctx context.Context) error {
	r, err := s.q.Get(ctx)
	if err != nil {
		return err
	}
	if r.S3Bucket == "" {
		return errors.New("no bucket is set up")
	}
	st, err := s.stores(r, S3)
	if err != nil {
		return err
	}
	t, ok := st.(interface{ Test() error })
	if !ok {
		return nil
	}
	return t.Test()
}

// StartMove begins copying every attachment to the other store. Uploads
// meanwhile go to both; when the copy is done Linnet switches over.
func (s *Service) StartMove(ctx context.Context, actor audit.Actor, to string) error {
	if to != FS && to != S3 {
		return validate.FieldErrors{"to": "must be fs or s3"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var r storagedb.AttachmentStorage
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.Get(ctx)
		if err != nil {
			return err
		}
		switch {
		case cur.MoveState == "moving":
			return ErrMoving
		case cur.Backend == to:
			return validate.FieldErrors{"to": "attachments are already there"}
		case to == S3 && (cur.S3Bucket == "" || len(cur.S3SecretKey) == 0):
			return validate.FieldErrors{"to": "set up the bucket first"}
		}
		ids, err := q.AttachmentIDs(ctx)
		if err != nil {
			return err
		}
		now := s.now()
		if err := q.StartMove(ctx, storagedb.StartMoveParams{MoveTo: to, MoveTotal: int64(len(ids)), Now: &now}); err != nil {
			return err
		}
		if r, err = q.Get(ctx); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "settings.attachments_move_started", TargetType: "instance",
			Details: map[string]any{"from": cur.Backend, "to": to, "files": len(ids)},
		})
	})
	if err != nil {
		return err
	}
	if err := s.begin(r); err != nil {
		s.fail(err)
		return err
	}
	return nil
}

// begin builds the target store and starts copying in the background.
func (s *Service) begin(r storagedb.AttachmentStorage) error {
	target, err := s.stores(r, r.MoveTo)
	if err != nil {
		return err
	}
	s.sw.Begin(target)
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		if err := s.copy(ctx, target); err != nil {
			if s.closing.Load() {
				return // shutting down: the move resumes at the next start
			}
			if errors.Is(err, context.Canceled) {
				err = errors.New("stopped")
			}
			s.fail(err)
		}
	}()
	return nil
}

func (s *Service) fail(err error) {
	s.log.Error("attachments move failed", "err", err)
	if s.sw != nil {
		s.sw.Abort()
	}
	msg := err.Error()
	if len(msg) > 500 {
		msg = msg[:500]
	}
	now := s.now()
	if err := s.q.FailMove(context.Background(), storagedb.FailMoveParams{MoveError: msg, Now: &now}); err != nil {
		s.log.Error("record failed move", "err", err)
	}
}

// copy puts every file the database knows into target, skipping those
// already there (a resumed move, or uploads made during it).
func (s *Service) copy(ctx context.Context, target attachments.Store) error {
	ids, err := s.q.AttachmentIDs(ctx)
	if err != nil {
		return err
	}
	src := s.sw.Current()
	var done, missing int64
	progress := func() error {
		return s.q.MoveProgress(ctx, storagedb.MoveProgressParams{MoveDone: done, MoveMissing: missing, MoveTotal: int64(len(ids))})
	}
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.copyOne(src, target, id); errors.Is(err, fs.ErrNotExist) {
			missing++ // gone already (deleted by hand): nothing to move
			s.log.Warn("attachments move: file missing", "id", id)
		} else if err != nil {
			return fmt.Errorf("copy %s: %w", id, err)
		}
		done++
		if i%25 == 0 {
			if err := progress(); err != nil {
				return err
			}
		}
	}
	// Switch in the database first: if Linnet stops between the two, the
	// next start opens the new store, which has everything.
	now := s.now()
	if err := s.q.FinishMove(ctx, storagedb.FinishMoveParams{MoveDone: done, MoveMissing: missing, Now: &now}); err != nil {
		return err
	}
	s.sw.Commit()
	s.log.Info("attachments moved", "files", done, "missing", missing)
	return nil
}

func (s *Service) copyOne(src, dst attachments.Store, id uuid.UUID) error {
	if ok, err := dst.Has(id); err != nil || ok {
		return err
	}
	f, err := src.Open(id)
	if err != nil {
		return err
	}
	defer f.Close()
	_, _, err = dst.Put(id, f, attachments.MaxFileSize)
	return err
}

// StopMove cancels a move in progress. Nothing is lost: every file is
// still in the current store.
func (s *Service) StopMove() {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

// Close stops a move for shutdown; it resumes at the next start.
func (s *Service) Close() {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel == nil {
		return
	}
	s.closing.Store(true)
	cancel()
	s.wg.Wait()
}
