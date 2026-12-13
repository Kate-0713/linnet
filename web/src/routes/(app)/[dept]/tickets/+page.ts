// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api, ApiError } from '#lib/api.ts';
import { can } from '#lib/departments.ts';
import { articleQuery, type ArticleSummary } from '#lib/kb.ts';
import type { Ticket, View } from '#lib/tickets.ts';
import { boardStatuses, type Column } from '#lib/tickets/board.ts';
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

export type Layout = 'list' | 'board';
const LAYOUT_KEY = 'linnet.ticketsLayout';

/** The layout to show: the address's, else the last one chosen here. */
export function chooseLayout(url: URL, technician: boolean): Layout {
	if (!technician) return 'list'; // requesters have no board
	const asked = url.searchParams.get('layout');
	if (asked === 'board' || asked === 'list') return asked;
	try {
		return localStorage.getItem(LAYOUT_KEY) === 'board' ? 'board' : 'list';
	} catch {
		return 'list';
	}
}

export function rememberLayout(l: Layout) {
	try {
		localStorage.setItem(LAYOUT_KEY, l);
	} catch {
		// Storage may be unavailable (private windows): the address still works.
	}
}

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
	const layout = chooseLayout(url, technician);
	let tickets: Ticket[] = [];
	let next = '';
	let columns: Column[] = [];
	let queryError = '';
	try {
		if (layout === 'board') {
			// One request per column: the search, with status= naming the
			// column (it replaces any status in the search) (ADR 24).
			columns = await Promise.all(
				boardStatuses.map(async (status) => {
					const params = new URLSearchParams({ q, status, sort: 'priority', limit: String(PAGE_SIZE) });
					const res = await api<{ items: Ticket[]; next_cursor?: string }>(
						'GET',
						`${base}/tickets?${params}`
					);
					return { status, tickets: res.items, next: res.next_cursor ?? '' };
				})
			);
		} else {
			const res = await api<{ items: Ticket[]; next_cursor?: string }>(
				'GET',
				`${base}/tickets?${new URLSearchParams({ q, limit: String(PAGE_SIZE) })}`
			);
			tickets = res.items;
			next = res.next_cursor ?? '';
		}
	} catch (e) {
		if (!(e instanceof ApiError) || (e.status !== 422 && e.status !== 400)) throw e;
		queryError = e.fields.q ?? e.detail ?? 'That search could not be understood.';
	}
	// A typed search (not a view) lists matching articles too, apart from
	// the tickets. Without them the tickets still show.
	const words = v === '' ? articleQuery(q) : '';
	let articles: ArticleSummary[] = [];
	if (words) {
		articles = await api<{ items: ArticleSummary[] }>(
			'GET',
			`${base}/kb/articles?${new URLSearchParams({ q: words })}`
		).then(
			(r) => r.items.slice(0, 5),
			() => []
		);
	}
	return { q, v, views, builtIns, tickets, next, columns, layout, queryError, technician, articles, words };
};
