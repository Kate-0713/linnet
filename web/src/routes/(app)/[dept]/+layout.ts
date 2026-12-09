// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api } from '#lib/api.ts';
import type { Department } from '#lib/departments.ts';
import type { LayoutLoad } from './$types';

// /<slug>/…: the department and what the viewer may do in it.
export const load: LayoutLoad = async ({ params, parent }) => {
	const { departments } = await parent();
	const brief = departments.find((d) => d.slug === params.dept);
	if (!brief) {
		error(404, 'Not found');
	}
	const department = await api<Department>('GET', `/departments/${brief.id}`);
	return { department };
};
