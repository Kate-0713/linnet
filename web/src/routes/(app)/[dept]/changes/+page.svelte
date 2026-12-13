<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.ts';
	import {
		changeStatusLabels,
		riskLabels,
		typeLabels,
		windowText,
		type ChangeSummary
	} from '#lib/changes.ts';
	import { can } from '#lib/departments.ts';
	import Button from '#lib/ui/Button.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const base = $derived(`/${dept.slug}/changes`);
	const filtered = $derived(Object.values(data.filters).some(Boolean));

	let search = $state('');
	$effect(() => {
		search = data.filters.q;
	});

	let extra = $state<ChangeSummary[]>([]);
	let next = $state('');
	let loadingMore = $state(false);
	$effect(() => {
		extra = [];
		next = data.next;
	});
	const changes = $derived([...data.changes, ...extra]);

	function show(change: Partial<PageData['filters']>) {
		const p = new URLSearchParams(Object.entries({ ...data.filters, ...change }).filter(([, v]) => v));
		goto(p.size ? `${base}?${p}` : base, { reset: false });
	}

	function submit(event: SubmitEvent) {
		event.preventDefault();
		show({ q: search.trim() });
	}

	async function more() {
		loadingMore = true;
		try {
			const res = await api<{ items: ChangeSummary[]; next_cursor?: string }>(
				'GET',
				`/departments/${dept.id}/changes?${data.query}&cursor=${encodeURIComponent(next)}`
			);
			extra = [...extra, ...res.items];
			next = res.next_cursor ?? '';
		} finally {
			loadingMore = false;
		}
	}
</script>

<svelte:head><title>Changes · {dept.name} · Linnet</title></svelte:head>

<main class="page">
	<PageHeader title="Changes">
		{#snippet actions()}
			<a href="{base}/templates">Standard templates</a>
			{#if can(dept, 'change.create')}<a class="new" href="{base}/new">New change</a>{/if}
		{/snippet}
	</PageHeader>

	<div class="filters">
		<form role="search" onsubmit={submit}>
			<label for="change-search" class="visually-hidden">Search changes</label>
			<input id="change-search" type="search" bind:value={search} placeholder="Search by title or number" />
		</form>
		<select
			aria-label="Status"
			value={data.filters.status}
			onchange={(e) => show({ status: e.currentTarget.value })}
		>
			<option value="">Any status</option>
			<option value="open">Open</option>
			{#each Object.entries(changeStatusLabels) as [v, text] (v)}<option value={v}>{text}</option>{/each}
		</select>
		<select
			aria-label="Type"
			value={data.filters.type}
			onchange={(e) => show({ type: e.currentTarget.value })}
		>
			<option value="">Any type</option>
			{#each Object.entries(typeLabels) as [v, text] (v)}<option value={v}>{text}</option>{/each}
		</select>
		<select
			aria-label="Risk"
			value={data.filters.risk}
			onchange={(e) => show({ risk: e.currentTarget.value })}
		>
			<option value="">Any risk</option>
			{#each Object.entries(riskLabels) as [v, text] (v)}<option value={v}>{text}</option>{/each}
		</select>
		<select
			aria-label="Approval"
			value={data.filters.approval}
			onchange={(e) => show({ approval: e.currentTarget.value })}
		>
			<option value="">Any approval state</option>
			<option value="needed">Needs approval</option>
			{#if can(dept, 'change.approve')}<option value="mine">Waiting for me</option>{/if}
		</select>
	</div>

	{#if changes.length === 0}
		<p class="empty">
			{data.invalid ? 'That filter isn’t recognised.' : filtered ? 'No changes match.' : 'No changes yet.'}
		</p>
	{:else}
		<div class="table-wrap">
			<table>
				<thead>
					<tr>
						<th scope="col">Number</th>
						<th scope="col">Title</th>
						<th scope="col">Type</th>
						<th scope="col">Risk</th>
						<th scope="col">Status</th>
						<th scope="col">Planned</th>
					</tr>
				</thead>
				<tbody>
					{#each changes as c (c.number)}
						<tr>
							<td class="key">{c.key}</td>
							<td class="title"><a href="{base}/{c.key}">{c.title}</a></td>
							<td>{typeLabels[c.type]}</td>
							<td>{riskLabels[c.risk]}</td>
							<td>{changeStatusLabels[c.status]}</td>
							<td>{windowText(c.planned_start, c.planned_end)}</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
		{#if next}
			<div><Button onclick={more} loading={loadingMore}>Load more</Button></div>
		{/if}
	{/if}
</main>

<style>
	.page {
		width: 100%;
		max-width: 1100px;
		margin: 0 auto;
		padding: 20px 28px 40px;
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	.new {
		display: inline-flex;
		align-items: center;
		height: 40px;
		padding: 0 16px;
		border-radius: var(--radius);
		background: var(--accent);
		color: var(--on-accent);
		font-weight: 600;
		text-decoration: none;
	}
	.filters {
		display: flex;
		gap: 10px;
		flex-wrap: wrap;
	}
	form {
		flex: 1 1 280px;
	}
	input[type='search'],
	select {
		height: 38px;
		padding: 0 10px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
	}
	input[type='search'] {
		width: 100%;
	}
	.table-wrap {
		overflow-x: auto;
		border: 1px solid var(--border);
		border-radius: 10px;
		background: var(--surface);
	}
	table {
		width: 100%;
		border-collapse: collapse;
	}
	th,
	td {
		text-align: left;
		padding: 10px 14px;
		border-bottom: 1px solid var(--border);
	}
	tbody tr:last-child td {
		border-bottom: 0;
	}
	th {
		font-size: 12px;
		color: var(--muted);
		font-weight: 600;
	}
	.key {
		white-space: nowrap;
		color: var(--muted);
	}
	.title a {
		font-weight: 500;
	}
	.empty {
		color: var(--muted);
	}
</style>
