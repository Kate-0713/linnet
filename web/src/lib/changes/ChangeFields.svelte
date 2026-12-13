<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { riskLabels, type ChangeForm, type Risk } from '#lib/changes.ts';
	import Select from '#lib/ui/Select.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import PlanFields from './PlanFields.svelte';

	// The fields of a change, for raising and editing one.
	let {
		form = $bindable(),
		draft = true,
		errors = {}
	}: { form: ChangeForm; draft?: boolean; errors?: Record<string, string> } = $props();
	// A standard change keeps everything its template was approved with: it can
	// be renamed and moved, and the page that uses this moves its end with it.
	const standard = $derived(form.type === 'standard');
</script>

<TextField label="Title" bind:value={form.title} maxlength={300} required error={errors.title} />
<div class="row">
	{#if !standard}
		<Select
			label="Type"
			bind:value={form.type}
			disabled={!draft}
			error={errors.type}
			options={[
				{ value: 'normal', label: 'Normal' },
				{ value: 'emergency', label: 'Emergency' }
			]}
		/>
		<Select
			label="Risk"
			bind:value={form.risk}
			error={errors.risk}
			options={(Object.keys(riskLabels) as Risk[]).map((v) => ({ value: v, label: riskLabels[v] }))}
		/>
	{/if}
	<TextField
		label="Planned start"
		type="datetime-local"
		bind:value={form.start}
		error={errors.planned_start}
	/>
	<TextField
		label="Planned end"
		type="datetime-local"
		bind:value={form.end}
		error={errors.planned_end}
		disabled={standard}
	/>
</div>
{#if form.type === 'emergency'}
	<p class="hint">An emergency change can start straight away, and needs approval afterwards.</p>
{/if}
{#if standard}
	<p class="hint">
		The type, risk, length and plans come from the template. Raise a normal change to do something different.
	</p>
{:else}
	<PlanFields bind:implementation={form.implementation} bind:rollback={form.rollback} {errors} />
{/if}

<style>
	.row {
		display: flex;
		gap: 12px;
		flex-wrap: wrap;
		align-items: flex-start;
	}
	.hint {
		margin: 0;
		font-size: 13px;
		color: var(--muted);
	}
</style>
