<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import SideNav from '#lib/shell/SideNav.svelte';
	import '#lib/styles/settings.css';
	import type { LayoutData } from './$types';

	let { data, children }: { data: LayoutData; children: Snippet } = $props();
</script>

<div class="settings">
	<SideNav
		title="{data.department.name} settings"
		back={{ href: `/${data.department.slug}/tickets`, label: 'Back to tickets' }}
		items={data.sections}
	/>
	<main class="settings-main">{@render children()}</main>
</div>
