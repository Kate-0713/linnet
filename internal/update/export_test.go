// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package update

// AllowHTTPForTests lets downloads come from a plain-HTTP test server.
func (u *Updater) AllowHTTPForTests() { u.allowHTTP = true }
