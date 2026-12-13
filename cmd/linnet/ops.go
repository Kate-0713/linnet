// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/kate-0713/linnet/internal/api"
	"github.com/kate-0713/linnet/internal/backup"
	"github.com/kate-0713/linnet/internal/config"
	"github.com/kate-0713/linnet/internal/store"
)

// runBackup writes a backup archive to the named file, a dated file in
// the current directory, or standard output for "-". It works while the
// server runs and needs only LINNET_DATA_DIR.
func runBackup(ctx context.Context, args []string, lookup func(string) (string, bool), stdout io.Writer, log *slog.Logger) error {
	fset := flag.NewFlagSet("backup", flag.ContinueOnError)
	encrypt := fset.Bool("encrypt", false, "encrypt the archive with a passphrase derived from LINNET_SECRET_KEY (see backup-key)")
	if err := fset.Parse(args); err != nil {
		return err
	}
	if fset.NArg() > 1 {
		return errors.New("usage: linnet backup [--encrypt] [FILE | -]")
	}
	dst := fset.Arg(0)
	if dst == "" {
		dst = "linnet-backup-" + time.Now().UTC().Format("20060102T150405Z") + ".tar.gz"
		if *encrypt {
			dst += backup.EncryptedExt
		}
	}
	dataDir := config.DataDirFromEnv(lookup)
	create := func(w io.Writer) (backup.Result, error) { return backup.Create(ctx, dataDir, version, w) }
	if *encrypt {
		key, _ := lookup("LINNET_SECRET_KEY")
		if len(key) < config.MinSecretKeyLen {
			return errors.New("--encrypt needs LINNET_SECRET_KEY")
		}
		create = func(w io.Writer) (backup.Result, error) {
			ew, err := backup.Encrypt(w, []byte(key))
			if err != nil {
				return backup.Result{}, err
			}
			res, err := backup.Create(ctx, dataDir, version, ew)
			if cerr := ew.Close(); err == nil {
				err = cerr
			}
			return res, err
		}
	}

	if dst == "-" {
		if f, ok := stdout.(*os.File); ok {
			if fi, err := f.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
				return errors.New("refusing to write a backup to a terminal; redirect it to a file")
			}
		}
		res, err := create(stdout)
		if err != nil {
			return err
		}
		logBackup(log, "-", res)
		return nil
	}

	// The archive holds password hashes and encrypted secrets: owner-only,
	// and never over an existing file.
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the operator names the file
	if err != nil {
		return fmt.Errorf("create backup file: %w", err)
	}
	res, err := create(f)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(dst)
		return err
	}
	logBackup(log, dst, res)
	return nil
}

func logBackup(log *slog.Logger, dst string, res backup.Result) {
	log.Info("backup written", "file", dst, "schema_version", res.SchemaVersion, "attachments", res.Attachments)
	if res.AttachmentStore == "s3" {
		log.Info("attachments are in the S3 bucket and aren't in the backup: the bucket's versioning keeps them")
	}
	if res.Missing > 0 {
		log.Warn("attachments recorded in the database had no file and aren't in the backup", "count", res.Missing)
	}
}

// runRestore replaces the data directory's contents with a backup. Linnet
// must be stopped. Existing data is kept, renamed, never deleted.
func runRestore(ctx context.Context, args []string, lookup func(string) (string, bool), stdin io.Reader, log *slog.Logger) error {
	fset := flag.NewFlagSet("restore", flag.ContinueOnError)
	force := fset.Bool("force", false, "replace existing data (it is renamed with a .pre-restore-<time> suffix, not deleted)")
	if err := fset.Parse(args); err != nil {
		return err
	}
	if fset.NArg() != 1 {
		return errors.New("usage: linnet restore [--force] FILE | -")
	}
	dataDir := config.DataDirFromEnv(lookup)

	src := stdin
	if name := fset.Arg(0); name != "-" {
		f, err := os.Open(name) //nolint:gosec // the operator names the file
		if err != nil {
			return fmt.Errorf("open backup: %w", err)
		}
		defer f.Close()
		src = f
	}
	// Encrypted archives (scheduled backups, backup --encrypt) need the key.
	src, err := backup.Decrypt(src, func() []byte {
		k, _ := lookup("LINNET_SECRET_KEY")
		return []byte(k)
	})
	if err != nil {
		return err
	}
	res, err := backup.Restore(ctx, dataDir, src, backup.Options{Replace: *force})
	if errors.Is(err, backup.ErrNotEmpty) {
		return fmt.Errorf("%w; rerun with --force to replace it (the current data is kept, renamed)", err)
	}
	for _, p := range res.SetAside {
		log.Info("previous data kept", "path", p)
	}
	if err != nil {
		return err
	}
	log.Info("backup restored", "created_at", res.CreatedAt, "linnet_version", res.LinnetVersion,
		"schema_version", res.SchemaVersion, "attachments", res.Attachments)
	if res.AttachmentStore == "s3" {
		log.Info("attachments are read from the S3 bucket set up in this backup: LINNET_SECRET_KEY must be the one they were encrypted with")
	}
	if res.Missing > 0 {
		log.Warn("attachments recorded in the database have no file", "count", res.Missing)
	}

	// Open it now, so migrations and any search index rebuild happen here
	// rather than on the next start, and a problem shows up straight away.
	db, err := store.Open(ctx, dataDir, store.Options{Logger: log})
	if err != nil {
		return fmt.Errorf("the restored database didn't open: %w", err)
	}
	return db.Close()
}

// runHealthcheck asks the local server's /readyz and fails unless it says
// ready. It exists for container health checks, since the image has no
// shell or curl.
func runHealthcheck(ctx context.Context, lookup func(string) (string, bool)) error {
	u, err := readyURL(config.ListenAddrFromEnv(lookup))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", u, resp.Status)
	}
	return nil
}

// readyURL turns a listen address into the URL of the local readiness
// probe: a wildcard or empty host becomes loopback.
func readyURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("LINNET_LISTEN_ADDR %q: %w", listen, err)
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/readyz", nil
}

// runOpenAPI prints the OpenAPI document, as served at /api/v1/openapi.json
// (ADR 23). It needs no configuration or database.
func runOpenAPI(out io.Writer) error {
	d, err := api.Document(version)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	_, err = out.Write(append(b, '\n'))
	return err
}

// runBackupKey prints the passphrase encrypted backups are made with, for
// decrypting one with the age command: age -d linnet-backup-….tar.gz.age
func runBackupKey(lookup func(string) (string, bool), stdout io.Writer) error {
	key, _ := lookup("LINNET_SECRET_KEY")
	if len(key) < config.MinSecretKeyLen {
		return errors.New("backup-key needs LINNET_SECRET_KEY")
	}
	pass, err := backup.Passphrase([]byte(key))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, pass)
	return err
}
