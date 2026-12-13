<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	// HTML rendered by the server from Markdown with goldmark and sanitised
	// by bluemonday; the page's CSP blocks scripts besides.
	let { html }: { html: string } = $props();
</script>

<div class="prose">
	<!-- eslint-disable-next-line svelte/no-at-html-tags -->
	{@html html}
</div>

<style>
	.prose {
		line-height: 1.6;
		overflow-wrap: anywhere;
	}
	.prose :global(p) {
		margin: 0 0 0.75em;
	}
	.prose :global(> :last-child) {
		margin-bottom: 0;
	}
	.prose :global(pre) {
		background: var(--raised);
		padding: 10px 12px;
		border-radius: var(--radius);
		overflow-x: auto;
	}
	.prose :global(code) {
		font-family: var(--mono);
		font-size: 0.92em;
	}
	.prose :global(blockquote) {
		margin: 0 0 0.75em;
		padding-left: 12px;
		border-left: 3px solid var(--border-strong);
		color: var(--muted);
	}
	.prose :global(ul),
	.prose :global(ol) {
		padding-left: 22px;
		margin: 0 0 0.75em;
	}
	.prose :global(img) {
		max-width: 100%;
		height: auto;
	}
	.prose :global(table) {
		border-collapse: collapse;
	}
	.prose :global(th),
	.prose :global(td) {
		border: 1px solid var(--border);
		padding: 4px 8px;
	}
</style>
