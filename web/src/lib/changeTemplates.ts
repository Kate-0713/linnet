// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Standard change templates and their recurring schedules (ADR 39).

import {
	riskLabels,
	type Approval,
	type ChangeEvent,
	type Notice,
	type Person,
	type Risk
} from './changes.ts';
import { toLocalInput } from './time.ts';

export type TemplateStatus = 'draft' | 'awaiting_approval' | 'approved';

export const templateStatusLabels: Record<TemplateStatus, string> = {
	draft: 'Draft',
	awaiting_approval: 'Awaiting approval',
	approved: 'Approved'
};

export type TemplateSummary = {
	id: string;
	name: string;
	title: string;
	risk: Risk;
	duration_minutes: number;
	status: TemplateStatus;
	can_raise: boolean;
	/** It is waiting for the viewer to approve or reject it. */
	can_decide: boolean;
	updated_at: string;
};

export type ChangeTemplate = TemplateSummary & {
	implementation_md: string;
	implementation_html: string;
	rollback_md: string;
	rollback_html: string;
	created_by: Person;
	submitted_by: Person | null;
	version: number;
	plan_version: number;
	created_at: string;
	editable: boolean;
	can_submit: boolean;
	can_withdraw: boolean;
	approvals: Approval[];
	needs_approver: boolean;
	can_set_approvers: boolean;
};

export type ChangeSchedule = {
	id: string;
	template_id: string;
	template_name: string;
	/** False: nothing is raised until the template is approved again. */
	template_approved: boolean;
	rrule: string;
	timezone: string;
	starts_at: string; // local, "2027-01-09T09:00"
	lead_minutes: number;
	active: boolean;
	next_planned_start: string | null;
	next_raise_at: string | null;
	last_run_at: string | null;
	last_result: 'created' | 'missed' | null;
	last_change_number: number | null;
	raised_by: string;
	upcoming: string[];
};

export const templatesPath = (deptId: string) => `/departments/${deptId}/change-templates`;
export const templatePath = (deptId: string, id: string) =>
	`${templatesPath(deptId)}/${encodeURIComponent(id)}`;

/** A length of time as the form holds it. */
export type Span = { value: number; unit: 'minutes' | 'hours' | 'days' };

export const unitMinutes: Record<Span['unit'], number> = { minutes: 1, hours: 60, days: 1440 };

/** The largest unit that holds the minutes exactly. */
export function splitMinutes(minutes: number): Span {
	if (minutes % 1440 === 0) return { value: minutes / 1440, unit: 'days' };
	if (minutes % 60 === 0) return { value: minutes / 60, unit: 'hours' };
	return { value: minutes, unit: 'minutes' };
}

/** Whole minutes. An emptied number box counts as nothing. */
export function spanMinutes(s: Span): number {
	return Math.round((Number(s.value) || 0) * unitMinutes[s.unit]);
}

/** "1 hour 30 minutes", "3 days". */
export function durationText(minutes: number): string {
	const parts: string[] = [];
	const add = (n: number, one: string) => {
		if (n) parts.push(`${n} ${one}${n === 1 ? '' : 's'}`);
	};
	add(Math.floor(minutes / 1440), 'day');
	add(Math.floor((minutes % 1440) / 60), 'hour');
	add(minutes % 60, 'minute');
	return parts.join(' ') || '0 minutes';
}

/** When a change from this template, started at a datetime-local value, ends. */
export function endsAt(start: string, minutes: number): string | null {
	const t = new Date(start).getTime();
	return start && !Number.isNaN(t) ? new Date(t + minutes * 60_000).toISOString() : null;
}

export const leadText = (minutes: number) =>
	minutes ? `${durationText(minutes)} ahead` : 'At the planned start';

export type TemplateForm = {
	name: string;
	title: string;
	risk: string;
	implementation: string;
	rollback: string;
	duration: Span;
};

export function emptyTemplateForm(): TemplateForm {
	return {
		name: '',
		title: '',
		risk: 'low',
		implementation: '',
		rollback: '',
		duration: { value: 1, unit: 'hours' }
	};
}

export function templateFormFrom(t: ChangeTemplate): TemplateForm {
	return {
		name: t.name,
		title: t.title,
		risk: t.risk,
		implementation: t.implementation_md,
		rollback: t.rollback_md,
		duration: splitMinutes(t.duration_minutes)
	};
}

export function templateBody(f: TemplateForm) {
	return {
		name: f.name,
		title: f.title,
		risk: f.risk,
		implementation_md: f.implementation,
		rollback_md: f.rollback,
		duration_minutes: spanMinutes(f.duration)
	};
}

