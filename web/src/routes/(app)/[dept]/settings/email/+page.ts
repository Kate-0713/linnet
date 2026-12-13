// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { api } from '#lib/api.ts';
import type { DepartmentEmail } from '#lib/email.ts';
import type { InboundMessage, Mailbox } from '#lib/mailbox.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ parent }) => {
	const { department } = await parent();
	const base = `/departments/${department.id}`;
	const [email, mailbox] = await Promise.all([
		api<DepartmentEmail>('GET', `${base}/email`),
		api<Mailbox>('GET', `${base}/mailbox`)
	]);
	const messages = mailbox.configured
		? (await api<{ items: InboundMessage[] }>('GET', `${base}/mailbox/messages`)).items
		: [];
	return { email, mailbox: mailbox.configured ? mailbox : null, messages };
};
