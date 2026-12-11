// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Every page an admin can reach loads with one main landmark, and every
// menu and list box on it opens, without a page error. Component errors (a Bits UI part outside
// its parent, say) only show up when the component renders, so the
// menus have to be opened to be checked.

import { expect, test } from '@playwright/test';
import { adminState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.use({ storageState: adminState });

const pages = [
	'/it/tickets',
	'/it/tickets/new',
	'/it/tickets/1',
	'/it/settings/details',
	'/it/settings/members',
	'/it/settings/groups',
	'/it/settings/recurring',
	'/it/settings/tags',
	'/it/settings/sla',
	'/facilities/tickets',
	'/account/security',
	'/admin/general',
	'/admin/departments',
	'/admin/calendars',
	'/admin/users',
	'/admin/roles',
	'/admin/providers'
];

for (const path of pages) {
	test(`${path}: loads and every menu opens`, async ({ page }) => {
		const errors = watchErrors(page);
		await page.goto(path);
		await page.waitForLoadState('networkidle');
		expect(new URL(page.url()).pathname, 'no redirect to sign-in').toBe(path);
		// Screen readers jump to the content by its landmark: exactly one.
		await expect(page.getByRole('main'), 'one main landmark').toHaveCount(1);

		const triggers = page.locator('[aria-haspopup="menu"], [aria-haspopup="listbox"]');
		const n = await triggers.count();
		// At least the shell's two: the department switcher and the account menu.
		expect(n, 'menu triggers found').toBeGreaterThanOrEqual(2);
		for (let i = 0; i < n; i++) {
			const trigger = triggers.nth(i);
			if (!(await trigger.isVisible()) || (await trigger.isDisabled())) continue;
			const name = (await trigger.getAttribute('aria-label')) ?? (await trigger.innerText()).trim();
			await trigger.click();
			const popup = page.locator('[role="menu"], [role="listbox"]').first();
			try {
				await expect(popup).toBeVisible({ timeout: 3000 });
			} catch {
				throw new Error(`"${name}" on ${path} didn't open. Page errors:\n${errors.join('\n') || '(none)'}`);
			}
			await page.keyboard.press('Escape');
			await expect(popup, `"${name}" closes`).toBeHidden();
		}
		expect(errors).toEqual([]);
	});
}

test('the department switcher moves between departments', async ({ page }) => {
	const errors = watchErrors(page);
	await page.goto('/it/tickets');
	const switcher = page.getByRole('button', { name: 'Switch department' });
	for (const [name, path] of [
		['Facilities', '/facilities/tickets'],
		['IT Support', '/it/tickets']
	]) {
		await switcher.click();
		await page.getByRole('menuitem', { name }).click();
		await expect(page).toHaveURL(path);
		await expect(switcher).toHaveText(name);
	}
	expect(errors).toEqual([]);
});
