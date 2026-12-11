// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Administration: instance and department settings, the account's theme,
// and recurring tickets raised by the built-in scheduler.

import { expect, test } from '@playwright/test';
import { adminState, caller, techState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.use({ storageState: adminState });

test('the instance timezone saves', async ({ page }) => {
	const errors = watchErrors(page);
	await page.goto('/admin/general');
	await page.locator('main select').first().selectOption('Europe/London');
	const save = page.getByRole('button', { name: 'Save', exact: true });
	if (await save.isEnabled()) await save.click(); // disabled when unchanged
	await expect(save).toBeDisabled();
	await page.reload();
	await expect(page.locator('main select').first()).toHaveValue('Europe/London');
	expect(errors).toEqual([]);
});

test('a new department, and a ticket prefix that clashes', async ({ page }) => {
	// The clash is a 409/422 by design; nothing else may be logged.
	const errors = watchErrors(page, [/Failed to load resource: .* (409|422) /]);
	await page.goto('/admin/departments');
	for (const [name, slug, prefix] of [
		['Estates', 'estates', 'EST'],
		['Clash', 'clash', 'IT']
	]) {
		await page.getByRole('button', { name: 'New department' }).click();
		await page.getByLabel('Name').fill(name);
		await page.getByLabel('Web address').fill(slug);
		await page.getByLabel('Ticket prefix').fill(prefix);
		await page.getByRole('button', { name: 'Create department' }).click();
		if (name === 'Estates') await expect(page.locator('main')).toContainText('Estates');
	}
	await expect(page.locator('main')).toContainText('already used by another department');
	const { items } = await (await page.request.get('/api/v1/departments')).json();
	expect(items.map((d: { slug: string }) => d.slug)).not.toContain('clash');
	expect(errors).toEqual([]);
});

test('department details: auto-close period and a category', async ({ page }) => {
	const errors = watchErrors(page);
	await page.goto('/it/settings/details');
	const days = page.locator('main input[inputmode=numeric]').first();
	await days.fill('3');
	await page.getByRole('button', { name: 'Save' }).first().click();
	await page.reload();
	await expect(page.locator('main input[inputmode=numeric]').first()).toHaveValue('3');

	await page.getByPlaceholder(/categor/i).fill('Hardware');
	await page.getByRole('button', { name: 'Add' }).click();
	await page.reload();
	await expect(page.getByLabel('Name of Hardware')).toHaveCount(1);
	expect(errors).toEqual([]);
});

test('the theme follows the account to a new browser', async ({ browser }) => {
	const first = await (await browser.newContext({ storageState: techState })).newPage();
	await first.goto('/it/tickets');
	await first.getByRole('button', { name: 'Account menu' }).click();
	await first.getByRole('menuitemradio', { name: 'Rosé Pine' }).click();
	await first.getByRole('menuitemradio', { name: 'Dark' }).click();
	await expect.poll(() => first.evaluate(() => document.documentElement.dataset.theme)).toBe('rosepine');
	await first.context().close();

	// Same account, empty browser storage: the theme comes from the account.
	const second = await (await browser.newContext({ storageState: techState })).newPage();
	await second.goto('/it/tickets');
	await expect.poll(() => second.evaluate(() => document.documentElement.dataset.theme)).toBe('rosepine');
	await second.context().close();
});

test('the scheduler raises a recurring ticket', async ({ page }) => {
	// The scheduler wakes every minute, so this can take up to two.
	test.setTimeout(180_000);
	await page.goto('/it/settings/recurring');
	const session = await (await page.request.get('/api/v1/auth/session')).json();
	const call = caller(page.request, session.csrf_token);
	const { items } = await call('GET', '/departments');
	const it = items.find((d: { slug: string }) => d.slug === 'it').id;

	const template = await call('POST', `/departments/${it}/templates`, {
		name: 'Backup check',
		title: "Check last night's backups",
		impact: 'medium',
		urgency: 'medium',
		requester_id: session.user.id
	});
	const start = new Date(Date.now() + 60_000).toISOString().slice(0, 16);
	await call('POST', `/departments/${it}/schedules`, {
		template_id: template.id,
		rrule: 'FREQ=DAILY',
		timezone: 'UTC',
		starts_at: start,
		active: true
	});

	let raised: number | undefined;
	await expect
		.poll(
			async () => {
				const { items } = await call('GET', `/departments/${it}/schedules`);
				raised = items.find(
					(s: { template_id: string }) => s.template_id === template.id
				)?.last_ticket_number;
				return raised;
			},
			{ timeout: 150_000, intervals: [5_000] }
		)
		.toBeTruthy();

	await page.goto(`/it/tickets/IT-${raised}`);
	await expect(page.locator('body')).toContainText("Check last night's backups");
	await page.goto('/it/settings/recurring');
	await expect(page.locator('main')).toContainText('Backup check');
});
