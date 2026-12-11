// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import {
	closureDate,
	dayProblem,
	describeDay,
	officeHours,
	splitClosureDate,
	weeklyHours
} from './calendars.ts';

describe('calendars', () => {
	it('checks a day as the server does', () => {
		expect(dayProblem([['09:00', '17:30']])).toBeNull();
		expect(dayProblem([['00:00', '24:00']])).toBeNull();
		expect(dayProblem([['09:00', '09:00']])).toMatch(/end after/);
		expect(
			dayProblem([
				['09:00', '12:00'],
				['11:00', '17:00']
			])
		).toMatch(/overlapping/);
		expect(
			dayProblem([
				['09:00', '12:00'],
				['12:00', '17:00']
			])
		).toMatch(/overlapping/);
		expect(dayProblem([['9:00', '17:00']])).toMatch(/between/);
		expect(dayProblem([['09:00', '24:30']])).toMatch(/between/);
	});
	it('describes hours', () => {
		expect(describeDay([])).toBe('Closed');
		expect(
			describeDay([
				['09:00', '12:30'],
				['13:30', '17:30']
			])
		).toBe('09:00–12:30, 13:30–17:30');
		expect(weeklyHours(officeHours())).toBe(42.5);
	});
	it('round-trips closure dates', () => {
		expect(closureDate('2026-12-24', true)).toBe('--12-24');
		expect(closureDate('2026-06-12', false)).toBe('2026-06-12');
		expect(splitClosureDate('2026-06-12')).toEqual({ isoDate: '2026-06-12', yearly: false });
		expect(splitClosureDate('--12-24').yearly).toBe(true);
		expect(splitClosureDate('--12-24').isoDate.slice(4)).toBe('-12-24');
	});
});
