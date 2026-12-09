// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { PermissionInfo, Role } from '#lib/admin.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ url, depends }) => {
	depends('linnet:roles');
	const [roles, perms] = await Promise.all([
		api<{ items: Role[] }>('GET', '/roles'),
		api<{ items: PermissionInfo[] }>('GET', '/permissions')
	]);
	const id = url.searchParams.get('role');
	const selected = roles.items.find((r) => r.id === id) ?? roles.items[0] ?? null;
	return { roles: roles.items, permissions: perms.items, selected };
};
