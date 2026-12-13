<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { api, ApiError, ifMatch } from '#lib/api.ts';
	import TemplateFields from '#lib/changes/TemplateFields.svelte';
	import {
		emptyTemplateForm,
		templateFormFrom,
		templatePatch,
		templatePath,
		type ChangeTemplate
	} from '#lib/changeTemplates.ts';
	import { guardUnsaved } from '#lib/kb/guard.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const t = $derived(data.template);
	const base = $derived(`/${dept.slug}/changes/templates`);
	const view = $derived(`${base}/${t.id}`);

	let form = $state(emptyTemplateForm());
	let start = $state(emptyTemplateForm());
	let saved = false;
	$effect(() => {
		const template = data.template;
		untrack(() => {
			start = templateFormFrom(template);
			form = templateFormFrom(template);
			saved = false;
		});
	});
	const body = $derived(templatePatch(start, form));
	const dirty = $derived(Object.keys(body).length > 0);
	// Anything but the two names is what was approved.
	const unapproves = $derived(Object.keys(body).some((k) => k !== 'name' && k !== 'title'));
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
			await api<ChangeTemplate>('PATCH', templatePath(dept.id, t.id), body, undefined, ifMatch(t.version));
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

<svelte:head><title>Edit {t.name} · {dept.name} · Linnet</title></svelte:head>

<nav aria-label="Breadcrumb" class="crumbs">
	<a href={base}>Standard templates</a><span aria-hidden="true">/</span>
	<a href={view}>{t.name}</a><span aria-hidden="true">/</span><span>Edit</span>
</nav>
<h1>Edit template</h1>
{#if t.status !== 'draft'}
	<Alert tone="warn">
		Changing the risk, duration or either plan takes this template back to draft, to be approved again.
		{unapproves ? 'Saving will do that.' : ''}
	</Alert>
{/if}
{#if conflict}
	<Alert>
		This template was updated while you were editing. Your text is still here: copy what you need, then
		<a href={view} target="_blank" rel="noreferrer">look at the current version</a> and reload this page.
	</Alert>
{/if}
{#if error}<Alert>{error}</Alert>{/if}
<form onsubmit={submit}>
	<TemplateFields bind:form {errors} />
	<div class="row">
		<Button
			type="submit"
			variant="primary"
			loading={saving}
			disabled={!form.name.trim() || !form.title.trim() || !dirty}
		>
			Save
		</Button>
		<a href={view}>Cancel</a>
	</div>
</form>
