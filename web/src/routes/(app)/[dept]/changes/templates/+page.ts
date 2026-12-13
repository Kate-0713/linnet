// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api } from '#lib/api.ts';
import { templatesPath, type TemplateSummary } from '#lib/changeTemplates.ts';
import { can } from '#lib/departments.ts';
import type { PageLoad } from './$types';

// ?tab=mine shows those waiting for you, for people who can approve.
export const load: PageLoad = async ({ url, parent }) => {
	const { department } = await parent();
	if (!can(department, 'change.read')) error(404, 'Not found');
	const list = await api<{ items: TemplateSummary[] }>('GET', templatesPath(department.id));
	const approves = can(department, 'change.approve');
	const mine = approves && url.searchParams.get('tab') === 'mine';
	return { templates: list.items, approves, mine };
};
