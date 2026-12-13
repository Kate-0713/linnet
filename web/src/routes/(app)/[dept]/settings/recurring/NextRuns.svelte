<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import { runTime } from '#lib/recurrence.ts';

	let {
		deptId,
		rule,
		timezone,
		startsAt,
		title = 'Next runs'
	}: { deptId: string; rule: string; timezone: string; startsAt: string; title?: string } = $props();

	// The next runs, as the server works them out, shortly after each change.
	let upcoming = $state<string[]>([]);
	let previewError = $state('');
	$effect(() => {
		const body = { rrule: rule, timezone, starts_at: startsAt };
		if (!rule || startsAt.length < 16) return;
		const timer = setTimeout(async () => {
			try {
				const res = await api<{ upcoming: string[] }>(
					'POST',
					`/departments/${deptId}/schedules/preview`,
					body
				);
				upcoming = res.upcoming;
				previewError = '';
			} catch (e) {
				upcoming = [];
				previewError =
					e instanceof ApiError ? (Object.values(e.fields)[0] ?? e.detail ?? e.message) : String(e);
			}
		}, 300);
		return () => clearTimeout(timer);
	});
</script>

<aside aria-label={title} class="runs">
	<h3>{title}</h3>
	{#if previewError}
		<p class="field-error">{previewError}</p>
	{:else if upcoming.length}
		<ul>
			{#each upcoming as u (u)}<li>{runTime(u, timezone)}</li>{/each}
		</ul>
		{#if timezone !== Intl.DateTimeFormat().resolvedOptions().timeZone}
			<p class="help">In {timezone.replaceAll('_', ' ')}.</p>
		{/if}
	{:else}
		<p class="help">None: the rule never fires after today.</p>
	{/if}
</aside>

<style>
	.runs {
		flex: 1 1 220px;
		max-width: 300px;
		padding: 14px 16px;
		border-radius: var(--radius-lg);
		background: var(--raised);
	}
	.runs h3 {
		font-size: 12px;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.06em;
		color: var(--muted);
		margin: 0 0 8px;
	}
	.runs ul {
		list-style: none;
		margin: 0;
		padding: 0;
	}
	.runs li {
		padding: 8px 0;
		border-top: 1px solid var(--border);
		font-variant-numeric: tabular-nums;
	}
</style>
