// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { AdminUser, Role } from '#lib/admin.ts';
import type { PageLoad } from './$types';

export const _PAGE_SIZE = 50;

export const load: PageLoad = async ({ url, depends }) => {
	depends('linnet:users');
	const q = url.searchParams.get('q') ?? '';
	const params = new URLSearchParams({ limit: String(_PAGE_SIZE) });
	if (q) params.set('q', q);
	const [users, roles] = await Promise.all([
		api<{ items: AdminUser[]; next_cursor?: string }>('GET', `/users?${params}`),
		api<{ items: Role[] }>('GET', '/roles')
	]);
	return {
		q,
		users: users.items,
		next: users.next_cursor ?? null,
		globalRoles: roles.items.filter((r) => r.scope === 'global')
	};
};
