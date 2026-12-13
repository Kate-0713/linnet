<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import { can } from '#lib/departments.ts';
	import { filePath, visibilityLabels, type Article, type Visibility } from '#lib/kb.ts';
	import { formatSize } from '#lib/tickets.ts';
	import { dateTime, relative } from '#lib/time.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import Prose from '#lib/ui/Prose.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const a = $derived(data.article);
	const base = $derived(`/${dept.slug}/kb`);
	const apiBase = $derived(`/departments/${dept.id}/kb/articles/${a.id}`);
	const canWrite = $derived(can(dept, 'kb.write'));
	const canPublish = $derived(can(dept, 'kb.publish'));
	const staff = $derived(can(dept, 'kb.read_internal'));
	// The newest revision isn't the one readers see.
	const pending = $derived(!!a.latest && a.latest.number !== a.published?.number);

	// Editors see the newest text unless they ask for the published one.
	let asPublished = $state(false);
	$effect(() => {
		void a.id;
		asPublished = false;
	});
	const shown = $derived((asPublished ? a.published : (a.latest ?? a.published))!);

	let error = $state('');
	const message = (e: unknown) =>
		e instanceof ApiError ? (Object.values(e.fields)[0] ?? e.detail ?? e.message) : String(e);

	async function refresh() {
		await invalidate('linnet:article');
	}

	// One confirmation dialog for the actions that change what readers see.
	type Ask = {
		title: string;
		description: string;
		confirmLabel: string;
		danger?: boolean;
		run: () => Promise<unknown>;
	};
	let ask = $state<Ask | null>(null);
	let asking = $state(false);
	function confirmThen(next: Ask) {
		error = '';
		ask = next;
		asking = true;
	}
	async function confirmed() {
		try {
			await ask!.run();
		} finally {
			// Whatever happened, show the article as it now is.
			await refresh();
		}
	}

	const publish = () =>
		confirmThen({
			title: 'Publish this article?',
			description:
				a.visibility === 'requesters'
					? 'Everyone in the department, requesters included, will be able to read it.'
					: 'Staff who can read internal articles will see this version.',
			confirmLabel: 'Publish',
			run: () => api('POST', `${apiBase}/publish`, { revision: a.latest!.number })
		});
	const unpublish = () =>
		confirmThen({
			title: 'Unpublish this article?',
			description: 'Readers will no longer see it. It stays as a draft.',
			confirmLabel: 'Unpublish',
			run: () => api('POST', `${apiBase}/unpublish`)
		});
	const archive = () =>
		confirmThen({
			title: 'Archive this article?',
			description: 'Readers will no longer see it, and it can’t be edited until restored.',
			confirmLabel: 'Archive',
			danger: true,
			run: () => api('POST', `${apiBase}/archive`)
		});
	const restore = () =>
		confirmThen({
			title: 'Restore this article?',
			description: a.published
				? 'Readers will see the published version again.'
				: 'It will return as a draft.',
			confirmLabel: 'Restore',
			run: () => api('POST', `${apiBase}/restore`)
		});

	// Visibility is only sent when it's what changed: this page may be stale.
	async function setMeta(category: string | null, visibility?: Visibility) {
		error = '';
		try {
			await api<Article>('PATCH', apiBase, { visibility, category_id: category });
		} catch (e) {
			error = message(e);
		}
		await refresh();
	}

	function changeVisibility(select: HTMLSelectElement) {
		const v = select.value as Visibility;
		if (!a.published || v === 'internal') {
			setMeta(a.category_id, v);
			return;
		}
		// Widening a published article takes effect at once: ask first.
		select.value = a.visibility;
		confirmThen({
			title: 'Show this to everyone in the department?',
			description: 'Requesters will be able to read the published version straight away.',
			confirmLabel: 'Show to everyone',
			run: () => api('PATCH', apiBase, { visibility: v, category_id: a.category_id })
		});
	}
</script>

<svelte:head><title>{shown.title} · {dept.name} · Linnet</title></svelte:head>

