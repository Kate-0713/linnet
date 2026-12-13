// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import { collapse, diffLines, fileMarkdown, revisionFiles, type ArticleFile } from './kb.ts';

const short = (from: string, to: string) =>
	diffLines(from, to).map((l) => ({ same: ' ', added: '+', removed: '-' })[l.kind] + l.text);

describe('diffLines', () => {
	it.each([
		['a\nb\nc', 'a\nb\nc', [' a', ' b', ' c']],
		['a\nb\nc', 'a\nB\nc', [' a', '-b', '+B', ' c']],
		['a\nc', 'a\nb\nc', [' a', '+b', ' c']],
		['a\nb\nc', 'a\nc', [' a', '-b', ' c']],
		['a\nb', 'b\na', ['-a', ' b', '+a']],
		['', 'a', ['+a']],
		['a', '', ['-a']],
		['a\r\nb', 'a\nb', [' a', ' b']],
		['a\na', 'a', [' a', '-a']]
	])('%j → %j', (from, to, want) => expect(short(from, to)).toEqual(want));

	it('shows a huge rewrite as two blocks rather than hanging', () => {
		const lines = (p: string) => Array.from({ length: 3000 }, (_, i) => p + i).join('\n');
		const out = diffLines(lines('a'), lines('b'));
		expect(out).toHaveLength(6000);
		expect(out[0].kind).toBe('removed');
		expect(out[5999].kind).toBe('added');
	});
});

describe('collapse', () => {
	it('keeps context around changes and counts what it hides', () => {
		const from = ['1', '2', '3', '4', '5', '6', '7'].join('\n');
		const to = ['1', '2', '3', 'four', '5', '6', '7'].join('\n');
		expect(collapse(diffLines(from, to), 1)).toEqual([
			{ kind: 'skipped', count: 2 },
			{ kind: 'same', text: '3' },
			{ kind: 'removed', text: '4' },
			{ kind: 'added', text: 'four' },
			{ kind: 'same', text: '5' },
			{ kind: 'skipped', count: 2 }
		]);
	});
});

const file = (id: string, filename: string, content_type = 'text/plain'): ArticleFile => ({
	id,
	filename,
	content_type,
	size: 1
});

describe('files', () => {
	it('embeds images and links other files, escaping the name', () => {
		expect(fileMarkdown(file('1', 'a.png', 'image/png'), '/f/1')).toBe('![a.png](/f/1)');
		expect(fileMarkdown(file('2', 'log [old].txt'), '/f/2')).toBe('[log \\[old\\].txt](/f/2)');
	});

	it('keeps a dropped file the text still links to', () => {
		const files = [file('a', 'a.txt'), file('b', 'b.txt'), file('c', 'c.txt')];
		expect(revisionFiles('see [b](/x/files/b)', files, new Set(['b', 'c']))).toEqual(['a', 'b']);
	});
});
