<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import '@fontsource-variable/inter';
	import '#lib/styles/tokens.css';
	import '#lib/styles/base.css';
	import { onMount, type Snippet } from 'svelte';
	import { appearance } from '#lib/appearance.svelte.ts';

	let { children }: { children: Snippet } = $props();
	onMount(() => appearance.init());
</script>

{@render children()}
