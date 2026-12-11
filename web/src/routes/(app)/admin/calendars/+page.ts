// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { BusinessCalendar, Region } from '#lib/calendars.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends, url }) => {
	depends('linnet:calendars');
	const [calendars, regions, settings] = await Promise.all([
		api<{ items: BusinessCalendar[] }>('GET', '/calendars'),
		api<{ items: Region[] }>('GET', '/calendars/regions'),
		api<{ timezone: string }>('GET', '/settings')
	]);
	return {
		calendars: calendars.items,
		regions: regions.items,
		defaultTimezone: settings.timezone,
		// ?c=<id>|new opens the editor.
		editing: url.searchParams.get('c')
	};
};
