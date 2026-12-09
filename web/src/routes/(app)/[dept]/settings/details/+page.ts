// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { Category } from '#lib/tickets.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ parent, depends }) => {
	depends('linnet:categories');
	const { department } = await parent();
	const { items } = await api<{ items: Category[] }>(
		'GET',
		`/departments/${department.id}/categories?archived=true`
	);
	return {
		categories: items
			.slice()
			.sort((a, b) => Number(a.archived) - Number(b.archived) || a.name.localeCompare(b.name))
	};
};
