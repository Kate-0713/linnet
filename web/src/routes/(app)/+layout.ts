// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { redirect } from '@sveltejs/kit';
import { api } from '#lib/api.ts';
import type { DepartmentBrief } from '#lib/departments.ts';
import { loginHref } from '#lib/returnTo.ts';
import { session } from '#lib/session.svelte.ts';
import type { LayoutLoad } from './$types';

export const ssr = false;

// Every signed-in page: no session goes to sign-in (and comes back after);
// a session that must enrol in MFA can only reach the security page.
export const load: LayoutLoad = async ({ url }) => {
	const s = session.current ?? (await session.load());
	if (!s) {
		redirect(307, loginHref(url.pathname + url.search));
	}
	if (s.mfa_enrolment_required) {
		if (url.pathname !== '/account/security') {
			redirect(307, '/account/security');
		}
		// Until enrolment, the server only answers /auth/* for this session.
		return { departments: [] as DepartmentBrief[] };
	}
	const { items } = await api<{ items: DepartmentBrief[] }>('GET', '/departments');
	return { departments: items };
};
