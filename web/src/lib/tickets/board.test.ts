// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import type { Ticket } from '#lib/tickets.ts';
import {
	boardStatuses,
	canMove,
	hasStatusTerms,
	moveCard,
	moveTargets,
	replaceCard,
	type Column
} from './board.ts';

const t = (id: string, status: Ticket['status']) => ({ id, status, version: 1 }) as Ticket;

describe('moves', () => {
	it('follows the status rules', () => {
		expect(canMove('open', 'resolved')).toBe(true);
		expect(canMove('open', 'new')).toBe(false); // nothing goes back to new
		expect(canMove('open', 'open')).toBe(false);
		expect(canMove('resolved', 'open')).toBe(true); // reopening
		expect(moveTargets('new')).toEqual(['open', 'waiting_requester', 'waiting_third_party', 'resolved']);
		expect(boardStatuses).not.toContain('closed');
	});

	it('moves a card to the top of its new column', () => {
		const cols: Column[] = [
			{ status: 'open', tickets: [t('a', 'open'), t('b', 'open')], next: '' },
			{ status: 'resolved', tickets: [t('c', 'resolved')], next: '' }
		];
		const moved = moveCard(cols, 'b', 'resolved');
		expect(moved[0].tickets.map((x) => x.id)).toEqual(['a']);
		expect(moved[1].tickets.map((x) => x.id)).toEqual(['b', 'c']);
		expect(moved[1].tickets[0].status).toBe('resolved');
		expect(cols[0].tickets).toHaveLength(2); // the original is untouched
		expect(moveCard(cols, 'nope', 'open')).toBe(cols);
		const fresh = { ...t('b', 'resolved'), version: 7 };
		expect(replaceCard(moved, fresh)[1].tickets[0].version).toBe(7);
	});
});

it('spots status terms in a search', () => {
	for (const q of ['status:open', 'is:open assignee:me', 'printer -status:resolved', 'IS:done']) {
		expect(hasStatusTerms(q), q).toBe(true);
	}
	for (const q of ['', 'printer', 'assignee:me "status:open"x', 'thisstatus:open']) {
		expect(hasStatusTerms(q), q).toBe(false);
	}
});
