<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.ts';
	import { collapse, diffLines } from '#lib/kb.ts';
	import { dateTime } from '#lib/time.ts';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const a = $derived(data.article);
	const view = $derived(`/${dept.slug}/kb/${a.id}`);
	const before = $derived(data.before);
	const after = $derived(data.after);
	const newest = $derived(data.revisions[0].number);
	const title = $derived(data.revisions[0].title);

	const blocks = $derived(collapse(diffLines(before.body_md, after.body_md)));
	const changed = $derived(blocks.some((b) => b.kind === 'added' || b.kind === 'removed'));
	const names = (list: { id: string; filename: string }[], others: { id: string }[]) =>
		list.filter((f) => !others.some((o) => o.id === f.id)).map((f) => f.filename);
	const filesAdded = $derived(names(after.files, before.files));
	const filesRemoved = $derived(names(before.files, after.files));

	function compare(from: number, to: number) {
		goto(`${view}/history?from=${from}&to=${to}`, { reset: false });
	}

	let restoring = $state(0);
	let asking = $state(false);
	async function restore() {
		await api('POST', `/departments/${dept.id}/kb/articles/${a.id}/revisions/${restoring}/restore`);
		await goto(view, { refreshAll: true });
	}
</script>

<svelte:head><title>History of {title} · {dept.name} · Linnet</title></svelte:head>

<main class="page">
	<nav aria-label="Breadcrumb" class="crumbs">
		<a href="/{dept.slug}/kb">Knowledge base</a><span aria-hidden="true">/</span>
		<a href={view}>{title}</a><span aria-hidden="true">/</span><span>History</span>
	</nav>
	<h1>History</h1>

	<div class="table-wrap">
		<table>
			<thead>
				<tr>
					<th scope="col">Version</th>
					<th scope="col">Title</th>
					<th scope="col">Saved by</th>
					<th scope="col">When</th>
					<th scope="col"><span class="visually-hidden">Actions</span></th>
				</tr>
			</thead>
			<tbody>
				{#each data.revisions as r (r.number)}
					<tr class:current={r.number === after.number}>
						<td>
							{r.number}
							{#if r.number === a.published?.number}<span class="tag">Published</span>{/if}
						</td>
						<td>{r.title}</td>
						<td>{r.author.display_name}</td>
						<td>{dateTime(r.created_at)}</td>
						<td class="actions">
							{#if r.number > 1}
								<Button
									variant="ghost"
									onclick={() => compare(r.number - 1, r.number)}
									aria-label="Changes in version {r.number}"
								>
									Changes
								</Button>
							{/if}
							{#if r.number !== newest && !a.archived}
								<Button
									variant="ghost"
									aria-label="Restore version {r.number}"
									onclick={() => {
										restoring = r.number;
										asking = true;
									}}
								>
									Restore
								</Button>
							{/if}
						</td>
					</tr>
				{/each}
			</tbody>
		</table>
	</div>

	{#if data.revisions.length > 1}
		<section aria-label="Comparison">
			<div class="pick">
				<label>
					From version
					<select
						value={before.number}
						onchange={(e) => compare(Number(e.currentTarget.value), after.number)}
					>
						{#each data.revisions as r (r.number)}<option value={r.number}>{r.number}</option>{/each}
					</select>
				</label>
				<label>
					to version
					<select
						value={after.number}
						onchange={(e) => compare(before.number, Number(e.currentTarget.value))}
					>
						{#each data.revisions as r (r.number)}<option value={r.number}>{r.number}</option>{/each}
					</select>
				</label>
			</div>
			{#if before.title !== after.title}
				<p>Title: <del>{before.title}</del> <ins>{after.title}</ins></p>
			{/if}
			{#if filesAdded.length}<p>Files added: {filesAdded.join(', ')}</p>{/if}
			{#if filesRemoved.length}<p>Files removed: {filesRemoved.join(', ')}</p>{/if}
			{#if changed}
				<ol class="diff">
					{#each blocks as b, i (i)}
						{#if b.kind === 'skipped'}
							<li class="skipped">{b.count} unchanged {b.count === 1 ? 'line' : 'lines'}</li>
						{:else}
							<li class={b.kind}>
								<span aria-hidden="true">{b.kind === 'added' ? '+' : b.kind === 'removed' ? '−' : ' '}</span>
								{#if b.kind !== 'same'}<span class="visually-hidden">{b.kind}:</span>{/if}
								<code>{b.text}</code>
							</li>
						{/if}
					{/each}
				</ol>
			{:else}
				<p class="muted">The text is the same.</p>
			{/if}
		</section>
	{/if}
</main>

<ConfirmDialog
	bind:open={asking}
	title="Restore version {restoring}?"
	description="It’s saved again as the newest version. Readers see no change until you publish it."
	confirmLabel="Restore"
	onconfirm={restore}
/>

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
	.crumbs {
		display: flex;
		gap: 8px;
		color: var(--muted);
	}
	.crumbs a {
		color: inherit;
	}
	h1 {
		font-size: 22px;
		font-weight: 600;
	}
	.table-wrap,
	section {
		border: 1px solid var(--border);
		border-radius: 10px;
		background: var(--surface);
	}
	.table-wrap {
		overflow-x: auto;
	}
	section {
		padding: 14px 16px;
	}
	table {
		width: 100%;
		border-collapse: collapse;
	}
	th,
	td {
		text-align: left;
		padding: 8px 14px;
		border-bottom: 1px solid var(--border);
	}
	th {
		font-size: 12px;
		color: var(--muted);
	}
	tr.current {
		background: var(--accent-soft);
	}
	.actions {
		white-space: nowrap;
		text-align: right;
	}
	.tag {
		font-size: 12px;
		padding: 1px 6px;
		border-radius: 4px;
		background: var(--success-soft);
		color: var(--success);
	}
	.pick {
		display: flex;
		gap: 12px;
		flex-wrap: wrap;
	}
	select {
		height: 34px;
		padding: 0 8px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
	}
	del {
		background: var(--danger-soft);
	}
	ins {
		background: var(--success-soft);
		text-decoration: none;
	}
	.diff {
		list-style: none;
		margin: 12px 0 0;
		padding: 0;
		font-family: var(--mono);
		font-size: 13px;
		overflow-wrap: anywhere;
	}
	.diff li {
		display: flex;
		gap: 10px;
		padding: 1px 8px;
	}
	.diff code {
		font-family: inherit;
		white-space: pre-wrap;
		min-width: 0;
	}
	.diff .added {
		background: var(--success-soft);
	}
	.diff .removed {
		background: var(--danger-soft);
	}
	.skipped,
	.muted {
		color: var(--muted);
	}
</style>
