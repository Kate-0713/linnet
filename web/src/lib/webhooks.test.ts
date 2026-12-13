// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import { deliveryState, displayURL, isInternalOnly, type Delivery } from './webhooks.ts';

describe('displayURL', () => {
	it.each([
		['https://hooks.example.com/in?token=abc', 'https://hooks.example.com/in?…'],
		['https://hooks.example.com/in', 'https://hooks.example.com/in'],
		['http://10.0.0.5:8080/x', 'http://10.0.0.5:8080/x'],
		['not a url', 'not a url']
	])('%s → %s', (raw, want) => expect(displayURL(raw)).toBe(want));
});

describe('deliveryState', () => {
	const d = (state: Delivery['state'], attempts: number) => ({ state, attempts }) as Delivery;
	it.each([
		[d('delivered', 1), 'Delivered'],
		[d('failed', 3), 'Failed'],
		[d('pending', 0), 'Queued'],
		[d('pending', 2), 'Retrying (attempt 3 next)']
	])('%o → %s', (x, want) => expect(deliveryState(x)).toBe(want));
});

it('marks SLA events internal-only', () => {
	expect(isInternalOnly('sla.breached')).toBe(true);
	expect(isInternalOnly('change_template.approved')).toBe(true);
	expect(isInternalOnly('ticket.created')).toBe(false);
});
