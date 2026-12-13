// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it, test } from 'vitest';
import {
	approvalNotice,
	changeNumber,
	createBody,
	emptyForm,
	eventText,
	fieldMessages,
	initialApprovers,
	moveDescription,
	moveLabel,
	movedEnd,
	patchBody,
	windowText,
	type Approval,
	type Change,
	type ChangeEvent
} from './changes.ts';

describe('changeNumber', () => {
	it.each([
		['IT-C12', 12],
		['c12', 12],
		['12', 12],
		['IT-12', null],
		['C0', null],
		['new', null],
		['', null]
	])('%s', (key, want) => expect(changeNumber(key)).toBe(want));
});

describe('patchBody', () => {
	const from = { ...emptyForm(), title: 'Patch', start: '2027-01-09T09:00', end: '2027-01-09T11:00' };

	it('sends nothing for an untouched form', () => {
		expect(patchBody(from, { ...from })).toEqual({});
	});
	it('sends only what differs', () => {
		expect(patchBody(from, { ...from, risk: 'high', rollback: 'restore' })).toEqual({
			risk: 'high',
			rollback_md: 'restore'
		});
	});
	it('clears the window with nulls', () => {
		expect(patchBody(from, { ...from, start: '', end: '' })).toEqual({
			planned_start: null,
			planned_end: null
		});
	});
});

it('createBody leaves an unplanned window null', () => {
	expect(createBody({ ...emptyForm(), title: 'x' })).toMatchObject({
		planned_start: null,
		planned_end: null
	});
});

it('windowText says when nothing is planned', () => {
	expect(windowText(null, null)).toBe('Not planned');
});

it('moveLabel tells an emergency start from a scheduled one', () => {
	expect(moveLabel('draft', 'in_progress')).toBe('Start emergency change');
	expect(moveLabel('scheduled', 'in_progress')).toBe('Start work');
});

it('fieldMessages names each field', () => {
	expect(fieldMessages({ rollback_md: 'say how to undo it', planned_start: 'choose when' })).toBe(
		'Rollback plan: say how to undo it. Planned start: choose when.'
	);
});

describe('eventText', () => {
	const event = (type: ChangeEvent['type'], before: object, after: object) =>
		eventText({
			id: '1',
			type,
			actor: { id: 'u', display_name: 'Tess' },
			created_at: '',
			before,
			after
		} as ChangeEvent);

	it.each([
		['created', {}, {}, 'raised this change'],
		[
			'status',
			{ status: 'draft' },
			{ status: 'awaiting_approval' },
			'moved it from Draft to Awaiting approval'
		],
		[
			'updated',
			{ risk: 'low', title: 'a' },
			{ risk: 'high', title: 'b' },
			'changed the title, risk from Low to High'
		],
		['file_added', {}, { filename: 'a.txt' }, 'added the file a.txt'],
		[
			'file_removed',
			{ filename: 'a.txt', status: 'scheduled' },
			{ status: 'awaiting_approval' },
			'removed the file a.txt, which sent it back for approval'
		],
		['approvers', { approver_ids: [] }, { approver_ids: ['a'] }, 'chose who approves it'],
		['approvers', { approver_ids: ['a'] }, { approver_ids: ['b'] }, 'updated who approves it'],
		['approved', {}, { plan_version: 1 }, 'approved it'],
		[
			'approved',
			{ status: 'awaiting_approval' },
			{ status: 'scheduled', self_approval: true },
			'approved it (their own change), which scheduled it'
		],
		[
			'rejected',
			{ status: 'awaiting_approval' },
			{ status: 'draft', comment: 'no' },
			'rejected it, which sent it back to draft'
		]
	] as const)('%s', (type, before, after, want) => {
		expect(event(type, before, after)).toBe(want);
	});
});

const approval = (id: string, decision: Approval['decision'], eligible = true): Approval => ({
	approver: { id, display_name: id },
	decision,
	comment: '',
	decided_at: null,
	eligible,
	self: false
});

