// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import {
	describeEvent,
	formatSize,
	manualStatuses,
	matrixPriority,
	slaState,
	tagQuery,
	ticketNumber,
	type TicketEvent
} from './tickets.ts';
import { due, fromLocalInput, relative, toLocalInput } from './time.ts';

describe('manualStatuses', () => {
	// Mirrors the server's canSetManually.
	it('never offers New, and Closed only from Resolved', () => {
		expect(manualStatuses('open')).toEqual(['waiting_requester', 'waiting_third_party', 'resolved']);
		expect(manualStatuses('resolved')).toEqual([
			'open',
			'waiting_requester',
			'waiting_third_party',
			'closed'
		]);
		expect(manualStatuses('new')).toEqual(['open', 'waiting_requester', 'waiting_third_party', 'resolved']);
		expect(manualStatuses('closed')).toEqual([]);
	});
});

describe('ticketNumber', () => {
	it.each([
		['IT-1042', 1042],
		['1042', 1042],
		['SWCA-7', 7],
		['it-1042', null],
		['IT-0', null],
		['IT-', null],
		['../1', null]
	])('%s → %s', (key, n) => expect(ticketNumber(key)).toBe(n));
});

describe('describeEvent', () => {
	const kate = { id: 'k', username: 'kate', display_name: "Kate O'Grady" };
	const ev = (type: string, before: object | null, after: object | null, actor = kate): TicketEvent => ({
		id: '1',
		type,
		actor,
		visibility: 'public',
		before: before as Record<string, unknown>,
		after: after as Record<string, unknown>,
		created_at: ''
	});
	it('describes alert events', () => {
		const sys = null as never;
		expect(describeEvent(ev('created', null, { alert_source: 'Grafana' }, sys))).toBe(
			'Linnet raised this ticket for an alert from Grafana'
		);
		expect(
			describeEvent(
				ev('status_changed', { status: 'new' }, { status: 'resolved', reason: 'alert_resolved' }, sys)
			)
		).toBe('Linnet resolved the ticket: the alert recovered');
		expect(describeEvent(ev('alert_fired', null, { source: 'Kuma', message: 'timeout\nmore' }, sys))).toBe(
			'The alert from Kuma fired again: timeout'
		);
		expect(describeEvent(ev('alert_recovered', null, { source: 'Kuma', message: '' }, sys))).toBe(
			'The alert from Kuma recovered'
		);
	});
	it('describes changes in words', () => {
		expect(describeEvent(ev('status_changed', { status: 'open' }, { status: 'resolved' }))).toBe(
			"Kate O'Grady changed the status from Open to Resolved"
		);
		expect(describeEvent(ev('assigned', { assignee_id: null }, { assignee_id: 'k' }))).toBe(
			"Kate O'Grady took the ticket"
		);
		expect(
			describeEvent(ev('assigned', { assignee_id: null }, { assignee_id: 'a' }), (id) =>
				id === 'a' ? 'Alice' : undefined
			)
		).toBe("Kate O'Grady assigned the ticket to Alice");
		expect(
			describeEvent(
				ev(
					'status_changed',
					{ status: 'resolved' },
					{ status: 'closed', reason: 'auto_close' },
					null as never
				)
			)
		).toMatch(/automatically/);
		expect(describeEvent(ev('message_added', null, { message_id: 'm' }))).toBeNull();
		expect(describeEvent(ev('created', null, { title: 'x' }))).toBeNull();
	});
});

describe('formatting', () => {
	it('sizes', () => {
		expect(formatSize(500)).toBe('500 B');
		expect(formatSize(253952)).toBe('248 KB');
		expect(formatSize(5 * 1024 * 1024)).toBe('5.0 MB');
	});
	it('relative times', () => {
		const now = Date.parse('2026-12-09T12:00:00Z');
		expect(relative('2026-12-09T11:59:30Z', now)).toBe('just now');
		expect(relative('2026-12-09T11:48:00Z', now)).toBe('12 min ago');
		expect(relative('2026-12-09T09:00:00Z', now)).toBe('3 h ago');
		expect(relative('2026-12-08T09:00:00Z', now)).toBe('Yesterday');
	});
	it('due dates', () => {
		const now = new Date(2026, 11, 9, 12, 0);
		expect(due(new Date(2026, 11, 9, 17, 0).toISOString(), now)).toBe('Today');
		expect(due(new Date(2026, 11, 10, 9, 0).toISOString(), now)).toBe('Tomorrow');
	});
	it('datetime-local round trip', () => {
		const iso = new Date(2026, 11, 9, 17, 30).toISOString();
		expect(fromLocalInput(toLocalInput(iso))).toBe(iso);
		expect(fromLocalInput('')).toBeNull();
	});
});

describe('matrixPriority', () => {
	// The table in internal/tickets/model.go.
	it.each([
		['high', 'high', 'critical'],
		['high', 'medium', 'high'],
		['medium', 'high', 'high'],
		['medium', 'medium', 'medium'],
		['high', 'low', 'medium'],
		['medium', 'low', 'low'],
		['low', 'low', 'planning']
	] as const)('%s × %s → %s', (i, u, p) => expect(matrixPriority(i, u)).toBe(p));
});

describe('tags', () => {
	const kate = { id: 'k', username: 'kate', display_name: 'Kate' };
	const ev = (before: string[], after: string[]): TicketEvent => ({
		id: '1',
		type: 'tags_changed',
		actor: kate,
		visibility: 'internal',
		before: { tags: before.map((name, i) => ({ id: `b${i}`, name })) },
		after: { tags: after.map((name, i) => ({ id: `a${i}`, name })) },
		created_at: '2026-12-11T00:00:00Z'
	});
	it.each([
		[[], ['VIP'], 'Kate added the tag VIP'],
		[['VIP'], ['VIP', 'vpn', 'urgent'], 'Kate added the tags vpn and urgent'],
		[['VIP', 'vpn'], [], 'Kate removed the tags VIP and vpn'],
		[['VIP'], ['vpn'], 'Kate added the tag vpn and removed VIP']
	])('%j → %j', (before, after, want) => expect(describeEvent(ev(before, after))).toBe(want));

	it('quotes names that need it', () => {
		expect(tagQuery('vpn')).toBe('tag:vpn');
		expect(tagQuery('on hold')).toBe('tag:"on hold"');
	});
});

describe('slaState', () => {
	const timer = (over: object) => ({
		state: 'running' as const,
		target_mins: 60,
		elapsed_mins: 10,
		due_at: '2026-12-14T10:00:00Z',
		stopped_at: null,
		warned_at: null,
		breached_at: null,
		...over
	});
	it.each([
		[timer({}), 'on_track'],
		[timer({ warned_at: 'x' }), 'at_risk'],
		[timer({ warned_at: 'x', breached_at: 'y' }), 'missed'],
		[timer({ state: 'paused', due_at: null }), 'paused'],
		[timer({ state: 'stopped', stopped_at: 'z' }), 'met'],
		[timer({ state: 'stopped', breached_at: 'y' }), 'missed'],
		[timer({ target_mins: null }), null],
		[null, null]
	])('%j → %s', (t, want) => expect(slaState(t)).toBe(want));
});
