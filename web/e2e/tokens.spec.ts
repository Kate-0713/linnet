// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// API tokens: a technician makes a read-only token, a script uses it,
// it can't write, and revoking it (by the owner or an admin) stops it.

import { expect, request, test, type APIRequestContext, type Browser, type Page } from '@playwright/test';
import { adminState, techState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.describe.configure({ mode: 'serial' });

let tess: Page;
let admin: Page;
let script: APIRequestContext; // no cookies: only the token
let token = '';
let itID = '';
const pageErrors: [string, string[]][] = [];

async function open(browser: Browser, state: string, who: string) {
	const page = await (await browser.newContext({ storageState: state })).newPage();
	pageErrors.push([who, watchErrors(page, [/Failed to load resource: .* 422 /])]);
	return page;
}

test.beforeAll(async ({ browser, baseURL }) => {
	tess = await open(browser, techState, 'tess');
	admin = await open(browser, adminState, 'admin');
	script = await request.newContext({ baseURL });
});
test.afterAll(async () => {
	for (const p of [tess, admin]) await p.context().close();
	await script.dispose();
});

const auth = () => ({ Authorization: `Bearer ${token}` });

test('a technician makes a read-only token and sees it once', async () => {
	await tess.goto('/');
	await tess.getByRole('button', { name: 'Account menu' }).click();
	await tess.getByRole('menuitem', { name: 'API tokens' }).click();
	await expect(tess).toHaveURL(/\/account\/tokens$/);
	// Technicians aren't offered the system admin scope.
	await expect(tess.getByText('System admin')).toHaveCount(0);
	await tess.getByLabel('Name').fill('Wallboard');
	await tess.getByLabel('Expires after').selectOption({ label: '30 days' });
	await tess.getByRole('button', { name: 'Create token' }).click();
	const shown = tess.getByTestId('new-token');
	await expect(shown).toHaveText(/^lnt_/);
	token = (await shown.textContent()) ?? '';
	await tess.getByRole('button', { name: 'Done' }).click();
	await tess.reload();
	await expect(tess.getByTestId('new-token')).toHaveCount(0);
	await expect(tess.locator('body')).not.toContainText(token);
	await expect(tess.getByText('Wallboard')).toBeVisible();
});

test('a script reads with it but can’t write or sign in', async () => {
	const depts = await script.get('/api/v1/departments', { headers: auth() });
	expect(depts.status()).toBe(200);
	itID = (await depts.json()).items.find((d: { slug: string }) => d.slug === 'it').id;
	const list = await script.get(`/api/v1/departments/${itID}/tickets`, { headers: auth() });
	expect(list.status()).toBe(200);
	expect((await list.json()).items.length).toBeGreaterThan(0);

	const write = await script.post(`/api/v1/departments/${itID}/tickets`, {
		headers: auth(),
		data: { title: 'Nope' }
	});
	expect(write.status()).toBe(403);
	expect(await write.text()).toContain('scopes');
	const sess = await script.get('/api/v1/auth/session', { headers: auth() });
	expect(sess.status()).toBe(403);
	const more = await script.post('/api/v1/tokens', {
		headers: auth(),
		data: { name: 'x', scopes: ['tickets:read'] }
	});
	expect(more.status()).toBe(403);

	await tess.reload();
	await expect(tess.getByText(/last used/)).toBeVisible();
});

test('an admin revokes it and the script is locked out', async () => {
	await admin.goto('/admin/users');
	await admin.getByRole('button', { name: 'Actions for Tess Tech' }).click();
	await admin.getByRole('menuitem', { name: 'API tokens…' }).click();
	await expect(admin.getByRole('dialog')).toContainText('Wallboard');
	await admin.getByRole('button', { name: 'Revoke Wallboard' }).click();
	await expect(admin.getByRole('dialog')).toContainText('No API tokens.');
	const after = await script.get(`/api/v1/departments/${itID}/tickets`, { headers: auth() });
	expect(after.status()).toBe(401);
});

test('no unexpected console errors', () => {
	for (const [who, errs] of pageErrors) expect(errs, who).toEqual([]);
});
