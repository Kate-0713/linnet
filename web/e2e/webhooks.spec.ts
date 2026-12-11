// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Webhooks: a system admin allows a private address, a department admin
// adds a webhook to it, sees its secret once, sends a test, and a new
// ticket is delivered, signed. Technicians can't manage webhooks.

import { createHmac } from 'node:crypto';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { expect, test, type Browser, type Page } from '@playwright/test';
import { adminState, requesterState, techState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.describe.configure({ mode: 'serial' });

type Received = { headers: Record<string, string | string[] | undefined>; body: string };
const received: Received[] = [];
let receiver: Server;
let hookURL = '';
let secret = '';
let admin: Page;
let rory: Page;
let tess: Page;
const pageErrors: [string, string[]][] = [];

async function open(browser: Browser, state: string, who: string) {
	const page = await (await browser.newContext({ storageState: state })).newPage();
	pageErrors.push([who, watchErrors(page, [/Failed to load resource: .* (403|422) /])]);
	return page;
}

test.beforeAll(async ({ browser }) => {
	receiver = createServer((req, res) => {
		let body = '';
		req.on('data', (c) => (body += c));
		req.on('end', () => {
			received.push({ headers: req.headers, body });
			res.writeHead(204).end();
		});
	});
	await new Promise<void>((r) => receiver.listen(0, '127.0.0.1', r));
	hookURL = `http://127.0.0.1:${(receiver.address() as AddressInfo).port}/linnet?token=abc`;
	admin = await open(browser, adminState, 'admin');
	rory = await open(browser, requesterState, 'rory');
	tess = await open(browser, techState, 'tess');
});
test.afterAll(async () => {
	for (const p of [admin, rory, tess]) await p.context().close();
	receiver.close();
});

function verify(r: Received) {
	const ts = String(r.headers['x-linnet-timestamp']);
	const want = 'sha256=' + createHmac('sha256', secret).update(`${ts}.${r.body}`).digest('hex');
	return r.headers['x-signature'] === want;
}

test('private addresses are refused until a system admin allows them', async () => {
	await admin.goto('/it/settings/webhooks?w=new');
	await admin.getByLabel('Name', { exact: true }).fill('Ops bot');
	await admin.getByLabel('Payload URL').fill(hookURL);
	await admin.getByRole('button', { name: 'Create webhook' }).click();
	await expect(admin.getByText(/private or special network/)).toBeVisible();

	await admin.goto('/admin/general');
	await admin.getByLabel('Allowed private addresses').fill('127.0.0.0/8');
	await admin.getByRole('button', { name: 'Save addresses' }).click();
	await expect(admin.getByText('Saved.')).toBeVisible();
});

test('a department admin adds a webhook and sees its secret once', async () => {
	await admin.goto('/it/settings/webhooks?w=new');
	await admin.getByLabel('Name', { exact: true }).fill('Ops bot');
	await admin.getByLabel('Payload URL').fill(hookURL);
	// SLA events need an internal webhook.
	await expect(admin.getByLabel('SLA breached')).toBeDisabled();
	await admin.getByLabel('Reply or note added').check();
	await admin.getByRole('button', { name: 'Create webhook' }).click();
	const shown = admin.getByTestId('webhook-secret');
	await expect(shown).toHaveText(/^whsec_/);
	secret = (await shown.textContent()) ?? '';

	await admin.getByRole('button', { name: 'Send test event' }).click();
	await expect(admin.getByRole('status')).toContainText('Delivered: the endpoint answered HTTP 204');
	expect(received).toHaveLength(1);
	expect(received[0].headers['x-linnet-event']).toBe('webhook.test');
	expect(verify(received[0])).toBe(true);

	await admin.getByRole('button', { name: 'Done' }).click();
	await admin.reload();
	await expect(admin.getByTestId('webhook-secret')).toHaveCount(0);
	await admin.goto('/it/settings/webhooks');
	await expect(admin.getByText('http://127.0.0.1')).toContainText('/linnet?…'); // token hidden
});

test('a new ticket is delivered, and a private note is not', async () => {
	await rory.goto('/it/tickets/new');
	await rory.getByLabel('Title').fill('Printer jammed again');
	await rory.locator('#description').fill('Tray 2');
	await rory.getByRole('button', { name: 'Create ticket' }).click();
	await expect(rory).toHaveURL(/\/it\/tickets\/IT-\d+$/);
	await expect
		.poll(() => received.filter((r) => r.headers['x-linnet-event'] === 'ticket.created').length)
		.toBe(1);
	const created = received.find((r) => r.headers['x-linnet-event'] === 'ticket.created')!;
	expect(verify(created)).toBe(true);
	expect(JSON.parse(created.body)).toMatchObject({ type: 'ticket.created', visibility: 'public' });

	await tess.goto(new URL(rory.url()).pathname);
	await tess.getByRole('tab', { name: 'Internal note' }).click();
	await tess.locator('textarea').last().fill('Secret supplier price: £12');
	await tess.getByRole('button', { name: 'Add internal note' }).click();
	await expect(tess.getByText('Secret supplier price')).toBeVisible();
	await tess.waitForTimeout(4000); // two dispatcher polls
	expect(received.some((r) => r.body.includes('Secret supplier price'))).toBe(false);

	await admin.goto('/it/settings/webhooks');
	await admin.getByRole('link', { name: 'Ops bot' }).click();
	await expect(admin.getByRole('table')).toContainText('Ticket created');
	await expect(admin.getByRole('table')).toContainText('Delivered');
});

test('a department admin adds a Matrix room; the token is never shown', async () => {
	await admin.goto('/it/settings/webhooks?w=new');
	await admin.getByLabel('Matrix room').check();
	await admin.getByLabel('Name', { exact: true }).fill('Ops room');
	await admin.getByLabel('Homeserver').fill('http://matrix.example.invalid');
	await admin.getByLabel('Room ID').fill('#ops:example.invalid');
	await admin.getByLabel('Access token').fill('syt_e2e_token');
	await admin.getByRole('button', { name: 'Add room' }).click();
	await expect(admin.getByText('must be https://')).toBeVisible();
	await expect(admin.getByText('must be a room ID')).toBeVisible();

	await admin.getByLabel('Homeserver').fill('https://matrix.example.invalid');
	await admin.getByLabel('Room ID').fill('!ops:example.invalid');
	await admin.getByRole('button', { name: 'Add room' }).click();
	await expect(admin.getByText('!ops:example.invalid on https://matrix.example.invalid')).toBeVisible();
	await expect(admin.locator('main')).not.toContainText('syt_e2e_token');

	await admin.getByRole('link', { name: 'Ops room' }).click();
	await expect(admin.getByLabel('Replace access token')).toHaveValue('');
	await expect(admin.getByRole('button', { name: 'Rotate secret' })).toHaveCount(0);
	await admin.getByRole('button', { name: 'Send test message' }).click();
	await expect(admin.getByRole('status')).toContainText('Not delivered');

	// A new homeserver needs the token again.
	await admin.getByLabel('Homeserver').fill('https://other.example.invalid');
	await expect(admin.getByText('Required again because the homeserver changed.')).toBeVisible();
	await expect(admin.getByLabel('Replace access token')).toHaveAttribute('required');
});

test('technicians can’t manage webhooks', async () => {
	await tess.goto('/it/settings/webhooks');
	await expect(tess.getByRole('heading', { name: 'Webhooks and Matrix' })).toHaveCount(0);
});

test('no unexpected console errors', () => {
	for (const [who, errs] of pageErrors) expect(errs, who).toEqual([]);
});
