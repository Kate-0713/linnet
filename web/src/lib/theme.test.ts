// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { readPrefs, themeName, type Family, type Mode } from './theme.ts';

describe('themeName', () => {
	it.each<[Family, Mode, boolean, string]>([
		['standard', 'system', false, 'standard-light'],
		['standard', 'system', true, 'standard-dark'],
		['standard', 'light', true, 'standard-light'],
		['standard', 'dark', false, 'standard-dark'],
		['rosepine', 'system', false, 'rosepine-dawn'],
		['rosepine', 'system', true, 'rosepine'],
		['rosepine', 'dark', false, 'rosepine'],
		['rosepine', 'light', true, 'rosepine-dawn']
	])('%s %s (system dark: %s) → %s', (family, mode, dark, want) => {
		expect(themeName(family, mode, dark)).toBe(want);
	});
});

describe('readPrefs', () => {
	it('defaults to Standard, following the system', () => {
		expect(readPrefs(() => null)).toEqual({ family: 'standard', mode: 'system' });
	});
	it('ignores unknown values', () => {
		expect(readPrefs(() => 'nonsense')).toEqual({ family: 'standard', mode: 'system' });
	});
});

describe('theme-init.js', () => {
	// The pre-paint script duplicates themeName; check it agrees.
	const src = readFileSync(new URL('../../static/theme-init.js', import.meta.url), 'utf8');
	it.each<[string | null, string | null, boolean]>([
		[null, null, false],
		[null, null, true],
		['rosepine', 'system', true],
		['rosepine', 'light', true],
		['standard', 'dark', false],
		['rosepine', null, false]
	])('family %s, mode %s, system dark %s', (f, m, dark) => {
		const store: Record<string, string | null> = { 'linnet.theme': f, 'linnet.mode': m };
		const doc = { documentElement: { dataset: {} as Record<string, string> } };
		new Function('localStorage', 'matchMedia', 'document', src)(
			{ getItem: (k: string) => store[k] },
			() => ({ matches: dark }),
			doc
		);
		const prefs = readPrefs((k) => store[k]);
		expect(doc.documentElement.dataset.theme).toBe(themeName(prefs.family, prefs.mode, dark));
	});
});
