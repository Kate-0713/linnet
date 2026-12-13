<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { onMount, type Snippet } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { setUnauthorizedHandler } from '#lib/api.ts';
	import { can } from '#lib/departments.ts';
	import { loginHref } from '#lib/returnTo.ts';
	import { session } from '#lib/session.svelte.ts';
	import Logo from '#lib/ui/Logo.svelte';
	import AccountMenu from '#lib/shell/AccountMenu.svelte';
	import DepartmentSwitcher from '#lib/shell/DepartmentSwitcher.svelte';
	import ReleaseBanner from '#lib/shell/ReleaseBanner.svelte';
	import type { LayoutData } from './$types';

	let { data, children }: { data: LayoutData; children: Snippet } = $props();
	const current = $derived(data.departments.find((d) => d.slug === page.params.dept) ?? null);
	// For any member of the department shown.
	const sections = $derived(
		current && page.data.department?.my_permissions.length
			? [
					{ href: `/${current.slug}/tickets`, label: 'Tickets' },
					{ href: `/${current.slug}/kb`, label: 'Knowledge base' },
					...(can(page.data.department, 'change.read')
						? [{ href: `/${current.slug}/changes`, label: 'Changes' }]
						: [])
				]
			: []
	);

	onMount(() => {
		// The session ended elsewhere (expired, signed out, deactivated).
		setUnauthorizedHandler(() => {
			session.current = null;
			goto(loginHref(page.url.pathname + page.url.search));
		});
		return () => setUnauthorizedHandler(null);
	});
</script>

<div class="shell">
	<header>
		<a href="/" class="home" aria-label="Linnet home"><Logo /></a>
		{#if !session.current?.mfa_enrolment_required}
			<DepartmentSwitcher departments={data.departments} {current} />
			{#if sections.length}
				<nav aria-label="Sections">
					{#each sections as s (s.href)}
						<a href={s.href} aria-current={page.url.pathname.startsWith(s.href) ? 'page' : undefined}>
							{s.label}
						</a>
					{/each}
				</nav>
			{/if}
		{/if}
		<div class="spacer"></div>
		<AccountMenu />
	</header>
	{#if session.current?.global_permissions.includes('system.admin') && !session.current?.mfa_enrolment_required}
		<ReleaseBanner />
	{/if}
	<div class="content">{@render children()}</div>
</div>

<style>
	.shell {
		min-height: 100vh;
		display: flex;
		flex-direction: column;
	}
	header {
		position: sticky;
		top: 0;
		z-index: 10;
		height: 56px;
		padding: 0 20px;
		display: flex;
		align-items: center;
		gap: 16px;
		background: var(--surface);
		border-bottom: 1px solid var(--border);
	}
	.home {
		color: var(--text);
		text-decoration: none;
	}
	nav {
		display: flex;
		gap: 4px;
	}
	nav a {
		padding: 6px 10px;
		border-radius: 6px;
		color: var(--text);
		text-decoration: none;
		white-space: nowrap;
	}
	nav a:hover {
		background: var(--raised);
	}
	nav a[aria-current='page'] {
		background: var(--accent-soft);
		color: var(--accent-strong);
		font-weight: 600;
	}
	.spacer {
		flex: 1;
	}
	.content {
		flex: 1;
		display: flex;
		flex-direction: column;
	}
</style>
