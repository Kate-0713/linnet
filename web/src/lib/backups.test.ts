// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import { describeSchedule } from './backups.ts';

describe('describeSchedule', () => {
	it('describes', () => {
		expect(describeSchedule({ enabled: false, frequency: 'daily', weekday: 0, time_of_day: '02:15' })).toBe(
			'Off'
		);
		expect(describeSchedule({ enabled: true, frequency: 'daily', weekday: 0, time_of_day: '02:15' })).toBe(
			'Every day at 02:15'
		);
		expect(describeSchedule({ enabled: true, frequency: 'weekly', weekday: 6, time_of_day: '23:00' })).toBe(
			'Every Saturday at 23:00'
		);
	});
});
