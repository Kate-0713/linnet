// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Change requests, mirroring /api/v1/departments/{dept}/changes (ADR 37).

import { toLocalInput, fromLocalInput, dateTime } from './time.ts';

export type ChangeType = 'standard' | 'normal' | 'emergency';
export type Risk = 'low' | 'medium' | 'high';
export type ChangeStatus =
	| 'draft'
	| 'awaiting_approval'
	| 'scheduled'
	| 'in_progress'
	| 'completed'
	| 'failed'
	| 'rolled_back'
	| 'reviewed';

export const typeLabels: Record<ChangeType, string> = {
	standard: 'Standard',
	normal: 'Normal',
	emergency: 'Emergency'
};

export const riskLabels: Record<Risk, string> = { low: 'Low', medium: 'Medium', high: 'High' };

export const changeStatusLabels: Record<ChangeStatus, string> = {
	draft: 'Draft',
	awaiting_approval: 'Awaiting approval',
	scheduled: 'Scheduled',
	in_progress: 'In progress',
	completed: 'Completed',
	failed: 'Failed',
	rolled_back: 'Rolled back',
	reviewed: 'Reviewed'
};

/** The list's "Open" filter: not finished yet. */
export const openStatuses: ChangeStatus[] = ['draft', 'awaiting_approval', 'scheduled', 'in_progress'];

export type ChangeSummary = {
	number: number;
	key: string;
	title: string;
	type: ChangeType;
	risk: Risk;
	status: ChangeStatus;
	planned_start: string | null;
	planned_end: string | null;
	updated_at: string;
};

export type ChangeFile = { id: string; filename: string; content_type: string; size: number };

type Person = { id: string; display_name: string };

export type Change = ChangeSummary & {
	implementation_md: string;
	implementation_html: string;
	rollback_md: string;
	rollback_html: string;
	raised_by: Person;
	started_by: Person | null;
	started_at: string | null;
	finished_at: string | null;
	reviewed_at: string | null;
	version: number;
	plan_version: number;
	created_at: string;
	/** Whether the viewer can edit the plan and files now. */
	editable: boolean;
	/** Where the viewer can move it now. */
	next_statuses: ChangeStatus[];
	files: ChangeFile[];
};

export type ChangeEvent = {
	id: string;
	type: 'created' | 'updated' | 'status' | 'file_added' | 'file_removed';
	actor: Person;
	before: Record<string, unknown> | null;
	after: Record<string, unknown> | null;
	created_at: string;
};

export type ChangeTicket = { number: number; key: string; title: string; status: string };

export function changePath(deptId: string, number: number): string {
	return `/departments/${deptId}/changes/${number}`;
}

/** The number in a change address: "IT-C12", "C12" or "12" → 12. */
export function changeNumber(key: string): number | null {
	const m = /^(?:(?:[a-z0-9]+-)?c)?([1-9][0-9]{0,11})$/i.exec(key);
	return m ? Number(m[1]) : null;
}

/** What the button that moves a change from one status to another says. */
export function moveLabel(from: ChangeStatus, to: ChangeStatus): string {
	switch (to) {
		case 'draft':
			return 'Withdraw to draft';
		case 'awaiting_approval':
			return 'Submit for approval';
		case 'in_progress':
			return from === 'draft' ? 'Start emergency change' : 'Start work';
		case 'completed':
			return 'Mark completed';
		case 'failed':
			return 'Mark failed';
		case 'rolled_back':
			return 'Mark rolled back';
		case 'reviewed':
			return 'Mark reviewed';
		default:
			return changeStatusLabels[to];
	}
}

/** What that move means, for the confirmation. */
export function moveDescription(from: ChangeStatus, to: ChangeStatus): string {
	if (to === 'awaiting_approval') return 'It needs both plans and a planned window.';
	if (to === 'in_progress' && from === 'draft')
		return 'Work starts without approval. Your name is recorded, it goes in the audit log, and it needs approval afterwards.';
	if (to === 'draft') return 'It leaves the approval queue so you can rework it.';
	if (to === 'reviewed') return 'A reviewed change can no longer be edited.';
	return 'This is recorded in the change’s history.';
}

