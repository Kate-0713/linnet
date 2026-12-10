// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// A ticket's life between a requester (Rory) and a technician (Tess), with
// the spec's hard rule checked along the way: internal notes, and files on
// them, never reach a requester, whether by page, search or direct URL.

import { expect, test, type Browser, type Page } from '@playwright/test';
import { requesterState, techState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.describe.configure({ mode: 'serial' });

let rory: Page;
let tess: Page;
let key = '';
let noteFile = '';
let roryFile = '';
const pageErrors: [string, string[]][] = [];

const file = (name: string, text: string) => ({ name, mimeType: 'text/plain', buffer: Buffer.from(text) });

async function open(browser: Browser, state: string, who: string) {
	const page = await (await browser.newContext({ storageState: state })).newPage();
	pageErrors.push([who, watchErrors(page)]);
	return page;
}

async function search(page: Page, q: string) {
	await page.goto('/it/tickets');
	const box = page.getByLabel('Search tickets');
	await box.fill(q);
	await box.press('Enter');
	await page.waitForLoadState('networkidle');
	return page.locator('body');
}

test.beforeAll(async ({ browser }) => {
	rory = await open(browser, requesterState, 'rory');
	tess = await open(browser, techState, 'tess');
});
test.afterAll(async () => {
	await rory.context().close();
	await tess.context().close();
});

test('the requester raises a ticket and replies with a file', async () => {
	await rory.goto('/it/tickets/new');
	await rory.getByLabel('Title').fill('Printer jammed on floor 2');
	await rory.locator('#description').fill('The office printers keep jamming');
	await rory.getByRole('button', { name: 'Create ticket' }).click();
	await expect(rory).toHaveURL(/\/it\/tickets\/IT-\d+$/);
	key = new URL(rory.url()).pathname.split('/').pop()!;
	await expect(rory.locator('body')).toContainText('Printer jammed on floor 2');

	await rory.locator('textarea').last().fill('Photo of the error attached');
	await rory.locator('input[type=file]').setInputFiles(file('printer.txt', 'error 0x42'));
	await rory.getByRole('button', { name: 'Send reply' }).click();
	const link = rory.locator('ul.files a', { hasText: 'printer.txt' }).first();
	await expect(link).toBeVisible();
	roryFile = (await link.getAttribute('href'))!;
});

test('the technician takes it, writes an internal note with a file, and replies', async () => {
	await tess.goto(`/it/tickets/${key}`);
	await tess.getByRole('button', { name: 'Assign to me' }).click();
	await expect(tess.getByLabel('Assignee')).not.toHaveValue('');

	await tess.getByRole('tab', { name: 'Internal note' }).click();
	await tess.locator('textarea').last().fill('Firmware on the gateway needs an update');
	await tess.locator('input[type=file]').setInputFiles(file('note.txt', 'gateway admin notes'));
	await tess.getByRole('button', { name: 'Add internal note' }).click();
	const link = tess.locator('ul.files a', { hasText: 'note.txt' }).first();
	await expect(link).toBeVisible();
	noteFile = (await link.getAttribute('href'))!;

	await tess.getByRole('tab', { name: 'Reply' }).click();
	await tess.locator('textarea').last().fill('Swapping the fuser today');
	const status = tess.locator('form select').last();
	const waiting = (await status.locator('option').allInnerTexts()).find((o) => /requester/i.test(o))!;
	await status.selectOption({ label: waiting });
	await tess.getByRole('button', { name: 'Send reply' }).click();
	await expect(tess.getByLabel('Status')).toHaveValue(/^waiting_requester/);
});

test('the requester sees the reply but never the note or its file', async () => {
	await rory.goto(`/it/tickets/${key}`);
	const main = rory.locator('body');
	await expect(main).toContainText('Swapping the fuser today');
	await expect(main).not.toContainText('Firmware');
	await expect(main).not.toContainText('note.txt');

	// Not by API either: the ticket's messages, its history, and the file by
	// its URL. (The same calls as the technician show they're the right ones.)
	const { items } = await (await rory.request.get('/api/v1/departments')).json();
	const base = `/api/v1/departments/${items.find((d: { slug: string }) => d.slug === 'it').id}/tickets/${key.replace('IT-', '')}`;
	for (const path of [`${base}/messages`, `${base}/events`]) {
		const asRory = await rory.request.get(path);
		const asTess = await tess.request.get(path);
		expect(asRory.status(), path).toBe(200);
		expect(await asRory.text(), path).not.toContain('Firmware');
		expect(await asRory.text(), path).not.toContain('note.txt');
		expect(await asTess.text(), path).toContain(path.endsWith('messages') ? 'Firmware' : '');
	}
	expect(await (await rory.request.get(`${base}/messages`)).text()).toContain('Swapping the fuser today');

	// The history records that a note was added, not its text: the requester
	// mustn't learn even that much.
	type Event = { type: string; visibility: string };
	const visibilities = async (page: Page) =>
		((await (await page.request.get(`${base}/events`)).json()).items as Event[]).map((e) => e.visibility);
	expect(await visibilities(tess)).toContain('internal');
	expect(new Set(await visibilities(rory))).toEqual(new Set(['public']));
	expect((await rory.request.get(noteFile)).status()).toBe(404);
	expect((await rory.request.get(roryFile)).status()).toBe(200);
	expect((await tess.request.get(noteFile)).status()).toBe(200);
});

test("the requester's reply reopens a ticket waiting on them", async () => {
	await rory.locator('textarea').last().fill('Thanks, that worked');
	await rory.getByRole('button', { name: 'Send reply' }).click();
	await expect(rory.locator('body')).toContainText('Thanks, that worked');
	await tess.goto(`/it/tickets/${key}`);
	await expect(tess.getByLabel('Status')).toHaveValue('open');
});

test('search: typos, notes only for technicians, phrases and exclusions, errors', async () => {
	await expect(await search(tess, 'printr')).toContainText(key);
	await expect(await search(tess, 'firmware')).toContainText(key);
	await expect(await search(rory, 'firmware')).not.toContainText(key);
	await expect(await search(rory, 'fuser')).toContainText(key);
	await expect(await search(tess, '"printer jammed" -toner')).toContainText(key);
	// Exclusions apply per document: the ticket's own text, or one message.
	await expect(await search(tess, '"printer jammed" -office')).not.toContainText(key);
	const bad = await search(tess, 'status:bogus');
	await expect(bad).toContainText(/unknown|invalid|must be/i);
	await expect(bad).not.toContainText(key);
});

test('a saved view, and a missing ticket', async () => {
	await search(tess, 'is:open printer');
	await tess.getByRole('button', { name: 'Save view' }).click();
	const dialog = tess.getByRole('dialog');
	await dialog.locator('input').first().fill('Open printers');
	await dialog.getByRole('button', { name: /save/i }).last().click();
	await tess.goto('/it/tickets');
	await expect(tess.locator('body')).toContainText('Open printers');

	await tess.goto('/it/tickets/IT-999');
	await expect(tess.locator('body')).toContainText(/not found|doesn't exist|404/i);
});

test('no page errors along the way', async () => {
	// The browser logs the deliberate query error (422) and the missing
	// ticket (404) as failed requests; nothing else may appear.
	const errors = pageErrors.flatMap(([who, list]) => list.map((e) => `${who}: ${e}`));
	expect(errors.filter((e) => !/Failed to load resource: .* (404|422) /.test(e))).toEqual([]);
});
