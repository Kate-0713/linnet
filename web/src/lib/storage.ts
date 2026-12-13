// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Where attachments live (ADR 31): /api/v1/settings/storage.

export type StorageBackend = 'fs' | 's3';

export type StorageMove = {
	state: 'idle' | 'moving' | 'failed' | 'done';
	to: StorageBackend | '';
	done: number;
	total: number;
	missing: number;
	error: string;
	started_at: string | null;
	finished_at: string | null;
};

export type StorageSettings = {
	backend: StorageBackend;
	s3_endpoint: string;
	s3_region: string;
	s3_bucket: string;
	s3_prefix: string;
	s3_access_key: string;
	s3_has_secret: boolean;
	move: StorageMove;
};

export const backendName: Record<StorageBackend, string> = {
	fs: 'this server',
	s3: 'the S3 bucket'
};

/** A one-line description of the latest move, or '' if there's none. */
export function describeMove(m: StorageMove): string {
	if (m.state === 'idle' || !m.to) return '';
	const where = backendName[m.to];
	const missing = m.missing
		? ` ${m.missing} ${m.missing === 1 ? 'file was' : 'files were'} already missing.`
		: '';
	switch (m.state) {
		case 'moving':
			return `Copying to ${where}: ${m.done} of ${m.total} ${m.total === 1 ? 'file' : 'files'}.`;
		case 'done':
			return `Moved ${m.done} ${m.done === 1 ? 'file' : 'files'} to ${where}.${missing}`;
		case 'failed':
			return m.error === 'stopped'
				? `The move to ${where} was stopped after ${m.done} of ${m.total} files. Attachments stayed where they were.`
				: `The move to ${where} failed after ${m.done} of ${m.total} files: ${m.error.replace(/\.$/, '')}. Attachments stayed where they were.`;
	}
}

/** The share of a move done, 0–1. */
export function moveProgress(m: Pick<StorageMove, 'done' | 'total'>): number {
	return m.total > 0 ? Math.min(1, m.done / m.total) : 1;
}
