<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { Dialog } from 'bits-ui';
	import { goto, invalidateAll } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import { can, mySettingsSections } from '#lib/departments.ts';
	import { slaFlag, type Ticket, type View } from '#lib/tickets.ts';
	import { due, relative } from '#lib/time.ts';
	import StatusPill from '#lib/tickets/StatusPill.svelte';
	import PriorityLabel from '#lib/tickets/PriorityLabel.svelte';
	import TagChip from '#lib/tickets/TagChip.svelte';
	import Button from '#lib/ui/Button.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import Alert from '#lib/ui/Alert.svelte';
	import Board from '#lib/tickets/Board.svelte';
	import { hasStatusTerms } from '#lib/tickets/board.ts';
	import { PAGE_SIZE, rememberLayout, type Layout } from './+page.ts';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const settings = $derived(mySettingsSections(dept));
	const base = $derived(`/${dept.slug}/tickets`);

	// Search box: edits stay local until submitted.
	let search = $state('');
	$effect(() => {
		search = data.q;
	});

	// "Load more" appends to the page's tickets.
	let extra = $state<Ticket[]>([]);
	let next = $state('');
	let loadingMore = $state(false);
	$effect(() => {
		extra = [];
		next = data.next;
	});
	const tickets = $derived([...data.tickets, ...extra]);

	const personal = $derived(data.views.filter((v) => !v.shared));
	const shared = $derived(data.views.filter((v) => v.shared));
	const current = $derived(
		data.builtIns.find((b) => b.key === data.v)?.name ??
			data.views.find((v) => v.id === data.v)?.name ??
			'Search results'
	);
	const currentSaved = $derived(data.views.find((v) => v.id === data.v) ?? null);

	// Views and searches keep the layout (list or board).
	function href(q: string, v: string, layout: Layout = data.layout) {
		const p = new URLSearchParams({ q, v });
		if (layout === 'board') p.set('layout', 'board');
		return `${base}?${p}`;
	}

	function submit(event: SubmitEvent) {
		event.preventDefault();
		const p = new URLSearchParams({ q: search.trim() });
		if (data.layout === 'board') p.set('layout', 'board');
		goto(`${base}?${p}`, { reset: false });
	}

	function setLayout(l: Layout) {
		rememberLayout(l);
		const p = new URLSearchParams({ q: data.q, v: data.v, layout: l });
		goto(`${base}?${p}`, { reset: false });
	}

	async function more() {
		loadingMore = true;
		try {
			const res = await api<{ items: Ticket[]; next_cursor?: string }>(
				'GET',
				`/departments/${dept.id}/tickets?${new URLSearchParams({ q: data.q, cursor: next, limit: String(PAGE_SIZE) })}`
			);
			extra = [...extra, ...res.items];
			next = res.next_cursor ?? '';
		} finally {
			loadingMore = false;
		}
	}

	// Saving the current search as a view.
	let saveOpen = $state(false);
	let viewName = $state('');
	let viewShared = $state(false);
	let saveError = $state('');
	let saving = $state(false);

	async function saveView(event: SubmitEvent) {
		event.preventDefault();
		saving = true;
		saveError = '';
		try {
			const v = await api<View>('POST', `/departments/${dept.id}/views`, {
				name: viewName,
				query: data.q,
				shared: viewShared
			});
			saveOpen = false;
			viewName = '';
			viewShared = false;
			await goto(href(v.query, v.id), { refreshAll: true });
		} catch (e) {
			saveError = e instanceof ApiError ? (Object.values(e.fields)[0] ?? e.message) : String(e);
		} finally {
			saving = false;
		}
	}

	async function deleteView(v: View) {
		if (!confirm(`Delete the view "${v.name}"?`)) return;
		await api('DELETE', `/departments/${dept.id}/views/${v.id}`);
		await goto(base, { refreshAll: true });
	}
</script>

<svelte:head><title>{current} · {dept.name} · Linnet</title></svelte:head>

