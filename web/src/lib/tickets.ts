// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Ticket types and labels, mirroring /api/v1.

export type Person = { id: string; username: string; display_name: string };
export type Status = 'new' | 'open' | 'waiting_requester' | 'waiting_third_party' | 'resolved' | 'closed';
export type Level = 'high' | 'medium' | 'low';
export type Priority = 'critical' | 'high' | 'medium' | 'low' | 'planning';

export type Ticket = {
	id: string;
	key: string;
	number: number;
	department_id: string;
	title: string;
	description_md: string;
	description_html: string;
	status: Status;
	impact: Level;
	urgency: Level;
	priority: Priority;
	priority_overridden: boolean;
	due_at: string | null;
	requester: Person;
	assignee: Person | null;
	category: { id: string; name: string } | null;
	created_at: string;
	updated_at: string;
	version: number;
	resolved_at: string | null;
	closed_at: string | null;
	template_id: string | null;
	schedule_id: string | null;
	catch_up: boolean;
	/** Staff only: absent for callers who may not see tags. */
	tags?: TicketTag[];
	/** Staff only; absent when no SLA policy applies. */
	sla_policy?: { id: string; name: string };
	/** SLA clocks; staff only. */
	sla?: { response: SLATimer | null; resolution: SLATimer | null };
};

export type SLATimer = {
	state: 'running' | 'paused' | 'stopped';
	target_mins: number | null;
	elapsed_mins: number;
	due_at: string | null;
	stopped_at: string | null;
	warned_at: string | null;
	breached_at: string | null;
};

/** How an SLA clock stands, for a badge: null when it has no target. */
export function slaState(
	t: SLATimer | null | undefined
): 'missed' | 'at_risk' | 'met' | 'paused' | 'on_track' | null {
	if (!t || t.target_mins === null) return null;
	if (t.breached_at) return 'missed';
	if (t.state === 'stopped') return 'met';
	if (t.state === 'paused') return 'paused';
	return t.warned_at ? 'at_risk' : 'on_track';
}

/** The worse of a ticket's two clocks, for lists: missed, at risk, or null. */
export function slaFlag(t: Ticket): 'missed' | 'at_risk' | null {
	const states = [slaState(t.sla?.response), slaState(t.sla?.resolution)];
	if (states.includes('missed')) return 'missed';
	if (states.includes('at_risk')) return 'at_risk';
	return null;
}

export type Attachment = { id: string; filename: string; content_type: string; size: number };

export type Message = {
	id: string;
	author: Person;
	body_md: string;
	body_html: string;
	visibility: 'public' | 'internal';
	attachments: Attachment[];
	created_at: string;
};

export type TicketEvent = {
	id: string;
	type: string;
	actor: Person | null;
	visibility: 'public' | 'internal';
	before: Record<string, unknown> | null;
	after: Record<string, unknown> | null;
	created_at: string;
};

export type View = { id: string; name: string; query: string; shared: boolean; editable: boolean };
export type Category = { id: string; name: string; archived: boolean };

export const tagColours = [
	'grey',
	'red',
	'orange',
	'yellow',
	'green',
	'teal',
	'blue',
	'purple',
	'pink'
] as const;
export type TagColour = (typeof tagColours)[number];
export type Tag = { id: string; name: string; colour: TagColour; archived: boolean };
export type TicketTag = Tag;

/** A tag filter for the query language: tag:vpn, or tag:"on hold". */
export function tagQuery(name: string): string {
	return /[\s:]/.test(name) ? `tag:"${name}"` : `tag:${name}`;
}
export type PersonOption = Person & { technician: boolean };

export const statusLabels: Record<Status, string> = {
	new: 'New',
	open: 'Open',
	waiting_requester: 'Waiting on requester',
	waiting_third_party: 'Waiting on third party',
	resolved: 'Resolved',
	closed: 'Closed'
};

export const priorityLabels: Record<Priority, string> = {
	critical: 'Critical',
	high: 'High',
	medium: 'Medium',
	low: 'Low',
	planning: 'Planning'
};

export const levelLabels: Record<Level, string> = { high: 'High', medium: 'Medium', low: 'Low' };

const levelNum: Record<Level, number> = { high: 1, medium: 2, low: 3 };
const priorityOrder: Priority[] = ['critical', 'high', 'medium', 'low', 'planning'];

/** The ITIL impact × urgency matrix, as the server computes it. */
export function matrixPriority(impact: Level, urgency: Level): Priority {
	return priorityOrder[levelNum[impact] + levelNum[urgency] - 2];
}

