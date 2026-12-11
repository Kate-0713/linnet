<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto, invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import { formatMins, type Policy } from '#lib/sla.ts';
	import { priorityLabels } from '#lib/tickets.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import PolicyEditor from './PolicyEditor.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const here = $derived(`/${dept.slug}/settings/sla`);
	const go = (q: string) => goto(q ? `${here}?${q}` : here, { reset: false });
	const refresh = () => invalidate('linnet:sla');

	const editing = $derived(
		data.editing === 'new' ? null : (data.policies.find((p) => p.id === data.editing) ?? undefined)
	);
	const editorOpen = $derived(data.editing === 'new' || editing !== undefined);
	const categoryName = $derived(new Map(data.categories.map((c) => [c.id, c.name])));
	const tagName = $derived(new Map(data.tags.map((t) => [t.id, t.name])));
	const deptCalendar = $derived(data.calendars.find((c) => c.id === dept.business_calendar_id)?.name);

	function conditions(p: Policy): string {
		const parts: string[] = [];
		if (p.priorities.length)
			parts.push(`Priority: ${p.priorities.map((x) => priorityLabels[x]).join(' or ')}`);
		if (p.category_ids.length)
			parts.push(`Category: ${p.category_ids.map((id) => categoryName.get(id) ?? '?').join(' or ')}`);
		if (p.tag_ids.length) parts.push(`Tagged ${p.tag_ids.map((id) => tagName.get(id) ?? '?').join(' or ')}`);
		return parts.length ? parts.join(' · ') : 'Any ticket';
	}
	function targets(p: Policy): string {
		const parts: string[] = [];
		if (p.response_mins !== null) parts.push(`respond within ${formatMins(p.response_mins)}`);
		if (p.resolve_mins !== null) parts.push(`resolve within ${formatMins(p.resolve_mins)}`);
		const s = parts.join(', ');
		return s.charAt(0).toUpperCase() + s.slice(1);
	}

	let error = $state('');
	function fail(e: unknown) {
		error = e instanceof ApiError ? e.detail || e.message : String(e);
	}
	async function move(i: number, by: number) {
		const ids = data.policies.map((p) => p.id);
		[ids[i], ids[i + by]] = [ids[i + by], ids[i]];
		error = '';
		try {
			await api('PUT', `/departments/${dept.id}/sla-policies/order`, { ids });
		} catch (e) {
			fail(e);
		}
		await refresh();
	}
	async function setActive(p: Policy, active: boolean) {
		error = '';
		try {
			await api('PATCH', `/departments/${dept.id}/sla-policies/${p.id}`, { active });
		} catch (e) {
			fail(e);
		}
		await refresh();
	}
	async function saved() {
		await refresh();
		await go('');
	}

	let confirmOpen = $state(false);
	let target = $state<Policy | null>(null);
	async function remove() {
		if (!target) return;
		error = '';
		try {
			await api('DELETE', `/departments/${dept.id}/sla-policies/${target.id}`);
			await saved();
		} catch (e) {
			fail(e);
		}
	}
</script>

<svelte:head><title>SLA policies · {dept.name} · Linnet</title></svelte:head>

<PageHeader
	title="SLA policies"
	description="Response and resolution targets for {dept.name} tickets. The first active policy in the list that matches a ticket applies, and it's chosen again when the ticket's priority, category or tags change, until it's resolved."
>
	{#snippet actions()}
		{#if !editorOpen}<Button variant="primary" onclick={() => go('p=new')}>New policy</Button>{/if}
	{/snippet}
</PageHeader>

{#if error}<Alert>{error}</Alert>{/if}

{#if editorOpen}
	<PolicyEditor
		deptId={dept.id}
		policy={editing ?? null}
		categories={data.categories}
		tags={data.tags}
		calendars={data.calendars}
		onsaved={saved}
		ondelete={(p) => {
			target = p;
			confirmOpen = true;
		}}
		oncancel={() => go('')}
	/>
{:else}
	<p class="help hours">
		Clocks count {deptCalendar ? `“${deptCalendar}” business hours` : 'round the clock'} unless a policy names its
		own calendar. Change it under Details and categories.
	</p>
	<ol class="card policies">
		{#each data.policies as p, i (p.id)}
			<li class:inactive={!p.active}>
				<span class="num" aria-hidden="true">{i + 1}</span>
				<div class="body">
					<a href="{here}?p={p.id}" class="name">{p.name}</a>
					{#if !p.active}<span class="pill">Inactive</span>{/if}
					<span class="muted">{conditions(p)}</span>
					<span>{targets(p)}{p.calendar_name ? ` · ${p.calendar_name}` : ''}</span>
				</div>
				<div class="row-actions">
					<button
						type="button"
						class="small-btn"
						onclick={() => setActive(p, !p.active)}
						aria-label="{p.active ? 'Deactivate' : 'Activate'} {p.name}"
					>
						{p.active ? 'Deactivate' : 'Activate'}
					</button>
					<button
						type="button"
						class="small-btn"
						disabled={i === 0}
						onclick={() => move(i, -1)}
						aria-label="Move {p.name} up"
					>
						↑
					</button>
					<button
						type="button"
						class="small-btn"
						disabled={i === data.policies.length - 1}
						onclick={() => move(i, 1)}
						aria-label="Move {p.name} down"
					>
						↓
					</button>
				</div>
			</li>
		{:else}
			<li class="muted">No policies yet: tickets here have no SLA targets.</li>
		{/each}
	</ol>
{/if}

<ConfirmDialog
	bind:open={confirmOpen}
	title="Delete {target?.name ?? 'policy'}?"
	description="Only possible when no open ticket uses it; deactivating keeps their targets. This can't be undone."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
/>

<style>
	.hours {
		margin: 0 0 12px;
	}
	.policies {
		list-style: none;
		margin: 0;
		padding: 0;
		overflow: hidden;
		max-width: 900px;
	}
	li {
		display: flex;
		align-items: center;
		gap: 14px;
		padding: 12px 16px;
		border-top: 1px solid var(--border);
	}
	li:first-child {
		border-top: 0;
	}
	.num {
		width: 22px;
		color: var(--muted);
		font-variant-numeric: tabular-nums;
	}
	.body {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.name {
		font-weight: 600;
		color: inherit;
	}
	.inactive .body {
		opacity: 0.7;
	}
	.muted {
		color: var(--muted);
	}
	.row-actions {
		display: flex;
		gap: 6px;
	}
</style>
