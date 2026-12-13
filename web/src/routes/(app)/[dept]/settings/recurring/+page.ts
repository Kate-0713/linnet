// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api, ApiError } from '#lib/api.ts';
import { templatesPath, type ChangeSchedule, type TemplateSummary } from '#lib/changeTemplates.ts';
import { can } from '#lib/departments.ts';
import type { Category, Level, PersonOption, Priority, Tag } from '#lib/tickets.ts';
import type { PageLoad } from './$types';

export type Template = {
	id: string;
	name: string;
	title: string;
	description_md: string;
	impact: Level;
	urgency: Level;
	priority: Priority | null;
	category_id: string | null;
	assignee_id: string | null;
	requester_id: string;
	due_after_hours: number | null;
	/** Default tags; staff only (absent without ticket.read_internal). */
	tag_ids?: string[];
};

export type Schedule = {
	id: string;
	template_id: string;
	template_name: string;
	rrule: string;
	timezone: string;
	starts_at: string; // local, "2026-12-01T08:00"
	active: boolean;
	skip_if_open: boolean;
	next_run_at: string | null;
	last_run_at: string | null;
	last_result: 'created' | 'skipped' | null;
	last_ticket_number: number | null;
	upcoming: string[];
};

export const load: PageLoad = async ({ parent, url, depends }) => {
	depends('linnet:recurring');
	const { department } = await parent();
	const base = `/departments/${department.id}`;
	// Recurring standard changes are shown to those who can read changes.
	const seesChanges = can(department, 'change.read');
	const [templates, schedules, people, categories, settings, tags, changes] = await Promise.all([
		api<{ items: Template[] }>('GET', `${base}/templates`),
		api<{ items: Schedule[] }>('GET', `${base}/schedules`),
		api<{ items: PersonOption[] }>('GET', `${base}/people`).catch((e) => {
			if (e instanceof ApiError && e.status === 403) return { items: [] as PersonOption[] };
			throw e;
		}),
		api<{ items: Category[] }>('GET', `${base}/categories`),
		api<{ timezone: string }>('GET', '/settings'),
		// Tags are staff-only; archived ones too, to show what a template still has.
		can(department, 'ticket.read_internal')
			? api<{ items: Tag[] }>('GET', `${base}/tags?archived=true`).then((r) => r.items)
			: Promise.resolve(null),
		seesChanges
			? Promise.all([
					api<{ items: ChangeSchedule[] }>('GET', `${base}/change-schedules`),
					api<{ items: TemplateSummary[] }>('GET', templatesPath(department.id))
				]).then(([s, t]) => ({ schedules: s.items, templates: t.items }))
			: Promise.resolve(null)
	]);
	const asked = url.searchParams.get('tab');
	const tab = asked === 'templates' ? 'templates' : asked === 'changes' && changes ? 'changes' : 'schedules';
	return {
		tab,
		changes,
		templates: templates.items.slice().sort((a, b) => a.name.localeCompare(b.name)),
		schedules: schedules.items
			.slice()
			.sort((a, b) => Number(b.active) - Number(a.active) || a.template_name.localeCompare(b.template_name)),
		people: people.items,
		categories: categories.items,
		tags,
		defaultTimezone: settings.timezone,
		// ?s=<id>|new opens the schedule editor, ?t=<id>|new the template editor.
		editSchedule: url.searchParams.get('s'),
		editTemplate: url.searchParams.get('t'),
		// ?template=<id> picks what a new recurring change starts with.
		preselect: url.searchParams.get('template')
	};
};
