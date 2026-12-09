<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import Logo from './Logo.svelte';

	let {
		title,
		subtitle = '',
		width = 400,
		children,
		footer
	}: {
		title: string;
		subtitle?: string;
		width?: number;
		children: Snippet;
		footer?: Snippet;
	} = $props();
</script>

<svelte:head><title>{title} · Linnet</title></svelte:head>

<div class="page">
	<div class="brand"><Logo size={28} /></div>
	<main class="card" style:max-width="{width}px">
		<div class="heading">
			<h1>{title}</h1>
			{#if subtitle}<p>{subtitle}</p>{/if}
		</div>
		{@render children()}
	</main>
	{#if footer}<div class="footer">{@render footer()}</div>{/if}
</div>

<style>
	.page {
		min-height: 100vh;
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		gap: 24px;
		padding: 48px 20px;
	}
	.brand :global(.logo) {
		font-size: 22px;
	}
	.card {
		width: 100%;
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--radius-lg);
		padding: 32px;
		display: flex;
		flex-direction: column;
		gap: 20px;
	}
	.heading {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	h1 {
		font-size: 22px;
		font-weight: 600;
	}
	p {
		margin: 0;
		color: var(--muted);
	}
	.footer {
		font-size: 13px;
		color: var(--muted);
	}
	@media (max-width: 480px) {
		.card {
			padding: 24px 20px;
		}
	}
</style>
