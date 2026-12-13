<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import '#lib/styles/templates.css';

	let { children }: { children: Snippet } = $props();
</script>

<main class="templates-page">{@render children()}</main>
