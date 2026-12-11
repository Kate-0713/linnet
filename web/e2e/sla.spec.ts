// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// SLA policies: a department admin sets them up in order; a ticket gets
// the first that matches, and a new one when triage changes it. Requesters
// never see policies.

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
	pageErrors.push([who, watchErrors(page)]);
	return page;
}

test.beforeAll(async ({ browser }) => {
	admin = await open(browser, adminState, 'admin');
	rory = await open(browser, requesterState, 'rory');
	tess = await open(browser, techState, 'tess');
});
test.afterAll(async () => {
	for (const p of [admin, rory, tess]) await p.context().close();
});

async function newPolicy(name: string, set: (p: Page) => Promise<void>) {
	await admin.getByRole('button', { name: 'New policy' }).click();
	await admin.getByLabel('Name', { exact: true }).fill(name);
	await set(admin);
	await admin.getByRole('button', { name: 'Create policy' }).click();
	await expect(admin.getByRole('link', { name })).toBeVisible();
}

test('a department admin sets up policies in order', async () => {
	await admin.goto('/it/settings/sla');
	await newPolicy('Default', async (p) => {
		await p.getByLabel('Resolution hours').fill('40');
	});
	await newPolicy('Critical', async (p) => {
		await p.getByRole('group', { name: 'Priority' }).getByRole('checkbox', { name: 'Critical' }).check();
		await p.getByLabel('Response minutes').fill('30');
		await p.getByLabel('Resolution hours').fill('4');
	});
	const list = admin.locator('ol.policies');
	await expect(list.locator('li').first()).toContainText('Default');
	await expect(list).toContainText('Respond within 30m, resolve within 4h');
	await expect(list).toContainText('Priority: Critical');

	// Critical must come first, or Default (any ticket) always wins.
	await admin.getByRole('button', { name: 'Move Critical up' }).click();
	await expect(list.locator('li').first()).toContainText('Critical');
});

test('a ticket gets the first match, and a new one when triage changes it', async () => {
	await rory.goto('/it/tickets/new');
	await rory.getByLabel('Title').fill('Payroll server unreachable');
	await rory.getByRole('button', { name: 'Create ticket' }).click();
	await expect(rory).toHaveURL(/\/it\/tickets\/IT-\d+$/);
	key = new URL(rory.url()).pathname.split('/').pop()!;

	await tess.goto(`/it/tickets/${key}`);
	const details = tess.getByRole('complementary', { name: 'Details' });
	await expect(details).toContainText('SLA policy');
	await expect(details).toContainText('Default');
	await tess.getByLabel('Priority').selectOption('critical');
	await expect(details).toContainText('Critical', { timeout: 10_000 });
	await expect(tess.locator('main')).toContainText('The SLA policy is now Critical');

	// Its clocks: response due within 30 minutes, until someone replies.
	await expect(details).toContainText('First response');
	await expect(details.locator('dd.sla').first()).toContainText('Due');
	await tess.locator('textarea').last().fill('Looking into it now.');
	await tess.getByRole('button', { name: 'Send reply' }).click();
	await expect(details.locator('dd.sla').first()).toContainText('Met');
	await expect(details).toContainText('Resolution');
});

test('the requester never sees policies', async () => {
	await rory.goto(`/it/tickets/${key}`);
	await expect(rory.locator('main')).toContainText('Payroll server unreachable');
	await expect(rory.getByRole('complementary', { name: 'Details' })).not.toContainText('SLA policy');
	await expect(rory.getByRole('complementary', { name: 'Details' })).not.toContainText('First response');
	await expect(rory.locator('main')).not.toContainText('The SLA policy is now');
});

test('no page errors along the way', async () => {
	const errors = pageErrors.flatMap(([who, list]) => list.map((e) => `${who}: ${e}`));
	expect(errors).toEqual([]);
});
