<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import { leadText, type ChangeSchedule, type TemplateSummary } from '#lib/changeTemplates.ts';
	import { can, type Department } from '#lib/departments.ts';
	import { describe, runTime } from '#lib/recurrence.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import Switch from '#lib/ui/Switch.svelte';
	import ChangeScheduleEditor from './ChangeScheduleEditor.svelte';

	// Recurring standard changes (ADR 39): the second kind of schedule.
	let {
		dept,
		schedules,
		templates,
		defaultTimezone,
		edit,
		preselect,
		go,
		refresh
	}: {
		dept: Department;
		schedules: ChangeSchedule[];
		templates: TemplateSummary[];
		defaultTimezone: string;
		/** The schedule being edited: an id, "new" or null. */
		edit: string | null;
		/** The template a new schedule starts with. */
		preselect: string | null;
		go: (query: string) => Promise<void>;
		refresh: () => Promise<void>;
	} = $props();

	// Saving a schedule raises changes in your name, so it needs that right.
	const canSave = $derived(can(dept, 'change.create'));
	const editing = $derived(edit === 'new' ? null : (schedules.find((s) => s.id === edit) ?? undefined));
	const open = $derived(canSave && (edit === 'new' || !!editing));
	const approved = $derived(templates.filter((t) => t.status === 'approved'));
	const path = (id: string) => `/departments/${dept.id}/change-schedules/${id}`;
	const key = (n: number) => `${dept.ticket_prefix}-C${n}`;

	let error = $state('');
	let notice = $state('');

	async function setActive(s: ChangeSchedule, active: boolean) {
		error = '';
		try {
			await api('PATCH', path(s.id), { active });
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			await refresh();
		}
	}

	async function saved(s: ChangeSchedule) {
		const next = s.next_planned_start ? runTime(s.next_planned_start, s.timezone) : 'none';
		notice = `Saved. Next change from ${s.template_name}: ${next}.`;
		await go('tab=changes');
		await refresh();
	}

	let deleting = $state<ChangeSchedule | null>(null);
	let confirming = $state(false);
	function remove(s: ChangeSchedule) {
		deleting = s;
		confirming = true;
	}
	async function removed() {
		await api('DELETE', path(deleting!.id));
		notice = 'Schedule deleted.';
		await go('tab=changes');
		await refresh();
	}
</script>

{#if error}<Alert>{error}</Alert>{/if}
{#if notice}<Alert tone="success">{notice}</Alert>{/if}
{#if !approved.length}
	<Alert tone="info">
		A schedule needs an approved <a href="/{dept.slug}/changes/templates">standard change template</a>.
	</Alert>
{/if}

{#if schedules.length}
	<div class="table-wrap">
		<table class="data-table">
			<thead>
				<tr>
					<th>Template</th><th>Repeats</th><th>Next change</th><th>Last run</th><th>Active</th><th></th>
				</tr>
			</thead>
			<tbody>
				{#each schedules as s (s.id)}
					<tr class:selected={s.id === edit}>
						<td>
							{#if canSave}
								<a href="?tab=changes&s={s.id}" data-sveltekit-reset="false" class="tname">
									{s.template_name}
								</a>
							{:else}<span class="tname">{s.template_name}</span>{/if}
							{#if !s.template_approved}
								<span class="warn block">
									Waiting: <a href="/{dept.slug}/changes/templates/{s.template_id}">the template</a> isn’t approved
								</span>
							{/if}
						</td>
						<td>
							{describe(s.rrule, s.starts_at.slice(11)) ?? s.rrule}
							<span class="help block">Raised: {leadText(s.lead_minutes).toLowerCase()}</span>
						</td>
						<td>
							{#if s.active && s.next_planned_start}{runTime(s.next_planned_start, s.timezone)}
							{:else}<span class="muted">{s.active ? 'None' : 'Off'}</span>{/if}
						</td>
						<td>
							{#if !s.last_run_at}<span class="muted">Not yet</span>
							{:else if s.last_result === 'missed'}<span class="warn">
									Missed {runTime(s.last_run_at, s.timezone)}: it couldn’t be raised in time
								</span>
							{:else}Raised {#if s.last_change_number}<a
										href="/{dept.slug}/changes/{key(s.last_change_number)}"
									>
										{key(s.last_change_number)}
									</a>{/if}
								{runTime(s.last_run_at, s.timezone)}{/if}
						</td>
						<td>
							<Switch
								label="{s.template_name} active"
								hideLabel
								disabled={!canSave}
								checked={s.active}
								onchange={(v) => setActive(s, v)}
							/>
						</td>
						<td class="actions">
							<button type="button" class="link" onclick={() => remove(s)}>Delete</button>
						</td>
					</tr>
				{/each}
			</tbody>
		</table>
	</div>
{:else}
	<p class="help">No recurring changes yet.</p>
{/if}

{#if open}
	{#key edit}
		<ChangeScheduleEditor
			deptId={dept.id}
			schedule={editing ?? null}
			{templates}
			{preselect}
			{defaultTimezone}
			onsaved={saved}
			oncancel={() => go('tab=changes')}
		/>
	{/key}
{/if}

<ConfirmDialog
	bind:open={confirming}
	title="Delete the schedule for {deleting?.template_name}?"
	description="No more changes are raised from it. Changes it already raised stay. To stop it for a while, turn it off instead."
	confirmLabel="Delete"
	danger
	onconfirm={removed}
/>

<style>
	.tname {
		font-weight: 600;
		color: var(--text);
	}
	.block {
		display: block;
	}
	.warn {
		color: var(--warn);
	}
	.link {
		border: 0;
		padding: 0;
		background: none;
		color: var(--danger);
		text-decoration: underline;
		cursor: pointer;
	}
	tr.selected td {
		background: var(--accent-soft);
	}
</style>
