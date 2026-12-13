// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, test } from 'vitest';
import {
	durationText,
	endsAt,
	leadText,
	nextHour,
	schedulePatch,
	spanMinutes,
	splitMinutes,
	templateEventText,
	templateNotice,
	templatePatch,
	type ChangeTemplate,
	type ScheduleForm,
	type Span,
	type TemplateForm
} from './changeTemplates.ts';
import type { Approval, ChangeEvent } from './changes.ts';

describe('lengths of time', () => {
	test.each<[number, Span, string]>([
		[0, { value: 0, unit: 'days' }, '0 minutes'],
		[1, { value: 1, unit: 'minutes' }, '1 minute'],
		[90, { value: 90, unit: 'minutes' }, '1 hour 30 minutes'],
		[120, { value: 2, unit: 'hours' }, '2 hours'],
		[1500, { value: 25, unit: 'hours' }, '1 day 1 hour'],
		[4320, { value: 3, unit: 'days' }, '3 days']
	])('%i minutes', (minutes, span, text) => {
		expect(splitMinutes(minutes)).toEqual(span);
		expect(spanMinutes(span)).toBe(minutes);
		expect(durationText(minutes)).toBe(text);
	});

	test('a number box part way through typing', () => {
		expect(spanMinutes({ value: '' as unknown as number, unit: 'days' })).toBe(0);
		expect(spanMinutes({ value: 1.5, unit: 'hours' })).toBe(90);
	});

	test('lead time', () => {
		expect(leadText(0)).toBe('At the planned start');
		expect(leadText(4320)).toBe('3 days ahead');
	});

	test('the end of a change, and the default start', () => {
		expect(endsAt('', 60)).toBeNull();
		expect(endsAt('2027-01-09T09:00', 90)).toBe(new Date('2027-01-09T10:30').toISOString());
		expect(nextHour(new Date('2027-01-09T09:59:30'))).toBe('2027-01-09T10:00');
	});
});

const form: TemplateForm = {
	name: 'Patching',
	title: 'Patch',
	risk: 'low',
	implementation: 'a',
	rollback: 'b',
	duration: { value: 1, unit: 'hours' }
};

test('only what changed is saved', () => {
	expect(templatePatch(form, form)).toEqual({});
	// The same length in another unit isn't a change to the plan.
	expect(templatePatch(form, { ...form, duration: { value: 60, unit: 'minutes' } })).toEqual({});
	expect(templatePatch(form, { ...form, name: 'P', rollback: 'c' })).toEqual({
		name: 'P',
		rollback_md: 'c'
	});

	const schedule: ScheduleForm = {
		template_id: 't',
		rrule: 'FREQ=WEEKLY',
		timezone: 'Europe/London',
		starts_at: '2027-01-09T09:00',
		lead: { value: 3, unit: 'days' }
	};
	expect(schedulePatch(schedule, schedule)).toEqual({});
	expect(schedulePatch(schedule, { ...schedule, lead: { value: 1, unit: 'days' } })).toEqual({
		lead_minutes: 1440
	});
});

const approval = (name: string, decision: Approval['decision']): Approval => ({
	approver: { id: name, display_name: name },
	decision,
	comment: '',
	decided_at: null,
	eligible: true,
	self: false
});

test.each<[Partial<ChangeTemplate>, 'info' | 'warn', RegExp]>([
	[{ status: 'draft' }, 'info', /^Draft/],
	[{ status: 'draft', approvals: [approval('Dan', 'rejected')] }, 'warn', /Rejected by Dan/],
	[
		{ status: 'awaiting_approval', approvals: [approval('Dan', 'approved'), approval('Eve', 'pending')] },
		'info',
		/1 of 2/
	],
	[{ status: 'awaiting_approval', needs_approver: true }, 'warn', /Nobody has been asked/],
	[{ status: 'approved' }, 'info', /without further approval/]
])('template notice %#', (t, tone, text) => {
	const notice = templateNotice({ approvals: [], needs_approver: false, ...t } as ChangeTemplate);
	expect(notice?.tone).toBe(tone);
	expect(notice?.text).toMatch(text);
});

const event = (
	type: ChangeEvent['type'],
	after: Record<string, unknown> = {},
	before: Record<string, unknown> = {}
): ChangeEvent => ({ id: '1', type, actor: { id: 'a', display_name: 'A' }, before, after, created_at: '' });

test.each<[ChangeEvent, string]>([
	[event('created', { name: 'x' }), 'wrote this template'],
	[event('submitted'), 'asked for it to be approved'],
	[event('withdrawn'), 'took it back to draft'],
	[event('approved', { status: 'approved' }), 'approved it, which made it usable'],
	[event('approved', { self_approval: true }), 'approved it (their own submission)'],
	[event('rejected'), 'rejected it, which sent it back to draft'],
	[
		event('updated', { risk: 'high', duration_minutes: 60, status: 'draft' }, { risk: 'low' }),
		'changed the risk from Low to High, duration, which sent it back to draft'
	],
	[event('updated', { name: 'new' }), 'changed the name']
])('template history %#', (e, text) => {
	expect(templateEventText(e)).toBe(text);
});
