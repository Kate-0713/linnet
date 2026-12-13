// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package backupjob

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// archiveName matches the archives this job writes, and only those: pruning
// never touches anything else at a destination.
var archiveName = regexp.MustCompile(`^linnet-backup-\d{8}T\d{6}Z\.tar\.gz(\.age)?$`)

// destination is where archives go.
type destination interface {
	Name() string
	Put(ctx context.Context, name, file string, size int64) error
	// List returns the archives there, in any order.
	List(ctx context.Context) ([]string, error)
	Delete(ctx context.Context, name string) error
	// Test writes and deletes a small file.
	Test(ctx context.Context) error
}

// prune deletes all but the newest keep archives. Names sort by time.
func prune(ctx context.Context, d destination, keep int) (int, error) {
	names, err := d.List(ctx)
	if err != nil {
		return 0, err
	}
	var ours []string
	for _, n := range names {
		if archiveName.MatchString(n) {
			ours = append(ours, n)
		}
	}
	slices.Sort(ours)
	deleted := 0
	for len(ours) > keep {
		if err := d.Delete(ctx, ours[0]); err != nil {
			return deleted, err
		}
		ours = ours[1:]
		deleted++
	}
	return deleted, nil
}

// dirDest is a directory on the server: another disk, or a NAS mount.
type dirDest struct{ dir string }

func (d dirDest) Name() string { return d.dir }

// checkDir validates a backup directory: absolute, existing, a directory,
// and not inside the data directory (a backup there is lost with it).
func checkDir(dir, dataDir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("must be an absolute path")
	}
	clean := filepath.Clean(dir)
	if data, err := filepath.Abs(dataDir); err == nil {
		if rel, err := filepath.Rel(data, clean); err == nil && !strings.HasPrefix(rel, "..") {
			return errors.New("is inside the data directory: a backup there is lost along with it")
		}
	}
	fi, err := os.Stat(clean)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("doesn't exist")
	case err != nil:
		return errors.New("can't be read by the account Linnet runs as")
	case !fi.IsDir():
		return errors.New("isn't a directory")
	}
	return nil
}

func (d dirDest) Put(_ context.Context, name, file string, _ int64) error {
	in, err := os.Open(file) //nolint:gosec // our own archive
	if err != nil {
		return err
	}
	defer in.Close()
	part := filepath.Join(d.dir, "."+name+".partial")
	out, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // the admin's directory
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(part, filepath.Join(d.dir, name))
	}
	if err != nil {
		_ = os.Remove(part)
	}
	return err
}

func (d dirDest) List(context.Context) ([]string, error) {
	es, err := os.ReadDir(d.dir)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(es))
	for _, e := range es {
		if e.Type().IsRegular() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

func (d dirDest) Delete(_ context.Context, name string) error {
	return os.Remove(filepath.Join(d.dir, name))
}

func (d dirDest) Test(context.Context) error {
	f, err := os.CreateTemp(d.dir, ".linnet-backup-test-")
	if err != nil {
		return errors.New("can't write there: check the directory's owner and permissions")
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

// S3 is an S3-compatible bucket: AWS, Backblaze B2, Cloudflare R2, Wasabi,
// MinIO, Garage…
type S3 struct {
	Endpoint  string // https://s3.eu-west-2.amazonaws.com
	Region    string
	Bucket    string
	Prefix    string // e.g. "linnet/"
	AccessKey string
	SecretKey string
}

type s3Dest struct {
	cfg S3
	c   *minio.Client
}

// checkEndpoint reads an endpoint URL: scheme and host, nothing else.
func checkEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" ||
		(u.Path != "" && u.Path != "/") || u.User != nil || u.RawQuery != "" {
		return nil, errors.New("must be a URL like https://s3.eu-west-2.amazonaws.com")
	}
	return u, nil
}

func newS3(cfg S3) (*s3Dest, error) {
	u, err := checkEndpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	c, err := minio.New(u.Host, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: u.Scheme == "https",
		Region: cfg.Region,
	})
	if err != nil {
		return nil, err
	}
	return &s3Dest{cfg: cfg, c: c}, nil
}

func (d *s3Dest) Name() string { return "s3://" + d.cfg.Bucket + "/" + d.cfg.Prefix }

func (d *s3Dest) Put(ctx context.Context, name, file string, size int64) error {
	f, err := os.Open(file) //nolint:gosec // our own archive
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = d.c.PutObject(ctx, d.cfg.Bucket, d.cfg.Prefix+name, f, size, minio.PutObjectOptions{ContentType: "application/octet-stream"})
	return s3Err(err)
}

func (d *s3Dest) List(ctx context.Context) ([]string, error) {
	var out []string
	for o := range d.c.ListObjects(ctx, d.cfg.Bucket, minio.ListObjectsOptions{Prefix: d.cfg.Prefix}) {
		if o.Err != nil {
			return nil, s3Err(o.Err)
		}
		name := strings.TrimPrefix(o.Key, d.cfg.Prefix)
		if !strings.Contains(name, "/") {
			out = append(out, name)
		}
	}
	return out, nil
}

func (d *s3Dest) Delete(ctx context.Context, name string) error {
	return s3Err(d.c.RemoveObject(ctx, d.cfg.Bucket, d.cfg.Prefix+name, minio.RemoveObjectOptions{}))
}

func (d *s3Dest) Test(ctx context.Context) error {
	key := d.cfg.Prefix + ".linnet-backup-test"
	if _, err := d.c.PutObject(ctx, d.cfg.Bucket, key, strings.NewReader("test"), 4, minio.PutObjectOptions{}); err != nil {
		return s3Err(err)
	}
	if _, err := d.List(ctx); err != nil {
		return err
	}
	return s3Err(d.c.RemoveObject(ctx, d.cfg.Bucket, key, minio.RemoveObjectOptions{}))
}

// s3Err keeps an S3 error's code and message, which say what to fix.
func s3Err(err error) error {
	if err == nil {
		return nil
	}
	if r := minio.ToErrorResponse(err); r.Code != "" {
		return fmt.Errorf("%s: %s", r.Code, r.Message)
	}
	return err
}
