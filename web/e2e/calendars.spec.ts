// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Business calendars: a system admin sets one up, and a department picks
// it for its SLA clocks.

import { expect, test } from '@playwright/test';
import { adminState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.use({ storageState: adminState });

test('a business calendar with a lunch hour, bank holidays and a closure', async ({ page }) => {
	const errors = watchErrors(page);
	await page.goto('/admin/calendars');
	await page.getByRole('button', { name: 'New calendar' }).click();
	await page.getByLabel('Name', { exact: true }).fill('Office hours');

	// Monday gets a lunch hour, then Tuesday to Friday copy it.
	const monday = page.getByRole('group', { name: 'Monday' });
	await monday.getByLabel('Monday until').fill('12:30');
	await monday.getByRole('button', { name: 'Add a stretch' }).click();
	await monday.getByLabel('Monday from').nth(1).fill('13:30');
	await monday.getByLabel('Monday until').nth(1).fill('17:30');
	await page.getByRole('button', { name: 'Copy Monday to Tuesday–Friday' }).click();
	await page.getByRole('group', { name: 'Saturday' }).getByRole('checkbox').check();

	await page.getByLabel('Time zone').selectOption('Europe/London');
	await page.getByRole('checkbox', { name: 'England and Wales' }).check();
	await page.getByRole('checkbox', { name: 'Scotland' }).check();
	await page.getByRole('button', { name: 'Add a closure' }).click();
	await page.getByLabel('Date', { exact: true }).fill('2026-12-24');
	await page.getByRole('checkbox', { name: 'Every year' }).check();
	await page.getByLabel('What it is').fill('Christmas Eve');
	await page.getByRole('button', { name: 'Create calendar' }).click();

	const card = page.locator('article', { hasText: 'Office hours' });
	await expect(card).toContainText('Europe/London');
	await expect(card).toContainText('09:00–12:30, 13:30–17:30');
	await expect(card).toContainText('England and Wales, Scotland');
	await expect(card).toContainText('1 of your own closure');
	await expect(card).toContainText('Next closed days');
	expect(errors).toEqual([]);
});

test('a broken day is caught before saving', async ({ page }) => {
	await page.goto('/admin/calendars?c=new');
	await page.getByLabel('Name', { exact: true }).fill('Broken');
	await page.getByRole('group', { name: 'Monday' }).getByLabel('Monday until').fill('08:00');
	await expect(page.getByRole('group', { name: 'Monday' })).toContainText('must end after it starts');
	await page.getByRole('button', { name: 'Create calendar' }).click();
	await expect(page.locator('main')).toContainText('need fixing');
});

test('a department picks the calendar, and it can no longer be deleted', async ({ page }) => {
	const errors = watchErrors(page, [/Failed to load resource: .* 409 /]);
	await page.goto('/it/settings/details');
	await page.getByLabel('Business hours').selectOption({ label: 'Office hours' });
	await page.getByRole('button', { name: 'Save' }).click();
	await expect(page.locator('main')).toContainText('Saved.');
	await page.reload();
	await expect(page.getByLabel('Business hours').locator('option:checked')).toHaveText('Office hours');

	await page.goto('/admin/calendars');
	await expect(page.locator('article', { hasText: 'Office hours' })).toContainText('used by 1 department');
	await page.getByRole('link', { name: 'Office hours' }).click();
	await page.getByRole('button', { name: 'Delete' }).click();
	await page.getByRole('alertdialog').getByRole('button', { name: 'Delete' }).click();
	await expect(page.locator('main')).toContainText(/uses this calendar/);
	expect(errors).toEqual([]);
});
