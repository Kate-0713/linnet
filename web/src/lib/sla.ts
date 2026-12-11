// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// SLA policies, mirroring /api/v1/departments/{dept}/sla-policies.

import type { Priority } from './tickets.ts';

export type Policy = {
	id: string;
	name: string;
	position: number;
	active: boolean;
	priorities: Priority[];
	category_ids: string[];
	tag_ids: string[];
	response_mins: number | null;
	resolve_mins: number | null;
	calendar_id: string | null;
	calendar_name?: string;
};

/** Business time, e.g. 90 → "1h 30m", 2400 → "40h". */
export function formatMins(m: number): string {
	const h = Math.floor(m / 60);
	const r = m % 60;
	if (!h) return `${r}m`;
	return r ? `${h}h ${r}m` : `${h}h`;
}

/** Minutes from hour and minute fields; null if both are empty, NaN if invalid. */
export function toMins(hours: string, minutes: string): number | null {
	const h = hours.trim();
	const m = minutes.trim();
	if (!h && !m) return null;
	if ((h && !/^\d+$/.test(h)) || (m && !/^\d+$/.test(m))) return NaN;
	const total = Number(h || 0) * 60 + Number(m || 0);
	return total > 0 ? total : NaN;
}

/** Hour and minute fields for a target. */
export function splitMins(m: number | null): { hours: string; minutes: string } {
	if (m === null) return { hours: '', minutes: '' };
	return { hours: String(Math.floor(m / 60)), minutes: m % 60 ? String(m % 60) : '' };
}
