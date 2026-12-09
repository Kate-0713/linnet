// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later
// Applies the saved theme before the first paint. Mirrors src/lib/theme.ts.
(function () {
	try {
		var f = localStorage.getItem('linnet.theme');
		var m = localStorage.getItem('linnet.mode');
		var dark = m === 'dark' || (m !== 'light' && matchMedia('(prefers-color-scheme: dark)').matches);
		document.documentElement.dataset.theme =
			f === 'rosepine' ? (dark ? 'rosepine' : 'rosepine-dawn') : dark ? 'standard-dark' : 'standard-light';
	} catch (e) {
		document.documentElement.dataset.theme = 'standard-light';
	}
})();
