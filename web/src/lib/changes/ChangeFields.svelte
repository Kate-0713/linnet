<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { riskLabels, type ChangeForm, type Risk } from '#lib/changes.ts';
	import Select from '#lib/ui/Select.svelte';
	import TextField from '#lib/ui/TextField.svelte';

	// The fields of a change, for raising and editing one.
	let {
		form = $bindable(),
		draft = true,
		errors = {}
	}: { form: ChangeForm; draft?: boolean; errors?: Record<string, string> } = $props();
	const uid = $props.id();

	const plans = [
		{ key: 'implementation', field: 'implementation_md', label: 'Implementation plan' },
		{ key: 'rollback', field: 'rollback_md', label: 'Rollback plan' }
	] as const;
</script>

<TextField label="Title" bind:value={form.title} maxlength={300} required error={errors.title} />
<div class="row">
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
	<TextField
		label="Planned start"
		type="datetime-local"
		bind:value={form.start}
		error={errors.planned_start}
	/>
	<TextField label="Planned end" type="datetime-local" bind:value={form.end} error={errors.planned_end} />
</div>
{#if form.type === 'emergency'}
	<p class="hint">An emergency change can start straight away, and needs approval afterwards.</p>
{/if}
{#each plans as p (p.key)}
	<div class="field">
		<label for="{uid}-{p.key}">{p.label}</label>
		<textarea
			id="{uid}-{p.key}"
			bind:value={form[p.key]}
			rows="10"
			aria-invalid={errors[p.field] ? 'true' : undefined}></textarea>
		{#if errors[p.field]}<p class="error">{errors[p.field]}</p>{:else}<p class="hint">
				Markdown supported
			</p>{/if}
	</div>
{/each}

<style>
	.row {
		display: flex;
		gap: 12px;
		flex-wrap: wrap;
		align-items: flex-start;
	}
	.field {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	label {
		font-weight: 500;
	}
	textarea {
		width: 100%;
		padding: 10px 12px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
		line-height: 1.5;
		resize: vertical;
	}
	.error,
	.hint {
		margin: 0;
		font-size: 13px;
		color: var(--muted);
	}
	.error {
		color: var(--danger);
	}
</style>
