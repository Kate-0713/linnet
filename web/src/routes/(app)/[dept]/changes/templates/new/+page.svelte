<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto } from '$app/navigation';
	import { api, ApiError, Retryable } from '#lib/api.ts';
	import TemplateFields from '#lib/changes/TemplateFields.svelte';
	import {
		emptyTemplateForm,
		templateBody,
		templatesPath,
		type ChangeTemplate
	} from '#lib/changeTemplates.ts';
	import { guardUnsaved } from '#lib/kb/guard.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const base = $derived(`/${dept.slug}/changes`);

	let form = $state(emptyTemplateForm());
	let error = $state('');
	let errors = $state<Record<string, string>>({});
	let saving = $state(false);
	let saved = false;
	const retry = new Retryable();
	guardUnsaved(() => !saved && (form.name !== '' || form.implementation !== '' || form.rollback !== ''));

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		saving = true;
		error = '';
		errors = {};
		try {
			const t = await retry.run((headers) =>
				api<ChangeTemplate>('POST', templatesPath(dept.id), templateBody(form), undefined, headers)
			);
			saved = true;
			await goto(`${base}/templates/${t.id}`);
		} catch (e) {
			if (!(e instanceof ApiError)) throw e;
			errors = e.fields;
			error = Object.keys(e.fields).length ? 'Check the fields below.' : e.detail || e.message;
		} finally {
			saving = false;
		}
	}
</script>

<svelte:head><title>New template · {dept.name} · Linnet</title></svelte:head>

<nav aria-label="Breadcrumb" class="crumbs">
	<a href={base}>Changes</a><span aria-hidden="true">/</span>
	<a href="{base}/templates">Standard templates</a><span aria-hidden="true">/</span><span>New</span>
</nav>
<h1>New template</h1>
{#if error}<Alert>{error}</Alert>{/if}
<form onsubmit={submit}>
	<TemplateFields bind:form {errors} />
	<p class="muted">This saves a draft. It needs approval before changes can be raised from it.</p>
	<div class="row">
		<Button
			type="submit"
			variant="primary"
			loading={saving}
			disabled={!form.name.trim() || !form.title.trim()}
		>
			Save draft
		</Button>
	</div>
</form>
