// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { ApiToken } from '#lib/tokens.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('linnet:tokens');
	const r = await api<{ items: ApiToken[]; scopes: string[] }>('GET', '/tokens');
	return { tokens: r.items, scopes: r.scopes };
};
