<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto } from '$app/navigation';
	import { api, Retryable, ApiError } from '#lib/api.ts';
	import { can } from '#lib/departments.ts';
	import { limitBytes, type Suggestion } from '#lib/kb.ts';
	import { session } from '#lib/session.svelte.ts';
	import { levelLabels, priorityLabels, type Level, type Priority, type Ticket } from '#lib/tickets.ts';
	import { fromLocalInput } from '#lib/time.ts';
	import TextField from '#lib/ui/TextField.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Alert from '#lib/ui/Alert.svelte';
	import TagChip from '#lib/tickets/TagChip.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const canUpdate = $derived(can(dept, 'ticket.update'));
	const canAssign = $derived(can(dept, 'ticket.assign'));
	const me = $derived(session.current?.user.id ?? '');

	let title = $state('');
	let description = $state('');
	let impact = $state<Level>('medium');
	let urgency = $state<Level>('medium');
	let priority = $state(''); // '' = from impact × urgency
	let category = $state('');
	let requester = $state('');
	let assignee = $state('');
	let dueAt = $state('');
	let tagIDs = $state<string[]>([]);

	// Articles that may answer it, from the title only: the description
	// would end up in proxy logs as part of the address. They never block
	// raising the ticket.
	let suggested = $state<Suggestion[]>([]);
	$effect(() => {
		const text = limitBytes(title.trim(), 500);
		const path = `/departments/${dept.id}/kb/suggestions?`;
		if (text.length < 3) {
			suggested = [];
			return;
		}
		let stale = false;
		const timer = setTimeout(async () => {
			const found = await api<{ items: Suggestion[] }>('GET', path + new URLSearchParams({ text })).then(
				(r) => r.items,
				() => []
			);
			if (!stale) suggested = found;
		}, 400);
		return () => {
			stale = true;
			clearTimeout(timer);
		};
	});

	let error = $state('');
	let fields = $state<Record<string, string>>({});
	let busy = $state(false);

	const levels = (Object.keys(levelLabels) as Level[]).map((l) => ({ value: l, label: levelLabels[l] }));

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		error = '';
		fields = {};
		busy = true;
		try {
			const body: Record<string, unknown> = { title, description_md: description, impact, urgency };
			if (category) body.category_id = category;
			if (requester && requester !== me) body.requester_id = requester;
			if (assignee) body.assignee_id = assignee;
			if (priority) body.priority = priority;
			const due = fromLocalInput(dueAt);
			if (due) body.due_at = due;
			if (tagIDs.length) body.tag_ids = tagIDs;
			const t = await createRetry.run((h) =>
				api<Ticket>('POST', `/departments/${dept.id}/tickets`, body, undefined, h)
			);
			await goto(`/${dept.slug}/tickets/${t.key}`, { replace: true });
		} catch (e) {
			if (e instanceof ApiError) {
				fields = e.fields;
				error = Object.keys(e.fields).length ? 'Please fix the fields below.' : e.message;
			} else {
				error = String(e);
			}
		} finally {
			busy = false;
		}
	}
	// Retrying after a dropped connection can't raise the ticket twice.
	const createRetry = new Retryable();
</script>

<svelte:head><title>New ticket · {dept.name} · Linnet</title></svelte:head>

