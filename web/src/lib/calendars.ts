// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Business calendars, mirroring /api/v1/calendars.

/** [from, to] as "HH:MM"; "24:00" ends a day. */
export type Stretch = [string, string];
/** Seven days, Sunday first (as the API sends them). */
export type Hours = Stretch[][];
export type Closure = { date: string; name: string }; // 2026-06-12, or --12-24 every year
export type Holiday = { date: string; name: string };

export type BusinessCalendar = {
	id: string;
	name: string;
	timezone: string;
	hours: Hours;
	regions: string[];
	closures: Closure[];
	departments: number;
	upcoming: Holiday[];
};

export type Region = { id: string; name: string; holidays: Holiday[] };

/** Day indexes in display order: Monday first. */
export const dayOrder = [1, 2, 3, 4, 5, 6, 0] as const;
export const dayNames = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];

export function emptyHours(): Hours {
	return [[], [], [], [], [], [], []];
}

/** Monday to Friday, 09:00 to 17:30. */
export function officeHours(): Hours {
	const h = emptyHours();
	for (const d of [1, 2, 3, 4, 5]) h[d] = [['09:00', '17:30']];
	return h;
}

function minutes(t: string): number | null {
	if (t === '24:00') return 24 * 60;
	const m = /^([01]\d|2[0-3]):([0-5]\d)$/.exec(t);
	return m ? Number(m[1]) * 60 + Number(m[2]) : null;
}

/** What's wrong with one day's hours, or null. Mirrors the server. */
export function dayProblem(day: Stretch[]): string | null {
	let prev = -1;
	for (const [a, b] of day) {
		const from = minutes(a);
		const to = minutes(b);
		if (from === null || to === null) return 'Times must be between 00:00 and 24:00.';
		if (from >= to) return 'Each stretch must end after it starts.';
		if (from <= prev) return 'Stretches must be in order without overlapping.';
		prev = to;
	}
	return null;
}

/** "09:00–12:30, 13:30–17:30", or "Closed". */
export function describeDay(day: Stretch[]): string {
	return day.length ? day.map(([a, b]) => `${a}–${b}`).join(', ') : 'Closed';
}

/** Total business hours in the week, e.g. 37.5. */
export function weeklyHours(h: Hours): number {
	let total = 0;
	for (const day of h) for (const [a, b] of day) total += (minutes(b) ?? 0) - (minutes(a) ?? 0);
	return total / 60;
}

/** A closure's date as the API wants it, from a date input and a yearly flag. */
export function closureDate(isoDate: string, yearly: boolean): string {
	return yearly ? `--${isoDate.slice(5)}` : isoDate;
}

/** The parts of a stored closure date, for the editor. */
export function splitClosureDate(date: string): { isoDate: string; yearly: boolean } {
	if (date.startsWith('--')) return { isoDate: `${new Date().getFullYear()}${date.slice(1)}`, yearly: true };
	return { isoDate: date, yearly: false };
}
