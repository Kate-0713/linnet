// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import { formatMins, splitMins, toMins } from './sla.ts';

describe('sla targets', () => {
	it.each([
		[30, '30m'],
		[60, '1h'],
		[90, '1h 30m'],
		[2400, '40h']
	])('%d → %s', (m, s) => expect(formatMins(m)).toBe(s));

	it('reads hour and minute fields', () => {
		expect(toMins('', '')).toBeNull();
		expect(toMins('4', '')).toBe(240);
		expect(toMins('', '45')).toBe(45);
		expect(toMins('1', '30')).toBe(90);
		expect(toMins('0', '0')).toBeNaN();
		expect(toMins('1.5', '')).toBeNaN();
		expect(toMins('x', '')).toBeNaN();
	});

	it('splits targets for editing', () => {
		expect(splitMins(null)).toEqual({ hours: '', minutes: '' });
		expect(splitMins(90)).toEqual({ hours: '1', minutes: '30' });
		expect(splitMins(240)).toEqual({ hours: '4', minutes: '' });
	});
});
