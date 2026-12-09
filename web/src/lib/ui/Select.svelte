<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { HTMLSelectAttributes } from 'svelte/elements';

	type Option = { value: string; label: string };
	type Props = Omit<HTMLSelectAttributes, 'value'> & {
		label: string;
		options: Option[];
		value?: string;
		error?: string;
		hideLabel?: boolean;
	};
	let { label, options, value = $bindable(''), error = '', hideLabel = false, id, ...rest }: Props = $props();
	const uid = $props.id();
	const selectId = $derived(id ?? `select-${uid}`);
</script>

<div class="field">
	<label for={selectId} class:visually-hidden={hideLabel}>{label}</label>
	<select id={selectId} bind:value aria-invalid={error ? 'true' : undefined} {...rest}>
		{#each options as o (o.value)}
			<option value={o.value}>{o.label}</option>
		{/each}
	</select>
	{#if error}<p class="error">{error}</p>{/if}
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
	select {
		height: 38px;
		padding: 0 8px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
	}
	select:disabled {
		opacity: 0.7;
	}
	.error {
		margin: 0;
		font-size: 13px;
		color: var(--danger);
	}
</style>
