<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { api, ApiError, ifMatch } from '#lib/api.ts';
	import { changePath, emptyForm, formFrom, movedEnd, patchBody, type Change } from '#lib/changes.ts';
	import ChangeFields from '#lib/changes/ChangeFields.svelte';
	import { guardUnsaved } from '#lib/kb/guard.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const c = $derived(data.change);
	const view = $derived(`/${dept.slug}/changes/${c.key}`);

	let form = $state(emptyForm());
	let start = $state(emptyForm());
	let saved = false;
	$effect(() => {
		const change = data.change;
		untrack(() => {
			start = formFrom(change);
			form = formFrom(change);
			saved = false;
		});
	});
	$effect(() => {
		if (form.type === 'standard') form.end = movedEnd(start, form.start);
	});
	const body = $derived(patchBody(start, form));
	const dirty = $derived(Object.keys(body).length > 0);
	guardUnsaved(() => !saved && dirty);

	let error = $state('');
	let errors = $state<Record<string, string>>({});
	let saving = $state(false);
	let conflict = $state(false);

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		saving = true;
		error = '';
		errors = {};
		conflict = false;
		try {
			await api<Change>('PATCH', changePath(dept.id, c.number), body, undefined, ifMatch(c.version));
			saved = true;
			await goto(view, { refreshAll: true });
		} catch (e) {
			if (!(e instanceof ApiError)) throw e;
			if (e.status === 412) {
				conflict = true;
				return;
			}
			errors = e.fields;
			error = Object.keys(e.fields).length ? 'Check the fields below.' : e.detail || e.message;
		} finally {
			saving = false;
		}
	}
</script>

<svelte:head><title>Edit {c.key} · {dept.name} · Linnet</title></svelte:head>

<main class="page">
	<nav aria-label="Breadcrumb" class="crumbs">
		<a href="/{dept.slug}/changes">Changes</a><span aria-hidden="true">/</span>
		<a href={view}>{c.key}</a><span aria-hidden="true">/</span><span>Edit</span>
	</nav>
	<h1>Edit {c.key}</h1>
	{#if c.status === 'scheduled' && c.type !== 'standard'}
		<Alert tone="warn">Changing the risk, window or either plan sends this change back for approval.</Alert>
	{/if}
	{#if conflict}
		<Alert>
			This change was updated while you were editing. Your text is still here: copy what you need, then
			<a href={view} target="_blank" rel="noreferrer">look at the current version</a> and reload this page.
		</Alert>
	{/if}
	{#if error}<Alert>{error}</Alert>{/if}
	<form onsubmit={submit}>
		<ChangeFields bind:form draft={c.status === 'draft'} {errors} />
		<div class="row">
			<Button type="submit" variant="primary" loading={saving} disabled={!form.title.trim() || !dirty}>
				Save
			</Button>
			<a href={view}>Cancel</a>
		</div>
	</form>
</main>

<style>
	.page {
		width: 100%;
		max-width: 900px;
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
	form {
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	.row {
		display: flex;
		gap: 16px;
		align-items: center;
	}
</style>
