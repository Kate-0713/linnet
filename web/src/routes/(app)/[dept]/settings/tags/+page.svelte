<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import { tagColours, type Tag, type TagColour } from '#lib/tickets.ts';
	import TagChip from '#lib/tickets/TagChip.svelte';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);

	const colourLabel = (c: TagColour) => c[0].toUpperCase() + c.slice(1);

	let error = $state('');
	let newName = $state('');
	let newColour = $state<TagColour>('grey');
	let adding = $state(false);
	const refresh = () => invalidate('linnet:tags');

	function fail(e: unknown) {
		error = e instanceof ApiError ? (Object.values(e.fields)[0] ?? e.detail ?? e.message) : String(e);
	}

	async function add(e: SubmitEvent) {
		e.preventDefault();
		adding = true;
		error = '';
		try {
			await api('POST', `/departments/${dept.id}/tags`, { name: newName.trim(), colour: newColour });
			newName = '';
			newColour = 'grey';
			await refresh();
		} catch (e) {
			fail(e);
		} finally {
			adding = false;
		}
	}

	async function patchTag(t: Tag, body: { name?: string; colour?: TagColour; archived?: boolean }) {
		error = '';
		try {
			await api('PATCH', `/departments/${dept.id}/tags/${t.id}`, body);
		} catch (e) {
			fail(e);
		} finally {
			await refresh();
		}
	}

	function rename(t: Tag, input: HTMLInputElement) {
		const v = input.value.trim();
		if (v && v !== t.name) patchTag(t, { name: v });
		else input.value = t.name;
	}
</script>

<svelte:head><title>Tags · {dept.name} · Linnet</title></svelte:head>

<PageHeader
	title="Tags"
	description="Labels technicians can put on {dept.name} tickets. Tags are for staff only: requesters never see them."
/>

<section class="card tags" aria-labelledby="tags-title">
	<div class="head">
		<h2 id="tags-title" class="visually-hidden">Tags</h2>
		<p class="help">
			Filter by tag with <code>tag:name</code> in the ticket search. Archived tags stay on old tickets but can't
			be added to others.
		</p>
		{#if error}<Alert>{error}</Alert>{/if}
	</div>
	<ul>
		{#each data.tags as t (t.id)}
			<li class:archived={t.archived}>
				{#if t.archived}
					<span class="name"><TagChip tag={t} /></span>
					<span class="pill">Archived</span>
					<button type="button" class="small-btn" onclick={() => patchTag(t, { archived: false })}>
						Restore
					</button>
				{:else}
					<span class="swatch" style:--c="var(--tag-{t.colour})" aria-hidden="true"></span>
					<input
						class="name-input"
						type="text"
						aria-label="Name of {t.name}"
						value={t.name}
						maxlength={50}
						onchange={(e) => rename(t, e.currentTarget)}
					/>
					<select
						class="colour"
						aria-label="Colour of {t.name}"
						value={t.colour}
						onchange={(e) => patchTag(t, { colour: e.currentTarget.value as TagColour })}
					>
						{#each tagColours as c (c)}<option value={c}>{colourLabel(c)}</option>{/each}
					</select>
					<button type="button" class="small-btn" onclick={() => patchTag(t, { archived: true })}>
						Archive
					</button>
				{/if}
			</li>
		{:else}
			<li class="muted">No tags yet.</li>
		{/each}
	</ul>
	<form class="add" onsubmit={add}>
		<label for="new-tag" class="visually-hidden">New tag</label>
		<input
			id="new-tag"
			class="input"
			type="text"
			placeholder="New tag"
			maxlength={50}
			bind:value={newName}
			required
		/>
		<label for="new-tag-colour" class="visually-hidden">Colour</label>
		<select id="new-tag-colour" class="input" bind:value={newColour}>
			{#each tagColours as c (c)}<option value={c}>{colourLabel(c)}</option>{/each}
		</select>
		<Button type="submit" loading={adding}>Add</Button>
	</form>
</section>

<style>
	.tags {
		overflow: hidden;
		max-width: 720px;
	}
	.head {
		padding: 20px 20px 14px;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	ul {
		list-style: none;
		margin: 0;
		padding: 0;
	}
	li {
		display: flex;
		align-items: center;
		gap: 10px;
		padding: 8px 14px;
		border-top: 1px solid var(--border);
	}
	.swatch {
		flex: none;
		width: 12px;
		height: 12px;
		margin-left: 4px;
		border-radius: 50%;
		background: var(--c);
	}
	.name,
	.name-input {
		flex: 1;
		min-width: 0;
	}
	.name-input {
		height: 34px;
		padding: 0 8px;
		border: 1px solid transparent;
		border-radius: var(--radius);
		background: transparent;
	}
	.name-input:hover,
	.name-input:focus {
		border-color: var(--border-strong);
		background: var(--input);
	}
	.colour {
		height: 34px;
		padding: 0 6px;
		border: 1px solid transparent;
		border-radius: var(--radius);
		background: transparent;
	}
	.colour:hover,
	.colour:focus {
		border-color: var(--border-strong);
		background: var(--input);
	}
	.add {
		display: flex;
		gap: 8px;
		padding: 14px;
		border-top: 1px solid var(--border);
		background: var(--raised);
	}
	.add input {
		flex: 1;
	}
	code {
		font-family: var(--mono);
		font-size: 12px;
	}
</style>
