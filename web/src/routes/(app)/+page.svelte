<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();

	onMount(() => {
		const first = data.departments[0];
		if (first) goto(`/${first.slug}/tickets`, { replaceState: true });
	});
</script>

<svelte:head><title>Linnet</title></svelte:head>

{#if data.departments.length === 0}
	<main class="empty">
		<h1>You're not in any department yet</h1>
		<p>Ask an administrator to add you to one, then sign in again.</p>
	</main>
{/if}

<style>
	.empty {
		margin: 80px auto;
		max-width: 480px;
		text-align: center;
		padding: 0 20px;
	}
	h1 {
		font-size: 20px;
		margin-bottom: 8px;
	}
	p {
		color: var(--muted);
		margin: 0;
	}
</style>
