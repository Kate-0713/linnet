// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api, ApiError } from '#lib/api.ts';
import { changeNumber, changePath, type Change } from '#lib/changes.ts';
import { can } from '#lib/departments.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ params, parent }) => {
	const { department } = await parent();
	const number = changeNumber(params.key);
	if (!can(department, 'change.read') || !number) error(404, 'Not found');
	try {
		const change = await api<Change>('GET', changePath(department.id, number));
		if (!change.editable) error(404, 'Not found');
		return { change };
	} catch (e) {
		if (e instanceof ApiError && e.status === 404) error(404, 'Not found');
		throw e;
	}
};
