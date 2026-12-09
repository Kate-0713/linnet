// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/tickets/ticketsdb"
)

// ErrNoStore means attachments were sent but no store is configured.
var ErrNoStore = errors.New("tickets: attachments are not configured")

// Attachment is a file on a message. It has no visibility of its own:
// whoever can see the message can see its files, and nobody else.
type Attachment struct {
	ID          uuid.UUID
	MessageID   uuid.UUID
	Filename    string
	ContentType string
	Size        int64
	SHA256      []byte // set by OpenAttachment only
	CreatedAt   time.Time
}

// Upload is a file already written to the store, waiting to be attached
// to a message by AddMessage. Until then it is an orphan, removed by
// DiscardUploads or, after a crash, by PurgeOrphanAttachments.
type Upload struct {
	ID          uuid.UUID
	Filename    string
	ContentType string
	Size        int64
	SHA256      []byte
}

// SetStore enables attachments.
func (s *Service) SetStore(st attachments.Store) { s.store = st }

// CheckMessage runs AddMessage's validation and permission checks without
// writing anything, so a handler can refuse a message before accepting
// any file bytes. AddMessage checks again; this is only an early exit.
func (s *Service) CheckMessage(ctx context.Context, c Caller, number int64, in MessageInput) error {
	in = in.withDefaults()
	if err := in.validate(true); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		cur, err := s.lock(ctx, s.q.WithTx(tx), c, number)
		if err != nil {
			return err
		}
		return checkMessagePerms(c, cur, in)
	})
}

// StoreUpload checks a file against the allowlist, by name and content,
// and writes it to the store. The content type stored is the canonical
// one for the extension, never what the client claimed.
func (s *Service) StoreUpload(name string, r io.Reader) (Upload, error) {
	if s.store == nil {
		return Upload{}, ErrNoStore
	}
	name = attachments.CleanFilename(name)
	br := bufio.NewReaderSize(r, 512)
	head, err := br.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		return Upload{}, fmt.Errorf("read upload: %w", err)
	}
	ct, err := attachments.Classify(name, head)
	if err != nil {
		return Upload{}, err
	}
	id := uuid.Must(uuid.NewV7())
	n, sum, err := s.store.Put(id, br, attachments.MaxFileSize)
	if err != nil {
		return Upload{}, err
	}
	return Upload{ID: id, Filename: name, ContentType: ct, Size: n, SHA256: sum}, nil
}

// DiscardUploads deletes stored uploads that won't be attached.
func (s *Service) DiscardUploads(ups []Upload) {
	for _, u := range ups {
		if err := s.store.Delete(u.ID); err != nil {
			slog.Warn("discard upload", "id", u.ID, "err", err)
		}
	}
}

func insertAttachments(ctx context.Context, q *ticketsdb.Queries, c Caller, ticketID, messageID uuid.UUID, ups []Upload) ([]Attachment, error) {
	out := make([]Attachment, 0, len(ups))
	for _, u := range ups {
		if err := q.InsertAttachment(ctx, ticketsdb.InsertAttachmentParams{
			ID: u.ID, DepartmentID: c.DepartmentID, TicketID: ticketID, MessageID: messageID, UploaderID: c.UserID,
			Filename: u.Filename, ContentType: u.ContentType, SizeBytes: u.Size, Sha256: u.SHA256,
		}); err != nil {
			return nil, fmt.Errorf("insert attachment: %w", err)
		}
		out = append(out, Attachment{ID: u.ID, MessageID: messageID, Filename: u.Filename, ContentType: u.ContentType, Size: u.Size})
	}
	return out, nil
}

// attachmentsByMessage lists the attachments the caller can see on a ticket.
func (s *Service) attachmentsByMessage(ctx context.Context, c Caller, ticketID uuid.UUID) (map[uuid.UUID][]Attachment, error) {
	rows, err := s.q.ListAttachments(ctx, ticketsdb.ListAttachmentsParams{
		DepartmentID: c.DepartmentID, TicketID: ticketID, IncludeInternal: c.Perms.Has(rbac.TicketReadInternal),
	})
	if err != nil {
		return nil, fmt.Errorf("list attachments: %w", err)
	}
	out := map[uuid.UUID][]Attachment{}
	for _, r := range rows {
		out[r.MessageID] = append(out[r.MessageID], Attachment{
			ID: r.ID, MessageID: r.MessageID, Filename: r.Filename, ContentType: r.ContentType, Size: r.SizeBytes, CreatedAt: r.CreatedAt,
		})
	}
	return out, nil
}

// OpenAttachment returns an attachment and its content, if the caller can
// see the ticket and the message it belongs to. Anything else is
// ErrNotFound, so IDs can't be probed. The caller closes the reader.
func (s *Service) OpenAttachment(ctx context.Context, c Caller, number int64, id uuid.UUID) (Attachment, io.ReadSeekCloser, error) {
	if s.store == nil {
		return Attachment{}, nil, ErrNotFound
	}
	t, err := s.Get(ctx, c, number) // applies the read_own restriction
	if err != nil {
		return Attachment{}, nil, err
	}
	r, err := s.q.GetAttachment(ctx, ticketsdb.GetAttachmentParams{
		DepartmentID: c.DepartmentID, TicketID: t.ID, ID: id, IncludeInternal: c.Perms.Has(rbac.TicketReadInternal),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Attachment{}, nil, ErrNotFound
	}
	if err != nil {
		return Attachment{}, nil, fmt.Errorf("get attachment: %w", err)
	}
	f, err := s.store.Open(id)
	if err != nil {
		return Attachment{}, nil, fmt.Errorf("open attachment %s: %w", id, err)
	}
	return Attachment{
		ID: r.ID, MessageID: r.MessageID, Filename: r.Filename, ContentType: r.ContentType,
		Size: r.SizeBytes, SHA256: r.Sha256, CreatedAt: r.CreatedAt,
	}, f, nil
}

// PurgeOrphanAttachments removes stored files with no database row that
// are older than grace (an upload whose message never committed), and
// abandoned partial uploads. grace must comfortably exceed the time an
// upload request can take.
func (s *Service) PurgeOrphanAttachments(ctx context.Context, grace time.Duration) (int, error) {
	if s.store == nil {
		return 0, nil
	}
	n, err := s.store.PurgeTemp(grace)
	if err != nil {
		return n, fmt.Errorf("purge temp files: %w", err)
	}
	cutoff := s.now().Add(-grace)
	var batch []uuid.UUID
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		existing, err := s.q.ExistingAttachmentIDs(ctx, batch)
		if err != nil {
			return fmt.Errorf("check attachments: %w", err)
		}
		keep := make(map[uuid.UUID]bool, len(existing))
		for _, id := range existing {
			keep[id] = true
		}
		for _, id := range batch {
			if !keep[id] {
				if err := s.store.Delete(id); err != nil {
					return err
				}
				n++
			}
		}
		batch = batch[:0]
		return nil
	}
	err = s.store.Walk(func(key uuid.UUID, mod time.Time) error {
		if mod.After(cutoff) {
			return nil
		}
		batch = append(batch, key)
		if len(batch) == 500 {
			return flush()
		}
		return nil
	})
	if err == nil {
		err = flush()
	}
	return n, err
}
