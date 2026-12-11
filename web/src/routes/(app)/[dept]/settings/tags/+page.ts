// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { Tag } from '#lib/tickets.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ parent, depends }) => {
	depends('linnet:tags');
	const { department } = await parent();
	const { items } = await api<{ items: Tag[] }>('GET', `/departments/${department.id}/tags?archived=true`);
	return {
		tags: items
			.slice()
			.sort((a, b) => Number(a.archived) - Number(b.archived) || a.name.localeCompare(b.name))
	};
};
