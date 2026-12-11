// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Tags: an admin sets them up, a technician tags a ticket and filters by
// tag, and the requester never sees them (tags are staff-only).

import { expect, test, type Browser, type Page } from '@playwright/test';
import { adminState, requesterState, techState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.describe.configure({ mode: 'serial' });

let admin: Page;
let rory: Page;
let tess: Page;
let key = '';
const pageErrors: [string, string[]][] = [];

async function open(browser: Browser, state: string, who: string) {
	const page = await (await browser.newContext({ storageState: state })).newPage();
	pageErrors.push([who, watchErrors(page, [/Failed to load resource: .* 422 /])]);
	return page;
}

async function search(page: Page, q: string) {
	await page.goto('/it/tickets');
	const box = page.getByLabel('Search tickets');
	await box.fill(q);
	await box.press('Enter');
	await page.waitForLoadState('networkidle');
	return page.locator('main');
}

test.beforeAll(async ({ browser }) => {
	admin = await open(browser, adminState, 'admin');
	rory = await open(browser, requesterState, 'rory');
	tess = await open(browser, techState, 'tess');
});
test.afterAll(async () => {
	for (const p of [admin, rory, tess]) await p.context().close();
});

test('a department admin sets up tags', async () => {
	await admin.goto('/it/settings/tags');
	for (const [name, colour] of [
		['VIP', 'Purple'],
		['On hold', 'Yellow']
	]) {
		await admin.getByPlaceholder('New tag').fill(name);
		await admin.getByLabel('Colour', { exact: true }).selectOption({ label: colour });
		await admin.getByRole('button', { name: 'Add' }).click();
		await expect(admin.getByLabel(`Name of ${name}`)).toBeVisible();
	}
	await expect(admin.getByLabel('Colour of VIP')).toHaveValue('purple');
});

test('a recurring template carries default tags', async () => {
	await admin.goto('/it/settings/recurring?tab=templates&t=new');
	await admin.getByLabel('Template name').fill('Patch Tuesday');
	await admin.getByLabel('Ticket title').fill('Apply this month’s patches');
	await admin.getByRole('group', { name: 'Default tags' }).getByRole('checkbox', { name: 'On hold' }).check();
	await admin.getByRole('button', { name: 'Create template' }).click();
	await admin.getByRole('link', { name: 'Patch Tuesday' }).click();
	const tags = admin.getByRole('group', { name: 'Default tags' });
	await expect(tags.getByRole('checkbox', { name: 'On hold' })).toBeChecked();
	await expect(tags.getByRole('checkbox', { name: 'VIP' })).not.toBeChecked();
});

test('a technician tags a ticket and finds it by tag', async () => {
	await rory.goto('/it/tickets/new');
	await rory.getByLabel('Title').fill('Laptop for the director');
	await rory.getByRole('button', { name: 'Create ticket' }).click();
	await expect(rory).toHaveURL(/\/it\/tickets\/IT-\d+$/);
	key = new URL(rory.url()).pathname.split('/').pop()!;

	await tess.goto(`/it/tickets/${key}`);
	await tess.getByRole('button', { name: 'Add tags' }).click();
	await tess.getByRole('menuitemcheckbox', { name: 'VIP' }).click();
	await tess.keyboard.press('Escape');
	const details = tess.getByRole('complementary', { name: 'Details' });
	await expect(details).toContainText('VIP');
	await expect(tess.locator('main')).toContainText('Tess Tech added the tag VIP');

	const found = await search(tess, 'tag:vip');
	await expect(found).toContainText(key);
	await expect(found.locator('tr', { hasText: key })).toContainText('VIP');
	await expect(await search(tess, 'tag:"on hold"')).not.toContainText(key);
});

test('staff can tag a ticket as they raise it; requesters get no tag picker', async () => {
	await tess.goto('/it/tickets/new');
	await tess.getByLabel('Title').fill('Walk-up: printer on floor 3');
	await tess.getByRole('group', { name: 'Tags' }).getByRole('checkbox', { name: 'On hold' }).check();
	await tess.getByRole('button', { name: 'Create ticket' }).click();
	await expect(tess).toHaveURL(/\/it\/tickets\/IT-\d+$/);
	await expect(tess.getByRole('complementary', { name: 'Details' })).toContainText('On hold');

	await rory.goto('/it/tickets/new');
	await expect(rory.getByLabel('Title')).toBeVisible();
	await expect(rory.getByRole('group', { name: 'Tags' })).toHaveCount(0);
	await expect(rory.locator('main')).not.toContainText('On hold');
});

test('the requester never sees tags', async () => {
	await rory.goto(`/it/tickets/${key}`);
	await expect(rory.locator('main')).toContainText('Laptop for the director');
	await expect(rory.locator('main')).not.toContainText('VIP');
	await expect(rory.getByRole('complementary', { name: 'Details' })).not.toContainText('Tags');

	await expect(await search(rory, 'laptop')).not.toContainText('VIP');
	const refused = await search(rory, 'tag:VIP');
	await expect(refused).toContainText(/only available to staff/i);
	await expect(refused).not.toContainText(key);

	await rory.goto('/it/settings/tags');
	await expect(rory.locator('main')).not.toContainText('VIP');
});

test('no page errors along the way', async () => {
	const errors = pageErrors.flatMap(([who, list]) => list.map((e) => `${who}: ${e}`));
	expect(errors.filter((e) => !/Failed to load resource: .* (403|404) /.test(e))).toEqual([]);
});
