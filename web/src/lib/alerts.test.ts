// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import { alertURL, setupHint } from './alerts.ts';

describe('alerts', () => {
	it('builds the URL', () => {
		expect(alertURL('https://help.example/', 'lna_x')).toBe('https://help.example/api/v1/alerts/lna_x');
	});
	it('gives Beszel a Shoutrrr URL', () => {
		const url = alertURL('https://help.example', 'lna_x');
		expect(setupHint('beszel', url)).toContain(
			'generic+https://help.example/api/v1/alerts/lna_x?template=json'
		);
		expect(setupHint('grafana', url)).toContain('Disable resolved message');
	});
});
