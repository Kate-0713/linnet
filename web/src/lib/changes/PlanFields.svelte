<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	// The implementation and rollback plans, for a change or a template.
	let {
		implementation = $bindable(),
		rollback = $bindable(),
		errors = {}
	}: { implementation: string; rollback: string; errors?: Record<string, string> } = $props();
	const uid = $props.id();
</script>

{#snippet hint(error: string | undefined)}
	{#if error}<p class="error">{error}</p>{:else}<p class="hint">Markdown supported</p>{/if}
{/snippet}

<div class="field">
	<label for="{uid}-implementation">Implementation plan</label>
	<textarea
		id="{uid}-implementation"
		bind:value={implementation}
		rows="10"
		aria-invalid={errors.implementation_md ? 'true' : undefined}></textarea>
	{@render hint(errors.implementation_md)}
</div>
<div class="field">
	<label for="{uid}-rollback">Rollback plan</label>
	<textarea
		id="{uid}-rollback"
		bind:value={rollback}
		rows="10"
		aria-invalid={errors.rollback_md ? 'true' : undefined}></textarea>
	{@render hint(errors.rollback_md)}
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
