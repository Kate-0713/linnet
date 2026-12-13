// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import { describeMove, moveProgress, type StorageMove } from './storage.ts';

const base: StorageMove = {
	state: 'idle',
	to: '',
	done: 0,
	total: 0,
	missing: 0,
	error: '',
	started_at: null,
	finished_at: null
};

describe('describeMove', () => {
	it.each<[Partial<StorageMove>, string]>([
		[{}, ''],
		[{ state: 'moving', to: 's3', done: 3, total: 10 }, 'Copying to the S3 bucket: 3 of 10 files.'],
		[{ state: 'moving', to: 's3', done: 0, total: 1 }, 'Copying to the S3 bucket: 0 of 1 file.'],
		[{ state: 'done', to: 'fs', done: 1, total: 1 }, 'Moved 1 file to this server.'],
		[
			{ state: 'done', to: 's3', done: 5, total: 5, missing: 2 },
			'Moved 5 files to the S3 bucket. 2 files were already missing.'
		],
		[
			{ state: 'failed', to: 's3', done: 2, total: 9, error: 'stopped' },
			'The move to the S3 bucket was stopped after 2 of 9 files. Attachments stayed where they were.'
		],
		[
			{ state: 'failed', to: 's3', done: 0, total: 9, error: 'Access Denied.' },
			'The move to the S3 bucket failed after 0 of 9 files: Access Denied. Attachments stayed where they were.'
		]
	])('%o', (m, want) => {
		expect(describeMove({ ...base, ...m })).toBe(want);
	});
});

describe('moveProgress', () => {
	it.each([
		[0, 0, 1],
		[0, 4, 0],
		[1, 4, 0.25],
		[5, 4, 1]
	])('%i of %i', (done, total, want) => {
		expect(moveProgress({ done, total })).toBe(want);
	});
});
