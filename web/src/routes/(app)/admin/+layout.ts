// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { error } from '@sveltejs/kit';
import { session } from '#lib/session.svelte.ts';
import type { LayoutLoad } from './$types';

// Administration is for system admins. The server checks every request
// anyway; this only spares others a page of 403s.
export const load: LayoutLoad = async ({ parent }) => {
	await parent();
	if (!session.current?.global_permissions.includes('system.admin')) {
		error(403, 'Only system admins can open administration.');
	}
};