/**
 * Only what differs from what the editor started with, so saving a new name
 * can't undo someone else's change to a plan.
 */
export function templatePatch(from: TemplateForm, to: TemplateForm): Record<string, string | number> {
	const before: Record<string, string | number> = templateBody(from);
	return Object.fromEntries(Object.entries(templateBody(to)).filter(([k, v]) => before[k] !== v));
}

/** What a template's page says about where its approval stands. */
export function templateNotice(t: ChangeTemplate): Notice | null {
	const done = t.approvals.filter((a) => a.decision === 'approved').length;
	const rejecters = t.approvals.filter((a) => a.decision === 'rejected').map((a) => a.approver.display_name);
	if (t.needs_approver) {
		const why = t.approvals.length
			? 'Someone it’s waiting on can no longer approve it.'
			: 'Nobody has been asked to approve this template.';
		const fix = t.can_set_approvers
			? 'Change the approvers.'
			: 'Whoever wrote it, or a change manager, can change the approvers.';
		return { tone: 'warn', text: `${why} ${fix}` };
	}
	if (t.status === 'approved')
		return {
			tone: 'info',
			text: 'Approved: changes raised from it are scheduled without further approval.'
		};
	if (t.status === 'awaiting_approval')
		return { tone: 'info', text: `Waiting for approval: ${done} of ${t.approvals.length} approved.` };
	if (rejecters.length)
		return { tone: 'warn', text: `Rejected by ${rejecters.join(', ')}. Make changes, then submit it again.` };
	return { tone: 'info', text: 'Draft: it has to be approved before changes can be raised from it.' };
}

const fieldNames: Record<string, string> = {
	name: 'name',
	title: 'title',
	risk: 'risk',
	implementation_md: 'implementation plan',
	rollback_md: 'rollback plan',
	duration_minutes: 'duration'
};

/** One line of a template's history. */
export function templateEventText(e: ChangeEvent): string {
	const before = e.before ?? {};
	const after = e.after ?? {};
	switch (e.type) {
		case 'created':
			return 'wrote this template';
		case 'submitted':
			return 'asked for it to be approved';
		case 'withdrawn':
			return 'took it back to draft';
		case 'approvers':
			return (before.approver_ids as unknown[] | undefined)?.length
				? 'updated who approves it'
				: 'chose who approves it';
		case 'approved':
			return `approved it${after.self_approval ? ' (their own submission)' : ''}${
				after.status === 'approved' ? ', which made it usable' : ''
			}`;
		case 'rejected':
			return 'rejected it, which sent it back to draft';
		default: {
			// In the form's order: the server's is alphabetical.
			const parts = Object.keys(fieldNames)
				.filter((k) => k in after)
				.map((k) => {
					if (k === 'risk') {
						const label = (v: unknown) => riskLabels[v as Risk] ?? String(v);
						return `risk from ${label(before[k])} to ${label(after[k])}`;
					}
					return fieldNames[k];
				});
			const back = after.status === 'draft' ? ', which sent it back to draft' : '';
			return `changed the ${parts.join(', ')}${back}`;
		}
	}
}

/** A schedule as its editor holds it. */
export type ScheduleForm = {
	template_id: string;
	rrule: string;
	timezone: string;
	starts_at: string;
	lead: Span;
};

export function scheduleFormFrom(s: ChangeSchedule): ScheduleForm {
	return {
		template_id: s.template_id,
		rrule: s.rrule,
		timezone: s.timezone,
		starts_at: s.starts_at,
		lead: splitMinutes(s.lead_minutes)
	};
}

export function scheduleBody(f: ScheduleForm) {
	const { lead, ...rest } = f;
	return { ...rest, lead_minutes: spanMinutes(lead) };
}

/**
 * Only what changed. Sending an unchanged start would move a schedule that
 * is waiting for its template past the occurrence it's waiting on.
 */
export function schedulePatch(from: ScheduleForm, to: ScheduleForm): Record<string, string | number> {
	const before: Record<string, string | number> = scheduleBody(from);
	return Object.fromEntries(Object.entries(scheduleBody(to)).filter(([k, v]) => before[k] !== v));
}

/** The datetime-local value for an hour from now, to the hour. */
export function nextHour(now = new Date()): string {
	const d = new Date(now);
	d.setHours(d.getHours() + 1, 0, 0, 0);
	return toLocalInput(d.toISOString());
}
