// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe as group, expect, it } from 'vitest';
import { defaultPicker, describe, fromRule, toRule, type Picker } from './recurrence.ts';

const p = (over: Partial<Picker>): Picker => ({ ...defaultPicker(), ...over });

group('toRule and fromRule', () => {
	it.each([
		[p({}), 'FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR'],
		[p({ freq: 'DAILY' }), 'FREQ=DAILY'],
		[p({ freq: 'DAILY', interval: 3 }), 'FREQ=DAILY;INTERVAL=3'],
		[p({ days: ['FR', 'MO'] }), 'FREQ=WEEKLY;BYDAY=MO,FR'], // in week order
		[p({ days: [] }), 'FREQ=WEEKLY'],
		[p({ freq: 'MONTHLY', monthly: { kind: 'day', day: 15 } }), 'FREQ=MONTHLY;BYMONTHDAY=15'],
		[
			p({ freq: 'MONTHLY', interval: 3, monthly: { kind: 'nth', n: 2, weekday: 'TU' } }),
			'FREQ=MONTHLY;INTERVAL=3;BYDAY=2TU'
		],
		[p({ freq: 'MONTHLY', monthly: { kind: 'nth', n: -1, weekday: 'FR' } }), 'FREQ=MONTHLY;BYDAY=-1FR'],
		[p({ freq: 'YEARLY' }), 'FREQ=YEARLY']
	])('%# → %s and back', (picker, rule) => {
		expect(toRule(picker)).toBe(rule);
		expect(toRule(fromRule(rule)!)).toBe(rule);
	});

	it.each([
		'',
		'FREQ=HOURLY',
		'FREQ=WEEKLY;BYHOUR=9',
		'FREQ=WEEKLY;BYDAY=1MO',
		'FREQ=MONTHLY',
		'FREQ=MONTHLY;BYDAY=5MO',
		'FREQ=MONTHLY;BYMONTHDAY=-1',
		'FREQ=MONTHLY;BYMONTHDAY=1;BYDAY=MO',
		'FREQ=DAILY;INTERVAL=0',
		'FREQ=DAILY;COUNT=5',
		'FREQ=DAILY;FREQ',
		'FREQ=DAILY;X=1=2'
	])('custom: %j', (rule) => expect(fromRule(rule)).toBeNull());

	it('accepts the RRULE: prefix and lower case', () => {
		expect(toRule(fromRule('rrule:freq=weekly;byday=mo')!)).toBe('FREQ=WEEKLY;BYDAY=MO');
	});
});

group('describe', () => {
	it.each([
		['FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR', '08:00', 'Every weekday at 08:00'],
		[
			'FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,TU,WE,TH,FR',
			'08:00',
			'Every 2 weeks on Monday, Tuesday, Wednesday, Thursday and Friday at 08:00'
		],
		['FREQ=WEEKLY;BYDAY=MO,FR', '', 'Every week on Monday and Friday'],
		['FREQ=DAILY', '06:30', 'Every day at 06:30'],
		['FREQ=MONTHLY;BYMONTHDAY=1', '10:00', 'Every month on the 1st at 10:00'],
		['FREQ=MONTHLY;BYMONTHDAY=22', '10:00', 'Every month on the 22nd at 10:00'],
		['FREQ=MONTHLY;BYMONTHDAY=13', '10:00', 'Every month on the 13th at 10:00'],
		['FREQ=MONTHLY;INTERVAL=3;BYDAY=2TU', '09:00', 'Every 3 months on the second Tuesday at 09:00'],
		['FREQ=MONTHLY;BYDAY=-1FR', '17:00', 'Every month on the last Friday at 17:00'],
		['FREQ=YEARLY', '09:00', 'Every year on the start date at 09:00']
	])('%s', (rule, time, want) => expect(describe(rule, time)).toBe(want));

	it('is null for custom rules', () => expect(describe('FREQ=HOURLY;INTERVAL=4', '08:00')).toBeNull());
});
