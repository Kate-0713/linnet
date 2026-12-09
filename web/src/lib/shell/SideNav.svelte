<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { page } from '$app/state';

	// The sidebar of a settings area: a way back, a heading and links. A
	// link is current when the path starts with its href.
	let {
		title,
		back,
		items
	}: {
		title: string;
		back: { href: string; label: string } | null;
		items: { href: string; label: string }[];
	} = $props();
	const current = (href: string) => page.url.pathname === href || page.url.pathname.startsWith(href + '/');
</script>

<nav aria-label={title}>
	{#if back}
		<a class="back" href={back.href}>
			<svg
				width="14"
				height="14"
				viewBox="0 0 24 24"
				fill="none"
				stroke="currentColor"
				stroke-width="2"
				aria-hidden="true"
			>
				<path d="m15 18-6-6 6-6" />
			</svg>{back.label}
		</a>
	{/if}
	<div class="group">
		<h2>{title}</h2>
		{#each items as i (i.href)}
			<a href={i.href} aria-current={current(i.href) ? 'page' : undefined}>{i.label}</a>
		{/each}
	</div>
</nav>

<style>
	nav {
		flex: 1 1 220px;
		max-width: 260px;
		padding: 20px 12px;
		border-right: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	.back {
		display: flex;
		align-items: center;
		gap: 6px;
		padding: 0 10px;
		color: var(--muted);
		text-decoration: none;
	}
	.back:hover {
		color: var(--text);
	}
	.group {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	h2 {
		font-size: 12px;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.06em;
		color: var(--muted);
		padding: 0 10px 6px;
	}
	.group a {
		padding: 8px 10px;
		border-radius: 6px;
		color: var(--text);
		text-decoration: none;
	}
	.group a:hover {
		background: var(--raised);
	}
	.group a[aria-current='page'] {
		background: var(--accent-soft);
		color: var(--accent-strong);
		font-weight: 600;
	}
	@media (max-width: 720px) {
		nav {
			max-width: none;
			border-right: 0;
			border-bottom: 1px solid var(--border);
		}
		.group {
			flex-direction: row;
			flex-wrap: wrap;
		}
		h2 {
			width: 100%;
		}
	}
</style>
