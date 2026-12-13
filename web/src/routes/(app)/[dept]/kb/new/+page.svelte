<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto } from '$app/navigation';
	import { api, ApiError, Retryable } from '#lib/api.ts';
	import { visibilityLabels, type Article, type Visibility } from '#lib/kb.ts';
	import ArticleFields from '#lib/kb/ArticleFields.svelte';
	import { guardUnsaved } from '#lib/kb/guard.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Select from '#lib/ui/Select.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);

	let title = $state('');
	let body = $state('');
	let visibility = $state('internal');
	let category = $state('');
	let error = $state('');
	let errors = $state<Record<string, string>>({});
	let saving = $state(false);
	let saved = false;
	const retry = new Retryable();
	guardUnsaved(() => !saved && (title !== '' || body !== ''));

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		saving = true;
		error = '';
		errors = {};
		try {
			const a = await retry.run((headers) =>
				api<Article>(
					'POST',
					`/departments/${dept.id}/kb/articles`,
					{ title, body_md: body, visibility, category_id: category || null },
					undefined,
					headers
				)
			);
			saved = true;
			await goto(`/${dept.slug}/kb/${a.id}`);
		} catch (e) {
			if (!(e instanceof ApiError)) throw e;
			errors = e.fields;
			error = Object.keys(e.fields).length ? 'Check the fields below.' : e.detail || e.message;
		} finally {
			saving = false;
		}
	}
</script>

<svelte:head><title>New article · {dept.name} · Linnet</title></svelte:head>

<main class="page">
	<nav aria-label="Breadcrumb" class="crumbs">
		<a href="/{dept.slug}/kb">Knowledge base</a><span aria-hidden="true">/</span><span>New article</span>
	</nav>
	<h1>New article</h1>
	{#if error}<Alert>{error}</Alert>{/if}
	<form onsubmit={submit}>
		<div class="row">
			<Select
				label="Readers"
				bind:value={visibility}
				options={(Object.keys(visibilityLabels) as Visibility[]).map((v) => ({
					value: v,
					label: visibilityLabels[v]
				}))}
			/>
			<Select
				label="Category"
				bind:value={category}
				options={[
					{ value: '', label: 'None' },
					...data.categories.map((c) => ({ value: c.id, label: c.name }))
				]}
			/>
		</div>
		<ArticleFields bind:title bind:body {errors} />
		<p class="hint">This saves a draft. You can add files and images once it exists.</p>
		<div class="row">
			<Button type="submit" variant="primary" loading={saving} disabled={!title.trim()}>Save draft</Button>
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
		gap: 12px;
		flex-wrap: wrap;
	}
	.hint {
		margin: 0;
		color: var(--muted);
	}
</style>
