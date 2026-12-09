// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import { providerPresets, type Provider } from '#lib/admin.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ url, depends }) => {
	depends('linnet:providers');
	const { items } = await api<{ items: Provider[] }>('GET', '/auth-providers');
	const providers = items.slice().sort((a, b) => a.position - b.position || a.name.localeCompare(b.name));
	const newPreset = url.searchParams.get('new');
	const preset = newPreset === null ? null : (providerPresets.find((p) => p.preset === newPreset) ?? null);
	const id = url.searchParams.get('p');
	const selected = preset ? null : (providers.find((p) => p.id === id) ?? providers[0] ?? null);
	return { providers, selected, preset };
};
