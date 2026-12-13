// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api, apiAll } from '#lib/api.ts';
import type { AlertItem, AlertSource } from '#lib/alerts.ts';
import type { PageLoad } from './$types';

type Member = { user_id: string; username: string; display_name: string; active: boolean };

export const load: PageLoad = async ({ parent, depends, url }) => {
	depends('linnet:alert-sources');
	const { department } = await parent();
	const base = `/departments/${department.id}/alert-sources`;
	const [sources, members] = await Promise.all([
		api<{ items: AlertSource[] }>('GET', base),
		apiAll<Member>(`/departments/${department.id}/members`)
	]);
	// ?s=<id>|new opens the editor; an existing source shows its alerts.
	const editing = url.searchParams.get('s');
	let alerts: AlertItem[] = [];
	if (editing && editing !== 'new' && sources.items.some((s) => s.id === editing)) {
		alerts = (await api<{ items: AlertItem[] }>('GET', `${base}/${editing}/alerts`)).items;
	}
	return {
		sources: sources.items,
		members: members.items
			.filter((m) => m.active)
			.sort((a, b) => a.display_name.localeCompare(b.display_name)),
		editing,
		alerts
	};
};
