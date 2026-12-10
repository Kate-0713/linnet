// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Starts the real binary on an empty data directory and seeds it through
// the API the way a new admin would: setup, two-factor enrolment (the
// System admin role requires it), a second department and a ticket. The
// signed-in admin session is saved for the tests. Returns the teardown.

import { spawn } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { randomBytes } from 'node:crypto';
import { request, type FullConfig } from '@playwright/test';
import { totp } from './totp.ts';

export const adminState = resolve(import.meta.dirname, '.auth/admin.json');
export const admin = { username: 'e2e-admin', password: 'e2e admin password that is long' };

export default async function globalSetup(config: FullConfig) {
	const baseURL = config.projects[0].use.baseURL!;
	const bin = resolve(process.env.LINNET_E2E_BIN ?? resolve(import.meta.dirname, '../../bin/linnet'));
	const dataDir = mkdtempSync(join(tmpdir(), 'linnet-e2e-'));

	const server = spawn(bin, ['serve'], {
		env: {
			...process.env,
			LINNET_BASE_URL: baseURL,
			LINNET_LISTEN_ADDR: `127.0.0.1:${new URL(baseURL).port}`,
			LINNET_DATA_DIR: dataDir,
			LINNET_SECRET_KEY: randomBytes(48).toString('base64')
		},
		stdio: ['ignore', 'ignore', 'pipe']
	});
	let log = '';
	const token = new Promise<string>((ok, fail) => {
		server.stderr!.on('data', (b: Buffer) => {
			log += b.toString();
			const m = /"setup_token":"([^"]+)"/.exec(log);
			if (m) ok(m[1]);
		});
		server.on('error', fail);
		server.on('exit', (code) => fail(new Error(`linnet exited (${code}) before setup:\n${log}`)));
		setTimeout(() => fail(new Error(`no setup token within 15 s:\n${log}`)), 15_000);
	});
	const teardown = async () => {
		server.kill('SIGTERM');
		await new Promise((r) => (server.exitCode === null ? server.once('exit', r) : r(null)));
		rmSync(dataDir, { recursive: true, force: true });
	};

	try {
		const api = await request.newContext({ baseURL });
		const call = async (method: string, path: string, data?: unknown, csrf?: string) => {
			const res = await api.fetch(`/api/v1${path}`, {
				method,
				data,
				headers: csrf ? { 'X-CSRF-Token': csrf } : {}
			});
			if (!res.ok()) throw new Error(`${method} ${path}: ${res.status()} ${await res.text()}`);
			return res.status() === 204 ? null : res.json();
		};

		const sess = await call('POST', '/setup', {
			setup_token: await token,
			username: admin.username,
			display_name: 'E2E Admin',
			password: admin.password,
			department: { name: 'IT Support', slug: 'it', ticket_prefix: 'IT' }
		});
		const csrf: string = sess.csrf_token;
		const { secret } = await call('POST', '/auth/mfa/totp', { password: admin.password }, csrf);
		await call('POST', '/auth/mfa/totp/confirm', { code: totp(secret) }, csrf);
		if ((await call('GET', '/auth/session')).mfa_enrolment_required) {
			throw new Error('two-factor enrolment did not complete');
		}

		await call(
			'POST',
			'/departments',
			{ name: 'Facilities', slug: 'facilities', ticket_prefix: 'FAC' },
			csrf
		);
		const { items } = await call('GET', '/departments');
		const it = items.find((d: { slug: string }) => d.slug === 'it');
		await call(
			'POST',
			`/departments/${it.id}/tickets`,
			{
				title: 'Printer on floor 2 is jammed',
				description_md: 'Paper tray 3.',
				impact: 'medium',
				urgency: 'medium'
			},
			csrf
		);

		mkdirSync(resolve(import.meta.dirname, '.auth'), { recursive: true });
		await api.storageState({ path: adminState });
		await api.dispose();
	} catch (e) {
		await teardown();
		throw e;
	}
	return teardown;
}
