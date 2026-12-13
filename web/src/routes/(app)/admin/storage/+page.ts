// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { StorageSettings } from '#lib/storage.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('linnet:storage');
	return { settings: await api<StorageSettings>('GET', '/settings/storage') };
};
