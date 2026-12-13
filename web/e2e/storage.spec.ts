// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Attachment storage (ADR 31): a system admin sets up a bucket, tests it,
// moves attachments there and back again.

import { expect, test } from '@playwright/test';
import { accessKey, startFakeS3 } from './fakes3.ts';
import { adminState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.use({ storageState: adminState });

test('a system admin moves attachments to a bucket and back', async ({ page }) => {
	const errors = watchErrors(page, [/Failed to load resource: .* 422 /]);
	const s3 = await startFakeS3('attachments');
	try {
		await page.goto('/admin/storage');
		await expect(page.getByRole('heading', { name: 'Attachment storage', level: 1 })).toBeVisible();
		await expect(page.getByRole('heading', { name: 'Attachments are stored on this server' })).toBeVisible();
		const toBucket = page.getByRole('button', { name: 'Move attachments to the bucket' });
		await expect(toBucket).toBeDisabled();

		await page.getByLabel('Endpoint').fill('s3.example.com');
		await page.getByRole('button', { name: 'Save' }).click();
		await expect(page.getByText('must be a URL like')).toBeVisible();

		await page.getByLabel('Endpoint').fill(s3.url);
		await page.getByLabel('Region').fill('us-east-1');
		await page.getByLabel('Bucket', { exact: true }).fill('attachments');
		await page.getByLabel('Access key ID').fill('AKIAWRONG');
		await page.getByLabel('Secret access key').fill('s3cret');
		await page.getByRole('button', { name: 'Save' }).click();
		await expect(page.getByText('Saved.')).toBeVisible();
		await page.getByRole('button', { name: 'Test bucket' }).click();
		await expect(page.getByTestId('storage-test')).toContainText('InvalidAccessKeyId');

		// A new access key needs the secret again.
		await page.getByLabel('Access key ID').fill(accessKey);
		await page.getByRole('button', { name: 'Save' }).click();
		await expect(page.getByText('is required when the endpoint or access key changes')).toBeVisible();
		await page.getByLabel('Secret access key').fill('s3cret');
		await page.getByRole('button', { name: 'Save' }).click();
		await expect(page.getByText('Saved.')).toBeVisible();
		await page.getByRole('button', { name: 'Test bucket' }).click();
		await expect(page.getByTestId('storage-test')).toHaveText('Wrote, read back and deleted a test file.');

		await toBucket.click();
		await expect(page.getByTestId('storage-move')).toContainText(/Moved \d+ files? to the S3 bucket/, {
			timeout: 30_000
		});
		await expect(
			page.getByRole('heading', { name: 'Attachments are stored on the S3 bucket' })
		).toBeVisible();
		await expect(page.getByLabel('Bucket', { exact: true })).toHaveAttribute('readonly');
		for (const [key, obj] of s3.objects) {
			expect(obj.subarray(0, 4).toString(), key).toBe('LNA1'); // encrypted
		}

		await page.getByRole('button', { name: 'Move attachments back to this server' }).click();
		await expect(page.getByTestId('storage-move')).toContainText(/Moved \d+ files? to this server/, {
			timeout: 30_000
		});
		await expect(page.getByRole('heading', { name: 'Attachments are stored on this server' })).toBeVisible();
		expect(errors).toEqual([]);
	} finally {
		await s3.close();
	}
});
