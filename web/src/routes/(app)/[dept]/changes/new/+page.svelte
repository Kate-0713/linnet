<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto } from '$app/navigation';
	import { api, ApiError, Retryable } from '#lib/api.ts';
	import { createBody, emptyForm, type Change } from '#lib/changes.ts';
	import ChangeFields from '#lib/changes/ChangeFields.svelte';
	import { guardUnsaved } from '#lib/kb/guard.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);

	let form = $state(emptyForm());
	let error = $state('');
	let errors = $state<Record<string, string>>({});
	let saving = $state(false);
	let saved = false;
	const retry = new Retryable();
	guardUnsaved(() => !saved && (form.title !== '' || form.implementation !== '' || form.rollback !== ''));

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		saving = true;
		error = '';
		errors = {};
		try {
			const c = await retry.run((headers) =>
				api<Change>('POST', `/departments/${dept.id}/changes`, createBody(form), undefined, headers)
			);
			saved = true;
			await goto(`/${dept.slug}/changes/${c.key}`);
		} catch (e) {
			if (!(e instanceof ApiError)) throw e;
			errors = e.fields;
			error = Object.keys(e.fields).length ? 'Check the fields below.' : e.detail || e.message;
		} finally {
			saving = false;
		}
	}
</script>

<svelte:head><title>New change · {dept.name} · Linnet</title></svelte:head>

<main class="page">
	<nav aria-label="Breadcrumb" class="crumbs">
		<a href="/{dept.slug}/changes">Changes</a><span aria-hidden="true">/</span><span>New change</span>
	</nav>
	<h1>New change</h1>
	{#if error}<Alert>{error}</Alert>{/if}
	<form onsubmit={submit}>
		<ChangeFields bind:form {errors} />
		<p class="hint">This saves a draft. You can add files and link tickets once it exists.</p>
		<div class="row">
			<Button type="submit" variant="primary" loading={saving} disabled={!form.title.trim()}>
				Save draft
			</Button>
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
	.hint {
		margin: 0;
		color: var(--muted);
	}
</style>
