// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// An admin invites someone, they set a password from the link, and a
// department admin adds them. Membership decides what they see; deactivation
// ends their access.

import { expect, test, type Browser, type Page } from '@playwright/test';
import { adminState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.describe.configure({ mode: 'serial' });

const pat = { username: 'pat', name: 'Pat Person', password: 'pats own long password' };
// Signed-out pages check the session first (401); a deactivated account's
// session and sign-in are refused (401, 403).
const expectedFailures = [/Failed to load resource: .* (401|403) /];

async function adminPage(browser: Browser): Promise<Page> {
	return (await browser.newContext({ storageState: adminState })).newPage();
}

async function signIn(page: Page, username: string, password: string) {
	await page.goto('/login');
	await page.getByLabel('Username').fill(username);
	await page.getByLabel('Password').fill(password);
	await page.getByRole('button', { name: /sign in/i }).click();
}

test('an invited person sets a password once and starts with no department', async ({ browser, page }) => {
	const errors = watchErrors(page, expectedFailures);
	const admin = await adminPage(browser);
	await admin.goto('/admin/users');
	await admin.getByRole('button', { name: 'Invite user' }).click();
	const dialog = admin.getByRole('dialog');
	await dialog.getByLabel('Username').fill(pat.username);
	await dialog.getByLabel('Display name').fill(pat.name);
	await dialog.getByRole('button', { name: 'Invite' }).click();
	const callout = admin.getByRole('status').filter({ hasText: `${pat.name} is invited.` });
	const link = await callout.locator('input').inputValue();
	expect(link).toMatch(/\/set-password#token=/);
	await admin.context().close();

	await page.goto(link);
	// The token leaves the address bar as soon as the page has read it.
	await expect.poll(() => page.evaluate(() => location.hash)).toBe('');
	await page.getByLabel('New password').fill(pat.password);
	await page.getByLabel('Confirm password').fill('something else entirely');
	await page.getByRole('button', { name: 'Set password' }).click();
	await expect(page.getByText("The passwords don't match.")).toBeVisible();
	await page.getByLabel('Confirm password').fill(pat.password);
	await page.getByRole('button', { name: 'Set password' }).click();
	await expect(page.getByRole('heading', { name: 'Password set' })).toBeVisible();

	// The link worked once. (A fresh page: from the same page, only the
	// hash would change and nothing would reload.)
	const again = await page.context().newPage();
	await again.goto(link);
	await expect(again.getByRole('heading', { name: "This link doesn't work" })).toBeVisible();
	await again.close();

	await signIn(page, pat.username, pat.password);
	await expect(page.getByRole('heading', { name: "You're not in any department yet" })).toBeVisible();
	expect(errors).toEqual([]);
});

test('a member sees their department and nothing of another', async ({ browser, page }) => {
	const admin = await adminPage(browser);
	await admin.goto('/facilities/settings/members');
	await admin.getByPlaceholder('Username').fill(pat.username);
	await admin.getByLabel('Role').first().selectOption({ label: 'Technician' });
	await admin.getByRole('button', { name: 'Add member' }).click();
	await expect(admin.locator('main')).toContainText(pat.name);
	await admin.context().close();

	await signIn(page, pat.username, pat.password);
	await expect(page.getByRole('button', { name: 'Switch department' })).toHaveText('Facilities');
	await expect.poll(() => page.evaluate(() => location.pathname)).toBe('/facilities/tickets');

	// IT's tickets aren't reachable, by page or by API.
	await page.goto('/it/tickets/1');
	await expect(page.locator('body')).not.toContainText('Printer on floor 2 is jammed');
	const depts = await (await page.request.get('/api/v1/departments')).json();
	expect(depts.items.map((d: { slug: string }) => d.slug)).toEqual(['facilities']);
});

test('deactivating someone ends their session and stops sign-in', async ({ browser, page }) => {
	const errors = watchErrors(page, expectedFailures);
	await signIn(page, pat.username, pat.password);
	await expect(page.getByRole('button', { name: 'Switch department' })).toBeVisible();

	const admin = await adminPage(browser);
	await admin.goto('/admin/users');
	const row = admin.getByRole('row').filter({ hasText: pat.name });
	// The confirmation is an alert dialog: announced as needing an answer,
	// opened without focus on the destructive button, and Escape cancels it.
	const confirm = admin.getByRole('alertdialog');
	await row.getByRole('button', { name: 'Actions' }).click();
	await admin.getByRole('menuitem', { name: 'Deactivate' }).click();
	await expect(confirm).toBeVisible();
	await expect(confirm.getByRole('button', { name: 'Deactivate' })).not.toBeFocused();
	await admin.keyboard.press('Escape');
	await expect(confirm).toBeHidden();
	await expect(row).not.toContainText(/deactivated/i);

	await row.getByRole('button', { name: 'Actions' }).click();
	await admin.getByRole('menuitem', { name: 'Deactivate' }).click();
	await confirm.getByRole('button', { name: 'Deactivate' }).click();
	await expect(row).toContainText(/deactivated/i);
	await admin.context().close();

	expect((await page.request.get('/api/v1/auth/session')).status()).toBe(401);
	await signIn(page, pat.username, pat.password);
	await expect(page.getByRole('alert')).toBeVisible();
	await expect.poll(() => page.evaluate(() => location.pathname)).toBe('/login');
	expect(errors).toEqual([]);
});
