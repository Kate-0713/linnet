// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api, ApiError } from '#lib/api.ts';
import { can } from '#lib/departments.ts';
import type { Article, Revision, RevisionBrief } from '#lib/kb.ts';
import type { PageLoad } from './$types';

// ?from= and ?to= pick the two revisions compared; by default the newest
// against the one before it.
export const load: PageLoad = async ({ params, url, parent, depends }) => {
	depends('linnet:article');
	const { department } = await parent();
	if (!can(department, 'kb.write')) error(404, 'Not found');
	const base = `/departments/${department.id}/kb/articles/${encodeURIComponent(params.id)}`;
	try {
		const [article, { items }] = await Promise.all([
			api<Article>('GET', base),
			api<{ items: RevisionBrief[] }>('GET', `${base}/revisions`)
		]);
		const pick = (name: string, fallback: number) => {
			const n = Number(url.searchParams.get(name));
			return items.some((r) => r.number === n) ? n : fallback;
		};
		const to = pick('to', items[0].number);
		const from = pick('from', Math.max(1, to - 1));
		const [before, after] = await Promise.all([
			api<Revision>('GET', `${base}/revisions/${from}`),
			api<Revision>('GET', `${base}/revisions/${to}`)
		]);
		return { article, revisions: items, before, after };
	} catch (e) {
		if (e instanceof ApiError && e.status === 404) error(404, 'Not found');
		throw e;
	}
};
