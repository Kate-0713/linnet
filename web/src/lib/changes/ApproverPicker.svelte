<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { maxApprovers, type Approver } from '#lib/changes.ts';

	// Who to ask. The server decides who is allowed; this only offers them.
	let {
		people,
		chosen = $bindable(),
		raiser,
		selfNote = 'Raised it'
	}: { people: Approver[]; chosen: string[]; raiser: string; selfNote?: string } = $props();
</script>

<fieldset>
	<legend>Approvers</legend>
	{#each people as p (p.id)}
		<label>
			<input
				type="checkbox"
				value={p.id}
				bind:group={chosen}
				disabled={p.required && chosen.includes(p.id)}
			/>
			<span>
				{p.display_name}
				{#if p.id === raiser}
					<small>{selfNote}: nobody else in the department can approve</small>
				{:else if p.required}
					<small>Rejected it, so stays on</small>
				{/if}
			</span>
		</label>
	{:else}
		<p>Nobody can approve changes here yet. Give someone the Change approver role.</p>
	{/each}
	{#if people.length > maxApprovers}<small>Choose up to {maxApprovers}.</small>{/if}
</fieldset>

<style>
	fieldset {
		margin: 0;
		padding: 0;
		border: 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
		max-height: 240px;
		overflow-y: auto;
	}
	legend {
		font-weight: 500;
		margin-bottom: 8px;
		padding: 0;
	}
	label {
		display: flex;
		gap: 8px;
		align-items: baseline;
	}
	small {
		display: block;
		color: var(--muted);
	}
	p {
		margin: 0;
		color: var(--muted);
	}
</style>
