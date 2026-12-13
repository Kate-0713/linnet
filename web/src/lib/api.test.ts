// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { afterEach, describe, expect, it, vi } from 'vitest';
import {
	api,
	apiAll,
	ApiError,
	ifMatch,
	newIdempotencyKey,
	Retryable,
	setCsrfToken,
	setUnauthorizedHandler
} from './api.ts';

function respond(status: number, body?: unknown, type = 'application/json') {
	return vi.fn(
		async (_url: RequestInfo | URL, _init?: RequestInit) =>
			new Response(body === undefined ? null : JSON.stringify(body), {
				status,
				headers: body === undefined ? {} : { 'Content-Type': type }
			})
	);
}

afterEach(() => {
	setCsrfToken(null);
	setUnauthorizedHandler(null);
});

describe('api', () => {
	it('sends JSON and the CSRF token on unsafe requests only', async () => {
		setCsrfToken('tok');
		const f = respond(200, { ok: true });
		await api('POST', '/things', { a: 1 }, f);
		await api('GET', '/things', undefined, f);
		const [url, post] = f.mock.calls[0];
		const get = f.mock.calls[1][1]!;
		expect(url).toBe('/api/v1/things');
		expect(post!.headers).toMatchObject({ 'X-CSRF-Token': 'tok', 'Content-Type': 'application/json' });
		expect(post!.body).toBe('{"a":1}');
		expect(get.headers).not.toHaveProperty('X-CSRF-Token');
	});

	it('leaves Content-Type to the browser for uploads', async () => {
		const f = respond(201, {});
		await api('POST', '/x', new FormData(), f);
		expect(f.mock.calls[0][1]!.headers).not.toHaveProperty('Content-Type');
	});

	it('returns undefined for 204', async () => {
		expect(await api('DELETE', '/x', undefined, respond(204))).toBeUndefined();
	});

	it('turns problem JSON into ApiError with field errors', async () => {
		const f = respond(
			422,
			{ status: 422, detail: 'invalid', errors: { 'department.slug': 'is reserved' } },
			'application/problem+json'
		);
		const err = (await api('POST', '/setup', {}, f).catch((e: unknown) => e)) as ApiError;
		expect(err).toBeInstanceOf(ApiError);
		expect(err.status).toBe(422);
		expect(err.fields['department.slug']).toBe('is reserved');
	});

	it('reports network failures as ApiError 0', async () => {
		const f = vi.fn(async () => {
			throw new TypeError('offline');
		});
		const err = (await api('GET', '/x', undefined, f).catch((e: unknown) => e)) as ApiError;
		expect(err).toBeInstanceOf(ApiError);
		expect(err.status).toBe(0);
	});

	it('signals an expired session, but not for sign-in itself', async () => {
		const onUnauthorized = vi.fn();
		setUnauthorizedHandler(onUnauthorized);
		await api('GET', '/departments', undefined, respond(401, { detail: '' })).catch(() => {});
		await api('POST', '/auth/login', {}, respond(401, { detail: '' })).catch(() => {});
		expect(onUnauthorized).toHaveBeenCalledTimes(1);
	});
});

describe('apiAll', () => {
	it('follows next_cursor until the last page', async () => {
		const pages = [{ items: [1, 2], next_cursor: 'a/b' }, { items: [3], next_cursor: 'c' }, { items: [4] }];
		let i = 0;
		const f = vi.fn(
			async () =>
				new Response(JSON.stringify(pages[i++]), {
					status: 200,
					headers: { 'Content-Type': 'application/json' }
				})
		);
		const all = await apiAll<number>('/things?x=1', 50, f);
		expect(all.items).toEqual([1, 2, 3, 4]);
		const urls = f.mock.calls.map((c) => (c as unknown[])[0]);
		expect(urls).toEqual([
			'/api/v1/things?x=1&limit=200',
			'/api/v1/things?x=1&limit=200&cursor=a%2Fb',
			'/api/v1/things?x=1&limit=200&cursor=c'
		]);
	});

	it('stops after maxPages', async () => {
		const f = vi.fn(
			async () =>
				new Response(JSON.stringify({ items: [1], next_cursor: 'more' }), {
					status: 200,
					headers: { 'Content-Type': 'application/json' }
				})
		);
		expect((await apiAll<number>('/things', 3, f)).items).toEqual([1, 1, 1]);
	});
});

describe('retries', () => {
	it('formats If-Match', () => expect(ifMatch(12)).toEqual({ 'If-Match': '"v12"' }));

	it('makes distinct keys', () => {
		const a = newIdempotencyKey();
		expect(a).toMatch(/^[0-9a-f]{32}$/);
		expect(newIdempotencyKey()).not.toBe(a);
	});

	it('keeps the key only across unanswered tries', async () => {
		const r = new Retryable();
		const seen: string[] = [];
		const net = async (h: Record<string, string>) => {
			seen.push(h['Idempotency-Key']);
			throw new ApiError(0, 'offline');
		};
		await expect(r.run(net)).rejects.toThrow();
		await expect(r.run(net)).rejects.toThrow();
		expect(seen[0]).toBe(seen[1]);
		await r.run(async (h) => seen.push(h['Idempotency-Key']));
		expect(seen[2]).toBe(seen[0]);
		await r.run(async (h) => seen.push(h['Idempotency-Key']));
		expect(seen[3]).not.toBe(seen[0]);
		await expect(
			r.run(async (h) => {
				seen.push(h['Idempotency-Key']);
				throw new ApiError(422, 'bad');
			})
		).rejects.toThrow();
		await r.run(async (h) => seen.push(h['Idempotency-Key']));
		expect(seen[5]).not.toBe(seen[4]);
	});

	it('sends extra headers', async () => {
		const f = respond(200, {});
		await api('PATCH', '/t', {}, f, { 'If-Match': '"v1"' });
		expect((f.mock.calls[0][1]!.headers as Record<string, string>)['If-Match']).toBe('"v1"');
	});
});
