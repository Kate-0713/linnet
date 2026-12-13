// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package attachments

import (
	"context"
	"crypto/cipher"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3Config is an S3-compatible bucket (ADR 31).
type S3Config struct {
	Endpoint  string // https://s3.eu-west-2.amazonaws.com
	Region    string
	Bucket    string
	Prefix    string // e.g. "linnet/attachments/"
	AccessKey string
	SecretKey string
}

// S3 stores attachments in a bucket, encrypted by Linnet.
type S3 struct {
	c      *minio.Client
	bucket string
	prefix string
	secret []byte
	tmp    string // local staging for uploads
}

// CheckEndpoint reads an endpoint URL: scheme and host, nothing else.
func CheckEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" ||
		(u.Path != "" && u.Path != "/") || u.User != nil || u.RawQuery != "" {
		return nil, errors.New("must be a URL like https://s3.eu-west-2.amazonaws.com")
	}
	return u, nil
}

// NewS3 returns a bucket store. secret is LINNET_SECRET_KEY; tmpDir is a
// private local directory where uploads are encrypted before they're sent.
func NewS3(cfg S3Config, secret []byte, tmpDir string) (*S3, error) {
	u, err := CheckEndpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	if len(secret) == 0 {
		return nil, errors.New("attachments: S3 needs LINNET_SECRET_KEY to encrypt files")
	}
	c, err := minio.New(u.Host, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: u.Scheme == "https",
		Region: cfg.Region,
	})
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return nil, fmt.Errorf("attachments staging directory: %w", err)
	}
	return &S3{c: c, bucket: cfg.Bucket, prefix: cfg.Prefix, secret: secret, tmp: tmpDir}, nil
}

func (s *S3) key(id uuid.UUID) string {
	k := id.String()
	return s.prefix + k[0:2] + "/" + k[2:4] + "/" + k
}