/** "Sat 9 Jan, 09:00 – 11:00", with both dates when it runs past midnight. */
export function windowText(start: string | null, end: string | null): string {
	if (!start || !end) return 'Not planned';
	const sameDay = new Date(start).toDateString() === new Date(end).toDateString();
	const to = sameDay
		? new Date(end).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
		: dateTime(end);
	return `${dateTime(start)} – ${to}`;
}

/** A change's content as the form holds it: times as datetime-local values. */
export type ChangeForm = {
	title: string;
	type: string;
	risk: string;
	implementation: string;
	rollback: string;
	start: string;
	end: string;
};

export function emptyForm(): ChangeForm {
	return { title: '', type: 'normal', risk: 'low', implementation: '', rollback: '', start: '', end: '' };
}

export function formFrom(c: Change): ChangeForm {
	return {
		title: c.title,
		type: c.type,
		risk: c.risk,
		implementation: c.implementation_md,
		rollback: c.rollback_md,
		start: toLocalInput(c.planned_start),
		end: toLocalInput(c.planned_end)
	};
}

export function createBody(f: ChangeForm) {
	return {
		title: f.title,
		type: f.type,
		risk: f.risk,
		implementation_md: f.implementation,
		rollback_md: f.rollback,
		planned_start: fromLocalInput(f.start),
		planned_end: fromLocalInput(f.end)
	};
}

/**
 * Only the fields that differ from what the editor started with. An
 * untouched window isn't sent: rounding it to the form's minutes would
 * count as changing the plan.
 */
export function patchBody(from: ChangeForm, to: ChangeForm): Record<string, string | null> {
	const out: Record<string, string | null> = {};
	if (to.title !== from.title) out.title = to.title;
	if (to.type !== from.type) out.type = to.type;
	if (to.risk !== from.risk) out.risk = to.risk;
	if (to.implementation !== from.implementation) out.implementation_md = to.implementation;
	if (to.rollback !== from.rollback) out.rollback_md = to.rollback;
	if (to.start !== from.start) out.planned_start = fromLocalInput(to.start);
	if (to.end !== from.end) out.planned_end = fromLocalInput(to.end);
	return out;
}

const fieldNames: Record<string, string> = {
	title: 'title',
	type: 'type',
	risk: 'risk',
	implementation_md: 'implementation plan',
	rollback_md: 'rollback plan',
	planned_start: 'planned start',
	planned_end: 'planned end'
};

/** Field errors as one readable message, for where no field can show them. */
export function fieldMessages(fields: Record<string, string>): string {
	return Object.entries(fields)
		.map(([k, v]) => {
			const name = fieldNames[k] ?? k;
			return `${name[0].toUpperCase()}${name.slice(1)}: ${v}.`;
		})
		.join(' ');
}

const label = (labels: Record<string, string>, v: unknown) => labels[String(v)] ?? String(v);

/** One line of a change's history. */
export function eventText(e: ChangeEvent): string {
	const before = e.before ?? {};
	const after = e.after ?? {};
	switch (e.type) {
		case 'created':
			return 'raised this change';
		case 'status':
			return `moved it from ${label(changeStatusLabels, before.status)} to ${label(changeStatusLabels, after.status)}`;
		case 'file_added':
			return `added the file ${after.filename}${sentBack(after)}`;
		case 'file_removed':
			return `removed the file ${before.filename}${sentBack(after)}`;
		default: {
			const fields = Object.keys(after).filter((k) => k in fieldNames);
			const parts = fields.map((k) => {
				if (k === 'risk')
					return `risk from ${label(riskLabels, before[k])} to ${label(riskLabels, after[k])}`;
				if (k === 'type')
					return `type from ${label(typeLabels, before[k])} to ${label(typeLabels, after[k])}`;
				return fieldNames[k];
			});
			return `changed the ${parts.join(', ')}${sentBack(after)}`;
		}
	}
}

// An edit to a scheduled change records that it went back to wait.
function sentBack(after: Record<string, unknown>): string {
	return after.status === 'awaiting_approval' ? ', which sent it back for approval' : '';
}
