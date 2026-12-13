// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Knowledge base articles, mirroring /api/v1/departments/{dept}/kb (ADR 34).

export type Visibility = 'internal' | 'requesters';

export const visibilityLabels: Record<Visibility, string> = {
	internal: 'Staff only',
	requesters: 'Everyone in the department'
};

export type ArticleFile = { id: string; filename: string; content_type: string; size: number };

export type Author = { id: string; display_name: string };

export type RevisionBrief = { number: number; title: string; author: Author; created_at: string };

export type Revision = RevisionBrief & { body_md: string; body_html: string; files: ArticleFile[] };

export type Article = {
	id: string;
	slug?: string;
	visibility: Visibility;
	category_id: string | null;
	category_name?: string;
	published_at: string | null;
	created_at: string;
	published: Revision | null;
	/** Only for those who can edit. */
	latest?: Revision;
	archived?: boolean;
};

export type ArticleSummary = {
	id: string;
	slug?: string;
	title: string;
	visibility: Visibility;
	category_id: string | null;
	category_name?: string;
	published_at: string | null;
	draft?: boolean;
	archived?: boolean;
};

export const MAX_FILE_SIZE = 25 * 1024 * 1024;

export function filePath(deptId: string, articleId: string, fileId: string): string {
	return `/api/v1/departments/${deptId}/kb/articles/${articleId}/files/${fileId}`;
}

/** Markdown that shows an image, or links to any other file. */
export function fileMarkdown(f: ArticleFile, url: string): string {
	const name = f.filename.replace(/[\\[\]]/g, '\\$&');
	return `${f.content_type.startsWith('image/') ? '!' : ''}[${name}](${url})`;
}

/**
 * The files a new revision uses: those kept, and any the text links to
 * (dropping one would break it for readers).
 */
export function revisionFiles(body: string, files: ArticleFile[], dropped: ReadonlySet<string>): string[] {
	return files.filter((f) => !dropped.has(f.id) || body.includes(`/files/${f.id}`)).map((f) => f.id);
}

export type DiffLine = { kind: 'same' | 'added' | 'removed'; text: string };

// The longest common subsequence table is rows × columns; past this the
// changed middle is shown as one block removed and one added.
const MAX_DIFF_CELLS = 4_000_000;

/** A line diff from one text to another. */
export function diffLines(from: string, to: string): DiffLine[] {
	const a = from === '' ? [] : from.split(/\r?\n/);
	const b = to === '' ? [] : to.split(/\r?\n/);
	let start = 0;
	while (start < a.length && start < b.length && a[start] === b[start]) start++;
	let end = 0;
	while (
		end < a.length - start &&
		end < b.length - start &&
		a[a.length - 1 - end] === b[b.length - 1 - end]
	) {
		end++;
	}
	const same = (text: string): DiffLine => ({ kind: 'same', text });
	const removed = (text: string): DiffLine => ({ kind: 'removed', text });
	const added = (text: string): DiffLine => ({ kind: 'added', text });
	const x = a.slice(start, a.length - end);
	const y = b.slice(start, b.length - end);
	const out = a.slice(0, start).map(same);

	if (x.length * y.length > MAX_DIFF_CELLS) {
		out.push(...x.map(removed), ...y.map(added));
	} else {
		// common[i][j] is the length of the longest common subsequence of
		// x[i:] and y[j:].
		const width = y.length + 1;
		const common = new Uint32Array((x.length + 1) * width);
		for (let i = x.length - 1; i >= 0; i--) {
			for (let j = y.length - 1; j >= 0; j--) {
				common[i * width + j] =
					x[i] === y[j]
						? common[(i + 1) * width + j + 1] + 1
						: Math.max(common[(i + 1) * width + j], common[i * width + j + 1]);
			}
		}
		let i = 0;
		let j = 0;
		while (i < x.length && j < y.length) {
			if (x[i] === y[j]) {
				out.push(same(x[i]));
				i++;
				j++;
			} else if (common[(i + 1) * width + j] >= common[i * width + j + 1]) {
				out.push(removed(x[i++]));
			} else {
				out.push(added(y[j++]));
			}
		}
		out.push(...x.slice(i).map(removed), ...y.slice(j).map(added));
	}
	out.push(...a.slice(a.length - end).map(same));
	return out;
}

export type DiffBlock = DiffLine | { kind: 'skipped'; count: number };

/** Hides long unchanged runs, keeping a few lines around each change. */
export function collapse(lines: DiffLine[], context = 3): DiffBlock[] {
	const keep = lines.map(() => false);
	lines.forEach((l, i) => {
		if (l.kind === 'same') return;
		for (let j = Math.max(0, i - context); j <= Math.min(lines.length - 1, i + context); j++) keep[j] = true;
	});
	const out: DiffBlock[] = [];
	let skipped = 0;
	lines.forEach((l, i) => {
		if (!keep[i]) {
			skipped++;
			return;
		}
		if (skipped) out.push({ kind: 'skipped', count: skipped });
		skipped = 0;
		out.push(l);
	});
	if (skipped) out.push({ kind: 'skipped', count: skipped });
	return out;
}

/** An article on a ticket, as the viewer may see it. */
export type LinkedArticle = {
	id: string;
	/** The newest title for editors, which may not be published yet. */
	title: string;
	visibility: Visibility;
	published: boolean;
	archived?: boolean;
};

export type Suggestion = { id: string; title: string };

/** Whether requesters can open it, so a public reply may link to it. */
export function shareable(a: { visibility: Visibility; published: boolean; archived?: boolean }): boolean {
	return a.visibility === 'requesters' && a.published && !a.archived;
}

/** A Markdown link to an article. The address is absolute, to work in email. */
export function articleMarkdown(origin: string, slug: string, id: string, title: string): string {
	return `[${title.replace(/[\\[\]`*_<]/g, '\\$&')}](${origin}/${slug}/kb/${id})`;
}

/** The first article the text links to that requesters can't open. */
export function unshareableLink(body: string, links: LinkedArticle[]): LinkedArticle | undefined {
	return links.find((l) => !shareable(l) && body.includes(`/kb/${l.id}`));
}

/** The words of a ticket search, without its status:, tag: and other filters. */
export function articleQuery(q: string): string {
	return q
		.replace(/(^|\s)-?[a-z_]+:("[^"]*"?|\S*)/gi, ' ')
		.replace(/\s+/g, ' ')
		.trim();
}

/** Cuts text to at most max bytes of UTF-8, between characters. */
export function limitBytes(text: string, max: number): string {
	const encoder = new TextEncoder();
	let out = '';
	let size = 0;
	for (const ch of text) {
		size += encoder.encode(ch).length;
		if (size > max) break;
		out += ch;
	}
	return out;
}
