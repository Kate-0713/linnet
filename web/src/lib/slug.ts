// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

/** Suggests a department slug from its name: "Side work – Client A" → "side-work-client-a". */
export function suggestSlug(name: string): string {
	return name
		.normalize('NFKD')
		.replace(/[̀-ͯ]/g, '')
		.toLowerCase()
		.replace(/[^a-z0-9]+/g, '-')
		.replace(/^-+|-+$/g, '')
		.slice(0, 63)
		.replace(/-+$/, '');
}

/** Suggests a ticket prefix from a department name: "Facilities" → "FAC", "Side work" → "SW". */
export function suggestPrefix(name: string): string {
	const words = name
		.normalize('NFKD')
		.replace(/[^A-Za-z0-9 ]/g, ' ')
		.split(/\s+/)
		.filter(Boolean);
	if (words.length === 0) return '';
	let p =
		words.length === 1
			? words[0].slice(0, 3)
			: words
					.map((w) => w[0])
					.join('')
					.slice(0, 4);
	p = p.toUpperCase();
	return /^[A-Z]/.test(p) ? p : `D${p}`.slice(0, 10);
}
