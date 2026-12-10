// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Browser tests against the real binary (`make e2e`). globalSetup starts
// Linnet on a fresh data directory, seeds it through the API, and stops it
// afterwards; see e2e/global-setup.ts.

import { defineConfig, devices } from '@playwright/test';

export const port = Number(process.env.LINNET_E2E_PORT ?? 18080);

export default defineConfig({
	testDir: 'e2e',
	globalSetup: './e2e/global-setup.ts',
	// One server, one database: tests share it, so run them in order.
	workers: 1,
	fullyParallel: false,
	forbidOnly: !!process.env.CI,
	retries: 0,
	reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
	use: {
		baseURL: `http://localhost:${port}`,
		trace: 'retain-on-failure',
		...devices['Desktop Chrome'],
		launchOptions: {
			// Where Playwright's own browser doesn't run (NixOS) or can't be
			// downloaded, point this at an installed Chrome or Chromium.
			executablePath: process.env.LINNET_E2E_CHROME || undefined
		}
	}
});
