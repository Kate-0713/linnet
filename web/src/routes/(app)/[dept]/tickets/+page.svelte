<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
</script>

<svelte:head><title>Tickets · {data.department.name} · Linnet</title></svelte:head>

<!-- The ticket list arrives in the next slice. -->
<main class="page">
	<h1>{data.department.name}</h1>
	<p>Tickets for {data.department.name} will appear here.</p>
</main>

<style>
	.page {
		padding: 24px 28px;
	}
	h1 {
		font-size: 22px;
		font-weight: 600;
		margin-bottom: 8px;
	}
	p {
		color: var(--muted);
		margin: 0;
	}
</style>
