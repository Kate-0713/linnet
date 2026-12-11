<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto, invalidate } from '$app/navigation';
	import { api } from '#lib/api.ts';
	import { dayNames, dayOrder, describeDay, weeklyHours, type BusinessCalendar } from '#lib/calendars.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import CalendarEditor from './CalendarEditor.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();

	const editing = $derived(
		data.editing === 'new' ? null : (data.calendars.find((c) => c.id === data.editing) ?? undefined)
	);
	const editorOpen = $derived(data.editing === 'new' || editing !== undefined);
	const regionName = $derived(new Map(data.regions.map((r) => [r.id, r.name])));

	async function go(q: string) {
		await goto(`/admin/calendars${q ? `?${q}` : ''}`, { reset: false });
	}
	async function saved() {
		await invalidate('linnet:calendars');
		await go('');
	}

	let confirmOpen = $state(false);
	let target = $state<BusinessCalendar | null>(null);
	let error = $state('');
	function askDelete(c: BusinessCalendar) {
		target = c;
		confirmOpen = true;
	}
	async function remove() {
		if (!target) return;
		error = '';
		try {
			await api('DELETE', `/calendars/${target.id}`);
			await saved();
		} catch (e) {
			error = e instanceof Error ? e.message : String(e);
		}
	}

	const shortDate = (d: string) =>
		new Date(`${d}T12:00:00Z`).toLocaleDateString(undefined, {
			weekday: 'short',
			day: 'numeric',
			month: 'short'
		});
</script>

<svelte:head><title>Business hours · Linnet</title></svelte:head>

<PageHeader
	title="Business hours"
	description="The hours SLA clocks count. Each department picks one in its settings; without one, its clocks run round the clock."
>
	{#snippet actions()}
		{#if !editorOpen}<Button variant="primary" onclick={() => go('c=new')}>New calendar</Button>{/if}
	{/snippet}
</PageHeader>

{#if error}<Alert>{error}</Alert>{/if}

{#if editorOpen}
	<CalendarEditor
		calendar={editing ?? null}
		regions={data.regions}
		defaultTimezone={data.defaultTimezone}
		onsaved={saved}
		ondelete={askDelete}
		oncancel={() => go('')}
	/>
{:else}
	<div class="list">
		{#each data.calendars as c (c.id)}
			<article class="card padded cal">
				<header>
					<h2><a href="/admin/calendars?c={c.id}">{c.name}</a></h2>
					<span class="muted">
						{c.timezone.replaceAll('_', ' ')} · {weeklyHours(c.hours)} hours a week · used by {c.departments}
						{c.departments === 1 ? 'department' : 'departments'}
					</span>
				</header>
				<dl class="hours">
					{#each dayOrder as d (d)}
						<dt>{dayNames[d].slice(0, 3)}</dt>
						<dd class:muted={!c.hours[d].length}>{describeDay(c.hours[d])}</dd>
					{/each}
				</dl>
				<p class="muted">
					{c.regions.length
						? `Bank holidays: ${c.regions.map((r) => regionName.get(r) ?? r).join(', ')}`
						: 'No bank holidays'}{c.closures.length
						? ` · ${c.closures.length} of your own ${c.closures.length === 1 ? 'closure' : 'closures'}`
						: ''}
				</p>
				{#if c.upcoming.length}
					<div>
						<h3>Next closed days</h3>
						<ul class="upcoming">
							{#each c.upcoming.slice(0, 5) as h (h.date)}
								<li><span class="when">{shortDate(h.date)}</span> {h.name}</li>
							{/each}
						</ul>
					</div>
				{/if}
			</article>
		{:else}
			<div class="card padded empty">
				<p>No business calendars yet. Until a department picks one, its SLA clocks count every hour.</p>
			</div>
		{/each}
	</div>
{/if}

<ConfirmDialog
	bind:open={confirmOpen}
	title="Delete {target?.name ?? 'calendar'}?"
	description="Departments can't be using it. This can't be undone."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
/>

<style>
	.list {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(360px, 1fr));
		gap: 16px;
		align-items: start;
	}
	.cal {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	header {
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	h2 {
		font-size: 16px;
	}
	h2 a {
		color: inherit;
	}
	h3 {
		font-size: 13px;
		font-weight: 600;
		margin-bottom: 4px;
	}
	.hours {
		display: grid;
		grid-template-columns: 48px 1fr;
		gap: 2px 8px;
		margin: 0;
		font-variant-numeric: tabular-nums;
	}
	dt {
		color: var(--muted);
	}
	dd {
		margin: 0;
	}
	.muted {
		color: var(--muted);
		margin: 0;
	}
	.upcoming {
		margin: 0;
		padding: 0;
		list-style: none;
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.when {
		display: inline-block;
		min-width: 110px;
		color: var(--muted);
	}
	.empty p {
		margin: 0;
	}
</style>
