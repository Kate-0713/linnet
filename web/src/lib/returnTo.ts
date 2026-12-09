// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

/**
 * Keeps a post-sign-in destination on this site, like the server's
 * sso.SafeReturnTo: a path starting with a single "/", or "/".
 */
export function safeReturnTo(p: string | null | undefined): string {
	if (
		!p ||
		p.length > 512 ||
		p[0] !== '/' ||
		p.startsWith('//') ||
		p.startsWith('/\\') ||
		/[\r\n\t\\]/.test(p)
	) {
		return '/';
	}
	return p;
}

/** The sign-in page, coming back to path afterwards. */
export function loginHref(path: string): string {
	const back = safeReturnTo(path);
	return back === '/' ? '/login' : `/login?return_to=${encodeURIComponent(back)}`;
}
