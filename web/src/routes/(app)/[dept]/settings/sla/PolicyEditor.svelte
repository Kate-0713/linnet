<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import type { BusinessCalendar } from '#lib/calendars.ts';
	import { splitMins, toMins, type Policy } from '#lib/sla.ts';
	import { priorityLabels, type Category, type Priority, type Tag } from '#lib/tickets.ts';
	import TagChip from '#lib/tickets/TagChip.svelte';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import TextField from '#lib/ui/TextField.svelte';

	let {
		deptId,
		policy,
		categories,
		tags,
		calendars,
		onsaved,
		ondelete,
		oncancel
	}: {
		deptId: string;
		policy: Policy | null;
		categories: Category[];
		tags: Tag[];
		calendars: BusinessCalendar[];
		onsaved: () => Promise<void>;
		ondelete: (p: Policy) => void;
		oncancel: () => void;
	} = $props();

	const priorities = Object.keys(priorityLabels) as Priority[];

	let name = $state('');
	let active = $state(true);
	let chosenPriorities = $state<string[]>([]);
	let categoryIDs = $state<string[]>([]);
	let tagIDs = $state<string[]>([]);
	let respH = $state('');
	let respM = $state('');
	let resH = $state('');
	let resM = $state('');
	let calendarID = $state('');
	let shown: string | null = null;
	$effect(() => {
		const key = policy?.id ?? 'new';
		if (key === shown) return;
		shown = key;
		name = policy?.name ?? '';
		active = policy?.active ?? true;
		chosenPriorities = [...(policy?.priorities ?? [])];
		categoryIDs = [...(policy?.category_ids ?? [])];
		tagIDs = [...(policy?.tag_ids ?? [])];
		({ hours: respH, minutes: respM } = splitMins(policy?.response_mins ?? null));
		({ hours: resH, minutes: resM } = splitMins(policy?.resolve_mins ?? null));
		calendarID = policy?.calendar_id ?? '';
		errors = {};
		error = '';
	});
	// Archived categories and tags show only if the policy already uses them.
	const categoryChoices = $derived(categories.filter((c) => !c.archived || categoryIDs.includes(c.id)));
	const tagChoices = $derived(tags.filter((t) => !t.archived || tagIDs.includes(t.id)));

	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let saving = $state(false);

	async function save(e: SubmitEvent) {
		e.preventDefault();
		const response = toMins(respH, respM);
		const resolve = toMins(resH, resM);
		const local: Record<string, string> = {};
		if (Number.isNaN(response)) local.response_mins = 'Whole hours and minutes, more than zero.';
		if (Number.isNaN(resolve)) local.resolve_mins = 'Whole hours and minutes, more than zero.';
		if (response === null && resolve === null)
			local.response_mins = 'Set a response target, a resolution target or both.';
		if (Object.keys(local).length) {
			errors = local;
			return;
		}
		saving = true;
		errors = {};
		error = '';
		const body = {
			name: name.trim(),
			active,
			priorities: chosenPriorities,
			category_ids: categoryIDs,
			tag_ids: tagIDs,
			response_mins: response,
			resolve_mins: resolve,
			calendar_id: calendarID || null
		};
		try {
			if (policy) await api('PATCH', `/departments/${deptId}/sla-policies/${policy.id}`, body);
			else await api('POST', `/departments/${deptId}/sla-policies`, body);
			await onsaved();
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
	<h2>{policy ? `Edit: ${policy.name}` : 'New SLA policy'}</h2>
	{#if error}<Alert>{error}</Alert>{/if}
	<div class="field-grid">
		<TextField label="Name" bind:value={name} error={errors.name} required maxlength={100} />
		<label class="check active">
			<input type="checkbox" bind:checked={active} />
			Active
		</label>
	</div>

	<fieldset>
		<legend>Applies to tickets with</legend>
		<p class="help">
			Leave a group empty to match anything. A ticket must match every group you fill in, and any choice
			within it.
		</p>
		<div class="group" role="group" aria-label="Priority">
			<span class="group-name">Priority</span>
			{#each priorities as p (p)}
				<label class="check">
					<input type="checkbox" value={p} bind:group={chosenPriorities} />
					{priorityLabels[p]}
				</label>
			{/each}
		</div>
		{#if errors.priorities}<span class="field-error">{errors.priorities}</span>{/if}
		{#if categoryChoices.length}
			<div class="group" role="group" aria-label="Category">
				<span class="group-name">Category</span>
				{#each categoryChoices as c (c.id)}
					<label class="check">
						<input type="checkbox" value={c.id} bind:group={categoryIDs} />
						{c.name}
					</label>
				{/each}
			</div>
			{#if errors.category_ids}<span class="field-error">{errors.category_ids}</span>{/if}
		{/if}
		{#if tagChoices.length}
			<div class="group" role="group" aria-label="Tags">
				<span class="group-name">Tags</span>
				{#each tagChoices as t (t.id)}
					<label class="check">
						<input type="checkbox" value={t.id} bind:group={tagIDs} />
						<TagChip tag={t} />
					</label>
				{/each}
			</div>
			{#if errors.tag_ids}<span class="field-error">{errors.tag_ids}</span>{/if}
		{/if}
	</fieldset>

	<fieldset>
		<legend>Targets</legend>
		<p class="help">In business time. Leave one empty for no target of that kind.</p>
		<div class="targets">
			<div class="target" role="group" aria-label="First response within">
				<span class="group-name">First response within</span>
				<span class="hm">
					<input type="text" inputmode="numeric" aria-label="Response hours" bind:value={respH} /> h
					<input type="text" inputmode="numeric" aria-label="Response minutes" bind:value={respM} /> m
				</span>
				{#if errors.response_mins}<span class="field-error">{errors.response_mins}</span>{/if}
			</div>
			<div class="target" role="group" aria-label="Resolution within">
				<span class="group-name">Resolution within</span>
				<span class="hm">
					<input type="text" inputmode="numeric" aria-label="Resolution hours" bind:value={resH} /> h
					<input type="text" inputmode="numeric" aria-label="Resolution minutes" bind:value={resM} /> m
				</span>
				{#if errors.resolve_mins}<span class="field-error">{errors.resolve_mins}</span>{/if}
			</div>
		</div>
		<label class="field-label">
			Business hours
			<select bind:value={calendarID}>
				<option value="">The department’s business hours</option>
				{#each calendars as c (c.id)}<option value={c.id}>{c.name}</option>{/each}
			</select>
			{#if errors.calendar_id}<span class="field-error">{errors.calendar_id}</span>{/if}
		</label>
	</fieldset>

	<div class="form-actions">
		<span class="grow"></span>
		{#if policy}<Button variant="danger" onclick={() => ondelete(policy)}>Delete</Button>{/if}
		<Button onclick={oncancel}>Cancel</Button>
		<Button type="submit" variant="primary" loading={saving}>
			{policy ? 'Save policy' : 'Create policy'}
		</Button>
	</div>
</form>

<style>
	fieldset {
		margin: 0;
		padding: 16px 0 0;
		border: 0;
		border-top: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	legend {
		font-weight: 600;
		padding: 0;
		float: left;
		width: 100%;
	}
	.group {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px 16px;
	}
	.group-name {
		min-width: 170px;
		font-weight: 500;
	}
	.check {
		display: inline-flex;
		align-items: center;
		gap: 6px;
	}
	.active {
		align-self: end;
		min-height: 40px;
	}
	.targets {
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	.target {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px 12px;
	}
	.hm {
		display: inline-flex;
		align-items: center;
		gap: 6px;
	}
	.hm input {
		width: 64px;
		height: 36px;
		padding: 0 8px;
		border: 1px solid var(--border-strong);
		border-radius: var(--radius);
		background: var(--input);
		font-variant-numeric: tabular-nums;
	}
	.grow {
		flex: 1;
	}
</style>
