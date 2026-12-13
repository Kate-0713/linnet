// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { BackupRun, BackupSettings } from '#lib/backups.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('linnet:backups');
	const [settings, runs, general] = await Promise.all([
		api<BackupSettings>('GET', '/settings/backups'),
		api<{ items: BackupRun[] }>('GET', '/backups/runs'),
		api<{ timezone: string }>('GET', '/settings')
	]);
	return { settings, runs: runs.items, timezone: general.timezone };
};
