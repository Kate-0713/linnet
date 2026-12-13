// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package attachments

import (
	"bufio"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"
)

// Upload is a file already written to the store, waiting for the database
// row that gives it an owner. Until then it is an orphan.
type Upload struct {
	ID          uuid.UUID
	Filename    string
	ContentType string
	Size        int64
	SHA256      []byte
}

// Save checks a file against the allowlist, by name and content, and
// writes it to the store under a new ID. The content type is the canonical
// one for the extension, never what the client claimed.
func Save(st Store, name string, r io.Reader) (Upload, error) {
	name = CleanFilename(name)
	br := bufio.NewReaderSize(r, 512)
	head, err := br.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		return Upload{}, fmt.Errorf("read upload: %w", err)
	}
	ct, err := Classify(name, head)
	if err != nil {
		return Upload{}, err
	}
	id := uuid.Must(uuid.NewV7())
	n, sum, err := st.Put(id, br, MaxFileSize)
	if err != nil {
		return Upload{}, err
	}
	return Upload{ID: id, Filename: name, ContentType: ct, Size: n, SHA256: sum}, nil
}
