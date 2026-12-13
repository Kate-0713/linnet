// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Two people edit the same ticket: the second change, made on a stale
// page, is refused and the page reloads instead of overwriting.

import { expect, test, type Browser, type Page } from '@playwright/test';
import { adminState, techState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.describe.configure({ mode: 'serial' });

let tess: Page;
let admin: Page;
const pageErrors: [string, string[]][] = [];

async function open(browser: Browser, state: string, who: string) {
	const page = await (await browser.newContext({ storageState: state })).newPage();
	pageErrors.push([who, watchErrors(page, [/Failed to load resource: .* 412 /])]);
	return page;
}

test.beforeAll(async ({ browser }) => {
	tess = await open(browser, techState, 'tess');
	admin = await open(browser, adminState, 'admin');
});
test.afterAll(async () => {
	for (const p of [tess, admin]) await p.context().close();
});

test('a change made on a stale page is refused, not lost', async () => {
	await tess.goto('/it/tickets/new');
	await tess.getByLabel('Title').fill('Shared drive is slow');
	await tess.getByRole('button', { name: 'Create ticket' }).click();
	await expect(tess).toHaveURL(/\/it\/tickets\/IT-\d+$/);
	const path = new URL(tess.url()).pathname;
	await admin.goto(path);

	// Admin changes the priority first...
	await admin.getByLabel('Priority').selectOption('critical');
	await expect(admin.getByLabel('Priority')).toHaveValue('critical');

	// ...so Tess's page is stale: her change is refused and the page reloads.
	await tess.getByLabel('Priority').selectOption('low');
	await expect(tess.getByText('Someone else changed this ticket')).toBeVisible();
	await expect(tess.getByLabel('Priority')).toHaveValue('critical');

	// Now current, her next change goes through.
	await tess.getByLabel('Priority').selectOption('low');
	await expect(tess.getByLabel('Priority')).toHaveValue('low');
	await expect(tess.getByText('Someone else changed this ticket')).toHaveCount(0);
});

test('no unexpected console errors', () => {
	for (const [who, errs] of pageErrors) expect(errs, who).toEqual([]);
});
