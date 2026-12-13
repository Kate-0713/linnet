// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { api, ApiError } from '#lib/api.ts';
import { openStatuses, type ChangeSummary } from '#lib/changes.ts';
import { can } from '#lib/departments.ts';
import type { PageLoad } from './$types';

// The list is driven by the address: ?q=, ?status=, ?type=, ?risk= and ?approval=.
export const load: PageLoad = async ({ url, parent }) => {
	const { department } = await parent();
	if (!can(department, 'change.read')) error(404, 'Not found');
	const filters = {
		q: url.searchParams.get('q') ?? '',
		status: url.searchParams.get('status') ?? '',
		type: url.searchParams.get('type') ?? '',
		risk: url.searchParams.get('risk') ?? '',
		approval: url.searchParams.get('approval') ?? ''
	};
	const query = new URLSearchParams({
		...filters,
		status: filters.status === 'open' ? openStatuses.join() : filters.status
	}).toString();
	try {
		const list = await api<{ items: ChangeSummary[]; next_cursor?: string }>(
			'GET',
			`/departments/${department.id}/changes?${query}`
		);
		return { filters, query, changes: list.items, next: list.next_cursor ?? '', invalid: false };
	} catch (e) {
		// A hand-edited address with a filter that doesn't exist.
		if (!(e instanceof ApiError) || e.status !== 422) throw e;
		return { filters, query, changes: [] as ChangeSummary[], next: '', invalid: true };
	}
};
