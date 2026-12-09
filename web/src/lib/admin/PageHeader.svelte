<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { Snippet } from 'svelte';

	let {
		title,
		description = '',
		actions
	}: { title: string; description?: string; actions?: Snippet } = $props();
</script>

<div class="head">
	<div class="text">
		<h1>{title}</h1>
		{#if description}<p>{description}</p>{/if}
	</div>
	{#if actions}<div class="actions">{@render actions()}</div>{/if}
</div>

<style>
	.head {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: 16px;
		flex-wrap: wrap;
	}
	.text {
		display: flex;
		flex-direction: column;
		gap: 6px;
		max-width: 720px;
	}
	h1 {
		font-size: 22px;
		font-weight: 600;
	}
	p {
		margin: 0;
		color: var(--muted);
		line-height: 1.5;
	}
	.actions {
		display: flex;
		gap: 8px;
		flex-wrap: wrap;
	}
</style>
