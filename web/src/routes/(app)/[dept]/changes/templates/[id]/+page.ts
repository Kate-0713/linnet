// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api, ApiError } from '#lib/api.ts';
import { templatePath, type ChangeTemplate } from '#lib/changeTemplates.ts';
import type { ChangeEvent } from '#lib/changes.ts';
import { can } from '#lib/departments.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ params, parent, depends }) => {
	depends('linnet:change-template');
	const { department } = await parent();
	if (!can(department, 'change.read')) error(404, 'Not found');
	const path = templatePath(department.id, params.id);
	try {
		const [template, events] = await Promise.all([
			api<ChangeTemplate>('GET', path),
			api<{ items: ChangeEvent[]; next_cursor?: string }>('GET', `${path}/events`)
		]);
		return { template, events: events.items, nextEvents: events.next_cursor ?? '' };
	} catch (e) {
		if (e instanceof ApiError && e.status === 404) error(404, 'Not found');
		throw e;
	}
};
