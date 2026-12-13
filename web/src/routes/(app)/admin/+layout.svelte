<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import SideNav from '#lib/shell/SideNav.svelte';
	import '#lib/styles/settings.css';
	import type { LayoutData } from './$types';

	let { data, children }: { data: LayoutData; children: Snippet } = $props();
	const first = $derived(data.departments[0]);
</script>

<div class="settings">
	<SideNav
		title="Administration"
		back={first ? { href: `/${first.slug}/tickets`, label: `Back to ${first.name}` } : null}
		items={[
			{ href: '/admin/users', label: 'Users' },
			{ href: '/admin/roles', label: 'Roles' },
			{ href: '/admin/providers', label: 'Sign-in providers' },
			{ href: '/admin/departments', label: 'Departments' },
			{ href: '/admin/calendars', label: 'Business hours' },
			{ href: '/admin/storage', label: 'Attachment storage' },
			{ href: '/admin/backups', label: 'Backups' },
			{ href: '/admin/general', label: 'General' }
		]}
	/>
	<main class="settings-main">{@render children()}</main>
</div>