<div class="layout">
	<nav aria-label="Views" class="views">
		<div class="group">
			<h2>{data.technician ? 'Views' : 'My requests'}</h2>
			{#each data.builtIns as b (b.key)}
				<a href={href(b.query, b.key)} aria-current={data.v === b.key ? 'page' : undefined}>{b.name}</a>
			{/each}
		</div>
		{#if personal.length}
			<div class="group">
				<h2>Mine</h2>
				{#each personal as v (v.id)}
					<a href={href(v.query, v.id)} aria-current={data.v === v.id ? 'page' : undefined}>{v.name}</a>
				{/each}
			</div>
		{/if}
		{#if shared.length}
			<div class="group">
				<h2>Shared</h2>
				{#each shared as v (v.id)}
					<a href={href(v.query, v.id)} aria-current={data.v === v.id ? 'page' : undefined}>{v.name}</a>
				{/each}
			</div>
		{/if}
		{#if settings.length}
			<div class="group">
				<h2>{dept.name} department</h2>
				{#each settings as l (l.href)}
					<a href={l.href}>{l.label}</a>
				{/each}
			</div>
		{/if}
	</nav>

	<main class="main">
		<div class="title-row">
			<h1>{current}</h1>
			<div class="actions">
				{#if data.technician}
					<div class="layout-switch" role="group" aria-label="Layout">
						<button type="button" aria-pressed={data.layout === 'list'} onclick={() => setLayout('list')}>
							List
						</button>
						<button type="button" aria-pressed={data.layout === 'board'} onclick={() => setLayout('board')}>
							Board
						</button>
					</div>
				{/if}
				{#if currentSaved?.editable}
					<Button variant="ghost" onclick={() => deleteView(currentSaved)}>Delete view</Button>
				{/if}
				<Button onclick={() => (saveOpen = true)}>Save view</Button>
				{#if can(dept, 'ticket.create')}
					<a class="new" href="{base}/new">New ticket</a>
				{/if}
			</div>
		</div>

		<form class="search" role="search" onsubmit={submit}>
			<svg
				width="16"
				height="16"
				viewBox="0 0 24 24"
				fill="none"
				stroke="currentColor"
				stroke-width="2"
				aria-hidden="true"
			>
				<circle cx="11" cy="11" r="7" /><path d="m20 20-3.5-3.5" />
			</svg>
			<label for="ticket-search" class="visually-hidden">Search tickets</label>
			<input
				id="ticket-search"
				type="search"
				bind:value={search}
				placeholder={can(dept, 'ticket.read_internal')
					? 'Search, or filter: status: priority: assignee: due: category: tag: sla:'
					: 'Search, or filter: status: priority: assignee: due: category:'}
				autocomplete="off"
				spellcheck="false"
			/>
		</form>
		{#if data.queryError}
			<Alert>{data.queryError}</Alert>
		{/if}

		{#if data.articles.length}
			<section class="articles" aria-labelledby="articles-title">
				<h2 id="articles-title">Knowledge base</h2>
				<ul>
					{#each data.articles as a (a.id)}
						<li><a href="/{dept.slug}/kb/{a.id}">{a.title}</a></li>
					{/each}
				</ul>
				<a class="all" href="/{dept.slug}/kb?{new URLSearchParams({ q: data.words })}">
					All matching articles
				</a>
			</section>
			<h2 class="group-title">Tickets</h2>
		{/if}

		{#if data.layout === 'board'}
			{#if hasStatusTerms(data.q)}
				<p class="hint">
					On the board the columns are the statuses, so the search's status filters don't apply here.
				</p>
			{/if}
			{#if !data.queryError}
				<Board
					deptId={dept.id}
					{base}
					q={data.q}
					initial={data.columns}
					canUpdate={can(dept, 'ticket.update')}
					pageSize={PAGE_SIZE}
				/>
			{/if}
		{:else if tickets.length === 0 && !data.queryError}
			<p class="empty">No tickets match.</p>
		{:else if tickets.length}
			<div class="table-wrap">
				<table>
					<thead>
						<tr>
							<th scope="col">Ticket</th>
							<th scope="col">Title</th>
							<th scope="col">Priority</th>
							<th scope="col">Status</th>
							<th scope="col">Assignee</th>
							<th scope="col">Due</th>
							<th scope="col">Updated</th>
						</tr>
					</thead>
					<tbody>
						{#each tickets as t (t.id)}
							{@const overdue =
								t.due_at &&
								new Date(t.due_at) < new Date() &&
								t.status !== 'resolved' &&
								t.status !== 'closed'}
							<tr>
								<td class="key">{t.key}</td>
								<td class="title">
									<a href="{base}/{t.key}">{t.title}</a>
									{#if t.schedule_id || t.template_id}<span class="tag">↻ Recurring</span>{/if}
									{#if t.catch_up}<span class="tag warn">Catch-up</span>{/if}
									{#if slaFlag(t) === 'missed'}<span class="tag danger">SLA missed</span>
									{:else if slaFlag(t) === 'at_risk'}<span class="tag warn">SLA at risk</span>{/if}
									<div class="sub">{t.requester.display_name}{t.category ? ` · ${t.category.name}` : ''}</div>
									{#if t.tags?.length}
										<div class="row-tags">
											{#each t.tags as g (g.id)}<TagChip tag={g} />{/each}
										</div>
									{/if}
								</td>
								<td><PriorityLabel priority={t.priority} /></td>
								<td><StatusPill status={t.status} /></td>
								<td class:muted={!t.assignee}>{t.assignee?.display_name ?? 'Unassigned'}</td>
								<td class:overdue class:muted={!t.due_at}>{t.due_at ? due(t.due_at) : '—'}</td>
								<td class="muted" title={new Date(t.updated_at).toLocaleString()}>
									{relative(t.updated_at)}
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
			{#if next}
				<div class="more"><Button onclick={more} loading={loadingMore}>Load more</Button></div>
			{/if}
		{/if}
	</main>
</div>

<Dialog.Root bind:open={saveOpen}>
	<Dialog.Portal>
		<Dialog.Overlay class="overlay" />
		<Dialog.Content class="dialog">
			<Dialog.Title class="dialog-title">Save view</Dialog.Title>
			<Dialog.Description class="dialog-desc">
				Saves this search: <code>{data.q || 'all tickets'}</code>
			</Dialog.Description>
			<form onsubmit={saveView} class="dialog-form">
				{#if saveError}<Alert>{saveError}</Alert>{/if}
				<TextField label="Name" bind:value={viewName} required maxlength={100} />
				{#if can(dept, 'dept.admin')}
					<label class="check">
						<input type="checkbox" bind:checked={viewShared} /> Share with everyone in {dept.name}
					</label>
				{/if}
				<div class="dialog-actions">
					<Dialog.Close type="button" class="btn-plain">Cancel</Dialog.Close>
					<Button type="submit" variant="primary" loading={saving}>Save</Button>
				</div>
			</form>
		</Dialog.Content>
	</Dialog.Portal>
</Dialog.Root>

<style>
	.articles {
		padding: 12px 14px;
		border: 1px solid var(--border);
		border-radius: 10px;
		background: var(--surface);
	}
	.articles h2,
	.group-title {
		margin: 0 0 6px;
		font-size: 13px;
		font-weight: 600;
	}
	.articles ul {
		margin: 0 0 6px;
		padding-left: 18px;
		overflow-wrap: anywhere;
	}
	.all {
		font-size: 13px;
	}
	.layout {
		flex: 1;
		display: flex;
		flex-wrap: wrap;
	}
	.views {
		flex: 1 1 200px;
		max-width: 250px;
		padding: 20px 12px;
		border-right: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		gap: 18px;
	}
	.group {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.group h2 {
		font-size: 12px;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.06em;
		color: var(--muted);
		padding: 0 10px 6px;
	}
	.group a {
		padding: 7px 10px;
		border-radius: 6px;
		color: var(--text);
		text-decoration: none;
	}
	.group a:hover {
		background: var(--raised);
	}
	.group a[aria-current='page'] {
		background: var(--accent-soft);
		color: var(--accent-strong);
		font-weight: 600;
	}
	.main {
		flex: 999 1 560px;
		min-width: 0;
		padding: 24px 28px;
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	.title-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		flex-wrap: wrap;
	}
	h1 {
		font-size: 22px;
		font-weight: 600;
	}
	.layout-switch {
		display: inline-flex;
		border: 1px solid var(--border-strong);
		border-radius: var(--radius);
		overflow: hidden;
	}
	.layout-switch button {
		border: 0;
		background: transparent;
		padding: 6px 12px;
		font: inherit;
		color: var(--text);
		cursor: pointer;
	}
	.layout-switch button + button {
		border-left: 1px solid var(--border-strong);
	}
	.layout-switch button[aria-pressed='true'] {
		background: var(--accent-soft);
		color: var(--accent-strong);
		font-weight: 600;
	}
	.hint {
		color: var(--muted);
		font-size: 13px;
		margin: 0;
	}
	.actions {
		display: flex;
		gap: 8px;
		align-items: center;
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
	.search {
		display: flex;
		align-items: center;
		gap: 10px;
		height: 42px;
		padding: 0 12px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--surface);
		color: var(--muted);
	}
	.search input {
		flex: 1;
		min-width: 0;
		border: 0;
		outline: 0;
		background: transparent;
		color: var(--text);
		font-family: var(--mono);
		font-size: 13px;
	}
	.search:focus-within {
		outline: 2px solid var(--focus);
		outline-offset: 1px;
	}
	.table-wrap {
		overflow-x: auto;
		border: 1px solid var(--border);
		border-radius: 10px;
		background: var(--surface);
	}
	table {
		width: 100%;
		min-width: 820px;
		border-collapse: collapse;
	}
	th {
		text-align: left;
		font-size: 12px;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		color: var(--muted);
		padding: 10px 14px;
		border-bottom: 1px solid var(--border);
	}
	td {
		padding: 11px 14px;
		border-bottom: 1px solid var(--border);
		white-space: nowrap;
	}
	tr:last-child td {
		border-bottom: 0;
	}
	.title {
		white-space: normal;
	}
	.title a {
		font-weight: 500;
		color: var(--text);
		text-decoration: none;
	}
	.title a:hover {
		text-decoration: underline;
	}
	.sub {
		font-size: 13px;
		color: var(--muted);
		margin-top: 2px;
	}
	.key,
	.muted {
		color: var(--muted);
	}
	.key {
		font-variant-numeric: tabular-nums;
	}
	.overdue {
		color: var(--danger);
		font-weight: 500;
	}
	.tag {
		margin-left: 8px;
		font-size: 12px;
		color: var(--muted);
	}
	.tag.warn {
		margin-left: 6px;
		padding: 1px 6px;
		border-radius: 4px;
		background: var(--warn-soft);
		color: var(--warn);
	}
	.empty {
		color: var(--muted);
		margin: 24px 0;
	}
	.more {
		display: flex;
		justify-content: center;
	}
	.dialog-form {
		display: flex;
		flex-direction: column;
		gap: 14px;
		margin-top: 6px;
	}
	.check {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.dialog-actions {
		display: flex;
		justify-content: flex-end;
		gap: 8px;
	}
	.row-tags {
		display: flex;
		flex-wrap: wrap;
		gap: 4px;
		margin-top: 4px;
	}
	.tag.danger {
		margin-left: 6px;
		padding: 1px 6px;
		border-radius: 4px;
		background: var(--danger-soft);
		color: var(--danger);
	}
</style>
