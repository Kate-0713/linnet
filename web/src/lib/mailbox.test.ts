// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import { fromDiffers } from './mailbox.ts';

describe('fromDiffers', () => {
	it.each([
		['it@acme.test', 'it@acme.test', false],
		['IT@Acme.test ', 'it@acme.test', false],
		['help@acme.test', 'it@acme.test', true],
		['', 'it@acme.test', false]
	])('%s vs %s', (from, mailbox, want) => {
		expect(fromDiffers(from, mailbox)).toBe(want);
	});
});
