// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Two appearance settings: the theme family and light/dark mode. Kept in
// sync with static/theme-init.js, which applies them before first paint.

export type Family = 'standard' | 'rosepine';
export type Mode = 'system' | 'light' | 'dark';

export const families: { value: Family; label: string }[] = [
	{ value: 'standard', label: 'Standard' },
	{ value: 'rosepine', label: 'Rosé Pine' }
];
export const modes: { value: Mode; label: string }[] = [
	{ value: 'system', label: 'System' },
	{ value: 'light', label: 'Light' },
	{ value: 'dark', label: 'Dark' }
];

export const FAMILY_KEY = 'linnet.theme';
export const MODE_KEY = 'linnet.mode';

/** The data-theme value for a family and mode. */
export function themeName(family: Family, mode: Mode, systemDark: boolean): string {
	const dark = mode === 'dark' || (mode === 'system' && systemDark);
	if (family === 'rosepine') {
		return dark ? 'rosepine' : 'rosepine-dawn';
	}
	return dark ? 'standard-dark' : 'standard-light';
}

/** Reads saved settings, falling back to the defaults for anything unknown. */
export function readPrefs(get: (key: string) => string | null): { family: Family; mode: Mode } {
	const f = get(FAMILY_KEY);
	const m = get(MODE_KEY);
	return {
		family: f === 'rosepine' ? 'rosepine' : 'standard',
		mode: m === 'light' || m === 'dark' ? m : 'system'
	};
}
