// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Command linnet runs the Linnet helpdesk server.
//
//	linnet [serve]                    run migrations, then serve HTTP (default)
//	linnet migrate                    run migrations and exit
//	linnet backup [--encrypt] [FILE | -]  write a backup archive (safe while serving)
//	linnet restore [--force] FILE | -     restore a backup archive (Linnet must be stopped)
//	linnet backup-key                     print the passphrase of encrypted backups
//	linnet openapi                    print the API's OpenAPI 3.1 document
//	linnet healthcheck                exit 0 if the local server is ready
//	linnet version                    print the version and exit
//
// backup and restore need only LINNET_DATA_DIR, and LINNET_SECRET_KEY for
// encrypted archives. Scheduled backups are set up in the admin UI. See
// OPERATIONS.md.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	// Embedded IANA zone data, so the instance timezone works in minimal
	// container images with no /usr/share/zoneinfo.
	_ "time/tzdata"

	"github.com/kate-0713/linnet/internal/accounts"
	"github.com/kate-0713/linnet/internal/alerts"
	"github.com/kate-0713/linnet/internal/api"
	"github.com/kate-0713/linnet/internal/auth"
	"github.com/kate-0713/linnet/internal/backup"
	"github.com/kate-0713/linnet/internal/backupjob"
	"github.com/kate-0713/linnet/internal/changes"
	"github.com/kate-0713/linnet/internal/config"
	"github.com/kate-0713/linnet/internal/departments"
	"github.com/kate-0713/linnet/internal/idempotency"
	"github.com/kate-0713/linnet/internal/inbound"
	"github.com/kate-0713/linnet/internal/kb"
	"github.com/kate-0713/linnet/internal/metrics"
	"github.com/kate-0713/linnet/internal/metrics/metricsdb"
	"github.com/kate-0713/linnet/internal/notify"
	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/recurring"
	"github.com/kate-0713/linnet/internal/release"
	"github.com/kate-0713/linnet/internal/secretbox"
	"github.com/kate-0713/linnet/internal/settings"
	"github.com/kate-0713/linnet/internal/sla"
	"github.com/kate-0713/linnet/internal/sso"
	"github.com/kate-0713/linnet/internal/storage"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/tokens"
	"github.com/kate-0713/linnet/internal/update"
	"github.com/kate-0713/linnet/internal/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	err := run(os.Args[1:], log)
	var re *restartError
	if errors.As(err, &re) {
		log.Info("restarting into the new version", "binary", re.exe)
		// Same PID, arguments and environment: systemd and the like see
		// one service that kept running.
		err = syscall.Exec(re.exe, os.Args, os.Environ()) //nolint:gosec // our own binary, verified before install
		log.Error("restart failed: start Linnet again (the previous binary is beside it, as .previous)", "err", err)
		os.Exit(1)
	}
	if err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(args []string, log *slog.Logger) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch cmd {
	case "version":
		fmt.Println(version)
		return nil
	case "backup":
		return runBackup(ctx, args[1:], os.LookupEnv, os.Stdout, log)
	case "restore":
		return runRestore(ctx, args[1:], os.LookupEnv, os.Stdin, log)
	case "backup-key":
		return runBackupKey(os.LookupEnv, os.Stdout)
	case "healthcheck":
		return runHealthcheck(ctx, os.LookupEnv)
	case "openapi":
		return runOpenAPI(os.Stdout)
	case "serve", "migrate":
	default:
		return fmt.Errorf("unknown command %q (want serve, migrate, backup, backup-key, restore, healthcheck, openapi or version)", cmd)
	}

	cfg, err := config.FromEnv(os.LookupEnv)
	if err != nil {
		return err
	}

	// Takes the data directory's instance lock and applies migrations.
	db, err := store.Open(ctx, cfg.DataDir, store.Options{Logger: log})
	if err != nil {
		return err
	}
	defer db.Close()
	log.Info("database", "path", db.Path())
	rbacStore := rbac.NewStore(db)
	if err := rbacStore.EnsureBuiltinRoles(ctx); err != nil {
		return err
	}
	if cmd == "migrate" {
		return nil
	}

	// Four concurrent hashes at 19 MiB each bounds login memory to ~76 MiB.
	hasher := auth.NewHasher(auth.DefaultArgon2, 4)
	accSvc := accounts.NewService(db, hasher, cfg.BaseURL, accounts.Config{})
	authSvc, err := auth.NewService(db, hasher, cfg.SecretKey, auth.Config{
		Issuer: "Linnet (" + cfg.BaseURL.Host + ")",
	})
	if err != nil {
		return err
	}

	ssoSvc, err := sso.NewService(db, cfg.SecretKey, log)
	if err != nil {
		return err
	}
	ssoSvc.SetBaseURL(cfg.BaseURL.String())
	authSvc.SetDirectory(ssoSvc)

	needed, err := authSvc.SetupNeeded(ctx)
	if err != nil {
		return err
	}
	if needed {
		log.Warn("first-run setup required: open the web UI and enter this setup token",
			"setup_url", cfg.BaseURL.String()+"/setup", "setup_token", authSvc.SetupToken())
	}

	settingsSvc := settings.NewService(db)
	// New releases (ADR 28): a daily check, unless an admin turns it off.
	releaseChecker := release.NewChecker(version, settingsSvc.ReleaseCheck, log)
	if api := os.Getenv("LINNET_RELEASE_API"); api != "" {
		releaseChecker.API = api // tests, or a mirror of GitHub's releases API
	}
	// In-app updates (ADR 29): only when an admin asks. Restarting shuts
	// the server down like a SIGTERM, then main runs the new binary.
	restart := make(chan struct{})
	var restartOnce sync.Once
	updater := update.New(version, releaseChecker, cfg.DataDir,
		func(ctx context.Context, w io.Writer) error {
			_, err := backup.Create(ctx, cfg.DataDir, version, w)
			return err
		},
		func() { restartOnce.Do(func() { close(restart) }) }, log)
	if api := os.Getenv("LINNET_RELEASE_API"); api != "" {
		updater.UseMirror(api)
	}
	go releaseChecker.Run(ctx)
	// Prometheus metrics (ADR 27): off until an admin makes a scrape token.
	metricsReg := metrics.New(version)
	metricsHandler := &metrics.Handler{
		Registry: metricsReg, Queries: metricsdb.New(db), DBSize: db.Size, Log: log,
		Check: settingsSvc.MetricsCheck,
	}
	ticketSvc := tickets.NewService(db, rbacStore, nil)
	ticketSvc.SetTimezone(settingsSvc.Location)
	slaSvc := sla.NewService(db, nil)
	ticketSvc.SetSLA(slaSvc)
	go slaSvc.Run(ctx, log)
	// Seals stored secrets (webhooks, Matrix, SMTP, IMAP, S3).
	box, err := secretbox.New(cfg.SecretKey)
	if err != nil {
		return err
	}
	// Attachments: the data directory or a bucket (ADR 31). Resumes a
	// move that a restart interrupted.
	storageSvc := storage.New(db, box, cfg.SecretKey, cfg.DataDir, log)
	attStore, err := storageSvc.Open(ctx)
	if err != nil {
		return err
	}
	defer storageSvc.Close()
	ticketSvc.SetStore(attStore)
	kbSvc := kb.NewService(db, nil)
	kbSvc.SetStore(attStore)
	changesSvc := changes.NewService(db, rbacStore, nil)
	changesSvc.SetStore(attStore)
	tokenSvc := tokens.NewService(db, nil)
	idemSvc := idempotency.NewService(db, nil)
	go purgeExpired(ctx, authSvc, accSvc, ssoSvc, tokenSvc, idemSvc, log)
	go autoClose(ctx, ticketSvc, log)
	go purgeOrphanAttachments(ctx, ticketSvc, log)
	recurringSvc := recurring.NewService(db, ticketSvc, rbacStore, nil, log)
	recurringSvc.SetDefaultTimezone(settingsSvc.Location)
	recurringSvc.SetChanges(changesSvc)
	go runSchedules(ctx, recurringSvc, log)
	// Scheduled backups (ADR 30), set up in the admin UI.
	backupSvc := backupjob.NewService(db, box, backupjob.Config{
		DataDir: cfg.DataDir, Version: version, SecretKey: cfg.SecretKey,
		Location: settingsSvc.Location, Log: log,
	})
	go backupSvc.Scheduler(ctx)
	// Delivers outbox events to sinks (ADR 15): webhooks, Matrix and email (ADR 17–19).
	notifySvc := notify.NewService(db, box, settingsSvc.PrivateDestinations, nil)
	notifySvc.SetBaseURL(cfg.BaseURL)
	dispatcher := outbox.NewDispatcher(db, outbox.Config{}, log)
	notifySvc.SetApprovals(changesSvc)
	for _, s := range append(notifySvc.Sinks(), notifySvc.EmailSink(), notifySvc.ApprovalEmailSink()) {
		dispatcher.Register(s)
	}
	// Email to tickets (ADR 25): reads each department's mailbox every minute.
	depSvc := departments.NewService(db, nil)
	inboundSvc := inbound.NewService(db, box, settingsSvc.PrivateDestinations,
		inbound.Deps{Tickets: ticketSvc, Accounts: accSvc, Members: depSvc, Perms: rbacStore}, nil)
	go inboundSvc.Run(ctx, time.Minute)
	// Monitoring alerts to tickets (ADR 26).
	alertsSvc := alerts.NewService(db, ticketSvc, nil)
	go pruneAlerts(ctx, alertsSvc)
	outboxDone := make(chan struct{})
	go func() {
		defer close(outboxDone)
		dispatcher.Run(ctx)
	}()

	ui, err := web.New()
	if err != nil {
		return err
	}
	if !ui.Built() {
		log.Warn("this binary has no web UI; build it with `make web`")
	}
	srv := api.NewServer(cfg.ListenAddr, api.NewHandler(api.Deps{
		Web:            ui,
		DB:             db,
		Auth:           authSvc,
		RBAC:           rbacStore,
		Accounts:       accSvc,
		Tickets:        ticketSvc,
		KB:             kbSvc,
		Changes:        changesSvc,
		Departments:    depSvc,
		Inbound:        inboundSvc,
		Alerts:         alertsSvc,
		Release:        releaseChecker,
		Updater:        updater,
		Backups:        backupSvc,
		Storage:        storageSvc,
		Settings:       settingsSvc,
		Metrics:        metricsReg,
		MetricsHandler: metricsHandler,
		Recurring:      recurringSvc,
		SSO:            ssoSvc,
		SLA:            slaSvc,
		Notify:         notifySvc,
		Tokens:         tokenSvc,
		Version:        version,
		Idempotency:    idemSvc,
		SecureCookies:  cfg.SecureCookies(),
		Log:            log,
	}), log)
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.ListenAddr, "base_url", cfg.BaseURL.String(), "version", version)
		errc <- srv.ListenAndServe()
	}()

	restarting := false
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	case <-restart:
		restarting = true
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err = srv.Shutdown(shutdownCtx)
	// Let in-flight deliveries record their outcome before the database
	// closes; an unrecorded one is retried after its lease anyway.
	select {
	case <-outboxDone:
	case <-shutdownCtx.Done():
	}
	// A manual backup still running is cancelled and recorded as such.
	backupSvc.Stop()
	if restarting && err == nil {
		return &restartError{exe: updater.Exe}
	}
	return err
}

