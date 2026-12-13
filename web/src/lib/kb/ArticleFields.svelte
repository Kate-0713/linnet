<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import TextField from '#lib/ui/TextField.svelte';

	// The title and Markdown body of a draft.
	let {
		title = $bindable(''),
		body = $bindable(''),
		textarea = $bindable(),
		errors = {}
	}: {
		title?: string;
		body?: string;
		textarea?: HTMLTextAreaElement;
		errors?: Record<string, string>;
	} = $props();
	const uid = $props.id();
</script>

<TextField label="Title" bind:value={title} maxlength={300} required error={errors.title} />
<div class="field">
	<label for="{uid}-body">Text</label>
	<textarea
		id="{uid}-body"
		bind:this={textarea}
		bind:value={body}
		rows="20"
		aria-invalid={errors.body ? 'true' : undefined}></textarea>
	{#if errors.body}<p class="error">{errors.body}</p>{:else}<p class="hint">Markdown supported</p>{/if}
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
