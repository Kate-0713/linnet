<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { HTMLInputAttributes } from 'svelte/elements';

	type Props = Omit<HTMLInputAttributes, 'value'> & {
		label: string;
		value?: string;
		error?: string;
		hint?: string;
	};
	let { label, value = $bindable(''), error = '', hint = '', id, ...rest }: Props = $props();
	const uid = $props.id();
	const inputId = $derived(id ?? `field-${uid}`);
</script>

<div class="field">
	<label for={inputId}>{label}</label>
	<input
		id={inputId}
		bind:value
		aria-invalid={error ? 'true' : undefined}
		aria-describedby={error ? `${inputId}-error` : hint ? `${inputId}-hint` : undefined}
		{...rest}
	/>
	{#if error}
		<p class="error" id="{inputId}-error">{error}</p>
	{:else if hint}
		<p class="hint" id="{inputId}-hint">{hint}</p>
	{/if}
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
	input {
		height: 40px;
		padding: 0 12px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
	}
	input[aria-invalid='true'] {
		border-color: var(--danger);
	}
	.error,
	.hint {
		margin: 0;
		font-size: 13px;
	}
	.error {
		color: var(--danger);
	}
	.hint {
		color: var(--muted);
	}
</style>
