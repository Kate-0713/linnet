// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// A small client for Linnet's /api/v1. The UI uses the same API as any
// other client; the session cookie is sent automatically, and unsafe
// requests carry the session's CSRF token.

/** An error response, parsed from RFC 9457 problem JSON. */
export class ApiError extends Error {
	status: number;
	detail: string;
	/** Field errors from a 422, keyed by field name ("department.slug"). */
	fields: Record<string, string>;

	constructor(status: number, detail: string, fields: Record<string, string> = {}) {
		super(detail || `request failed (${status})`);
		this.status = status;
		this.detail = detail;
		this.fields = fields;
	}
}

let csrfToken: string | null = null;
let onUnauthorized: (() => void) | null = null;

/**
 * Called when a signed-in request gets a 401: the session expired or was
 * ended elsewhere. The app sends the person back to sign in.
 */
export function setUnauthorizedHandler(fn: (() => void) | null) {
	onUnauthorized = fn;
}

/** Sets the CSRF token from the current session (null after sign-out). */
export function setCsrfToken(token: string | null) {
	csrfToken = token;
}

const unsafe = new Set(['POST', 'PUT', 'PATCH', 'DELETE']);

type Fetch = typeof fetch;

/**
 * Calls the API. Bodies are JSON (or FormData for uploads). Resolves with
 * the decoded JSON, or undefined for 204. Rejects with ApiError.
 */
export async function api<T = unknown>(
	method: string,
	path: string,
	body?: unknown,
	fetcher: Fetch = fetch
): Promise<T> {
	const headers: Record<string, string> = { Accept: 'application/json' };
	let payload: BodyInit | undefined;
	if (body instanceof FormData) {
		payload = body;
	} else if (body !== undefined) {
		headers['Content-Type'] = 'application/json';
		payload = JSON.stringify(body);
	}
	if (unsafe.has(method) && csrfToken) {
		headers['X-CSRF-Token'] = csrfToken;
	}
	let res: Response;
	try {
		res = await fetcher(`/api/v1${path}`, { method, headers, body: payload, credentials: 'same-origin' });
	} catch {
		throw new ApiError(0, 'Linnet could not be reached. Check your connection and try again.');
	}
	if (res.status === 204) {
		return undefined as T;
	}
	const type = res.headers.get('Content-Type') ?? '';
	const data = type.includes('json') ? await res.json().catch(() => ({})) : {};
	if (res.status === 401 && onUnauthorized && !path.startsWith('/auth/')) {
		onUnauthorized();
	}
	if (!res.ok) {
		const fields =
			typeof data.errors === 'object' && data.errors ? (data.errors as Record<string, string>) : {};
		throw new ApiError(res.status, typeof data.detail === 'string' ? data.detail : '', fields);
	}
	return data as T;
}
