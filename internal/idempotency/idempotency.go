// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package idempotency keeps POST responses by Idempotency-Key, so a
// client can retry a request without doing it twice (ADR 22).
package idempotency

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/idempotency/idempotencydb"
)

// TTL is how long a key and its response are kept.
const TTL = 24 * time.Hour

// Service stores keys.
type Service struct {
	q   *idempotencydb.Queries
	now func() time.Time
}

// NewService returns a Service; now may be nil for the real clock.
func NewService(db idempotencydb.DBTX, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{q: idempotencydb.New(db), now: now}
}

// Record is a key's stored request and, once finished, response.
type Record struct {
	Method, Path string
	RequestHash  []byte
	Status       int // 0 while the first request runs
	Replayable   bool
	ContentType  string
	Location     string
	Body         []byte
}

// Response is what Finish stores.
type Response struct {
	Status      int
	Replayable  bool
	ContentType string
	Location    string
	Body        []byte
}

var placeholder = make([]byte, 32)

// Reserve claims key for user. ok is false if the key exists: Get it.
func (s *Service) Reserve(ctx context.Context, user uuid.UUID, key, method, path string) (bool, error) {
	n, err := s.q.ReserveKey(ctx, idempotencydb.ReserveKeyParams{UserID: user, Key: key, Method: method, Path: path, RequestHash: placeholder, CreatedAt: s.now()})
	if err != nil {
		return false, fmt.Errorf("reserve idempotency key: %w", err)
	}
	return n == 1, nil
}

// ErrExpired means a stored key is past its TTL (and awaits pruning).
var ErrExpired = errors.New("idempotency: expired")

// Get returns a key's record.
func (s *Service) Get(ctx context.Context, user uuid.UUID, key string) (Record, error) {
	r, err := s.q.GetKey(ctx, idempotencydb.GetKeyParams{UserID: user, Key: key})
	if err != nil {
		return Record{}, err
	}
	if s.now().Sub(r.CreatedAt) > TTL {
		return Record{}, ErrExpired
	}
	return Record{
		Method: r.Method, Path: r.Path, RequestHash: r.RequestHash, Status: int(r.Status),
		Replayable: r.Replayable, ContentType: r.ContentType, Location: r.Location, Body: r.Body,
	}, nil
}

// Finish stores the response to a reserved key, with the hash of the
// request it answered.
func (s *Service) Finish(ctx context.Context, user uuid.UUID, key string, requestHash []byte, resp Response) error {
	if !resp.Replayable {
		resp.Body = nil
	}
	return s.q.FinishKey(ctx, idempotencydb.FinishKeyParams{
		UserID: user, Key: key, RequestHash: requestHash, Status: int64(resp.Status), Replayable: resp.Replayable,
		ContentType: resp.ContentType, Location: resp.Location, Body: resp.Body,
	})
}

// Release frees a reserved key whose request didn't finish (a server
// error), so it can be retried.
func (s *Service) Release(ctx context.Context, user uuid.UUID, key string) error {
	return s.q.ReleaseKey(ctx, idempotencydb.ReleaseKeyParams{UserID: user, Key: key})
}

// Prune deletes keys past their TTL.
func (s *Service) Prune(ctx context.Context) (int64, error) {
	return s.q.DeleteExpiredKeys(ctx, s.now().Add(-TTL))
}
