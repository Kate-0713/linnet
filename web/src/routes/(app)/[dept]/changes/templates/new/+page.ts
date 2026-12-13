// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { can } from '#lib/departments.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ parent }) => {
	const { department } = await parent();
	if (!can(department, 'change.create')) error(404, 'Not found');
	return {};
};
