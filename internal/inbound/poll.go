// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package inbound

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/inbound/inbounddb"
)

// maxPerPoll bounds the messages read from one mailbox per poll, so one
// busy mailbox can't hold up the rest; the next poll carries on.
const maxPerPoll = 100

// keepLog is how long the processed-message log is kept.
const keepLog = 90 * 24 * time.Hour

// Run polls every interval until ctx ends.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.PollAll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// PollAll reads every active mailbox once.
func (s *Service) PollAll(ctx context.Context) {
	boxes, err := s.q.ActiveMailboxes(ctx)
	if err != nil {
		slog.Error("inbound: list mailboxes", "err", err)
		return
	}
	for _, m := range boxes {
		if ctx.Err() != nil {
			return
		}
		s.poll(ctx, m)
	}
	if _, err := s.q.PruneMessages(ctx, s.now().Add(-keepLog)); err != nil {
		slog.Error("inbound: prune log", "err", err)
	}
}

func (s *Service) poll(ctx context.Context, m inbounddb.Mailbox) {
	err := s.pollOne(ctx, m)
	msg := ""
	if err != nil {
		var te *TestError
		if errors.As(err, &te) {
			msg = te.Msg
		} else {
			msg = "couldn't read the mailbox: see the server log"
		}
		slog.Warn("inbound: poll", "mailbox", m.ID, "err", err)
	}
	now := s.now()
	if err := s.q.SetPollResult(ctx, inbounddb.SetPollResultParams{ID: m.ID, LastPolledAt: &now, LastError: clip(msg, 500)}); err != nil {
		slog.Error("inbound: save poll result", "mailbox", m.ID, "err", err)
	}
}

// PollDepartment reads one department's mailbox now (tests, and a future
// "check now" button).
func (s *Service) PollDepartment(ctx context.Context, dept uuid.UUID) error {
	m, err := s.q.GetMailbox(ctx, dept)
	if err != nil {
		return err
	}
	return s.pollOne(ctx, m)
}

func (s *Service) pollOne(ctx context.Context, m inbounddb.Mailbox) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	c, err := s.connect(ctx, m)
	if err != nil {
		return err
	}
	defer c.close()
	sel, err := c.selectFolder(m.Folder)
	if err != nil {
		return err
	}
	// UIDs are 32-bit; anything else stored means start afresh.
	if int64(sel.UIDValidity) != m.UidValidity || m.UidValidity == 0 || m.LastUid < 0 || m.LastUid > math.MaxUint32 {
		// First poll, or the folder was rebuilt: start from now. Mail
		// already there is never imported (it could be years of it).
		last := int64(0)
		if sel.UIDNext > 0 {
			last = int64(sel.UIDNext) - 1
		} else if uids, err := c.newUIDs(0); err == nil && len(uids) > 0 {
			last = int64(uids[len(uids)-1])
		}
		return s.q.SetCursor(ctx, inbounddb.SetCursorParams{ID: m.ID, UidValidity: int64(sel.UIDValidity), LastUid: last})
	}
	uids, err := c.newUIDs(imap.UID(uint32(m.LastUid))) //nolint:gosec // checked above
	if err != nil {
		return err
	}
	if len(uids) > maxPerPoll {
		uids = uids[:maxPerPoll]
	}
	own, err := s.ownAddresses(ctx)
	if err != nil {
		return err
	}
	for _, uid := range uids {
		if err := s.message(ctx, c, m, uid, own); err != nil {
			return err
		}
		// Past this message: whatever happened to it is in the log.
		if err := s.q.SetCursor(ctx, inbounddb.SetCursorParams{ID: m.ID, UidValidity: m.UidValidity, LastUid: int64(uid)}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) message(ctx context.Context, c *conn, m inbounddb.Mailbox, uid imap.UID, own map[string]bool) error {
	size, err := c.size(uid)
	if err != nil {
		return err
	}
	if size < 0 {
		return nil
	}
	if size > MaxMessageSize {
		return s.record(ctx, m, Email{MessageKey: "uid:" + itoa(m.UidValidity) + ":" + itoa(int64(uid))},
			result{OutcomeRejected, "the message is larger than 40 MB", noTicket})
	}
	raw, err := c.fetch(uid)
	if err != nil {
		return err
	}
	if raw == nil {
		return nil
	}
	err = s.handle(ctx, m, raw, own)
	if errors.Is(err, errLeaveUnread) {
		return nil
	}
	if err != nil {
		// The database failed: stop here and try this message again on
		// the next poll (the log dedupes by Message-ID).
		return err
	}
	if err := c.markSeen(uid); err != nil {
		slog.Warn("inbound: mark seen", "mailbox", m.ID, "err", err)
	}
	return nil
}

func (s *Service) ownAddresses(ctx context.Context) (map[string]bool, error) {
	addrs, err := s.q.OwnAddresses(ctx)
	if err != nil {
		return nil, err
	}
	own := make(map[string]bool, len(addrs))
	for _, a := range addrs {
		own[strings.ToLower(strings.TrimSpace(a))] = true
	}
	return own, nil
}
