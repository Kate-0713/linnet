// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api, ApiError } from '#lib/api.ts';
import { templatePath, type ChangeTemplate } from '#lib/changeTemplates.ts';
import { can } from '#lib/departments.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ params, parent }) => {
	const { department } = await parent();
	if (!can(department, 'change.read')) error(404, 'Not found');
	try {
		const template = await api<ChangeTemplate>('GET', templatePath(department.id, params.id));
		if (!template.editable) error(404, 'Not found');
		return { template };
	} catch (e) {
		if (e instanceof ApiError && e.status === 404) error(404, 'Not found');
		throw e;
	}
};
