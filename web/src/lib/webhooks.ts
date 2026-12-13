// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Webhooks and Matrix rooms, mirroring /api/v1/departments/{dept}/webhooks
// (ADR 17, 18).

export type WebhookKind = 'generic' | 'matrix';

export type Webhook = {
	id: string;
	kind: WebhookKind;
	name: string;
	url: string; // payload URL, or a Matrix homeserver
	room?: string; // Matrix room ID
	events: string[];
	internal: boolean;
	active: boolean;
	secret?: string; // generic only, when made or rotated
};

export type Delivery = {
	event_id: string;
	event_type: string;
	state: 'pending' | 'delivered' | 'failed';
	attempts: number;
	last_error?: string;
	created_at: string;
	finished_at: string | null;
	next_attempt_at: string | null;
};

export type TestResult = { ok: boolean; status: number; error?: string; permanent?: boolean };

export const eventLabels: Record<string, string> = {
	'ticket.created': 'Ticket created',
	'ticket.updated': 'Ticket updated',
	'ticket.assigned': 'Ticket assigned',
	'ticket.message_added': 'Reply or note added',
	'sla.warning': 'SLA nearly due',
	'sla.breached': 'SLA breached',
	'kb.published': 'Article published',
	'kb.updated': 'Article updated',
	'change.awaiting_approval': 'Change needs approval',
	'change.approved': 'Change approved',
	'change.rejected': 'Change rejected',
	'change_template.awaiting_approval': 'Standard change template needs approval',
	'change_template.approved': 'Standard change template approved',
	'change_template.rejected': 'Standard change template rejected'
};

/** Events only an internal webhook may receive. */
export const isInternalOnly = (e: string) =>
	e.startsWith('sla.') || e.startsWith('change.') || e.startsWith('change_template.');

/** The URL without its query string, which may hold a token. */
export function displayURL(raw: string): string {
	try {
		const u = new URL(raw);
		return u.search ? `${u.origin}${u.pathname}?…` : `${u.origin}${u.pathname}`;
	} catch {
		return raw;
	}
}

/** Short text for a delivery's outcome. */
export function deliveryState(d: Delivery): string {
	if (d.state === 'delivered') return 'Delivered';
	if (d.state === 'failed') return 'Failed';
	return d.attempts ? `Retrying (attempt ${d.attempts + 1} next)` : 'Queued';
}
