// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { Department } from '#lib/departments.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('linnet:departments');
	const { items } = await api<{ items: Department[] }>('GET', '/departments?archived=true');
	return {
		departments: items
			.slice()
			.sort((a, b) => Number(a.archived) - Number(b.archived) || a.name.localeCompare(b.name))
	};
};
