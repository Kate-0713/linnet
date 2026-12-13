// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// The kanban board (ADR 24): the ticket list's search, shown as one
// column per status. Moving a card changes the ticket's status, under the
// same rules as the ticket page.

import { manualStatuses, type Status, type Ticket } from '#lib/tickets.ts';

/** The board's columns. Closed isn't one: closed tickets can't change. */
export const boardStatuses: Status[] = [
	'new',
	'open',
	'waiting_requester',
	'waiting_third_party',
	'resolved'
];

export type Column = { status: Status; tickets: Ticket[]; next: string };

/** Whether a card in `from` may be dropped on `to`. */
export function canMove(from: Status, to: Status): boolean {
	return manualStatuses(from).includes(to);
}

/** The columns a card may move to, for its "Move to" menu. */
export function moveTargets(from: Status): Status[] {
	return boardStatuses.filter((s) => canMove(from, s));
}

/**
 * Whether the search names statuses. On the board the columns are the
 * statuses, so status: and is: terms don't apply there; the UI says so.
 */
export function hasStatusTerms(q: string): boolean {
	return /(^|\s)-?(status|is):/i.test(q);
}

/**
 * Moves a ticket between columns, as shown before the server answers:
 * out of its column and to the top of the target. Returns new columns;
 * the input is untouched, so a failed move can put the old ones back.
 */
export function moveCard(columns: Column[], id: string, to: Status): Column[] {
	const card = columns.flatMap((c) => c.tickets).find((t) => t.id === id);
	if (!card) return columns;
	return columns.map((c) => {
		const rest = c.tickets.filter((t) => t.id !== id);
		return c.status === to ? { ...c, tickets: [{ ...card, status: to }, ...rest] } : { ...c, tickets: rest };
	});
}

/** Puts the server's copy of a ticket in place of the optimistic one. */
export function replaceCard(columns: Column[], t: Ticket): Column[] {
	return columns.map((c) => ({ ...c, tickets: c.tickets.map((x) => (x.id === t.id ? t : x)) }));
}
