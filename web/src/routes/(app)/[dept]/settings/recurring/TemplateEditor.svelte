<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		levelLabels,
		matrixPriority,
		priorityLabels,
		type Category,
		type Level,
		type PersonOption,
		type Priority
	} from '#lib/tickets.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import type { Template } from './+page.ts';

	let {
		deptId,
		template,
		people,
		categories,
		onsaved,
		ondelete,
		oncancel
	}: {
		deptId: string;
		template: Template | null;
		people: PersonOption[];
		categories: Category[];
		onsaved: (t: Template) => Promise<void>;
		ondelete: (t: Template) => void;
		oncancel: () => void;
	} = $props();

	const me = $derived(session.current?.user);
	// Requesters: anyone in the department (and you, who may not be listed).
	const requesters = $derived(
		me && !people.some((p) => p.id === me.id)
			? [{ id: me.id, display_name: me.display_name, username: me.username, technician: true }, ...people]
			: people
	);
	const technicians = $derived(people.filter((p) => p.technician));
	const levels = Object.keys(levelLabels) as Level[];

	let name = $state('');
	let title = $state('');
	let description = $state('');
	let impact = $state<Level>('medium');
	let urgency = $state<Level>('medium');
	let priority = $state<'' | Priority>('');
	let categoryID = $state('');
	let assigneeID = $state('');
	let requesterID = $state('');
	let dueHours = $state('');
	let shown: string | null = null;
	$effect(() => {
		const key = template?.id ?? 'new';
		if (key === shown) return;
		shown = key;
		name = template?.name ?? '';
		title = template?.title ?? '';
		description = template?.description_md ?? '';
		impact = template?.impact ?? 'medium';
		urgency = template?.urgency ?? 'medium';
		priority = template?.priority ?? '';
		categoryID = template?.category_id ?? '';
		assigneeID = template?.assignee_id ?? '';
		requesterID = template?.requester_id ?? me?.id ?? '';
		dueHours = template?.due_after_hours ? String(template.due_after_hours) : '';
		errors = {};
		error = '';
	});

	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let saving = $state(false);
	async function save(e: SubmitEvent) {
		e.preventDefault();
		const hours = dueHours.trim();
		if (hours && !/^\d+$/.test(hours)) {
			errors = { due_after_hours: 'must be a whole number of hours' };
			return;
		}
		saving = true;
		errors = {};
		error = '';
		const body = {
			name: name.trim(),
			title: title.trim(),
			description_md: description,
			impact,
			urgency,
			priority: priority || null,
			category_id: categoryID || null,
			assignee_id: assigneeID || null,
			requester_id: requesterID,
			due_after_hours: hours ? Number(hours) : null
		};
		try {
			const t = template
				? await api<Template>('PATCH', `/departments/${deptId}/templates/${template.id}`, body)
				: await api<Template>('POST', `/departments/${deptId}/templates`, body);
			await onsaved(t);
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) {
				errors = e.fields;
				error = 'Something needs fixing; see below.';
			} else error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			saving = false;
		}
	}
</script>

<form class="card padded" onsubmit={save}>
	<h2>{template ? `Edit template: ${template.name}` : 'New template'}</h2>
	{#if error}<Alert>{error}</Alert>{/if}
	<div class="field-grid">
		<TextField
			label="Template name"
			bind:value={name}
			error={errors.name}
			hint="Only shown here."
			required
			maxlength={100}
		/>
		<TextField label="Ticket title" bind:value={title} error={errors.title} required maxlength={200} />
	</div>
	<label class="field-label">
		Description
		<textarea rows="5" bind:value={description} aria-invalid={errors.description_md ? 'true' : undefined}
		></textarea>
		{#if errors.description_md}<span class="field-error">{errors.description_md}</span>{:else}<span
				class="help"
			>
				Markdown. A checklist works well: - [ ] Check the backup log.
			</span>{/if}
	</label>
	<div class="field-grid">
		<label class="field-label">
			Impact
			<select bind:value={impact}>
				{#each levels as l (l)}<option value={l}>{levelLabels[l]}</option>{/each}
			</select>
		</label>
		<label class="field-label">
			Urgency
			<select bind:value={urgency}>
				{#each levels as l (l)}<option value={l}>{levelLabels[l]}</option>{/each}
			</select>
		</label>
		<label class="field-label">
			Priority
			<select bind:value={priority}>
				<option value="">{priorityLabels[matrixPriority(impact, urgency)]} (from impact × urgency)</option>
				{#each Object.keys(priorityLabels) as p (p)}<option value={p}>
						{priorityLabels[p as Priority]}
					</option>{/each}
			</select>
		</label>
		<label class="field-label">
			Category
			<select bind:value={categoryID} aria-invalid={errors.category_id ? 'true' : undefined}>
				<option value="">None</option>
				{#each categories as c (c.id)}<option value={c.id}>{c.name}</option>{/each}
			</select>
			{#if errors.category_id}<span class="field-error">{errors.category_id}</span>{/if}
		</label>
		<label class="field-label">
			Requester
			<select bind:value={requesterID} aria-invalid={errors.requester_id ? 'true' : undefined}>
				{#each requesters as p (p.id)}<option value={p.id}>{p.display_name}</option>{/each}
			</select>
			{#if errors.requester_id}<span class="field-error">{errors.requester_id}</span>{/if}
		</label>
		<label class="field-label">
			Assignee
			<select bind:value={assigneeID} aria-invalid={errors.assignee_id ? 'true' : undefined}>
				<option value="">Unassigned</option>
				{#each technicians as p (p.id)}<option value={p.id}>{p.display_name}</option>{/each}
			</select>
			{#if errors.assignee_id}<span class="field-error">{errors.assignee_id}</span>{/if}
		</label>
		<label class="field-label">
			Due after
			<span class="inline">
				<input
					type="text"
					inputmode="numeric"
					pattern="[0-9]*"
					bind:value={dueHours}
					class="hours"
					aria-invalid={errors.due_after_hours ? 'true' : undefined}
				/>
				hours
			</span>
			{#if errors.due_after_hours}<span class="field-error">{errors.due_after_hours}</span>{:else}<span
					class="help"
				>
					From when the ticket is raised. Empty for no due date.
				</span>{/if}
		</label>
	</div>
	<div class="form-actions">
		<span class="grow"></span>
		{#if template}<Button variant="danger" onclick={() => ondelete(template)}>Delete</Button>{/if}
		<Button onclick={oncancel}>Cancel</Button>
		<Button type="submit" variant="primary" loading={saving}>
			{template ? 'Save template' : 'Create template'}
		</Button>
	</div>
</form>

<style>
	.inline {
		display: flex;
		align-items: center;
		gap: 8px;
		font-weight: 400;
	}
	.hours {
		width: 100px;
		height: 40px;
		padding: 0 12px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
	}
	.grow {
		flex: 1;
	}
</style>
