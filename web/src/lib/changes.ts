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

export type Person = { id: string; display_name: string };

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
	/** False once work has started: files can then only be added. */
	files_removable: boolean;
	/** Where the viewer can move it now. */
	next_statuses: ChangeStatus[];
	files: ChangeFile[];
	/** Who has been asked to approve it (ADR 38). */
	approvals: Approval[];
	/** Every one of them has approved the plan as it is. */
	approved: boolean;
	/** Nobody is listed, or someone waiting can no longer approve. */
	needs_approver: boolean;
	can_decide: boolean;
	can_set_approvers: boolean;
	/** The template a standard change was raised from, while it exists. */
	template_id: string | null;
};

export type Approval = {
	approver: Person;
	decision: 'pending' | 'approved' | 'rejected';
	comment: string;
	decided_at: string | null;
	eligible: boolean;
	self: boolean;
};

/** Someone who can be asked to approve a change. */
export type Approver = Person & {
	/** They have rejected it, so they stay listed. */
	required: boolean;
};

export const maxApprovers = 10;

/**
 * Who starts ticked in the picker: those already listed and those who have
 * to stay, or the only person there is.
 */
export function initialApprovers(people: Approver[], approvals: Approval[]): string[] {
	const listed = new Set(approvals.map((a) => a.approver.id));
	const chosen = people.filter((p) => p.required || listed.has(p.id)).map((p) => p.id);
	if (chosen.length) return chosen;
	return people.length === 1 ? [people[0].id] : [];
}

export function approvalLabel(a: Approval): string {
	if (a.decision === 'approved') return 'Approved';
	if (a.decision === 'rejected') return 'Rejected';
	return a.eligible ? 'Waiting' : 'Can no longer approve';
}

export type Notice = { tone: 'info' | 'warn'; text: string };

/** What a change's page says about where its approval stands. */
export function approvalNotice(c: Change): Notice | null {
	const done = c.approvals.filter((a) => a.decision === 'approved').length;
	const rejecters = c.approvals.filter((a) => a.decision === 'rejected').map((a) => a.approver.display_name);
	const rejected = `Rejected by ${rejecters.join(', ')}.`;
	if (c.needs_approver) {
		const why = c.approvals.length
			? 'Someone it’s waiting on can no longer approve it.'
			: 'Nobody has been asked to approve this change.';
		const fix = c.can_set_approvers
			? 'Change the approvers.'
			: 'Whoever raised it, or a change manager, can change the approvers.';
		return { tone: 'warn', text: `${why} ${fix}` };
	}
	if (c.status === 'awaiting_approval')
		return { tone: 'info', text: `Waiting for approval: ${done} of ${c.approvals.length} approved.` };
	if (c.status === 'draft' && c.type === 'standard')
		return {
			tone: 'info',
			text: 'This standard change was cancelled. To do the work, raise a new one from the template.'
		};
	if (c.status === 'draft')
		return rejecters.length
			? { tone: 'warn', text: `${rejected} Make changes, then submit it again.` }
			: null;
	if (c.type !== 'emergency' || !c.started_at || c.approved) return null;
	if (c.status === 'in_progress')
		return {
			tone: 'warn',
			text: 'Emergency change: started without approval. Approvers can decide once it’s finished.'
		};
	if (rejecters.length)
		return {
			tone: 'warn',
			text: `${rejected} It can’t be marked reviewed until the write-up is updated and approved.`
		};
	return {
		tone: 'warn',
		text: `Emergency change: waiting for retrospective approval, ${done} of ${c.approvals.length} so far. It can’t be marked reviewed without it.`
	};
}

export type ChangeEvent = {
	id: string;
	type:
		| 'created'
		| 'updated'
		| 'status'
		| 'file_added'
		| 'file_removed'
		| 'approvers'
		| 'approved'
		| 'rejected'
		// On templates only.
		| 'submitted'
		| 'withdrawn';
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
export function moveLabel(from: ChangeStatus, to: ChangeStatus, type?: ChangeType): string {
	switch (to) {
		case 'draft':
			// A standard change can't be scheduled again once withdrawn.
			return type === 'standard' ? 'Cancel change' : 'Withdraw to draft';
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
export function moveDescription(from: ChangeStatus, to: ChangeStatus, type?: ChangeType): string {
	if (to === 'draft' && type === 'standard')
		return 'It can’t be scheduled again. To do the work later, raise a new change from the template.';
	if (to === 'awaiting_approval')
		return 'It needs both plans and a planned window, and everyone you choose has to approve it.';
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

/** The end that keeps a change its length when its start moves. */
export function movedEnd(from: ChangeForm, start: string): string {
	const moved = Date.parse(start) + Date.parse(from.end) - Date.parse(from.start);
	return Number.isNaN(moved) ? '' : toLocalInput(new Date(moved).toISOString());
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
	planned_end: 'planned end',
	approvers: 'approvers',
	comment: 'comment'
};

// The fields an edit to a change can record.
const edited = ['title', 'type', 'risk', 'implementation_md', 'rollback_md', 'planned_start', 'planned_end'];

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
			if (!after.template) return 'raised this change';
			return `raised this from the template ${after.template}${after.schedule_id ? ', on a recurring schedule' : ''}`;
		case 'status':
			return `moved it from ${label(changeStatusLabels, before.status)} to ${label(changeStatusLabels, after.status)}`;
		case 'file_added':
			return `added the file ${after.filename}${sentBack(after)}`;
		case 'file_removed':
			return `removed the file ${before.filename}${sentBack(after)}`;
		case 'approvers':
			return (before.approver_ids as unknown[] | undefined)?.length
				? 'updated who approves it'
				: 'chose who approves it';
		case 'approved':
			return `approved it${after.self_approval ? ' (their own change)' : ''}${
				after.status === 'scheduled' ? ', which scheduled it' : ''
			}`;
		case 'rejected':
			return `rejected it${after.status === 'draft' ? ', which sent it back to draft' : ''}`;
		default: {
			// In the form's order: the server's is alphabetical.
			const fields = edited.filter((k) => k in after);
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
