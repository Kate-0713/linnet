// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Email to requesters: a system admin sets up SMTP, a department admin
// turns email on, and the requester is emailed a technician's reply and
// the resolution, but never an internal note.

import { createServer, type Server } from 'node:net';
import type { AddressInfo } from 'node:net';
import { expect, test, type Browser, type Page } from '@playwright/test';
import { adminState, requesterState, techState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.describe.configure({ mode: 'serial' });

type Mail = { from: string; to: string; data: string };
const mails: Mail[] = [];
let smtp: Server;
let smtpPort = 0;
let admin: Page;
let rory: Page;
let tess: Page;
let ticket = '';
const pageErrors: [string, string[]][] = [];

// Just enough SMTP for Go's net/smtp, without TLS or AUTH.
function startSMTP() {
	smtp = createServer((sock) => {
		let buf = '';
		let inData = false;
		let cur: Mail = { from: '', to: '', data: '' };
		const say = (l: string) => sock.write(l + '\r\n');
		say('220 e2e ESMTP');
		sock.on('data', (chunk) => {
			buf += chunk.toString('utf8');
			let i: number;
			while ((i = buf.indexOf('\r\n')) >= 0) {
				const line = buf.slice(0, i);
				buf = buf.slice(i + 2);
				if (inData) {
					if (line === '.') {
						inData = false;
						mails.push(cur);
						cur = { from: '', to: '', data: '' };
						say('250 queued');
					} else cur.data += line.replace(/^\./, '') + '\n';
					continue;
				}
				const cmd = line.toUpperCase();
				if (cmd.startsWith('EHLO')) say('250 e2e');
				else if (cmd.startsWith('MAIL FROM:')) {
					cur.from = line.slice(10).replace(/[<>]| .*/g, '');
					say('250 ok');
				} else if (cmd.startsWith('RCPT TO:')) {
					cur.to = line.slice(8).replace(/[<>]/g, '');
					say('250 ok');
				} else if (cmd === 'DATA') {
					inData = true;
					say('354 go ahead');
				} else if (cmd === 'QUIT') {
					say('221 bye');
					sock.end();
				} else say('250 ok');
			}
		});
	});
	return new Promise<void>((r) =>
		smtp.listen(0, '127.0.0.1', () => {
			smtpPort = (smtp.address() as AddressInfo).port;
			r();
		})
	);
}

/** The decoded text of mails to an address (quoted-printable soft breaks removed). */
function textTo(addr: string) {
	return mails
		.filter((m) => m.to === addr)
		.map((m) =>
			m.data.replace(/=\n/g, '').replace(/=([0-9A-F]{2})/g, (_, h) => String.fromCharCode(parseInt(h, 16)))
		);
}

async function open(browser: Browser, state: string, who: string) {
	const page = await (await browser.newContext({ storageState: state })).newPage();
	pageErrors.push([who, watchErrors(page, [/Failed to load resource: .* 422 /])]);
	return page;
}

test.beforeAll(async ({ browser }) => {
	await startSMTP();
	admin = await open(browser, adminState, 'admin');
	rory = await open(browser, requesterState, 'rory');
	tess = await open(browser, techState, 'tess');
});
test.afterAll(async () => {
	for (const p of [admin, rory, tess]) await p.context().close();
	smtp.close();
});

test('a system admin sets up SMTP and sends a test', async () => {
	await admin.goto('/admin/general');
	await admin.getByLabel('SMTP server').fill('127.0.0.1');
	await admin.getByRole('combobox', { name: /^Security/ }).selectOption('none');
	await admin.getByLabel('Port', { exact: true }).fill(String(smtpPort));
	await admin.getByLabel('Default From address').fill('help@example.test');
	await admin.getByRole('button', { name: 'Save email settings' }).click();
	await expect(admin.getByText('Saved.').last()).toBeVisible();

	await admin.getByLabel('Send a test email to').fill('kate@example.test');
	await admin.getByRole('button', { name: 'Send test' }).click();
	await expect(admin.getByRole('status').filter({ hasText: 'kate@' })).toContainText(
		'Sent to kate@example.test'
	);
	expect(textTo('kate@example.test').join()).toContain('test email from Linnet');
});

test('a department admin turns requester email on with its own From', async () => {
	await admin.goto('/it/settings/email');
	await admin.getByRole('switch', { name: 'Email requesters about their tickets' }).click();
	await admin.getByLabel('From name', { exact: true }).fill('Acme IT');
	await admin.getByLabel('From address', { exact: true }).fill('it@acme.test');
	await admin.getByRole('button', { name: 'Save', exact: true }).click();
	await expect(admin.getByText('Saved.')).toBeVisible();
});

test('a department admin is told a mailbox host is on a private network', async () => {
	await admin.goto('/it/settings/email');
	const incoming = admin.getByRole('region', { name: 'Incoming mail' });
	await expect(incoming.getByText('Only mail that arrives after saving is read')).toBeVisible();
	await expect(incoming.getByRole('button', { name: 'Test connection' })).toBeDisabled();
	await incoming.getByLabel('Address').fill('it@acme.test');
	await incoming.getByLabel('IMAP server').fill('192.168.1.10');
	await incoming.getByLabel('Username').fill('it');
	await incoming.getByLabel('Password').fill('secret');
	await incoming.getByRole('button', { name: 'Save incoming mail' }).click();
	await expect(incoming.getByText('is on a private network')).toBeVisible();
	await expect(admin.getByRole('heading', { name: 'Recent mail' })).toHaveCount(0);
});

test('the requester is emailed a reply and the resolution, not a note', async () => {
	await rory.goto('/it/tickets/new');
	await rory.getByLabel('Title').fill('Monitor flickers');
	await rory.locator('#description').fill('Since Monday');
	await rory.getByRole('button', { name: 'Create ticket' }).click();
	await expect(rory).toHaveURL(/\/it\/tickets\/IT-\d+$/);
	ticket = new URL(rory.url()).pathname;
	const key = ticket.split('/').pop()!;

	await tess.goto(ticket);
	await tess.getByRole('tab', { name: 'Internal note' }).click();
	await tess.locator('textarea').last().fill('Warranty ends next week, quietly replace it');
	await tess.getByRole('button', { name: 'Add internal note' }).click();
	await expect(tess.getByText('Warranty ends next week')).toBeVisible();
	await tess.getByRole('tab', { name: 'Reply' }).click();
	await tess.locator('textarea').last().fill('Swapping the cable now');
	await tess.getByRole('button', { name: 'Send reply' }).click();
	await expect(tess.getByText('Swapping the cable now')).toBeVisible();
	await tess.getByLabel('Status').selectOption('resolved');

	await expect.poll(() => textTo('rory@example.test').length, { timeout: 15_000 }).toBe(2);
	const all = textTo('rory@example.test').join('\n');
	expect(all).toContain(`Tess Tech replied to your ticket ${key}`);
	expect(all).toContain('Swapping the cable now');
	expect(all).toContain(`Your ticket ${key}: Monitor flickers has been resolved`);
	expect(all).toContain('From: "Acme IT" <it@acme.test>');
	expect(all).not.toContain('Warranty');
	expect(mails.filter((m) => m.to === 'rory@example.test').every((m) => m.from === 'it@acme.test')).toBe(
		true
	);
});

test('technicians can’t change email settings', async () => {
	await tess.goto('/it/settings/email');
	await expect(tess.getByRole('heading', { name: 'Email to requesters' })).toHaveCount(0);
	await expect(tess.getByRole('heading', { name: 'Incoming mail' })).toHaveCount(0);
});

test('no unexpected console errors', () => {
	for (const [who, errs] of pageErrors) expect(errs, who).toEqual([]);
});
