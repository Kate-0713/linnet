// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Starts the real binary on an empty data directory. Used by globalSetup
// for the shared instance, and by tests that need an instance of their own
// (first-run setup).

import { spawn } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';

export type Linnet = {
	baseURL: string;
	/** The one-time setup token from the server log. */
	setupToken: string;
	/** For tests that need a database state the API can't make. */
	dataDir: string;
	stop: () => Promise<void>;
};

export async function startLinnet(port: number): Promise<Linnet> {
	const baseURL = `http://localhost:${port}`;
	const bin = resolve(process.env.LINNET_E2E_BIN ?? resolve(import.meta.dirname, '../../bin/linnet'));
	const dataDir = mkdtempSync(join(tmpdir(), 'linnet-e2e-'));
	const server = spawn(bin, ['serve'], {
		env: {
			...process.env,
			LINNET_BASE_URL: baseURL,
			LINNET_LISTEN_ADDR: `127.0.0.1:${port}`,
			LINNET_DATA_DIR: dataDir,
			LINNET_SECRET_KEY: randomBytes(48).toString('base64'),
			// Never ask the real GitHub: nothing listens here, so checks fail fast.
			LINNET_RELEASE_API: 'http://127.0.0.1:9'
		},
		stdio: ['ignore', 'ignore', 'pipe']
	});
	const stop = async () => {
		if (server.exitCode === null) {
			server.kill('SIGTERM');
			await new Promise((r) => server.once('exit', r));
		}
		rmSync(dataDir, { recursive: true, force: true });
	};

	let log = '';
	try {
		const setupToken = await new Promise<string>((ok, fail) => {
			server.stderr!.on('data', (b: Buffer) => {
				log += b.toString();
				const m = /"setup_token":"([^"]+)"/.exec(log);
				if (m) ok(m[1]);
			});
			server.on('error', fail);
			server.on('exit', (code) => fail(new Error(`linnet exited (${code}) before setup:\n${log}`)));
			setTimeout(() => fail(new Error(`no setup token within 15 s:\n${log}`)), 15_000);
		});
		return { baseURL, setupToken, dataDir, stop };
	} catch (e) {
		await stop();
		throw e;
	}
}
