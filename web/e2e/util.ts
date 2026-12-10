// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import type { Page } from '@playwright/test';

/** Collects uncaught exceptions and console errors from the page. */
export function watchErrors(page: Page, ignore: RegExp[] = []): string[] {
	const errors: string[] = [];
	page.on('pageerror', (e) => errors.push(`pageerror: ${e.message}`));
	page.on('console', (m) => {
		if (m.type() === 'error' && !ignore.some((re) => re.test(m.text()))) errors.push(`console: ${m.text()}`);
	});
	return errors;
}
