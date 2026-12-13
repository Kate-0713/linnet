// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api, ApiError } from '#lib/api.ts';
import { can } from '#lib/departments.ts';
import type { Article } from '#lib/kb.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ params, parent }) => {
	const { department } = await parent();
	if (!can(department, 'kb.write')) error(404, 'Not found');
	try {
		const article = await api<Article>(
			'GET',
			`/departments/${department.id}/kb/articles/${encodeURIComponent(params.id)}`
		);
		// An archived article must be restored before it can be edited.
		if (article.archived || !article.latest) error(404, 'Not found');
		return { article, latest: article.latest };
	} catch (e) {
		if (e instanceof ApiError && e.status === 404) error(404, 'Not found');
		throw e;
	}
};
