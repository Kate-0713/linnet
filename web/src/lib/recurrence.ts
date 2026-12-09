// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// The schedule editor's picker, as an RRULE and back. The server parses
// and runs the rule (internal/recurring); this only covers the shapes the
// picker can make. Anything else is shown and edited as a custom rule.
// The time of day isn't part of the rule: it comes from starts_at.

export type Freq = 'DAILY' | 'WEEKLY' | 'MONTHLY' | 'YEARLY';
export const weekdays = ['MO', 'TU', 'WE', 'TH', 'FR', 'SA', 'SU'] as const;
export type Weekday = (typeof weekdays)[number];

export const weekdayNames: Record<Weekday, string> = {
	MO: 'Monday',
	TU: 'Tuesday',
	WE: 'Wednesday',
	TH: 'Thursday',
	FR: 'Friday',
	SA: 'Saturday',
	SU: 'Sunday'
};

export type Picker = {
	freq: Freq;
	interval: number;
	/** WEEKLY: the days; empty means the start date's weekday. */
	days: Weekday[];
	/** MONTHLY: a day of the month, or the nth weekday ("second Tuesday"). */
	monthly: { kind: 'day'; day: number } | { kind: 'nth'; n: 1 | 2 | 3 | 4 | -1; weekday: Weekday };
};

export function defaultPicker(): Picker {
	return {
		freq: 'WEEKLY',
		interval: 1,
		days: ['MO', 'TU', 'WE', 'TH', 'FR'],
		monthly: { kind: 'day', day: 1 }
	};
}

/** The RRULE for a picker. */
export function toRule(p: Picker): string {
	const parts = [`FREQ=${p.freq}`];
	// Number inputs can be empty or fractional while someone types.
	const interval = Math.floor(Number(p.interval) || 1);
	if (interval > 1) parts.push(`INTERVAL=${interval}`);
	if (p.freq === 'WEEKLY' && p.days.length) {
		parts.push(`BYDAY=${weekdays.filter((d) => p.days.includes(d)).join(',')}`);
	}
	if (p.freq === 'MONTHLY') {
		const m = p.monthly;
		const day = Math.min(31, Math.max(1, Math.floor(Number(m.kind === 'day' ? m.day : 1) || 1)));
		parts.push(m.kind === 'day' ? `BYMONTHDAY=${day}` : `BYDAY=${m.n}${m.weekday}`);
	}
	return parts.join(';');
}

/** The picker for a rule, or null if the picker can't show it. */
export function fromRule(rule: string): Picker | null {
	const fields = new Map<string, string>();
	for (const part of rule.replace(/^RRULE:/i, '').split(';')) {
		if (!part) continue;
		const [k, v, ...rest] = part.split('=');
		if (!k || v === undefined || rest.length) return null;
		fields.set(k.toUpperCase(), v.toUpperCase());
	}
	const freq = fields.get('FREQ') as Freq | undefined;
	if (!freq || !['DAILY', 'WEEKLY', 'MONTHLY', 'YEARLY'].includes(freq)) return null;
	const p = defaultPicker();
	p.freq = freq;
	p.days = [];
	const interval = fields.get('INTERVAL');
	if (interval !== undefined) {
		if (!/^[1-9]\d{0,2}$/.test(interval)) return null;
		p.interval = Number(interval);
	}
	const known = new Set(['FREQ', 'INTERVAL']);
	const byday = fields.get('BYDAY');
	if (freq === 'WEEKLY' && byday !== undefined) {
		const days = byday.split(',');
		if (!days.every((d) => (weekdays as readonly string[]).includes(d))) return null;
		p.days = days as Weekday[];
		known.add('BYDAY');
	}
	if (freq === 'MONTHLY') {
		const md = fields.get('BYMONTHDAY');
		if (md !== undefined && byday === undefined) {
			if (!/^([1-9]|[12]\d|3[01])$/.test(md)) return null;
			p.monthly = { kind: 'day', day: Number(md) };
			known.add('BYMONTHDAY');
		} else if (byday !== undefined && md === undefined) {
			const m = /^(-1|[1-4])(MO|TU|WE|TH|FR|SA|SU)$/.exec(byday);
			if (!m) return null;
			p.monthly = { kind: 'nth', n: Number(m[1]) as 1 | 2 | 3 | 4 | -1, weekday: m[2] as Weekday };
			known.add('BYDAY');
		} else if (md !== undefined || byday !== undefined) return null;
		else return null; // the picker always says which day
	}
	for (const k of fields.keys()) if (!known.has(k)) return null;
	return p;
}

const ordinals: Record<string, string> = {
	'1': 'first',
	'2': 'second',
	'3': 'third',
	'4': 'fourth',
	'-1': 'last'
};

function nth(n: number): string {
	const s = ['th', 'st', 'nd', 'rd'];
	const v = n % 100;
	return `${n}${s[(v - 20) % 10] ?? s[v] ?? s[0]}`;
}

function list(items: string[]): string {
	return items.length <= 1 ? items.join('') : `${items.slice(0, -1).join(', ')} and ${items.at(-1)}`;
}

/** Plain English for a rule at a time of day ("08:00"), or null for a custom rule. */
export function describe(rule: string, time: string): string | null {
	const p = fromRule(rule);
	if (!p) return null;
	const at = time ? ` at ${time}` : '';
	const every = (one: string, many: string) =>
		p.interval === 1 ? `Every ${one}` : `Every ${p.interval} ${many}`;
	switch (p.freq) {
		case 'DAILY':
			return every('day', 'days') + at;
		case 'WEEKLY': {
			const days = weekdays.filter((d) => p.days.includes(d));
			if (p.interval === 1 && days.join() === 'MO,TU,WE,TH,FR') return `Every weekday${at}`;
			const on = days.length ? ` on ${list(days.map((d) => weekdayNames[d]))}` : '';
			return every('week', 'weeks') + on + at;
		}
		case 'MONTHLY': {
			const m = p.monthly;
			const on =
				m.kind === 'day' ? `the ${nth(m.day)}` : `the ${ordinals[String(m.n)]} ${weekdayNames[m.weekday]}`;
			return (p.interval === 1 ? `Every month on ${on}` : `Every ${p.interval} months on ${on}`) + at;
		}
		case 'YEARLY':
			return every('year', 'years') + ' on the start date' + at;
	}
}

/** A run time in the schedule's own time zone ("Thu 10 Dec, 08:00"). */
export function runTime(iso: string, timeZone: string): string {
	try {
		return new Intl.DateTimeFormat(undefined, {
			weekday: 'short',
			day: 'numeric',
			month: 'short',
			year: new Date(iso).getFullYear() === new Date().getFullYear() ? undefined : 'numeric',
			hour: '2-digit',
			minute: '2-digit',
			timeZone
		}).format(new Date(iso));
	} catch {
		return new Date(iso).toLocaleString();
	}
}
