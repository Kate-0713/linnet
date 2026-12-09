// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { FAMILY_KEY, MODE_KEY, readPrefs, themeName, type Family, type Mode } from './theme.ts';

function storage(): Storage | null {
	try {
		return window.localStorage;
	} catch {
		return null;
	}
}

/**
 * The viewer's appearance settings. They belong to the account (see
 * session.svelte.ts); this browser keeps a copy so the right theme paints
 * before the app loads, and on the sign-in page.
 */
class Appearance {
	family = $state<Family>('standard');
	mode = $state<Mode>('system');
	#media: MediaQueryList | null = null;

	init() {
		const prefs = readPrefs((k) => storage()?.getItem(k) ?? null);
		this.family = prefs.family;
		this.mode = prefs.mode;
		this.#media = window.matchMedia('(prefers-color-scheme: dark)');
		this.#media.addEventListener('change', () => this.apply());
		this.apply();
	}

	/** Takes the account's settings, without saving them back. */
	fromAccount(prefs: { theme: string; mode: string }) {
		const p = readPrefs((k) => (k === FAMILY_KEY ? prefs.theme : prefs.mode));
		this.set(p.family, p.mode);
	}

	set(family: Family, mode: Mode) {
		this.family = family;
		this.mode = mode;
		try {
			storage()?.setItem(FAMILY_KEY, family);
			storage()?.setItem(MODE_KEY, mode);
		} catch {
			// Private browsing: the choice lasts for this page only.
		}
		this.apply();
	}

	apply() {
		document.documentElement.dataset.theme = themeName(this.family, this.mode, this.#media?.matches ?? false);
	}
}

export const appearance = new Appearance();
