// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api, ApiError } from '#lib/api.ts';
import { can } from '#lib/departments.ts';
import type { Ticket, View } from '#lib/tickets.ts';
import type { PageLoad } from './$types';

export type BuiltInView = { key: string; name: string; query: string };

/** Views every technician has; requesters get their own two. */
export function builtInViews(technician: boolean): BuiltInView[] {
	return technician
		? [
				{ key: 'mine', name: 'My open tickets', query: 'is:open assignee:me' },
				{ key: 'unassigned', name: 'Unassigned', query: 'is:open assignee:none' },
				{ key: 'open', name: 'All open', query: 'is:open' },
				{ key: 'resolved', name: 'Recently resolved', query: 'is:done sort:updated' }
			]
		: [
				{ key: 'open', name: 'My open requests', query: 'is:open' },
				{ key: 'all', name: 'All my requests', query: '' }
			];
}

export const PAGE_SIZE = 50;

// The list is driven by the address: ?q= is the query, ?v= the selected
// view. Without q, the first sensible view for this person.
export const load: PageLoad = async ({ url, parent }) => {
	const { department } = await parent();
	const technician = can(department, 'ticket.read');
	const builtIns = builtInViews(technician);
	const q = url.searchParams.get('q') ?? 'is:open';
	const v = url.searchParams.get('v') ?? (url.searchParams.has('q') ? '' : 'open');
	const base = `/departments/${department.id}`;
	const views = (await api<{ items: View[] }>('GET', `${base}/views`)).items;
	let tickets: Ticket[] = [];
	let next = '';
	let queryError = '';
	try {
		const res = await api<{ items: Ticket[]; next_cursor?: string }>(
			'GET',
			`${base}/tickets?${new URLSearchParams({ q, limit: String(PAGE_SIZE) })}`
		);
		tickets = res.items;
		next = res.next_cursor ?? '';
	} catch (e) {
		if (!(e instanceof ApiError) || (e.status !== 422 && e.status !== 400)) throw e;
		queryError = e.fields.q ?? e.detail ?? 'That search could not be understood.';
	}
	return { q, v, views, builtIns, tickets, next, queryError, technician };
};
