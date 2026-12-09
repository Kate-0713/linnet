// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api, ApiError, setCsrfToken } from './api.ts';
import { appearance } from './appearance.svelte.ts';
import type { Family, Mode } from './theme.ts';

export type User = { id: string; username: string; display_name: string; email: string | null };

export type Session = {
	user: User;
	csrf_token: string;
	expires_at: string;
	mfa_enabled: boolean;
	mfa_enrolment_required: boolean;
	global_permissions: string[];
	preferences: { theme: Family; mode: Mode };
};

class SessionStore {
	current = $state<Session | null>(null);
	loaded = $state(false);

	/** Loads the session from the cookie; null when signed out. */
	async load(): Promise<Session | null> {
		try {
			this.current = await api<Session>('GET', '/auth/session');
		} catch (e) {
			if (!(e instanceof ApiError) || e.status !== 401) {
				throw e;
			}
			this.current = null;
		}
		setCsrfToken(this.current?.csrf_token ?? null);
		if (this.current) {
			appearance.fromAccount(this.current.preferences);
		}
		this.loaded = true;
		return this.current;
	}

	/** Applies and saves appearance settings to the account. */
	async savePreferences(theme: Family, mode: Mode) {
		appearance.set(theme, mode);
		if (!this.current) return;
		this.current.preferences = await api<{ theme: Family; mode: Mode }>('PATCH', '/auth/preferences', {
			theme,
			mode
		});
	}

	can(permission: string): boolean {
		const p = this.current?.global_permissions ?? [];
		return p.includes(permission) || p.includes('system.admin');
	}

	async signOut() {
		try {
			await api('POST', '/auth/logout');
		} finally {
			this.current = null;
			setCsrfToken(null);
		}
	}
}

export const session = new SessionStore();

/** Initials for an avatar. */
export function initials(name: string): string {
	const parts = name.trim().split(/\s+/).filter(Boolean);
	if (parts.length === 0) return '?';
	const first = parts[0][0] ?? '';
	const last = parts.length > 1 ? (parts[parts.length - 1][0] ?? '') : '';
	return (first + last).toUpperCase();
}