func opCtx(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

// s3Err keeps an S3 error's code and message, which say what to fix, and
// turns a missing object into fs.ErrNotExist.
func s3Err(err error) error {
	if err == nil {
		return nil
	}
	r := minio.ToErrorResponse(err)
	switch r.Code {
	case "":
		return err
	case "NoSuchKey":
		return fs.ErrNotExist
	}
	return fmt.Errorf("%s: %s", r.Code, r.Message)
}

// Put encrypts r into a local temporary file, then uploads it whole: a
// failed upload leaves nothing in the bucket.
func (s *S3) Put(id uuid.UUID, r io.Reader, maxBytes int64) (int64, []byte, error) {
	tmp, err := os.CreateTemp(s.tmp, "upload-*")
	if err != nil {
		return 0, nil, fmt.Errorf("create temp file: %w", err)
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	enc, err := newSealer(tmp, s.secret, id)
	if err != nil {
		return 0, nil, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(enc, h), io.LimitReader(r, maxBytes+1))
	if err != nil {
		return 0, nil, fmt.Errorf("write file: %w", err)
	}
	if n > maxBytes {
		return 0, nil, ErrTooLarge
	}
	if err := enc.Close(); err != nil {
		return 0, nil, err
	}
	size := sealedSize(n)
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return 0, nil, err
	}
	ctx, cancel := opCtx(10 * time.Minute)
	defer cancel()
	// One request for anything up to 64 MiB: no multipart uploads left
	// half-done in the bucket.
	_, err = s.c.PutObject(ctx, s.bucket, s.key(id), tmp, size, minio.PutObjectOptions{
		ContentType: "application/octet-stream", PartSize: 64 << 20,
	})
	if err != nil {
		return 0, nil, fmt.Errorf("upload: %w", s3Err(err))
	}
	return n, h.Sum(nil), nil
}

// Has reports whether the file is stored.
func (s *S3) Has(id uuid.UUID) (bool, error) {
	ctx, cancel := opCtx(30 * time.Second)
	defer cancel()
	_, err := s.c.StatObject(ctx, s.bucket, s.key(id), minio.StatObjectOptions{})
	if err = s3Err(err); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Open returns the decrypted file; reads fetch only what's needed.
func (s *S3) Open(id uuid.UUID) (io.ReadSeekCloser, error) {
	ctx, cancel := opCtx(30 * time.Second)
	defer cancel()
	info, err := s.c.StatObject(ctx, s.bucket, s.key(id), minio.StatObjectOptions{})
	if err != nil {
		return nil, s3Err(err)
	}
	size, err := plainSize(info.Size)
	if err != nil {
		return nil, err
	}
	var opts minio.GetObjectOptions
	_ = opts.SetRange(0, headerSize-1)
	obj, err := s.c.GetObject(ctx, s.bucket, s.key(id), opts)
	if err != nil {
		return nil, s3Err(err)
	}
	head := make([]byte, headerSize)
	_, err = io.ReadFull(obj, head)
	_ = obj.Close()
	if err != nil {
		return nil, s3Err(err)
	}
	if string(head[:4]) != string(magic) {
		return nil, ErrCorrupt
	}
	aead, err := fileAEAD(s.secret, head[4:20], id)
	if err != nil {
		return nil, err
	}
	last := uint32(0)
	if size > 0 {
		last = uint32((size - 1) / chunkSize) //nolint:gosec // bounded by the 4 GiB chunk limit
	}
	return &s3Reader{s: s, id: id, size: size, last: last, prefix: head[20:27], aead: aead}, nil
}

type s3Reader struct {
	s      *S3
	id     uuid.UUID
	size   int64
	last   uint32
	prefix []byte
	aead   cipher.AEAD
	pos    int64
	obj    io.ReadCloser
	plain  io.Reader
	cancel context.CancelFunc
}

func (r *s3Reader) Read(p []byte) (int, error) {
	if r.pos >= r.size {
		return 0, io.EOF
	}
	if r.plain == nil {
		if err := r.start(); err != nil {
			return 0, err
		}
	}
	n, err := r.plain.Read(p)
	r.pos += int64(n)
	if errors.Is(err, io.EOF) && r.pos < r.size {
		err = fmt.Errorf("%w: cut short", ErrCorrupt)
	}
	return n, err
}

// start fetches from the chunk holding pos to the end.
func (r *s3Reader) start() error {
	chunk := r.pos / chunkSize
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	var opts minio.GetObjectOptions
	_ = opts.SetRange(headerSize+chunk*sealedChunk, 0)
	obj, err := r.s.c.GetObject(ctx, r.s.bucket, r.s.key(r.id), opts)
	if err != nil {
		cancel()
		return s3Err(err)
	}
	r.obj, r.cancel = obj, cancel
	o := &opener{
		r: obj, aead: r.aead, prefix: r.prefix, index: uint32(chunk), last: r.last, //nolint:gosec // bounded
		in: make([]byte, sealedChunk),
	}
	// Skip to pos within the chunk.
	if skip := r.pos - chunk*chunkSize; skip > 0 {
		if _, err := io.CopyN(io.Discard, o, skip); err != nil {
			r.stop()
			return s3Err(err)
		}
	}
	r.plain = o
	return nil
}

func (r *s3Reader) stop() {
	if r.obj != nil {
		_ = r.obj.Close()
		r.cancel()
	}
	r.obj, r.plain, r.cancel = nil, nil, nil
}

func (r *s3Reader) Seek(offset int64, whence int) (int64, error) {
	var pos int64
	switch whence {
	case io.SeekStart:
		pos = offset
	case io.SeekCurrent:
		pos = r.pos + offset
	case io.SeekEnd:
		pos = r.size + offset
	default:
		return 0, errors.New("attachments: bad whence")
	}
	if pos < 0 {
		return 0, errors.New("attachments: negative position")
	}
	if pos != r.pos {
		r.stop()
		r.pos = pos
	}
	return pos, nil
}

func (r *s3Reader) Close() error {
	r.stop()
	return nil
}

// Delete removes a file; a missing one is fine.
func (s *S3) Delete(id uuid.UUID) error {
	ctx, cancel := opCtx(30 * time.Second)
	defer cancel()
	return s3Err(s.c.RemoveObject(ctx, s.bucket, s.key(id), minio.RemoveObjectOptions{}))
}

// Walk visits stored files.
func (s *S3) Walk(fn func(key uuid.UUID, mod time.Time) error) error {
	ctx, cancel := opCtx(time.Hour)
	defer cancel()
	for o := range s.c.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: s.prefix, Recursive: true}) {
		if o.Err != nil {
			return s3Err(o.Err)
		}
		id, err := uuid.Parse(path.Base(o.Key))
		if err != nil || s.key(id) != o.Key {
			continue // not ours
		}
		if err := fn(id, o.LastModified); err != nil {
			return err
		}
	}
	return nil
}

// PurgeTemp removes local staging files left by a crash mid-upload.
func (s *S3) PurgeTemp(age time.Duration) (int, error) {
	return purgeDir(s.tmp, age)
}

// Test writes, reads back and deletes a small encrypted file.
func (s *S3) Test() error {
	id := uuid.Must(uuid.NewV7())
	if _, _, err := s.Put(id, strings.NewReader("linnet"), 100); err != nil {
		return err
	}
	defer func() { _ = s.Delete(id) }()
	f, err := s.Open(id)
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	if string(b) != "linnet" {
		return errors.New("read back something else")
	}
	return nil
}
