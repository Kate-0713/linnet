// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import { can } from '#lib/departments.ts';
import type { ArticleSummary } from '#lib/kb.ts';
import type { Category } from '#lib/tickets.ts';
import type { PageLoad } from './$types';

// The list is driven by the address: ?q=, ?category= and ?archived=true.
export const load: PageLoad = async ({ url, parent }) => {
	const { department } = await parent();
	const base = `/departments/${department.id}`;
	const q = url.searchParams.get('q') ?? '';
	const category = url.searchParams.get('category') ?? '';
	const archived = can(department, 'kb.write') && url.searchParams.get('archived') === 'true';
	const params = new URLSearchParams({ q, category });
	if (archived) params.set('archived', 'true');
	const [list, categories] = await Promise.all([
		api<{ items: ArticleSummary[]; next_cursor?: string }>('GET', `${base}/kb/articles?${params}`),
		api<{ items: Category[] }>('GET', `${base}/categories`)
	]);
	return {
		q,
		category,
		archived,
		articles: list.items,
		next: list.next_cursor ?? '',
		categories: categories.items.filter((c) => !c.archived)
	};
};
