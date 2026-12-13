// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api } from '#lib/api.ts';
import { can } from '#lib/departments.ts';
import type { Category } from '#lib/tickets.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ parent }) => {
	const { department } = await parent();
	if (!can(department, 'kb.write')) error(404, 'Not found');
	const { items } = await api<{ items: Category[] }>('GET', `/departments/${department.id}/categories`);
	return { categories: items.filter((c) => !c.archived) };
};