// restartError asks main to run the newly installed binary in this
// process's place, once everything (the database, its lock) is closed.
type restartError struct{ exe string }

func (e *restartError) Error() string { return "restart into " + e.exe }

// purgeExpired deletes expired sessions, MFA challenges, account links
// and API tokens hourly.
func purgeExpired(ctx context.Context, svc *auth.Service, acc *accounts.Service, ssoSvc *sso.Service, tok *tokens.Service, idem *idempotency.Service, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := svc.PurgeSessions(ctx)
			if err != nil {
				log.Warn("purge sessions", "err", err)
				continue
			}
			if n > 0 {
				log.Info("purged sessions", "count", n)
			}
			if _, err := acc.PurgeLinks(ctx); err != nil {
				log.Warn("purge account links", "err", err)
			}
			if _, err := ssoSvc.PurgeLogins(ctx); err != nil {
				log.Warn("purge unfinished SSO sign-ins", "err", err)
			}
			if _, err := tok.PruneExpired(ctx); err != nil {
				log.Warn("purge expired API tokens", "err", err)
			}
			if _, err := idem.Prune(ctx); err != nil {
				log.Warn("purge idempotency keys", "err", err)
			}
		}
	}
}

// autoClose closes resolved tickets once their department's auto-close
// period (default 7 days) has passed, checking every 10 minutes.
func autoClose(ctx context.Context, svc *tickets.Service, log *slog.Logger) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := svc.CloseResolved(ctx)
			if err != nil {
				log.Warn("auto-close tickets", "err", err)
				continue
			}
			if n > 0 {
				log.Info("auto-closed tickets", "count", n)
			}
		}
	}
}

// purgeOrphanAttachments removes, hourly, files whose message never
// committed (a crash mid-request) and abandoned partial uploads. The
// grace period is well beyond the longest an upload request may take.
func purgeOrphanAttachments(ctx context.Context, svc *tickets.Service, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := svc.PurgeOrphanAttachments(ctx, 2*time.Hour)
			if err != nil {
				log.Warn("purge orphaned attachments", "err", err)
				continue
			}
			if n > 0 {
				log.Info("purged orphaned attachments", "count", n)
			}
		}
	}
}

// runSchedules raises recurring tickets every minute, starting straight
// away so runs missed while the server was down are caught up on start.
// The instance lock means this is the only scheduler for the database.
func runSchedules(ctx context.Context, svc *recurring.Service, log *slog.Logger) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		res, err := svc.RunDue(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			log.Warn("recurring schedules", "err", err)
		case res.Created+res.Skipped+res.Failed+res.Missed > 0:
			log.Info("recurring schedules ran", "created", res.Created, "skipped", res.Skipped, "failed", res.Failed, "missed", res.Missed)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// pruneAlerts forgets recovered alerts on long-closed tickets, daily.
func pruneAlerts(ctx context.Context, svc *alerts.Service) {
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		svc.Prune(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
