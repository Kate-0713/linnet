// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import {
	changeNumber,
	createBody,
	emptyForm,
	eventText,
	fieldMessages,
	moveLabel,
	patchBody,
	windowText,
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
			'changed the risk from Low to High, title'
		],
		['file_added', {}, { filename: 'a.txt' }, 'added the file a.txt'],
		[
			'file_removed',
			{ filename: 'a.txt', status: 'scheduled' },
			{ status: 'awaiting_approval' },
			'removed the file a.txt, which sent it back for approval'
		]
	] as const)('%s', (type, before, after, want) => {
		expect(event(type, before, after)).toBe(want);
	});
});
