// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import { suggestPrefix, suggestSlug } from './slug.ts';
import { ssoErrorMessage } from './signin.ts';

describe('suggestions', () => {
	it.each([
		['IT', 'it', 'IT'],
		['Facilities', 'facilities', 'FAC'],
		['Side work – Client A', 'side-work-client-a', 'SWCA'],
		['Café Ops', 'cafe-ops', 'CO'],
		['2nd line', '2nd-line', 'D2L'],
		['', '', '']
	])('%j → %s, %s', (name, slug, prefix) => {
		expect(suggestSlug(name)).toBe(slug);
		expect(suggestPrefix(name)).toBe(prefix);
	});
});

describe('ssoErrorMessage', () => {
	it('explains known codes and falls back for others', () => {
		expect(ssoErrorMessage(null)).toBe('');
		expect(ssoErrorMessage('no_access')).toMatch(/no access/);
		expect(ssoErrorMessage('made_up')).toBe(ssoErrorMessage('error'));
	});
});
