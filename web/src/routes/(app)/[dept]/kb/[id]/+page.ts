// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api, ApiError } from '#lib/api.ts';
import { can } from '#lib/departments.ts';
import type { Article } from '#lib/kb.ts';
import type { Category } from '#lib/tickets.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ params, parent, depends }) => {
	depends('linnet:article');
	const { department } = await parent();
	const base = `/departments/${department.id}`;
	try {
		const [article, categories] = await Promise.all([
			api<Article>('GET', `${base}/kb/articles/${encodeURIComponent(params.id)}`),
			can(department, 'kb.write')
				? api<{ items: Category[] }>('GET', `${base}/categories`)
				: Promise.resolve({ items: [] as Category[] })
		]);
		return { article, categories: categories.items.filter((c) => !c.archived) };
	} catch (e) {
		if (e instanceof ApiError && e.status === 404) error(404, 'Not found');
		throw e;
	}
};
