// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// API tokens (ADR 20), mirroring /api/v1/tokens.

export type ApiToken = {
	id: string;
	name: string;
	prefix: string;
	scopes: string[];
	expires_at: string | null;
	last_used_at: string | null;
	last_used_ip?: string;
	created_at: string;
	token?: string; // only in the response that makes it
};

export const scopeInfo: Record<string, { label: string; help: string }> = {
	'tickets:read': {
		label: 'Read tickets',
		help: 'List, search and read tickets, notes included where you can see them.'
	},
	'tickets:write': {
		label: 'Read and write tickets',
		help: 'Also raise tickets, reply, add notes, update and assign, as far as your roles allow.'
	},
	'recurring:write': { label: 'Recurring tickets', help: 'Manage ticket templates and schedules.' },
	'kb:read': { label: 'Read knowledge base', help: 'Read articles, internal ones where you can see them.' },
	'kb:write': {
		label: 'Write knowledge base',
		help: 'Also write and publish articles, as far as your roles allow.'
	},
	'changes:read': { label: 'Read changes', help: 'Read change requests.' },
	'changes:write': {
		label: 'Read and write changes',
		help: 'Also raise and manage changes. A token can never approve one.'
	},
	'departments:admin': {
		label: 'Department admin',
		help: 'Members, categories, tags, SLAs, webhooks and email.'
	},
	admin: { label: 'System admin', help: 'Users, departments, sign-in and instance settings. Not tickets.' }
};

export const expiryChoices = [
	{ days: 30, label: '30 days' },
	{ days: 90, label: '90 days' },
	{ days: 365, label: '1 year' },
	{ days: 0, label: 'Never' }
];

/** Scopes worth offering to someone: admin scopes only to admins. */
export function offeredScopes(all: string[], isAdmin: boolean): string[] {
	return all.filter((s) => isAdmin || s !== 'admin');
}

/** Whether a token has expired at `now`. */
export function expired(t: ApiToken, now = Date.now()): boolean {
	return t.expires_at !== null && new Date(t.expires_at).getTime() <= now;
}
