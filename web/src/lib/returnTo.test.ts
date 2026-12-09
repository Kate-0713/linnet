// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import { loginHref, safeReturnTo } from './returnTo.ts';

describe('safeReturnTo', () => {
	// The same cases as the server's TestSafeReturnTo.
	it.each([
		['/tickets/IT-1?x=1', '/tickets/IT-1?x=1'],
		['', '/'],
		[null, '/'],
		['//evil.example', '/'],
		['/\\evil.example', '/'],
		['https://evil', '/'],
		['tickets', '/'],
		['/a\r\nLocation: x', '/'],
		['/' + 'a'.repeat(600), '/']
	])('%j → %s', (input, want) => {
		expect(safeReturnTo(input)).toBe(want);
	});

	it('builds sign-in links', () => {
		expect(loginHref('/')).toBe('/login');
		expect(loginHref('/it/tickets?q=is:open')).toBe('/login?return_to=%2Fit%2Ftickets%3Fq%3Dis%3Aopen');
		expect(loginHref('//evil')).toBe('/login');
	});
});
