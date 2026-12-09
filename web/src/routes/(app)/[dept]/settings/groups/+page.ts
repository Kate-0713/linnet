// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { Role } from '#lib/admin.ts';
import type { PageLoad } from './$types';

export type Mapping = {
	id: string;
	provider_id: string;
	provider_name: string;
	group_name: string;
	role_id: string;
	role_name: string;
	precedence: number;
};
export type MappingProvider = { id: string; name: string; kind: 'ldap' | 'oidc'; enabled: boolean };

export const load: PageLoad = async ({ parent, depends }) => {
	depends('linnet:mappings');
	const { department } = await parent();
	const base = `/departments/${department.id}/group-mappings`;
	const [mappings, providers, roles] = await Promise.all([
		api<{ items: Mapping[] }>('GET', base),
		api<{ items: MappingProvider[] }>('GET', `${base}/providers`),
		api<{ items: Role[] }>('GET', '/roles')
	]);
	return {
		mappings: mappings.items,
		providers: providers.items,
		roles: roles.items.filter((r) => r.scope === 'department')
	};
};
