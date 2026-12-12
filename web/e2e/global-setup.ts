// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Starts the shared instance and seeds it through the API: the admin (with
// two-factor, which System admin requires), a second department, a ticket,
// and two people in IT: Tess, a technician, and Rory, a requester. Their
// signed-in sessions are saved for the tests. Returns the teardown.

import { mkdirSync } from 'node:fs';
import { resolve } from 'node:path';
import { request, type APIRequestContext, type FullConfig } from '@playwright/test';
import { startLinnet } from './server.ts';
import { totp } from './totp.ts';

const auth = resolve(import.meta.dirname, '.auth');
export const adminState = resolve(auth, 'admin.json');
export const techState = resolve(auth, 'tess.json');
export const requesterState = resolve(auth, 'rory.json');
export const admin = { username: 'e2e-admin', password: 'e2e admin password that is long' };
export const tech = { username: 'tess', name: 'Tess Tech', password: 'a long password for tess' };
export const requester = { username: 'rory', name: 'Rory Requester', password: 'a long password for rory' };

/** Calls the API, failing on any non-2xx answer. */
export function caller(api: APIRequestContext, csrf?: string) {
	return async (method: string, path: string, data?: unknown) => {
		const res = await api.fetch(`/api/v1${path}`, {
			method,
			data,
			headers: csrf ? { 'X-CSRF-Token': csrf } : {}
		});
		if (!res.ok()) throw new Error(`${method} ${path}: ${res.status()} ${await res.text()}`);
		return res.status() === 204 ? null : res.json();
	};
}

/** Signs a local account without two-factor in and saves its session. */
async function signIn(baseURL: string, who: { username: string; password: string }, path: string) {
	const api = await request.newContext({ baseURL });
	await caller(api)('POST', '/auth/login', { username: who.username, password: who.password });
	await api.storageState({ path });
	await api.dispose();
}

export default async function globalSetup(config: FullConfig) {
	const port = Number(new URL(config.projects[0].use.baseURL!).port);
	const linnet = await startLinnet(port);
	try {
		const { baseURL } = linnet;
		const api = await request.newContext({ baseURL });
		const sess = await caller(api)('POST', '/setup', {
			setup_token: linnet.setupToken,
			username: admin.username,
			display_name: 'E2E Admin',
			password: admin.password,
			department: { name: 'IT Support', slug: 'it', ticket_prefix: 'IT' }
		});
		const call = caller(api, sess.csrf_token);
		const { secret } = await call('POST', '/auth/mfa/totp', { password: admin.password });
		await call('POST', '/auth/mfa/totp/confirm', { code: totp(secret) });
		if ((await call('GET', '/auth/session')).mfa_enrolment_required) {
			throw new Error('two-factor enrolment did not complete');
		}

		await call('POST', '/departments', { name: 'Facilities', slug: 'facilities', ticket_prefix: 'FAC' });
		const { items } = await call('GET', '/departments');
		const it = items.find((d: { slug: string }) => d.slug === 'it');
		await call('POST', `/departments/${it.id}/tickets`, {
			title: 'Printer on floor 2 is jammed',
			description_md: 'Paper tray 3.',
			impact: 'medium',
			urgency: 'medium'
		});

		// Tess and Rory: invited, password set through their link, added to IT.
		const roles = (await call('GET', '/roles')).items as { id: string; key?: string }[];
		const roleID = (key: string) => roles.find((r) => r.key === key)!.id;
		for (const [who, role] of [
			[tech, 'technician'],
			[requester, 'requester']
		] as const) {
			const { link } = await call('POST', '/users', {
				username: who.username,
				display_name: who.name,
				email: `${who.username}@example.test`
			});
			const token = new URL(link.url).hash.replace(/^#token=/, '');
			await caller(await request.newContext({ baseURL }))('POST', '/auth/links/redeem', {
				token,
				password: who.password
			});
			await call('POST', `/departments/${it.id}/members`, { username: who.username, role_id: roleID(role) });
		}

		mkdirSync(auth, { recursive: true });
		await api.storageState({ path: adminState });
		await api.dispose();
		await signIn(baseURL, tech, techState);
		await signIn(baseURL, requester, requesterState);
	} catch (e) {
		await linnet.stop();
		throw e;
	}
	return linnet.stop;
}
