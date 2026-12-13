<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api } from '#lib/api.ts';
	import type { ChangeEvent } from '#lib/changes.ts';
	import { dateTime, relative } from '#lib/time.ts';
	import Button from '#lib/ui/Button.svelte';

	// The trail of a change or a template, newest page first.
	let {
		first,
		cursor,
		path,
		text
	}: { first: ChangeEvent[]; cursor: string; path: string; text: (e: ChangeEvent) => string } = $props();

	let extra = $state<ChangeEvent[]>([]);
	let next = $state('');
	let loading = $state(false);
	$effect(() => {
		void first;
		extra = [];
		next = cursor;
	});
	const events = $derived([...first, ...extra]);

	async function more() {
		loading = true;
		try {
			const res = await api<{ items: ChangeEvent[]; next_cursor?: string }>(
				'GET',
				`${path}?cursor=${encodeURIComponent(next)}`
			);
			extra = [...extra, ...res.items];
			next = res.next_cursor ?? '';
		} finally {
			loading = false;
		}
	}
</script>

<ol>
	{#each events as e (e.id)}
		<li>
			<strong>{e.actor.display_name}</strong>
			{text(e)}
			<span class="muted" title={dateTime(e.created_at)}>· {relative(e.created_at)}</span>
			{#if e.after?.note}<p>{e.after.note}</p>{/if}
			{#if e.after?.comment}<p>{e.after.comment}</p>{/if}
		</li>
	{/each}
</ol>
{#if next}<div><Button onclick={more} {loading}>Load more</Button></div>{/if}

<style>
	ol {
		list-style: none;
		margin: 0 0 8px;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	p {
		margin: 2px 0 0;
		padding-left: 10px;
		border-left: 2px solid var(--border-strong);
		white-space: pre-wrap;
	}
	.muted {
		color: var(--muted);
		font-weight: 400;
	}
</style>