/** The statuses a person can set by hand from `from`, as the server allows. */
export function manualStatuses(from: Status): Status[] {
	if (from === 'closed') return [];
	return (Object.keys(statusLabels) as Status[]).filter(
		(to) => to !== from && to !== 'new' && (to !== 'closed' || from === 'resolved')
	);
}

export function isDone(s: Status): boolean {
	return s === 'resolved' || s === 'closed';
}

/** The number in a ticket address: "IT-1042" or "1042" → 1042. */
export function ticketNumber(key: string): number | null {
	const m = /^(?:[A-Z][A-Z0-9]{0,9}-)?([1-9][0-9]{0,17})$/.exec(key);
	return m ? Number(m[1]) : null;
}

export function formatSize(bytes: number): string {
	if (bytes < 1024) return `${bytes} B`;
	if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`;
	return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

/**
 * One line for a history event, or null for events shown another way.
 * name looks a user ID up, for assignment events.
 */
export function describeEvent(
	e: TicketEvent,
	name: (id: string) => string | undefined = () => undefined
): string | null {
	const who = e.actor?.display_name ?? 'Linnet';
	const a = e.after ?? {};
	const b = e.before ?? {};
	switch (e.type) {
		case 'created':
			if (a.alert_source) return `${who} raised this ticket for an alert from ${String(a.alert_source)}`;
			return a.catch_up
				? `${who} raised this ticket from a recurring schedule, standing in for missed runs`
				: a.schedule_id
					? `${who} raised this ticket from a recurring schedule`
					: null;
		case 'status_changed':
			if (a.reason === 'auto_close') return 'Linnet closed the ticket automatically after it stayed resolved';
			if (a.reason === 'alert_resolved') return 'Linnet resolved the ticket: the alert recovered';
			if (a.reason === 'alert_reopened') return 'Linnet reopened the ticket: the alert fired again';
			return `${who} changed the status from ${statusLabels[b.status as Status] ?? b.status} to ${statusLabels[a.status as Status] ?? a.status}`;
		case 'assigned': {
			if (!a.assignee_id) return `${who} unassigned the ticket`;
			const to = name(String(a.assignee_id));
			if (e.actor && e.actor.id === a.assignee_id) return `${who} took the ticket`;
			return to ? `${who} assigned the ticket to ${to}` : `${who} changed the assignee`;
		}
		case 'priority_changed':
			return a.priority_overridden
				? `${who} set the priority to ${priorityLabels[a.priority as Priority] ?? a.priority}`
				: `${who} changed the priority to ${priorityLabels[a.priority as Priority] ?? a.priority} (from impact × urgency)`;
		case 'due_changed':
			return a.due_at ? `${who} set the due date` : `${who} removed the due date`;
		case 'category_changed':
			return a.category_id ? `${who} changed the category` : `${who} removed the category`;
		case 'fields_changed':
			return `${who} edited the title or description`;
		case 'tags_changed':
			return describeTags(who, b.tags, a.tags);
		case 'sla_policy_changed':
			return a.name ? `The SLA policy is now ${a.name}` : 'No SLA policy applies now';
		case 'alert_fired':
		case 'alert_recovered': {
			const what = e.type === 'alert_fired' ? 'fired again' : 'recovered';
			const msg = typeof a.message === 'string' && a.message ? `: ${a.message.split('\n')[0]}` : '';
			return `The alert from ${String(a.source ?? 'monitoring')} ${what}${msg}`;
		}
		default:
			return null;
	}
}

function tagNamesOf(v: unknown): string[] {
	if (!Array.isArray(v)) return [];
	return v.map((t) => String((t as { name?: unknown })?.name ?? '')).filter(Boolean);
}

function list(names: string[]): string {
	if (names.length <= 1) return names.join('');
	return `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}`;
}

function describeTags(who: string, before: unknown, after: unknown): string {
	const was = tagNamesOf(before);
	const now = tagNamesOf(after);
	const added = now.filter((n) => !was.includes(n));
	const removed = was.filter((n) => !now.includes(n));
	const tags = (ns: string[]) => `${ns.length === 1 ? 'tag' : 'tags'} ${list(ns)}`;
	if (added.length && removed.length) return `${who} added the ${tags(added)} and removed ${list(removed)}`;
	if (added.length) return `${who} added the ${tags(added)}`;
	if (removed.length) return `${who} removed the ${tags(removed)}`;
	return `${who} changed the tags`;
}
