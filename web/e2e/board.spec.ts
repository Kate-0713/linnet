// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// The kanban board: a technician drags a card to another status, moves
// one with the keyboard menu, can't drop where the status rules say no,
// and a stale board is reloaded instead of overwriting. Requesters have
// no board.

import { expect, test, type Browser, type Page } from '@playwright/test';
import { adminState, caller, requesterState, techState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.describe.configure({ mode: 'serial' });

let tess: Page;
let rory: Page;
let admin: Page;
let itID = '';
let key = '';
const pageErrors: [string, string[]][] = [];

async function open(browser: Browser, state: string, who: string) {
	const page = await (await browser.newContext({ storageState: state })).newPage();
	pageErrors.push([who, watchErrors(page, [/Failed to load resource: .* 412 /])]);
	return page;
}

async function api(page: Page) {
	const session = await (await page.request.get('/api/v1/auth/session')).json();
	return caller(page.request, session.csrf_token);
}

const column = (page: Page, name: string) => page.getByRole('region', { name: new RegExp(`^${name}`) });
const card = (page: Page, k: string) => page.locator(`li[data-key="${k}"]`);

test.beforeAll(async ({ browser }) => {
	tess = await open(browser, techState, 'tess');
	rory = await open(browser, requesterState, 'rory');
	admin = await open(browser, adminState, 'admin');
	const call = await api(tess);
	itID = (await call('GET', '/departments')).items.find((d: { slug: string }) => d.slug === 'it').id;
	key = (await call('POST', `/departments/${itID}/tickets`, { title: 'Board card: VPN drops' })).key;
});
test.afterAll(async () => {
	for (const p of [tess, rory, admin]) await p.context().close();
});

test('a technician switches to the board and drags a card', async () => {
	await tess.goto('/it/tickets');
	await tess.getByRole('button', { name: 'Board' }).click();
	await expect(tess).toHaveURL(/layout=board/);
	await expect(card(tess, key)).toBeVisible();
	await expect(column(tess, 'New').locator(`li[data-key="${key}"]`)).toBeVisible();
	await expect(tess.getByText("the search's status filters don't apply")).toBeVisible(); // is:open
	// Every column fits a 1280-pixel window beside the views, so every
	// drop target is on screen.
	const last = await column(tess, 'Resolved').boundingBox();
	expect(last!.x + last!.width).toBeLessThanOrEqual(tess.viewportSize()!.width);

	await card(tess, key).dragTo(column(tess, 'Open'));
	await expect(column(tess, 'Open').locator(`li[data-key="${key}"]`)).toBeVisible();
	await tess.reload();
	await expect(column(tess, 'Open').locator(`li[data-key="${key}"]`)).toBeVisible();
});

test('a drop the status rules forbid does nothing', async () => {
	await card(tess, key).dragTo(column(tess, 'New')); // nothing goes back to New
	await tess.reload();
	await expect(column(tess, 'Open').locator(`li[data-key="${key}"]`)).toBeVisible();
});

test('the Move menu works without a mouse', async () => {
	await tess.getByRole('button', { name: `Move ${key}` }).click();
	await expect(tess.getByRole('menuitem', { name: 'New' })).toHaveCount(0);
	await tess.getByRole('menuitem', { name: 'Waiting on third party' }).click();
	await expect(column(tess, 'Waiting on third party').locator(`li[data-key="${key}"]`)).toBeVisible();
	await expect(tess.getByRole('status').filter({ hasText: 'moved to' })).toContainText(
		`${key} moved to Waiting on third party`
	);
});

test('a stale board is reloaded, not overwritten', async () => {
	// Someone else resolves it while Tess's board still shows the old state.
	const call = await api(admin);
	const n = Number(key.split('-')[1]);
	await call('PATCH', `/departments/${itID}/tickets/${n}`, { status: 'open' });
	await card(tess, key).dragTo(column(tess, 'Resolved'));
	await expect(tess.getByText(`${key} changed since the board loaded`)).toBeVisible();
	await expect(column(tess, 'Open').locator(`li[data-key="${key}"]`)).toBeVisible();
});

test('the board is remembered, and requesters have none', async () => {
	await tess.goto('/it/tickets');
	await expect(column(tess, 'Open')).toBeVisible();
	await tess.getByRole('button', { name: 'List' }).click();
	await expect(tess.getByRole('table')).toBeVisible();

	await rory.goto('/it/tickets?layout=board');
	await expect(rory.getByRole('button', { name: 'Board' })).toHaveCount(0);
	await expect(rory.getByRole('region', { name: /^New/ })).toHaveCount(0);
});

test('no unexpected console errors', () => {
	for (const [who, errs] of pageErrors) expect(errs, who).toEqual([]);
});
