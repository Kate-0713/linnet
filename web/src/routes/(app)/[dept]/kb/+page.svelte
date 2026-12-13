<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.ts';
	import { can } from '#lib/departments.ts';
	import { visibilityLabels, type ArticleSummary } from '#lib/kb.ts';
	import { dateTime, relative } from '#lib/time.ts';
	import Button from '#lib/ui/Button.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const base = $derived(`/${dept.slug}/kb`);
	const editor = $derived(can(dept, 'kb.write'));
	// Requesters only ever see requester articles: no need to say so.
	const staff = $derived(can(dept, 'kb.read_internal'));

	let search = $state('');
	$effect(() => {
		search = data.q;
	});

	let extra = $state<ArticleSummary[]>([]);
	let next = $state('');
	let loadingMore = $state(false);
	$effect(() => {
		extra = [];
		next = data.next;
	});
	const articles = $derived([...data.articles, ...extra]);

	function show(q: string, category: string, archived: boolean) {
		const p = new URLSearchParams();
		if (q) p.set('q', q);
		if (category) p.set('category', category);
		if (archived) p.set('archived', 'true');
		goto(p.size ? `${base}?${p}` : base, { reset: false });
	}

	function submit(event: SubmitEvent) {
		event.preventDefault();
		show(search.trim(), data.category, data.archived);
	}

	async function more() {
		loadingMore = true;
		try {
			const p = new URLSearchParams({ q: data.q, category: data.category, cursor: next });
			if (data.archived) p.set('archived', 'true');
			const res = await api<{ items: ArticleSummary[]; next_cursor?: string }>(
				'GET',
				`/departments/${dept.id}/kb/articles?${p}`
			);
			extra = [...extra, ...res.items];
			next = res.next_cursor ?? '';
		} finally {
			loadingMore = false;
		}
	}
</script>

<svelte:head><title>Knowledge base · {dept.name} · Linnet</title></svelte:head>

<main class="page">
	<PageHeader title="Knowledge base">
		{#snippet actions()}
			{#if editor}<a class="new" href="{base}/new">New article</a>{/if}
		{/snippet}
	</PageHeader>

	<div class="filters">
		<form role="search" onsubmit={submit}>
			<label for="kb-search" class="visually-hidden">Search articles</label>
			<input id="kb-search" type="search" bind:value={search} placeholder="Search articles" />
		</form>
		<label class="visually-hidden" for="kb-category">Category</label>
		<select
			id="kb-category"
			value={data.category}
			onchange={(e) => show(data.q, e.currentTarget.value, data.archived)}
		>
			<option value="">All categories</option>
			{#each data.categories as c (c.id)}<option value={c.id}>{c.name}</option>{/each}
		</select>
		{#if editor}
			<label class="check">
				<input
					type="checkbox"
					checked={data.archived}
					onchange={(e) => show(data.q, data.category, e.currentTarget.checked)}
				/>
				Archived
			</label>
		{/if}
	</div>

	{#if articles.length === 0}
		<p class="empty">{data.q || data.category ? 'No articles match.' : 'No articles yet.'}</p>
	{:else}
		<div class="table-wrap">
			<table>
				<thead>
					<tr>
						<th scope="col">Title</th>
						<th scope="col">Category</th>
						{#if staff}<th scope="col">Readers</th>{/if}
						<th scope="col">Published</th>
					</tr>
				</thead>
				<tbody>
					{#each articles as a (a.id)}
						<tr>
							<td class="title">
								<a href="{base}/{a.id}">{a.title}</a>
								{#if a.draft}<span class="tag">{a.published_at ? 'Unpublished changes' : 'Draft'}</span>{/if}
							</td>
							<td>{a.category_name ?? ''}</td>
							{#if staff}<td>{visibilityLabels[a.visibility]}</td>{/if}
							<td>
								{#if a.published_at}
									<span title={dateTime(a.published_at)}>{relative(a.published_at)}</span>
								{:else}
									<span class="muted">Not yet</span>
								{/if}
							</td>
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
		align-items: center;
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
	.check {
		display: inline-flex;
		align-items: center;
		gap: 6px;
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
	.title a {
		font-weight: 500;
		margin-right: 8px;
	}
	.tag {
		font-size: 12px;
		padding: 1px 6px;
		border-radius: 4px;
		background: var(--warn-soft);
		color: var(--warn);
		white-space: nowrap;
	}
	.muted,
	.empty {
		color: var(--muted);
	}
</style>
