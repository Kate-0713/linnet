// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Metrics: off until a system admin turns them on; Prometheus then scrapes
// with the token shown once.

import { expect, request, test } from '@playwright/test';
import { adminState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.use({ storageState: adminState });

async function scrape(baseURL: string, token: string) {
	const ctx = await request.newContext();
	const r = await ctx.get(`${baseURL}/metrics`, {
		headers: token ? { Authorization: `Bearer ${token}` } : {}
	});
	const out = { status: r.status(), text: await r.text() };
	await ctx.dispose();
	return out;
}

test('a system admin turns metrics on and off', async ({ page, baseURL }) => {
	const errors = watchErrors(page, []);
	expect((await scrape(baseURL!, '')).status).toBe(404);

	await page.goto('/admin/general');
	const section = page.getByRole('region', { name: 'Prometheus metrics' });
	await expect(section).toContainText('answers 404');
	await section.getByRole('button', { name: 'Turn on' }).click();
	const config = section.getByTestId('metrics-config');
	await expect(config).toContainText('credentials: lnm_');
	const token = (await config.textContent())!.match(/lnm_\S+/)![0];

	const ok = await scrape(baseURL!, token);
	expect(ok.status).toBe(200);
	expect(ok.text).toContain('linnet_build_info');
	expect((await scrape(baseURL!, 'lnm_wrong')).status).toBe(401);

	await section.getByRole('button', { name: 'Done' }).click();
	await expect(section.getByTestId('metrics-config')).toHaveCount(0);
	await section.getByRole('button', { name: 'Turn off' }).click();
	await page.getByRole('alertdialog').getByRole('button', { name: 'Turn off' }).click();
	await expect(section).toContainText('answers 404');
	expect((await scrape(baseURL!, token)).status).toBe(404);
	expect(errors).toEqual([]);
});

test('the updates section explains a development build and reports a failed check', async ({ page }) => {
	await page.goto('/admin/general');
	const section = page.getByRole('region', { name: 'Updates' });
	await expect(section).toContainText("That's a development build");
	await section.getByRole('button', { name: 'Check now' }).click();
	await expect(section).toContainText("The last check failed: couldn't reach GitHub");
	await section.getByRole('switch', { name: 'Check for new releases daily' }).click();
	await page.reload();
	await expect(
		page
			.getByRole('region', { name: 'Updates' })
			.getByRole('switch', { name: 'Check for new releases daily' })
	).toHaveAttribute('aria-checked', 'false');
});
