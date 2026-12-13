// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Just enough of S3 for the e2e tests, like internal/testutil/fakes3: one
// bucket, PUT, HEAD, GET (with ranges), list (V2) and DELETE, with the
// access key checked but not the signature.

import { createServer, type IncomingMessage, type ServerResponse } from 'node:http';
import type { AddressInfo } from 'node:net';

export const accessKey = 'AKIATEST';

export type FakeS3 = {
	url: string;
	objects: Map<string, Buffer>;
	close: () => Promise<void>;
};

function s3Error(res: ServerResponse, status: number, code: string) {
	res.writeHead(status, { 'Content-Type': 'application/xml' });
	res.end(
		`<?xml version="1.0" encoding="UTF-8"?><Error><Code>${code}</Code><Message>${code} (fake)</Message></Error>`
	);
}

// aws-chunked bodies: "<hex size>;chunk-signature=…\r\n<data>\r\n".
function unchunk(b: Buffer): Buffer {
	const out: Buffer[] = [];
	let i = 0;
	for (;;) {
		const nl = b.indexOf('\r\n', i);
		if (nl < 0) break;
		const size = parseInt(b.subarray(i, nl).toString().split(';')[0], 16);
		if (!size) break;
		out.push(b.subarray(nl + 2, nl + 2 + size));
		i = nl + 2 + size + 2;
	}
	return Buffer.concat(out);
}

async function body(req: IncomingMessage): Promise<Buffer> {
	const parts: Buffer[] = [];
	for await (const c of req) parts.push(c as Buffer);
	return Buffer.concat(parts);
}

const escape = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;');

export async function startFakeS3(bucket: string): Promise<FakeS3> {
	const objects = new Map<string, Buffer>();
	const server = createServer(async (req, res) => {
		if (!(req.headers.authorization ?? '').includes(`Credential=${accessKey}/`)) {
			return s3Error(res, 403, 'InvalidAccessKeyId');
		}
		const url = new URL(req.url ?? '/', 'http://x');
		const path = decodeURIComponent(url.pathname.slice(1));
		const slash = path.indexOf('/');
		const [b, key] = slash < 0 ? [path, ''] : [path.slice(0, slash), path.slice(slash + 1)];
		if (b !== bucket) return s3Error(res, 404, 'NoSuchBucket');
		const data = await body(req);
		if (req.method === 'PUT' && key) {
			const streaming = String(req.headers['x-amz-content-sha256'] ?? '').startsWith('STREAMING-');
			objects.set(key, streaming ? unchunk(data) : data);
			res.writeHead(200, { ETag: '"x"' });
			return res.end();
		}
		if ((req.method === 'GET' || req.method === 'HEAD') && key) {
			const obj = objects.get(key);
			if (!obj) {
				if (req.method === 'HEAD') {
					res.writeHead(404);
					return res.end();
				}
				return s3Error(res, 404, 'NoSuchKey');
			}
			const headers: Record<string, string> = {
				'Last-Modified': new Date('2026-12-01T00:00:00Z').toUTCString(),
				ETag: '"x"',
				'Content-Type': 'application/octet-stream'
			};
			let start = 0;
			let end = obj.length - 1;
			let status = 200;
			const range = req.headers.range;
			if (range) {
				const [s, e] = range.replace('bytes=', '').split('-');
				start = Number(s);
				if (e) end = Math.min(Number(e), obj.length - 1);
				headers['Content-Range'] = `bytes ${start}-${end}/${obj.length}`;
				status = 206;
			}
			headers['Content-Length'] = String(end - start + 1);
			res.writeHead(status, headers);
			return res.end(req.method === 'GET' ? obj.subarray(start, end + 1) : undefined);
		}
		if (req.method === 'GET' && !key) {
			const prefix = url.searchParams.get('prefix') ?? '';
			const keys = [...objects.keys()].filter((k) => k.startsWith(prefix)).sort();
			const contents = keys
				.map(
					(k) =>
						`<Contents><Key>${escape(k)}</Key><LastModified>2026-12-01T00:00:00Z</LastModified><Size>${objects.get(k)!.length}</Size></Contents>`
				)
				.join('');
			res.writeHead(200, { 'Content-Type': 'application/xml' });
			return res.end(
				`<ListBucketResult><Name>${bucket}</Name><Prefix>${escape(prefix)}</Prefix><KeyCount>${keys.length}</KeyCount><IsTruncated>false</IsTruncated>${contents}</ListBucketResult>`
			);
		}
		if (req.method === 'DELETE' && key) {
			objects.delete(key);
			res.writeHead(204);
			return res.end();
		}
		s3Error(res, 501, 'NotImplemented');
	});
	await new Promise<void>((r) => server.listen(0, '127.0.0.1', r));
	const { port } = server.address() as AddressInfo;
	return {
		url: `http://127.0.0.1:${port}`,
		objects,
		close: () => new Promise((r) => server.close(() => r()))
	};
}
