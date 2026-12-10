// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// First run, end to end, on an instance of its own: the setup page, the
// two-factor enrolment System admin requires, then signing in with a code
// and with a recovery code.

import { expect, test } from '@playwright/test';
import { startLinnet, type Linnet } from './server.ts';
import { totp } from './totp.ts';
import { watchErrors } from './util.ts';

const port = Number(process.env.LINNET_E2E_PORT ?? 18080) + 1;
const kate = { username: 'kate', password: 'correct horse battery staple 1' };
// Signed-out pages check the session (401), and these tests send a wrong
// setup token and wrong codes on purpose (403, 401).
const expectedFailures = [/Failed to load resource: .* (401|403) /];

test.describe.configure({ mode: 'serial' });

let linnet: Linnet;
let secret = '';
let enrolCode = '';
let recoveryCodes: string[] = [];

test.beforeAll(async () => {
	linnet = await startLinnet(port);
});
test.afterAll(async () => {
	await linnet?.stop();
});

test('setup creates the admin and first department, then requires two-factor', async ({ page }) => {
	const errors = watchErrors(page, expectedFailures);
	await page.goto(`${linnet.baseURL}/`);
	await expect(page).toHaveURL(/\/setup$/);

	await page.getByLabel('Setup token').fill('wrong-token');
	await page.getByLabel('Your name').fill('Kate Admin');
	await page.getByLabel('Username').fill(kate.username);
	await page.getByLabel('Password', { exact: true }).fill(kate.password);
	await page.getByLabel('Confirm password').fill(kate.password);
	await page.getByLabel('Name', { exact: true }).fill('IT Support');
	await page.getByLabel('Web address').fill('it');
	await page.getByLabel('Ticket prefix').fill('IT');
	await page.getByRole('button', { name: 'Create and sign in' }).click();
	await expect(page.getByText(/invalid setup token/i)).toBeVisible();

	await page.getByLabel('Setup token').fill(linnet.setupToken);
	await page.getByRole('button', { name: 'Create and sign in' }).click();
	// System admin requires two-factor: the only page open is security.
	await expect(page).toHaveURL(/\/account\/security$/);

	await page.getByLabel('Your password').fill(kate.password);
	await page.getByRole('button', { name: /^set up$/i }).click();
	secret = (await page.locator('main code').first().innerText()).trim();
	enrolCode = totp(secret);
	await page.getByLabel('Code').fill(enrolCode);
	await page.getByRole('button', { name: /turn on/i }).click();
	const codeList = page.locator('main li').filter({ hasText: /^[a-z0-9]{5}-[a-z0-9]{5}$/ });
	await expect(codeList.first()).toBeVisible();
	recoveryCodes = (await codeList.allInnerTexts()).map((c) => c.trim());
	expect(recoveryCodes.length, 'recovery codes shown').toBeGreaterThanOrEqual(8);

	await page.goto(`${linnet.baseURL}/`);
	await expect(page).toHaveURL(/\/it\/tickets$/);
	expect(errors).toEqual([]);
});

test('setup can only run once', async ({ page }) => {
	await page.goto(`${linnet.baseURL}/setup`);
	await expect(page).toHaveURL(/\/login$/);
	const res = await page.request.post(`${linnet.baseURL}/api/v1/setup`, {
		data: {
			setup_token: linnet.setupToken,
			username: 'second',
			display_name: 'Second Admin',
			password: 'another long password here',
			department: { name: 'Other', slug: 'other', ticket_prefix: 'OT' }
		}
	});
	expect(res.status()).toBe(409);
});

test('sign in with a password and an authenticator code', async ({ page }) => {
	const errors = watchErrors(page, expectedFailures);
	await page.goto(`${linnet.baseURL}/login`);
	await page.getByLabel('Username').fill(kate.username);
	await page.getByLabel('Password').fill('not the password');
	await page.getByRole('button', { name: /sign in/i }).click();
	await expect(page.getByText('Invalid username or password.')).toBeVisible();

	await page.getByLabel('Password').fill(kate.password);
	await page.getByRole('button', { name: /sign in/i }).click();
	// The code used at enrolment never works again (replay protection).
	await page.getByLabel('Code').fill(enrolCode);
	await page.getByRole('button', { name: 'Verify' }).click();
	await expect(page.getByRole('alert')).toContainText("didn't work");

	// The server accepts one step of clock drift but only steps after the
	// last one used, so the next step's code is always fresh here.
	await page.getByLabel('Code').fill(totp(secret, Date.now() + 30_000));
	await page.getByRole('button', { name: 'Verify' }).click();
	await expect(page).toHaveURL(/\/it\/tickets$/);
	expect(errors).toEqual([]);
});

test('a deep link signs in with a recovery code and comes back; the code is then spent', async ({
	page,
	browser
}) => {
	await page.goto(`${linnet.baseURL}/admin/users`);
	await expect(page).toHaveURL(/\/login\?return_to=%2Fadmin%2Fusers$/);
	await page.getByLabel('Username').fill(kate.username);
	await page.getByLabel('Password').fill(kate.password);
	await page.getByRole('button', { name: /sign in/i }).click();
	await page.getByLabel('Code').fill(recoveryCodes[0]);
	await page.getByRole('button', { name: 'Verify' }).click();
	await expect(page).toHaveURL(/\/admin\/users$/);
	await expect(page.locator('main')).toContainText('Kate Admin');

	// Signing out ends the session; the same recovery code doesn't work twice.
	await page.getByRole('button', { name: 'Account menu' }).click();
	await page.getByRole('menuitem', { name: 'Sign out' }).click();
	await expect(page).toHaveURL(/\/login/);
	const again = await browser.newPage();
	await again.goto(`${linnet.baseURL}/login`);
	await again.getByLabel('Username').fill(kate.username);
	await again.getByLabel('Password').fill(kate.password);
	await again.getByRole('button', { name: /sign in/i }).click();
	await again.getByLabel('Code').fill(recoveryCodes[0]);
	await again.getByRole('button', { name: 'Verify' }).click();
	await expect(again.getByRole('alert')).toBeVisible();
	await expect(again).toHaveURL(/\/login/);
	await again.close();
});
