// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package backupjob

import "context"

// Tick runs one pass of the scheduler.
func (s *Service) Tick(ctx context.Context) error { return s.tick(ctx) }
