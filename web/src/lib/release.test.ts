// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import { showBanner, updating, type ReleaseStatus } from './release.ts';

const s = (over: Partial<ReleaseStatus>): ReleaseStatus => ({
	current: 'v1.0.0',
	release_build: true,
	latest: 'v1.1.0',
	latest_url: '',
	published_at: null,
	update_available: true,
	check_enabled: true,
	checked_at: null,
	error: '',
	can_update: false,
	update_blocker: '',
	update_phase: 'idle',
	update_to: '',
	update_error: '',
	...over
});

describe('showBanner', () => {
	it('shows a newer release until it is dismissed', () => {
		expect(showBanner(s({}), '')).toBe(true);
		expect(showBanner(s({}), 'v1.1.0')).toBe(false);
		expect(showBanner(s({ latest: 'v1.2.0' }), 'v1.1.0')).toBe(true);
	});
	it('hides when up to date, checking is off, or unknown', () => {
		expect(showBanner(s({ update_available: false }), '')).toBe(false);
		expect(showBanner(s({ check_enabled: false }), '')).toBe(false);
		expect(showBanner(null, '')).toBe(false);
	});
});

describe('updating', () => {
	it('is true between starting and the restart', () => {
		expect(updating(s({ update_phase: 'downloading' }))).toBe(true);
		expect(updating(s({ update_phase: 'restarting' }))).toBe(true);
		expect(updating(s({ update_phase: 'failed' }))).toBe(false);
		expect(updating(s({}))).toBe(false);
	});
});
