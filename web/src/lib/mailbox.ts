// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Email to tickets (ADR 25): /api/v1/departments/{dept}/mailbox.

export type MailboxSecurity = 'tls' | 'starttls';

export type Mailbox = {
	/** false: no mailbox yet; the rest are defaults. */
	configured: boolean;
	address: string;
	host: string;
	port: number;
	security: MailboxSecurity;
	username: string;
	folder: string;
	active: boolean;
	create_requesters: boolean;
	require_auth: boolean;
	authserv_id: string;
	last_polled_at: string | null;
	last_error: string;
};

export type InboundMessage = {
	id: string;
	from: string;
	subject: string;
	outcome: 'created' | 'replied' | 'ignored' | 'rejected';
	reason: string;
	ticket_key: string;
	received_at: string;
};

export const mailboxSecurityLabels: Record<MailboxSecurity, string> = {
	tls: 'TLS (usually port 993)',
	starttls: 'STARTTLS (usually port 143)'
};

export const mailboxDefaultPort: Record<MailboxSecurity, number> = { tls: 993, starttls: 143 };

export const outcomeLabels: Record<InboundMessage['outcome'], string> = {
	created: 'New ticket',
	replied: 'Reply',
	ignored: 'Ignored',
	rejected: 'Rejected'
};

/** Whether the address requesters see in From differs from where replies
 * are read: then requesters' mail clients may show two addresses. */
export function fromDiffers(from: string, mailbox: string): boolean {
	return from !== '' && from.trim().toLowerCase() !== mailbox.trim().toLowerCase();
}
