// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Reviewing a custom role's new permissions (ADR 32). A role only has some
// after an upgrade, so this uses an instance of its own and writes that
// state into its database.

import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { expect, test } from '@playwright/test';
import { startLinnet, type Linnet } from './server.ts';
import { totp } from './totp.ts';
import { watchErrors } from './util.ts';

const port = Number(process.env.LINNET_E2E_PORT ?? 18080) + 2;
let linnet: Linnet;

test.use({ storageState: { cookies: [], origins: [] } });
test.beforeAll(async () => {
	linnet = await startLinnet(port);
});
test.afterAll(async () => {
	await linnet?.stop();
});

test('new permissions are offered, not granted, until an admin decides', async ({ page }) => {
	const errors = watchErrors(page);
	let csrf = '';
	async function call(method: string, path: string, data?: unknown) {
		const res = await page.request.fetch(`${linnet.baseURL}/api/v1${path}`, {
			method,
			data,
			headers: csrf ? { 'X-CSRF-Token': csrf } : {}
		});
		expect(res.ok(), `${method} ${path}: ${res.status()}`).toBeTruthy();
		return res.status() === 204 ? null : res.json();
	}
	const password = 'e2e roles password that is long';
	const sess = await call('POST', '/setup', {
		setup_token: linnet.setupToken,
		username: 'roles-admin',
		display_name: 'Roles Admin',
		password,
		department: { name: 'IT Support', slug: 'it', ticket_prefix: 'IT' }
	});
	csrf = sess.csrf_token;
	const { secret } = await call('POST', '/auth/mfa/totp', { password });
	await call('POST', '/auth/mfa/totp/confirm', { code: totp(secret) });
	const role = await call('POST', '/roles', {
		name: 'Triage',
		scope: 'department',
		permissions: ['ticket.read']
	});

	// As if the role had been made before these two permissions existed.
	const db = new DatabaseSync(join(linnet.dataDir, 'linnet.db'));
	db.exec('PRAGMA busy_timeout = 5000');
	db.prepare(
		`UPDATE roles SET reviewed_permissions =
		   (SELECT json_group_array(value) FROM json_each(reviewed_permissions)
		    WHERE value NOT IN ('kb.write', 'change.approve'))
		 WHERE id = ?`
	).run(role.id);
	db.close();

	await page.goto(`${linnet.baseURL}/admin/roles?role=${role.id}`);
	await expect(page.getByRole('link', { name: /Triage.*new permissions to review/ })).toBeVisible();
	const review = page.getByRole('group', { name: 'New permissions' });
	await expect(review.getByRole('checkbox')).toHaveCount(2);
	for (const box of await review.getByRole('checkbox').all()) await expect(box).not.toBeChecked();

	await review.getByRole('checkbox', { name: /kb\.write/ }).check();
	await review.getByRole('button', { name: 'Add ticked, dismiss the rest' }).click();
	await expect(review).toHaveCount(0);
	await page.reload();
	await expect(review).toHaveCount(0);

	const { items } = await call('GET', '/roles');
	const after = items.find((r: { id: string }) => r.id === role.id);
	expect(after.permissions).toEqual(['kb.write', 'ticket.read']);
	expect(after.new_permissions).toEqual([]);
	expect(errors).toEqual([]);
});
