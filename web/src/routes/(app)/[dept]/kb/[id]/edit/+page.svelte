<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { tick, untrack } from 'svelte';
	import { SvelteSet } from 'svelte/reactivity';
	import { goto } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import {
		fileMarkdown,
		filePath,
		MAX_FILE_SIZE,
		revisionFiles,
		type Article,
		type ArticleFile
	} from '#lib/kb.ts';
	import ArticleFields from '#lib/kb/ArticleFields.svelte';
	import { guardUnsaved } from '#lib/kb/guard.ts';
	import { formatSize } from '#lib/tickets.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const a = $derived(data.article);
	const view = $derived(`/${dept.slug}/kb/${a.id}`);
	const apiBase = $derived(`/departments/${dept.id}/kb/articles/${a.id}`);

	// What the editor started from; a save names it, so it can't silently
	// overwrite someone else's (the server answers 409).
	let base = $state(0);
	let title = $state('');
	let body = $state('');
	let files = $state<ArticleFile[]>([]);
	const dropped = new SvelteSet<string>();
	let saved = false;
	$effect(() => {
		const latest = data.latest;
		untrack(() => {
			base = latest.number;
			title = latest.title;
			body = latest.body_md;
			files = latest.files;
			dropped.clear();
			saved = false;
		});
	});
	const dirty = $derived(
		title !== data.latest.title ||
			body !== data.latest.body_md ||
			revisionFiles(body, files, dropped).join() !== data.latest.files.map((f) => f.id).join()
	);
	guardUnsaved(() => !saved && dirty);

	let textarea = $state<HTMLTextAreaElement>();
	let fileInput = $state<HTMLInputElement>();
	let error = $state('');
	let errors = $state<Record<string, string>>({});
	let saving = $state(false);
	let uploading = $state(false);
	let conflict = $state(false);

	const message = (e: unknown) =>
		e instanceof ApiError ? (Object.values(e.fields)[0] ?? e.detail ?? e.message) : String(e);

	async function upload(list: FileList | null) {
		if (!list) return;
		error = '';
		uploading = true;
		try {
			for (const f of Array.from(list)) {
				if (f.size > MAX_FILE_SIZE) {
					error = `${f.name} is too large: files may be at most 25 MiB each.`;
					continue;
				}
				const form = new FormData();
				form.append('file', f, f.name);
				const up = await api<ArticleFile>('POST', `${apiBase}/files`, form);
				files = [...files, up];
			}
		} catch (e) {
			error = message(e);
		} finally {
			uploading = false;
			if (fileInput) fileInput.value = '';
		}
	}

	async function insert(f: ArticleFile) {
		dropped.delete(f.id);
		const md = fileMarkdown(f, filePath(dept.id, a.id, f.id));
		const at = textarea?.selectionStart ?? body.length;
		body = body.slice(0, at) + md + body.slice(textarea?.selectionEnd ?? at);
		await tick();
		textarea?.focus();
		textarea?.setSelectionRange(at + md.length, at + md.length);
	}

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		saving = true;
		error = '';
		errors = {};
		conflict = false;
		try {
			await api<Article>('POST', `${apiBase}/revisions`, {
				base_revision: base,
				title,
				body_md: body,
				file_ids: revisionFiles(body, files, dropped)
			});
			saved = true;
			await goto(view, { refreshAll: true });
		} catch (e) {
			if (e instanceof ApiError && e.status === 409) {
				conflict = true;
				return;
			}
			if (e instanceof ApiError) errors = e.fields;
			error = message(e);
		} finally {
			saving = false;
		}
	}
</script>

<svelte:head><title>Edit {data.latest.title} · {dept.name} · Linnet</title></svelte:head>

<main class="page">
	<nav aria-label="Breadcrumb" class="crumbs">
		<a href="/{dept.slug}/kb">Knowledge base</a><span aria-hidden="true">/</span>
		<a href={view}>{data.latest.title}</a><span aria-hidden="true">/</span><span>Edit</span>
	</nav>
	<h1>Edit article</h1>
	{#if conflict}
		<Alert>
			Someone else saved this article while you were editing. Your text is still here: copy what you need,
			then
			<a href={view} target="_blank" rel="noreferrer">compare it with theirs</a> and reload this page.
		</Alert>
	{/if}
	{#if error}<Alert>{error}</Alert>{/if}

	<form onsubmit={submit}>
		<ArticleFields bind:title bind:body bind:textarea {errors} />

		<fieldset>
			<legend>Files</legend>
			{#if files.length}
				<ul>
					{#each files as f (f.id)}
						{@const used = body.includes(`/files/${f.id}`)}
						<li>
							<label>
								<input
									type="checkbox"
									checked={used || !dropped.has(f.id)}
									disabled={used}
									onchange={(e) => (e.currentTarget.checked ? dropped.delete(f.id) : dropped.add(f.id))}
								/>
								{f.filename}
							</label>
							<span class="muted">{formatSize(f.size)}{used ? ' · used in the text' : ''}</span>
							<Button variant="ghost" onclick={() => insert(f)} aria-label="Insert {f.filename}">
								Insert
							</Button>
						</li>
					{/each}
				</ul>
			{/if}
			<label class="add">
				Add files
				<input
					bind:this={fileInput}
					type="file"
					multiple
					disabled={uploading}
					onchange={(e) => upload(e.currentTarget.files)}
				/>
			</label>
			<p class="muted">Readers can open a ticked file once this version is published.</p>
		</fieldset>

		<div class="row">
			<Button
				type="submit"
				variant="primary"
				loading={saving}
				disabled={!title.trim() || !dirty || uploading}
			>
				Save draft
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
	fieldset {
		border: 1px solid var(--border);
		border-radius: 10px;
		padding: 12px 16px;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	legend {
		font-weight: 500;
		padding: 0 4px;
	}
	ul {
		list-style: none;
		margin: 0;
		padding: 0;
	}
	li {
		display: flex;
		align-items: center;
		gap: 12px;
		flex-wrap: wrap;
		overflow-wrap: anywhere;
	}
	.add {
		display: flex;
		gap: 10px;
		align-items: center;
		flex-wrap: wrap;
	}
	.row {
		display: flex;
		gap: 16px;
		align-items: center;
	}
	.muted {
		margin: 0;
		color: var(--muted);
		font-size: 13px;
	}
</style>
