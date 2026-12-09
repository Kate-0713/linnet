// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { Role } from '#lib/admin.ts';
import type { PageLoad } from './$types';

export type Member = {
	user_id: string;
	username: string;
	display_name: string;
	active: boolean;
	role_id: string;
	role_name: string;
	source: 'manual' | 'group_sync';
	added_at: string;
};

export const load: PageLoad = async ({ parent, depends }) => {
	depends('linnet:members');
	const { department } = await parent();
	const [members, roles] = await Promise.all([
		api<{ items: Member[] }>('GET', `/departments/${department.id}/members`),
		api<{ items: Role[] }>('GET', '/roles')
	]);
	return {
		members: members.items.slice().sort((a, b) => a.display_name.localeCompare(b.display_name)),
		roles: roles.items.filter((r) => r.scope === 'department')
	};
};
