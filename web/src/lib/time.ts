// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

const minute = 60_000;
const hour = 60 * minute;
const day = 24 * hour;

/** "just now", "12 min ago", "3 h ago", "Yesterday", "4 days ago", then a date. */
export function relative(iso: string, now = Date.now()): string {
	const t = new Date(iso).getTime();
	const d = now - t;
	if (d < minute) return 'just now';
	if (d < hour) return `${Math.floor(d / minute)} min ago`;
	if (d < day) return `${Math.floor(d / hour)} h ago`;
	if (d < 2 * day) return 'Yesterday';
	if (d < 7 * day) return `${Math.floor(d / day)} days ago`;
	return dateOnly(iso);
}

export function dateOnly(iso: string): string {
	return new Date(iso).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
}

export function dateTime(iso: string): string {
	return new Date(iso).toLocaleString(undefined, {
		weekday: 'short',
		day: 'numeric',
		month: 'short',
		hour: '2-digit',
		minute: '2-digit'
	});
}

/** A due date for a list: "Today", "Tomorrow", "Fri 11 Dec", or a full date further out. */
export function due(iso: string, now = new Date()): string {
	const d = new Date(iso);
	const startOf = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
	const days = Math.round((startOf(d) - startOf(now)) / day);
	if (days === 0) return 'Today';
	if (days === 1) return 'Tomorrow';
	if (days === -1) return 'Yesterday';
	if (days > 1 && days < 7)
		return d.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' });
	return dateOnly(iso);
}

/** Value for <input type="datetime-local"> in the viewer's time zone. */
export function toLocalInput(iso: string | null): string {
	if (!iso) return '';
	const d = new Date(iso);
	const pad = (n: number) => String(n).padStart(2, '0');
	return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** Back from <input type="datetime-local"> to an ISO instant. */
export function fromLocalInput(v: string): string | null {
	if (!v) return null;
	const d = new Date(v);
	return Number.isNaN(d.getTime()) ? null : d.toISOString();
}
