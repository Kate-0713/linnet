// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig } from 'vitest/config';

export default defineConfig({
	plugins: [
		sveltekit({
			// A single-page app: the Go binary embeds the build and serves
			// 200.html for every path that isn't a file. The
			// Content-Security-Policy is set there too, from the built page.
			adapter: adapter({ pages: 'build', assets: 'build', fallback: '200.html' })
		})
	],
	server: {
		// `npm run dev` talks to a Linnet server on :8080 (`make run`).
		proxy: { '/api': { target: process.env.LINNET_API ?? 'http://localhost:8080' } }
	},
	test: { include: ['src/**/*.test.ts'], environment: 'node' }
});
