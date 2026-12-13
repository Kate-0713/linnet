// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Scheduled backups (ADR 30): /api/v1/settings/backups and /api/v1/backups.

export type BackupSettings = {
	enabled: boolean;
	frequency: 'daily' | 'weekly';
	weekday: number;
	time_of_day: string;
	keep: number;
	dir_enabled: boolean;
	dir: string;
	dir_encrypt: boolean;
	s3_enabled: boolean;
	s3_endpoint: string;
	s3_region: string;
	s3_bucket: string;
	s3_prefix: string;
	s3_access_key: string;
	s3_has_secret: boolean;
	updated_at: string;
};

export type BackupRun = {
	id: string;
	trigger: 'schedule' | 'manual';
	started_at: string;
	finished_at: string | null;
	ok: boolean;
	file: string;
	size: number;
	detail: string;
};

export const weekdays = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];

/** A one-line description of the schedule. */
export function describeSchedule(
	s: Pick<BackupSettings, 'enabled' | 'frequency' | 'weekday' | 'time_of_day'>
): string {
	if (!s.enabled) return 'Off';
	return s.frequency === 'weekly'
		? `Every ${weekdays[s.weekday] ?? 'week'} at ${s.time_of_day}`
		: `Every day at ${s.time_of_day}`;
}
