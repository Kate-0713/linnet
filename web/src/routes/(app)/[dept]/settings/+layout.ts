// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { mySettingsSections } from '#lib/departments.ts';
import type { LayoutLoad } from './$types';

// Department settings: department admins, and people who manage recurring
// tickets (who see only that page). The server checks every request.
export const load: LayoutLoad = async ({ parent, url }) => {
	const { department } = await parent();
	const sections = mySettingsSections(department);
	if (!sections.length) {
		error(403, `You can't change ${department.name}'s settings.`);
	}
	const here = sections.find((s) => url.pathname.startsWith(s.href));
	if (!here && url.pathname !== `/${department.slug}/settings`) {
		error(403, `You can't change this in ${department.name}.`);
	}
	return { sections };
};
