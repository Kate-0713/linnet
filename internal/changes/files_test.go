// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package changes_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/attachments"
	"github.com/kate-0713/linnet/internal/changes"
	"github.com/kate-0713/linnet/internal/page"
	"github.com/kate-0713/linnet/internal/validate"
)

func (w *world) files() {
	w.t.Helper()
	st, err := attachments.NewFS(w.t.TempDir())
	if err != nil {
		w.t.Fatal(err)
	}
	w.svc.SetStore(st)
}

func (w *world) addFile(c changes.Caller, n int64) (changes.File, error) {
	return w.svc.AddFile(ctx, c, n, "notes.txt", bytes.NewBufferString("steps"))
}

// A file is part of the plan: adding or removing one is a new plan version,
// and sends a scheduled change back for approval.
func TestFilesAreContent(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.files()
	x := w.create("Patch", changes.Normal)
	w.status(x, changes.Scheduled)
	f, err := w.addFile(w.tech, x.Number)
	if err != nil {
		t.Fatal(err)
	}
	got := w.must(w.svc.Get(ctx, w.tech, x.Number))
	if got.Status != changes.AwaitingApproval || got.PlanVersion != 2 || len(got.Files) != 1 {
		t.Fatalf("after adding: %s, plan %d, %d files", got.Status, got.PlanVersion, len(got.Files))
	}
	w.status(x, changes.Scheduled)
	if err := w.svc.RemoveFile(ctx, w.tech, x.Number, f.ID); err != nil {
		t.Fatal(err)
	}
	got = w.must(w.svc.Get(ctx, w.tech, x.Number))
	if got.Status != changes.AwaitingApproval || got.PlanVersion != 3 || len(got.Files) != 0 {
		t.Fatalf("after removing: %s, plan %d, %d files", got.Status, got.PlanVersion, len(got.Files))
	}
	events, _, err := w.svc.Events(ctx, w.tech, x.Number, page.Request{})
	if err != nil || len(events) != 3 || events[1].Type != "file_added" || events[2].Type != "file_removed" {
		t.Fatalf("events = %+v, %v", events, err)
	}
}

func TestFileAccess(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.files()
	x, y := w.create("Patch", changes.Normal), w.create("Other", changes.Normal)
	f, err := w.addFile(w.tech, x.Number)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name              string
		caller            changes.Caller
		number            int64
		add, open, remove error
	}{
		{"another technician", w.other, x.Number, changes.ErrForbidden, nil, changes.ErrForbidden},
		{"auditor", w.auditor, x.Number, changes.ErrForbidden, nil, changes.ErrForbidden},
		{"requester", w.requester, x.Number, changes.ErrNotFound, changes.ErrNotFound, changes.ErrNotFound},
		{"another department", w.outsider, x.Number, changes.ErrNotFound, changes.ErrNotFound, changes.ErrNotFound},
		{"another change's file", w.tech, y.Number, nil, changes.ErrNotFound, changes.ErrNotFound},
	} {
		_, content, err := w.svc.OpenFile(ctx, tc.caller, tc.number, f.ID)
		if !errors.Is(err, tc.open) {
			t.Errorf("%s: open = %v, want %v", tc.name, err, tc.open)
		}
		if content != nil {
			_ = content.Close()
		}
		if err := w.svc.RemoveFile(ctx, tc.caller, tc.number, f.ID); !errors.Is(err, tc.remove) {
			t.Errorf("%s: remove = %v, want %v", tc.name, err, tc.remove)
		}
		if tc.add != nil {
			if _, err := w.addFile(tc.caller, tc.number); !errors.Is(err, tc.add) {
				t.Errorf("%s: add = %v, want %v", tc.name, err, tc.add)
			}
		}
	}
	if err := w.svc.RemoveFile(ctx, w.admin, x.Number, uuid.Must(uuid.NewV7())); !errors.Is(err, changes.ErrNotFound) {
		t.Errorf("no such file: %v", err)
	}
}

func TestFileLimitsAndLocks(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.files()
	x := w.create("Patch", changes.Normal)
	first, err := w.addFile(w.tech, x.Number)
	if err != nil {
		t.Fatal(err)
	}
	for range changes.MaxFilesPerChange - 1 {
		if _, err := w.addFile(w.tech, x.Number); err != nil {
			t.Fatal(err)
		}
	}
	var fe validate.FieldErrors
	if _, err := w.addFile(w.tech, x.Number); !errors.As(err, &fe) || fe["files"] == "" {
		t.Errorf("one too many: %v", err)
	}
	w.status(x, changes.InProgress)
	if _, err := w.addFile(w.tech, x.Number); !errors.Is(err, changes.ErrLocked) {
		t.Errorf("add once started: %v", err)
	}
	if err := w.svc.RemoveFile(ctx, w.tech, x.Number, first.ID); !errors.Is(err, changes.ErrLocked) {
		t.Errorf("remove once started: %v", err)
	}
}

// Once work starts on an emergency change, files are only added: nothing an
// approver should see can disappear.
func TestEmergencyFilesAreAddOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.files()
	x := w.create("Outage", changes.Emergency)
	early, err := w.addFile(w.tech, x.Number)
	if err != nil {
		t.Fatal(err)
	}
	for _, to := range []changes.Status{changes.InProgress, changes.Completed} {
		w.must(w.move(w.tech, x.Number, to))
		if err := w.svc.RemoveFile(ctx, w.tech, x.Number, early.ID); !errors.Is(err, changes.ErrLocked) {
			t.Errorf("remove while %s: %v", to, err)
		}
		if err := w.svc.RemoveFile(ctx, w.admin, x.Number, early.ID); !errors.Is(err, changes.ErrLocked) {
			t.Errorf("admin remove while %s: %v", to, err)
		}
		if _, err := w.addFile(w.tech, x.Number); err != nil {
			t.Errorf("add while %s: %v", to, err)
		}
		got := w.must(w.svc.Get(ctx, w.tech, x.Number))
		if got.FilesRemovable || !got.Editable {
			t.Errorf("while %s: removable %v, editable %v", to, got.FilesRemovable, got.Editable)
		}
	}
}
