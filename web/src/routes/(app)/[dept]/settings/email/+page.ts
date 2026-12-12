// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { DepartmentEmail } from '#lib/email.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ parent }) => {
	const { department } = await parent();
	return { email: await api<DepartmentEmail>('GET', `/departments/${department.id}/email`) };
};
