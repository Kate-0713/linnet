// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api, apiAll, ApiError } from '#lib/api.ts';
import { can } from '#lib/departments.ts';
import type { LinkedArticle } from '#lib/kb.ts';
import {
	ticketNumber,
	type Category,
	type Message,
	type PersonOption,
	type Tag,
	type Ticket,
	type TicketEvent
} from '#lib/tickets.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ params, parent, depends }) => {
	depends('linnet:ticket');
	const { department } = await parent();
	const n = ticketNumber(params.key);
	if (n === null) error(404, 'Not found');
	const base = `/departments/${department.id}`;
	const editor = can(department, 'ticket.update') || can(department, 'ticket.assign');
	try {
		const [ticket, messages, events, articles, people, categories, tags] = await Promise.all([
			api<Ticket>('GET', `${base}/tickets/${n}`),
			apiAll<Message>(`${base}/tickets/${n}/messages`),
			apiAll<TicketEvent>(`${base}/tickets/${n}/events`),
			api<{ items: LinkedArticle[] }>('GET', `${base}/tickets/${n}/articles`),
			editor
				? api<{ items: PersonOption[] }>('GET', `${base}/people`)
				: Promise.resolve({ items: [] as PersonOption[] }),
			can(department, 'ticket.update')
				? api<{ items: Category[] }>('GET', `${base}/categories`)
				: Promise.resolve({ items: [] as Category[] }),
			// Tags are staff-only; only those who can change them need the list.
			can(department, 'ticket.update') && can(department, 'ticket.read_internal')
				? api<{ items: Tag[] }>('GET', `${base}/tags`)
				: Promise.resolve({ items: [] as Tag[] })
		]);
		return {
			ticket,
			messages: messages.items,
			events: events.items,
			articles: articles.items,
			people: people.items,
			categories: categories.items.filter((c) => !c.archived),
			tags: tags.items
		};
	} catch (e) {
		if (e instanceof ApiError && e.status === 404) error(404, 'Not found');
		throw e;
	}
};
