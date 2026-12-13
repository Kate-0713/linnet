// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Scheduled backups: a system admin points backups at a directory, tests
// it, and backs up now; the archive lands there, encrypted.

import { mkdtempSync, readdirSync, readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { expect, test } from '@playwright/test';
import { adminState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.use({ storageState: adminState });

test('a system admin backs up to a directory', async ({ page }) => {
	const errors = watchErrors(page, [/Failed to load resource: .* 422 /]);
	const dir = mkdtempSync(join(tmpdir(), 'linnet-e2e-backups-'));
	await page.goto('/admin/backups');
	await expect(page.getByRole('heading', { name: 'Backups', level: 1 })).toBeVisible();
	await expect(page.getByText('No backups yet.')).toBeVisible();

	await page.getByRole('switch', { name: 'Write backups to a directory' }).click();
	await page.getByLabel('Directory', { exact: true }).fill('relative/path');
	await page.getByRole('button', { name: 'Save' }).click();
	await expect(page.getByText('must be an absolute path')).toBeVisible();

	await page.getByLabel('Directory', { exact: true }).fill(dir);
	await page.getByRole('switch', { name: 'Back up on a schedule' }).click();
	await page.getByLabel('How often').selectOption('weekly');
	await page.getByLabel('On', { exact: true }).selectOption('Saturday');
	await page.getByRole('button', { name: 'Save' }).click();
	await expect(page.getByText('Saved.')).toBeVisible();
	await expect(page.getByText(/Every Saturday at 02:15/)).toBeVisible();

	await page.getByRole('button', { name: 'Test destinations' }).click();
	await expect(page.getByTestId('backup-test')).toContainText(`${dir}: OK`);

	await page.getByRole('button', { name: 'Back up now' }).click();
	const row = page.getByRole('row', { name: /Manual/ });
	await expect(row).toContainText('OK', { timeout: 30_000 });
	await expect(row).toContainText('.tar.gz.age');

	const files = readdirSync(dir).filter((f) => f.startsWith('linnet-backup-'));
	expect(files).toHaveLength(1);
	expect(readFileSync(join(dir, files[0])).subarray(0, 21).toString()).toBe('age-encryption.org/v1');
	expect(errors).toEqual([]);
});
