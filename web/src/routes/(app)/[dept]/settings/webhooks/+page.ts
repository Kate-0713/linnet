// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { Delivery, Webhook } from '#lib/webhooks.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ parent, depends, url }) => {
	depends('linnet:webhooks');
	const { department } = await parent();
	const base = `/departments/${department.id}/webhooks`;
	const { items, event_types } = await api<{ items: Webhook[]; event_types: string[] }>('GET', base);
	// ?w=<id>|new opens the editor; an existing webhook shows its deliveries.
	const editing = url.searchParams.get('w');
	let deliveries: Delivery[] = [];
	if (editing && editing !== 'new' && items.some((w) => w.id === editing)) {
		deliveries = (await api<{ items: Delivery[] }>('GET', `${base}/${editing}/deliveries`)).items;
	}
	return { webhooks: items, eventTypes: event_types, editing, deliveries };
};
