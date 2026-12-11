// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api } from '#lib/api.ts';
import { can } from '#lib/departments.ts';
import type { Category, PersonOption, Tag } from '#lib/tickets.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ parent }) => {
	const { department } = await parent();
	if (!can(department, 'ticket.create')) error(403, "You can't raise tickets here");
	const base = `/departments/${department.id}`;
	const [categories, people, tags] = await Promise.all([
		api<{ items: Category[] }>('GET', `${base}/categories`),
		can(department, 'ticket.assign') || can(department, 'ticket.update')
			? api<{ items: PersonOption[] }>('GET', `${base}/people`)
			: Promise.resolve({ items: [] as PersonOption[] }),
		// Tags are staff-only: only those who may set them get the list.
		can(department, 'ticket.update') && can(department, 'ticket.read_internal')
			? api<{ items: Tag[] }>('GET', `${base}/tags`)
			: Promise.resolve({ items: [] as Tag[] })
	]);
	return {
		categories: categories.items.filter((c) => !c.archived),
		people: people.items,
		tags: tags.items.filter((t) => !t.archived)
	};
};
