<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { riskLabels, type Risk } from '#lib/changes.ts';
	import type { TemplateForm } from '#lib/changeTemplates.ts';
	import Select from '#lib/ui/Select.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import PlanFields from './PlanFields.svelte';
	import SpanField from './SpanField.svelte';

	let { form = $bindable(), errors = {} }: { form: TemplateForm; errors?: Record<string, string> } = $props();
</script>

<TextField
	label="Template name"
	bind:value={form.name}
	maxlength={100}
	required
	error={errors.name}
	hint="How it’s listed, such as “Monthly patching”."
/>
<TextField
	label="Change title"
	bind:value={form.title}
	maxlength={300}
	required
	error={errors.title}
	hint="The title each change raised from it starts with."
/>
<div class="row">
	<Select
		label="Risk"
		bind:value={form.risk}
		error={errors.risk}
		options={(Object.keys(riskLabels) as Risk[]).map((v) => ({ value: v, label: riskLabels[v] }))}
	/>
	<SpanField label="Duration" bind:span={form.duration} min={1} error={errors.duration_minutes} />
</div>
<PlanFields bind:implementation={form.implementation} bind:rollback={form.rollback} {errors} />

<style>
	.row {
		display: flex;
		gap: 12px;
		flex-wrap: wrap;
		align-items: flex-start;
	}
</style>
