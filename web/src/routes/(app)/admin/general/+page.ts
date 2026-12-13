// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { EmailSettings } from '#lib/email.ts';
import type { ReleaseStatus } from '#lib/release.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async () => {
	const [settings, pd, email, metrics, release] = await Promise.all([
		api<{ timezone: string; updated_at: string }>('GET', '/settings'),
		api<{ private_destinations: string[] }>('GET', '/settings/private-destinations'),
		api<EmailSettings>('GET', '/settings/email'),
		api<{ enabled: boolean }>('GET', '/settings/metrics'),
		api<ReleaseStatus>('GET', '/system/release')
	]);
	return {
		settings,
		privateDestinations: pd.private_destinations,
		email,
		metricsEnabled: metrics.enabled,
		release
	};
};
