// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Alerts: a department admin adds an Uptime Kuma source, sees its URL
// once, and the tool's down and up notifications open and resolve one
// ticket. Technicians can't manage alert sources.

import { expect, request, test, type Browser, type Page } from '@playwright/test';
import { adminState, techState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.describe.configure({ mode: 'serial' });

let admin: Page;
let tess: Page;
let url = '';
const pageErrors: [string, string[]][] = [];

async function open(browser: Browser, state: string, who: string) {
	const page = await (await browser.newContext({ storageState: state })).newPage();
	pageErrors.push([who, watchErrors(page, [/Failed to load resource: .* (403|422) /])]);
	return page;
}

test.beforeAll(async ({ browser }) => {
	admin = await open(browser, adminState, 'admin');
	tess = await open(browser, techState, 'tess');
});
test.afterAll(async () => {
	for (const p of [admin, tess]) await p.context().close();
});

const kuma = (status: number, msg: string) => ({
	heartbeat: { status, msg },
	monitor: { id: 42, name: 'Print server', hostname: '10.0.0.9' }
});

// A monitoring tool: no cookies, no CSRF token.
async function send(body: object) {
	const ctx = await request.newContext();
	const r = await ctx.post(url, { data: body });
	const out = { status: r.status(), body: await r.json() };
	await ctx.dispose();
	return out;
}

test('a department admin adds a source and sees its URL once', async () => {
	await admin.goto('/it/settings/alerts');
	await admin.getByRole('button', { name: 'Add' }).click();
	await admin.getByLabel('Name').fill('Uptime Kuma');
	await admin.getByLabel('Sent by').selectOption('uptime_kuma');
	const who = admin.getByLabel('Raise tickets for');
	const value = await who.locator('option', { hasText: '(rory)' }).getAttribute('value');
	await who.selectOption(value!);
	await admin.getByRole('button', { name: 'Create' }).click();
	const shown = admin.getByTestId('alert-url');
	await expect(shown).toContainText('/api/v1/alerts/lna_');
	url = (await shown.textContent())!.trim();
	await expect(admin.getByText('Preset - application/json')).toBeVisible();
	await admin.getByRole('button', { name: 'Done' }).click();
	await expect(admin.getByTestId('alert-url')).toHaveCount(0);
	await admin.reload();
	await expect(admin.getByText(/lna_/)).toHaveCount(0);
});

test('down opens a ticket, repeats count, up resolves it', async () => {
	let r = await send(kuma(0, 'connect ECONNREFUSED'));
	expect(r.status).toBe(200);
	expect(r.body.results[0].outcome).toBe('created');
	const key = r.body.results[0].ticket_key as string;
	r = await send(kuma(0, 'still refused'));
	expect(r.body.results[0].outcome).toBe('repeat');
	r = await send(kuma(1, '200 OK'));
	expect(r.body.results[0]).toMatchObject({ outcome: 'resolved', ticket_key: key });

	await tess.goto(`/it/tickets/${key}`);
	await expect(tess.getByRole('heading', { name: 'Print server is down' })).toBeVisible();
	await expect(tess.getByText('Linnet raised this ticket for an alert from Uptime Kuma')).toBeVisible();
	await expect(tess.getByText('The alert from Uptime Kuma recovered: 200 OK')).toBeVisible();
	await expect(tess.getByText('Linnet resolved the ticket: the alert recovered')).toBeVisible();

	await admin.goto('/it/settings/alerts');
	await admin.getByRole('link', { name: 'Uptime Kuma' }).click();
	const row = admin.getByRole('row', { name: /monitor:42/ });
	await expect(row).toContainText('Recovered');
	await expect(row).toContainText('3 notifications');
});

test('a wrong URL is a 404', async () => {
	const ctx = await request.newContext();
	const bad = await ctx.post(url.replace(/lna_.*/, 'lna_nope'), { data: kuma(0, 'x') });
	expect(bad.status()).toBe(404);
	await ctx.dispose();
});

test('technicians can’t manage alert sources', async () => {
	await tess.goto('/it/settings/alerts');
	await expect(tess.getByRole('heading', { name: 'Alerts', exact: true })).toHaveCount(0);
});

test('no unexpected console errors', () => {
	for (const [who, errs] of pageErrors) expect(errs, who).toEqual([]);
});