<main class="page">
	<nav aria-label="Breadcrumb" class="crumbs">
		<a href="/{dept.slug}/tickets">{dept.name}</a> / New ticket
	</nav>
	<h1>New ticket</h1>
	{#if error}<Alert>{error}</Alert>{/if}
	<form onsubmit={submit} class="form">
		<TextField label="Title" bind:value={title} error={fields.title} required maxlength={300} />
		<div aria-live="polite">
			{#if suggested.length}
				<section class="suggestions" aria-labelledby="suggestions-title">
					<h2 id="suggestions-title">These articles might help</h2>
					<ul>
						{#each suggested as s (s.id)}
							<li><a href="/{dept.slug}/kb/{s.id}" target="_blank" rel="noopener">{s.title}</a></li>
						{/each}
					</ul>
				</section>
			{/if}
		</div>
		<div class="field">
			<label for="description">Description</label>
			<textarea
				id="description"
				bind:value={description}
				rows="8"
				aria-invalid={fields.description_md ? 'true' : undefined}></textarea>
			<p class="hint">
				{fields.description_md ?? 'Markdown is supported. Attach files in a reply once the ticket exists.'}
			</p>
		</div>
		<div class="grid">
			<Select label="Impact" bind:value={impact} options={levels} error={fields.impact} />
			<Select label="Urgency" bind:value={urgency} options={levels} error={fields.urgency} />
			{#if data.categories.length}
				<Select
					label="Category"
					bind:value={category}
					error={fields.category_id}
					options={[
						{ value: '', label: 'None' },
						...data.categories.map((c) => ({ value: c.id, label: c.name }))
					]}
				/>
			{/if}
		</div>
		{#if canUpdate || canAssign}
			<fieldset>
				<legend>Technician options</legend>
				<div class="grid">
					{#if canUpdate}
						<Select
							label="Requester"
							bind:value={requester}
							error={fields.requester_id}
							options={[
								{ value: '', label: 'Me' },
								...data.people.filter((p) => p.id !== me).map((p) => ({ value: p.id, label: p.display_name }))
							]}
						/>
					{/if}
					{#if canAssign}
						<Select
							label="Assignee"
							bind:value={assignee}
							error={fields.assignee_id}
							options={[
								{ value: '', label: 'Unassigned' },
								...data.people
									.filter((p) => p.technician)
									.map((p) => ({ value: p.id, label: p.display_name }))
							]}
						/>
					{/if}
					{#if canUpdate}
						<Select
							label="Priority"
							bind:value={priority}
							error={fields.priority}
							options={[
								{ value: '', label: 'From impact × urgency' },
								...(Object.keys(priorityLabels) as Priority[]).map((p) => ({
									value: p,
									label: priorityLabels[p]
								}))
							]}
						/>
						<TextField label="Due" type="datetime-local" bind:value={dueAt} error={fields.due_at} />
					{/if}
				</div>
				{#if data.tags.length}
					<fieldset class="tags" aria-describedby="tags-help">
						<legend>Tags</legend>
						<div class="tag-list">
							{#each data.tags as g (g.id)}
								<label class="tag-option">
									<input type="checkbox" value={g.id} bind:group={tagIDs} />
									<TagChip tag={g} />
								</label>
							{/each}
						</div>
						{#if fields.tag_ids}<span class="field-error">{fields.tag_ids}</span>{:else}<p
								class="hint"
								id="tags-help"
							>
								Staff only: the requester won't see them.
							</p>{/if}
					</fieldset>
				{/if}
			</fieldset>
		{/if}
		<div class="actions">
			<a href="/{dept.slug}/tickets" class="cancel">Cancel</a>
			<Button type="submit" variant="primary" loading={busy}>Create ticket</Button>
		</div>
	</form>
</main>

<style>
	.page {
		width: 100%;
		max-width: 820px;
		margin: 0 auto;
		padding: 24px 28px 40px;
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	.crumbs {
		color: var(--muted);
	}
	.crumbs a {
		color: inherit;
	}
	h1 {
		font-size: 22px;
		font-weight: 600;
	}
	.form {
		display: flex;
		flex-direction: column;
		gap: 18px;
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--radius-lg);
		padding: 24px;
	}
	.suggestions {
		padding: 12px 14px;
		border-radius: var(--radius);
		background: var(--accent-soft);
	}
	.suggestions h2 {
		margin: 0 0 6px;
		font-size: 13px;
		font-weight: 600;
	}
	.suggestions ul {
		margin: 0;
		padding-left: 18px;
		overflow-wrap: anywhere;
	}
	.field {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	.field label {
		font-weight: 500;
	}
	textarea {
		padding: 10px 12px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
		resize: vertical;
		line-height: 1.5;
	}
	textarea[aria-invalid='true'] {
		border-color: var(--danger);
	}
	.hint {
		margin: 0;
		font-size: 13px;
		color: var(--muted);
	}
	.grid {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
		gap: 14px;
	}
	fieldset {
		border: 0;
		border-top: 1px solid var(--border);
		padding: 16px 0 0;
		margin: 0;
	}
	legend {
		font-weight: 600;
		padding: 0 8px 0 0;
	}
	.actions {
		display: flex;
		justify-content: flex-end;
		align-items: center;
		gap: 12px;
	}
	.cancel {
		color: var(--muted);
	}
	fieldset.tags {
		border: 0;
		padding: 14px 0 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	fieldset.tags legend {
		font-weight: 500;
		margin-bottom: 8px;
	}
	.tag-list {
		display: flex;
		flex-wrap: wrap;
		gap: 6px 14px;
	}
	.tag-option {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		cursor: pointer;
	}
</style>
