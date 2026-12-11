// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { BusinessCalendar } from '#lib/calendars.ts';
import type { Policy } from '#lib/sla.ts';
import type { Category, Tag } from '#lib/tickets.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ parent, depends, url }) => {
	depends('linnet:sla');
	const { department } = await parent();
	const base = `/departments/${department.id}`;
	const [policies, categories, tags, calendars] = await Promise.all([
		api<{ items: Policy[] }>('GET', `${base}/sla-policies`),
		api<{ items: Category[] }>('GET', `${base}/categories?archived=true`),
		api<{ items: Tag[] }>('GET', `${base}/tags?archived=true`),
		api<{ items: BusinessCalendar[] }>('GET', '/calendars')
	]);
	return {
		policies: policies.items,
		categories: categories.items,
		tags: tags.items,
		calendars: calendars.items,
		// ?p=<id>|new opens the editor.
		editing: url.searchParams.get('p')
	};
};
