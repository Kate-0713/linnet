// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { expect, it } from 'vitest';
import { expired, offeredScopes, scopeInfo, type ApiToken } from './tokens.ts';

it('offers the admin scope only to admins', () => {
	const all = Object.keys(scopeInfo);
	expect(offeredScopes(all, false)).not.toContain('admin');
	expect(offeredScopes(all, true)).toContain('admin');
	expect(offeredScopes(all, false)).toContain('departments:admin');
});

it('knows when a token has expired', () => {
	const t = (expires_at: string | null) => ({ expires_at }) as ApiToken;
	const now = Date.parse('2026-12-12T12:00:00Z');
	expect(expired(t(null), now)).toBe(false);
	expect(expired(t('2026-12-12T12:00:00Z'), now)).toBe(true);
	expect(expired(t('2026-12-13T00:00:00Z'), now)).toBe(false);
});
