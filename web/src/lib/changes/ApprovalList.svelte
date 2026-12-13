<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { approvalLabel, type Approval } from '#lib/changes.ts';
	import { dateTime, relative } from '#lib/time.ts';

	// Who has been asked, and what each of them said.
	let { approvals, selfNote = 'raised it' }: { approvals: Approval[]; selfNote?: string } = $props();
</script>

{#if approvals.length}
	<ul>
		{#each approvals as a (a.approver.id)}
			<li>
				<strong>{a.approver.display_name}</strong>
				{#if a.self}<span class="muted">({selfNote})</span>{/if}
				· {approvalLabel(a)}
				{#if a.decided_at}
					<span class="muted" title={dateTime(a.decided_at)}>· {relative(a.decided_at)}</span>
				{/if}
				{#if a.comment}<p>{a.comment}</p>{/if}
			</li>
		{/each}
	</ul>
{:else}
	<p class="muted">Nobody yet.</p>
{/if}

<style>
	ul {
		list-style: none;
		margin: 0 0 8px;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	p {
		margin: 0;
	}
	li p {
		margin-top: 2px;
		padding-left: 10px;
		border-left: 2px solid var(--border-strong);
		white-space: pre-wrap;
	}
	.muted {
		color: var(--muted);
		font-weight: 400;
	}
</style>
