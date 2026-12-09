// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async () => ({
	settings: await api<{ timezone: string; updated_at: string }>('GET', '/settings')
});
