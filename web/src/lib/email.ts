// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Email to requesters (ADR 19): /api/v1/settings/email and
// /api/v1/departments/{dept}/email.

export type Security = 'starttls' | 'tls' | 'none';

export type EmailSettings = {
	host: string;
	port: number;
	security: Security;
	username: string;
	has_password: boolean;
	from_name: string;
	from_address: string;
	configured: boolean;
};

export type DepartmentEmail = {
	enabled: boolean;
	from_name: string;
	from_address: string;
	configured: boolean;
	default_from_address: string;
};

export type EmailTestResult = { ok: boolean; to: string; error?: string; permanent?: boolean };

export const securityLabels: Record<Security, string> = {
	starttls: 'STARTTLS (usually port 587)',
	tls: 'TLS (usually port 465)',
	none: 'None (a relay on this network only)'
};

/** The usual port for a security mode. */
export const defaultPort: Record<Security, number> = { starttls: 587, tls: 465, none: 25 };
