<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { Span } from '#lib/changeTemplates.ts';

	// A length of time: a number and its unit.
	let {
		label,
		span = $bindable(),
		min = 0,
		error = '',
		hint = ''
	}: { label: string; span: Span; min?: number; error?: string; hint?: string } = $props();
	const uid = $props.id();
</script>

<div class="field">
	<label for="{uid}-value">{label}</label>
	<span class="pair">
		<input
			id="{uid}-value"
			type="number"
			{min}
			step="1"
			required
			bind:value={span.value}
			aria-invalid={error ? 'true' : undefined}
		/>
		<select aria-label="{label} unit" bind:value={span.unit}>
			<option value="minutes">minutes</option>
			<option value="hours">hours</option>
			<option value="days">days</option>
		</select>
	</span>
	{#if error}<p class="error">{error}</p>{:else if hint}<p class="hint">{hint}</p>{/if}
</div>

<style>
	.field {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	label {
		font-weight: 500;
	}
	.pair {
		display: flex;
		gap: 8px;
	}
	input,
	select {
		height: 40px;
		padding: 0 10px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
	}
	input {
		width: 90px;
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
