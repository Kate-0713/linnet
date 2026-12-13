// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Types and helpers for the administration pages.

export type UserStatus = 'active' | 'invited' | 'deactivated';

export type AdminUser = {
	id: string;
	username: string;
	display_name: string;
	email?: string;
	status: UserStatus;
	source: 'local' | 'external';
	providers: string[];
	mfa_enabled: boolean;
	created_at: string;
	global_roles: { id: string; key?: string; name: string }[];
};

/** A one-time link (invite or password reset). Shown once. */
export type OneTimeLink = { kind: string; url: string; expires_at: string };

export type Scope = 'department' | 'global';

export type Role = {
	id: string;
	key?: string;
	name: string;
	scope: Scope;
	permissions: string[];
	built_in: boolean;
	locked: boolean;
	require_mfa: boolean;
	/** Added since this custom role was last reviewed; empty for built-ins. */
	new_permissions: string[];
};

export type PermissionInfo = { name: string; scope: Scope; implies: string[] };

export type LDAPConfig = {
	url: string;
	start_tls: boolean;
	allow_plaintext: boolean;
	ca_cert: string;
	bind_dn: string;
	user_base_dn: string;
	user_filter: string;
	username_attr: string;
	display_name_attr: string;
	email_attr: string;
	id_attr: string;
	group_base_dn: string;
	group_filter: string;
};

export type OIDCConfig = {
	issuer: string;
	client_id: string;
	scopes: string[];
	username_claim: string;
	strip_domain: boolean;
	display_name_claim: string;
	email_claim: string;
	groups_claim: string;
};

export type Provider = {
	id: string;
	kind: 'ldap' | 'oidc';
	name: string;
	enabled: boolean;
	link_by_username: boolean;
	position: number;
	config: LDAPConfig | OIDCConfig;
	redirect_uri?: string;
	has_secret: boolean;
	identity_count: number;
};

export type ProviderTest = {
	ok: boolean;
	error: string | null;
	found: boolean;
	user?: { dn: string; username: string; display_name: string; email: string; groups: string[] };
};

/** What the "add a provider" buttons create. */
export const providerPresets = [
	{ preset: 'active_directory', kind: 'ldap', label: 'Active Directory', name: 'Active Directory' },
	{ preset: 'openldap', kind: 'ldap', label: 'OpenLDAP', name: 'OpenLDAP' },
	{ preset: 'entra', kind: 'oidc', label: 'Entra ID', name: 'Entra ID' },
	{ preset: 'authentik', kind: 'oidc', label: 'Authentik', name: 'Authentik' },
	{ preset: 'keycloak', kind: 'oidc', label: 'Keycloak', name: 'Keycloak' },
	{ preset: '', kind: 'oidc', label: 'Other OIDC', name: '' }
] as const;

export type ProviderPreset = (typeof providerPresets)[number];

export function emptyLDAP(): LDAPConfig {
	return {
		url: '',
		start_tls: false,
		allow_plaintext: false,
		ca_cert: '',
		bind_dn: '',
		user_base_dn: '',
		user_filter: '',
		username_attr: '',
		display_name_attr: '',
		email_attr: '',
		id_attr: '',
		group_base_dn: '',
		group_filter: ''
	};
}

export function emptyOIDC(): OIDCConfig {
	return {
		issuer: '',
		client_id: '',
		scopes: [],
		username_claim: '',
		strip_domain: false,
		display_name_claim: '',
		email_claim: '',
		groups_claim: ''
	};
}

/** Plain-language descriptions for the role editor; unknown names show as-is. */
export const permissionDescriptions: Record<string, string> = {
	'ticket.create': 'Raise tickets',
	'ticket.read_own': 'Read tickets they raised',
	'ticket.reply_own': 'Reply on tickets they raised',
	'ticket.read': 'Read every ticket in the department',
	'ticket.read_internal': 'See internal notes',
	'ticket.reply': 'Reply publicly on any ticket',
	'ticket.note': 'Write internal notes',
	'ticket.update': 'Change status, priority, due date, category and title',
	'ticket.assign': 'Change the assignee',
	'recurring.manage': 'Manage ticket templates and recurring schedules',
	'dept.admin': 'Manage members, group mappings and department settings',
	'kb.read_internal': 'Read internal knowledge base articles',
	'kb.write': 'Write and edit knowledge base articles',
	'kb.publish': 'Publish knowledge base articles',
	'change.read': 'Read change requests',
	'change.create': 'Raise change requests',
	'change.approve': 'Approve or reject changes',
	'change.manage': 'Manage changes and change templates',
	'system.admin': 'Manage everything: users, roles, sign-in, departments and settings'
};

type Catalogue = Map<string, PermissionInfo>;

export function catalogue(items: PermissionInfo[]): Catalogue {
	return new Map(items.map((p) => [p.name, p]));
}

/**
 * What an admin's ticks on a custom role's new permissions mean: add the
 * ticked ones and dismiss the rest, except those a ticked one includes.
 */
export function reviewChoices(offered: string[], ticked: string[], cat: Catalogue) {
	const included = includedBy(ticked, cat);
	return {
		add: offered.filter((p) => ticked.includes(p)),
		dismiss: offered.filter((p) => !ticked.includes(p) && !included.has(p))
	};
}

/** Everything the given permissions grant, themselves excluded unless implied. */
function grantedBy(perms: Iterable<string>, cat: Catalogue): Set<string> {
	const out = new Set<string>();
	const stack = [...perms].flatMap((p) => cat.get(p)?.implies ?? []);
	while (stack.length) {
		const p = stack.pop()!;
		if (out.has(p)) continue;
		out.add(p);
		stack.push(...(cat.get(p)?.implies ?? []));
	}
	return out;
}

/**
 * For each permission another one in the set already grants, the
 * permission that grants it (the first, alphabetically), so the editor can
 * say "included by ticket.note".
 */
export function includedBy(explicit: Iterable<string>, cat: Catalogue): Map<string, string> {
	const out = new Map<string, string>();
	for (const p of [...explicit].sort()) {
		for (const q of grantedBy([p], cat)) {
			if (q !== p && !out.has(q)) out.set(q, p);
		}
	}
	return out;
}

/** Drops permissions that others in the set already grant. */
export function explicitOnly(perms: string[], cat: Catalogue): string[] {
	const granted = new Set<string>();
	for (const p of perms) {
		for (const q of grantedBy([p], cat)) if (q !== p) granted.add(q);
	}
	// A cycle would drop both; implications form no cycles, but keep one if so.
	const out = perms.filter((p) => !granted.has(p));
	return (out.length || !perms.length ? out : perms).slice().sort();
}

/** How a user signs in, for the users table. */
export function signInLabel(u: AdminUser): string {
	if (u.source === 'local') return 'Local';
	return u.providers.length ? u.providers.join(', ') : 'Directory';
}

export const statusLabels: Record<UserStatus, string> = {
	active: 'Active',
	invited: 'Invited',
	deactivated: 'Deactivated'
};

/** Every IANA time zone the browser knows, with the current one kept. */
export function timeZones(current: string): string[] {
	let zones: string[] = [];
	try {
		zones = Intl.supportedValuesOf('timeZone');
	} catch {
		zones = ['UTC'];
	}
	if (!zones.includes('UTC')) zones = ['UTC', ...zones];
	if (current && !zones.includes(current)) zones = [current, ...zones];
	return zones;
}