<main class="page">
	<nav aria-label="Breadcrumb" class="crumbs">
		<a href={base}>Knowledge base</a><span aria-hidden="true">/</span><span>{shown.title}</span>
	</nav>

	<div class="head">
		<h1>{shown.title}</h1>
		{#if canWrite || canPublish}
			<div class="actions">
				{#if canWrite}<a class="link-button" href="{base}/{a.id}/history">History</a>{/if}
				{#if a.archived}
					{#if canPublish}<Button onclick={restore}>Restore</Button>{/if}
				{:else}
					{#if canWrite}<a class="link-button" href="{base}/{a.id}/edit">Edit</a>{/if}
					{#if canPublish}
						{#if a.published}<Button onclick={unpublish}>Unpublish</Button>{/if}
						<Button variant="ghost" onclick={archive}>Archive</Button>
						{#if pending}<Button variant="primary" onclick={publish}>Publish</Button>{/if}
					{/if}
				{/if}
			</div>
		{/if}
	</div>

	{#if error}<Alert>{error}</Alert>{/if}
	{#if a.archived}
		<Alert tone="warn">This article is archived. Readers can’t see it.</Alert>
	{:else if pending && !a.published}
		<Alert tone="warn">Draft: only editors can see this article.</Alert>
	{:else if pending}
		<Alert tone="warn">
			{asPublished
				? 'This is what readers see. There are newer changes.'
				: 'These changes aren’t published. Readers still see the earlier version.'}
			<button type="button" class="switch" onclick={() => (asPublished = !asPublished)}>
				{asPublished ? 'Show the newest version' : 'Show the published version'}
			</button>
		</Alert>
	{/if}

	<div class="columns">
		<article aria-label="Article">
			{#if shown.body_md.trim()}
				<Prose html={shown.body_html} />
			{:else}
				<p class="muted">No text.</p>
			{/if}
		</article>

		<aside aria-label="Details">
			<dl>
				{#if staff}
					<dt>Readers</dt>
					<dd>
						{#if canWrite && !a.archived}
							<select
								aria-label="Readers"
								value={a.visibility}
								disabled={!!a.published && !canPublish}
								onchange={(e) => changeVisibility(e.currentTarget)}
							>
								{#each Object.entries(visibilityLabels) as [v, label] (v)}<option value={v}>
										{label}
									</option>{/each}
							</select>
						{:else}{visibilityLabels[a.visibility]}{/if}
					</dd>
				{/if}

				<dt>Category</dt>
				<dd>
					{#if canWrite && !a.archived}
						<select
							aria-label="Category"
							value={a.category_id ?? ''}
							onchange={(e) => setMeta(e.currentTarget.value || null)}
						>
							<option value="">None</option>
							{#if a.category_id && !data.categories.some((c) => c.id === a.category_id)}
								<option value={a.category_id}>{a.category_name}</option>
							{/if}
							{#each data.categories as c (c.id)}<option value={c.id}>{c.name}</option>{/each}
						</select>
					{:else}{a.category_name ?? 'None'}{/if}
				</dd>

				<dt>Published</dt>
				<dd>
					{#if a.published_at}
						<span title={dateTime(a.published_at)}>{relative(a.published_at)}</span>
					{:else}Not yet{/if}
				</dd>

				<dt>Written by</dt>
				<dd>{shown.author.display_name}<span class="muted">{relative(shown.created_at)}</span></dd>
			</dl>

			{#if shown.files.length}
				<h2>Files</h2>
				<ul>
					{#each shown.files as f (f.id)}
						<li>
							<a href={filePath(dept.id, a.id, f.id)} download={f.filename}>{f.filename}</a>
							<span class="muted">{formatSize(f.size)}</span>
						</li>
					{/each}
				</ul>
			{/if}
		</aside>
	</div>
</main>

{#if ask}
	<ConfirmDialog
		bind:open={asking}
		title={ask.title}
		description={ask.description}
		confirmLabel={ask.confirmLabel}
		danger={ask.danger}
		onconfirm={confirmed}
	/>
{/if}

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
	.head {
		display: flex;
		justify-content: space-between;
		align-items: flex-start;
		gap: 16px;
		flex-wrap: wrap;
	}
	h1 {
		font-size: 24px;
		font-weight: 600;
		overflow-wrap: anywhere;
		min-width: 0;
	}
	h2 {
		font-size: 13px;
		font-weight: 600;
		margin: 12px 0 6px;
	}
	.actions {
		display: flex;
		gap: 8px;
		flex-wrap: wrap;
	}
	.link-button {
		display: inline-flex;
		align-items: center;
		height: 40px;
		padding: 0 16px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--surface);
		color: var(--text);
		font-weight: 500;
		text-decoration: none;
	}
	.link-button:hover {
		background: var(--raised);
	}
	.switch {
		border: 0;
		background: none;
		padding: 0;
		margin-left: 8px;
		color: inherit;
		text-decoration: underline;
		cursor: pointer;
	}
	.columns {
		display: flex;
		gap: 24px;
		flex-wrap: wrap;
		align-items: flex-start;
	}
	article,
	aside {
		border: 1px solid var(--border);
		border-radius: 10px;
		background: var(--surface);
		padding: 16px 18px;
	}
	article {
		flex: 999 1 560px;
		min-width: 0;
	}
	aside {
		flex: 1 1 240px;
		max-width: 320px;
	}
	dl {
		margin: 0;
		display: flex;
		flex-direction: column;
	}
	dt {
		color: var(--muted);
		font-size: 12px;
	}
	dd {
		margin: 0 0 10px;
		font-weight: 500;
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	select {
		height: 34px;
		padding: 0 8px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
		max-width: 100%;
	}
	ul {
		margin: 0;
		padding-left: 18px;
		overflow-wrap: anywhere;
	}
	.muted {
		color: var(--muted);
		font-weight: 400;
	}
</style>