describe('initialApprovers', () => {
	const person = (id: string, required = false) => ({ id, display_name: id, required });

	it('ticks those listed and those who must stay', () => {
		const people = [person('a'), person('b', true), person('c')];
		expect(initialApprovers(people, [approval('c', 'pending'), approval('gone', 'pending')])).toEqual([
			'b',
			'c'
		]);
	});
	it('ticks the only person there is', () => {
		expect(initialApprovers([person('a')], [])).toEqual(['a']);
	});
	it('otherwise leaves the choice open', () => {
		expect(initialApprovers([person('a'), person('b')], [])).toEqual([]);
	});
});

describe('approvalNotice', () => {
	const change = (over: Partial<Change>) =>
		({
			type: 'normal',
			status: 'awaiting_approval',
			started_at: null,
			approvals: [approval('cleo', 'approved'), approval('dan', 'pending')],
			approved: false,
			needs_approver: false,
			can_set_approvers: false,
			...over
		}) as Change;
	const emergency = { type: 'emergency', started_at: '2027-01-09T09:00:00Z' } as const;

	it.each([
		['waiting', {}, 'info', '1 of 2 approved'],
		['nobody asked', { needs_approver: true, approvals: [] }, 'warn', 'Nobody has been asked'],
		[
			'stuck, for the raiser',
			{ needs_approver: true, can_set_approvers: true },
			'warn',
			'Change the approvers.'
		],
		[
			'sent back',
			{ status: 'draft', approvals: [approval('cleo', 'rejected')] },
			'warn',
			'Rejected by cleo.'
		],
		['running', { ...emergency, status: 'in_progress' }, 'warn', 'once it’s finished'],
		['finished', { ...emergency, status: 'completed' }, 'warn', '1 of 2 so far'],
		[
			'refused afterwards',
			{ ...emergency, status: 'failed', approvals: [approval('cleo', 'rejected')] },
			'warn',
			'write-up is updated'
		]
	] as const)('%s', (_, over, tone, text) => {
		const got = approvalNotice(change(over as Partial<Change>));
		expect(got?.tone).toBe(tone);
		expect(got?.text).toContain(text);
	});

	it.each([
		['scheduled', { status: 'scheduled', approved: true }],
		['a fresh draft', { status: 'draft', approvals: [] }],
		['an approved emergency', { ...emergency, status: 'completed', approved: true }]
	] as const)('says nothing about %s', (_, over) => {
		expect(approvalNotice(change(over as Partial<Change>))).toBeNull();
	});
});

test('a standard change is cancelled, not withdrawn', () => {
	expect(moveLabel('scheduled', 'draft', 'standard')).toBe('Cancel change');
	expect(moveLabel('scheduled', 'draft', 'normal')).toBe('Withdraw to draft');
	expect(moveDescription('scheduled', 'draft', 'standard')).toContain('can’t be scheduled again');
});

test('a standard change’s history names its template', () => {
	const created = (after: Record<string, unknown>) =>
		eventText({
			id: '1',
			type: 'created',
			actor: { id: 'a', display_name: 'A' },
			before: null,
			after,
			created_at: ''
		});
	expect(created({})).toBe('raised this change');
	expect(created({ template: 'Patching' })).toBe('raised this from the template Patching');
	expect(created({ template: 'Patching', schedule_id: 'x' })).toBe(
		'raised this from the template Patching, on a recurring schedule'
	);
});

test('a moved standard change keeps its length', () => {
	const from = { ...emptyForm(), start: '2027-01-09T09:00', end: '2027-01-09T10:30' };
	expect(movedEnd(from, '2027-01-12T23:00')).toBe('2027-01-13T00:30');
	expect(movedEnd(from, from.start)).toBe(from.end);
	expect(movedEnd(from, '')).toBe('');
});

test('history names fields in the form’s order, however they arrive', () => {
	const after = { planned_end: 'b', planned_start: 'a', title: 't' };
	expect(
		eventText({
			id: '1',
			type: 'updated',
			actor: { id: 'a', display_name: 'A' },
			before: {},
			after,
			created_at: ''
		})
	).toBe('changed the title, planned start, planned end');
});
