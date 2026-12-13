<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import {
		articleMarkdown,
		shareable,
		type Article,
		type ArticleSummary,
		type LinkedArticle
	} from '#lib/kb.ts';

	type Props = {
		dept: { id: string; slug: string };
		ticket: number;
		links: LinkedArticle[];
		/** May link and unlink: ticket.update on a ticket that isn't closed. */
		editable: boolean;
		/** What the composer is writing; null when links can't be inserted. */
		composing: 'reply' | 'note' | null;
		oninsert: (markdown: string) => void;
		onchange: () => Promise<void>;
	};
	let { dept, ticket, links, editable, composing, oninsert, onchange }: Props = $props();

	const base = $derived(`/departments/${dept.id}`);
	let search = $state('');
	let results = $state<ArticleSummary[] | null>(null);
	let error = $state('');
	let busy = $state(false);
	const unlinked = $derived(results?.filter((r) => !r.archived && !links.some((l) => l.id === r.id)));

	async function run(fn: () => Promise<void>) {
		error = '';
		busy = true;
		try {
			await fn();
		} catch (e) {
			error = e instanceof ApiError ? (Object.values(e.fields)[0] ?? e.detail ?? e.message) : String(e);
		} finally {
			busy = false;
		}
	}

	function find(event: SubmitEvent) {
		event.preventDefault();
		const q = search.trim();
		if (!q) return;
		run(async () => {
			const p = new URLSearchParams({ q });
			results = (await api<{ items: ArticleSummary[] }>('GET', `${base}/kb/articles?${p}`)).items;
		});
	}

	const link = (id: string) =>
		run(async () => {
			await api('POST', `${base}/tickets/${ticket}/articles`, { article_id: id });
			search = '';
			results = null;
			await onchange();
		});

	const unlink = (id: string) =>
		run(async () => {
			await api('DELETE', `${base}/tickets/${ticket}/articles/${id}`);
			await onchange();
		});

	// The list's title may be an unpublished one: put the published title
	// into the message.
	const insert = (l: LinkedArticle) =>
		run(async () => {
			const a = await api<Article>('GET', `${base}/kb/articles/${l.id}`);
			const title = a.published?.title ?? (composing === 'note' ? a.latest?.title : undefined);
			if (title === undefined) return;
			oninsert(articleMarkdown(location.origin, dept.slug, l.id, title));
		});
</script>

<section aria-label="Articles">
	<h2>Articles</h2>
	{#if error}<p class="error" role="alert">{error}</p>{/if}
	{#if links.length}
		<ul>
			{#each links as l (l.id)}
				<li>
					<!-- A new tab, so a half-written reply isn't lost. -->
					<a href="/{dept.slug}/kb/{l.id}" target="_blank" rel="noopener">{l.title}</a>
					{#if l.archived}<span class="muted">Archived</span>
					{:else if !l.published}<span class="muted">Draft</span>
					{:else if l.visibility === 'internal'}<span class="muted">Staff only</span>{/if}
					<span class="buttons">
						{#if composing === 'note' || (composing === 'reply' && shareable(l))}
							<button type="button" aria-label="Insert link to {l.title}" onclick={() => insert(l)}>
								Insert link
							</button>
						{/if}
						{#if editable}
							<button
								type="button"
								aria-label="Unlink {l.title}"
								disabled={busy}
								onclick={() => unlink(l.id)}
							>
								Unlink
							</button>
						{/if}
					</span>
				</li>
			{/each}
		</ul>
	{:else}
		<p class="muted">None linked.</p>
	{/if}

	{#if editable}
		<form role="search" onsubmit={find}>
			<label for="article-search" class="visually-hidden">Find an article to link</label>
			<input id="article-search" type="search" bind:value={search} placeholder="Find an article to link" />
		</form>
		{#if unlinked}
			{#if unlinked.length}
				<ul aria-label="Matching articles">
					{#each unlinked as r (r.id)}
						<li>
							<span>{r.title}</span>
							<span class="buttons">
								<button type="button" aria-label="Link {r.title}" disabled={busy} onclick={() => link(r.id)}>
									Link
								</button>
							</span>
						</li>
					{/each}
				</ul>
			{:else}
				<p class="muted">No other articles match.</p>
			{/if}
		{/if}
	{/if}
</section>

<style>
	section {
		display: flex;
		flex-direction: column;
		gap: 8px;
		padding: 12px 0;
		border-top: 1px solid var(--border);
	}
	h2 {
		font-size: 13px;
		font-weight: 600;
		margin: 0;
	}
	ul {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
		overflow-wrap: anywhere;
	}
	li {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 2px 8px;
	}
	.buttons {
		margin-left: auto;
		display: inline-flex;
		gap: 8px;
	}
	button {
		border: 0;
		background: none;
		padding: 0;
		font-size: 13px;
		color: var(--accent-strong);
		text-decoration: underline;
		cursor: pointer;
	}
	input {
		width: 100%;
		height: 34px;
		padding: 0 8px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
	}
	p {
		margin: 0;
	}
	.muted {
		color: var(--muted);
		font-size: 13px;
	}
	.error {
		color: var(--danger);
		font-size: 13px;
	}
</style>
