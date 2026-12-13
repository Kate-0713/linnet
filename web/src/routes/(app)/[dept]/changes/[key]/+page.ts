// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api, ApiError } from '#lib/api.ts';
import { changeNumber, changePath, type Change, type ChangeEvent, type ChangeTicket } from '#lib/changes.ts';
import { can } from '#lib/departments.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ params, parent, depends }) => {
	depends('linnet:change');
	const { department } = await parent();
	const number = changeNumber(params.key);
	if (!can(department, 'change.read') || !number) error(404, 'Not found');
	const path = changePath(department.id, number);
	try {
		const [change, tickets, events] = await Promise.all([
			api<Change>('GET', path),
			api<{ items: ChangeTicket[] }>('GET', `${path}/tickets`),
			api<{ items: ChangeEvent[]; next_cursor?: string }>('GET', `${path}/events`)
		]);
		return { change, tickets: tickets.items, events: events.items, nextEvents: events.next_cursor ?? '' };
	} catch (e) {
		if (e instanceof ApiError && e.status === 404) error(404, 'Not found');
		throw e;
	}
};
