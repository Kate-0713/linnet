<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto, invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import { can } from '#lib/departments.ts';
	import { describe, runTime } from '#lib/recurrence.ts';
	import { priorityLabels, matrixPriority } from '#lib/tickets.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import Switch from '#lib/ui/Switch.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import ChangeSchedules from './ChangeSchedules.svelte';
	import ScheduleEditor from './ScheduleEditor.svelte';
	import TemplateEditor from './TemplateEditor.svelte';
	import type { Schedule, Template } from './+page.ts';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const here = $derived(`/${dept.slug}/settings/recurring`);
	const refresh = () => invalidate('linnet:recurring');

	const editingSchedule = $derived(
		data.editSchedule === 'new' ? null : (data.schedules.find((s) => s.id === data.editSchedule) ?? undefined)
	);
	const scheduleOpen = $derived(
		data.tab === 'schedules' && (data.editSchedule === 'new' || !!editingSchedule)
	);
	const editingTemplate = $derived(
		data.editTemplate === 'new' ? null : (data.templates.find((t) => t.id === data.editTemplate) ?? undefined)
	);
	const templateOpen = $derived(
		data.tab === 'templates' && (data.editTemplate === 'new' || !!editingTemplate)
	);
	const names = $derived(new Map(data.people.map((p) => [p.id, p.display_name])));

	let error = $state('');
	let notice = $state('');
	const go = (q: string) => goto(q ? `${here}?${q}` : here, { reset: false });

	async function setActive(s: Schedule, active: boolean) {
		error = '';
		try {
			await api('PATCH', `/departments/${dept.id}/schedules/${s.id}`, { active });
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			await refresh();
		}
	}

	async function scheduleSaved(s: Schedule) {
		notice = `Saved. ${s.template_name} next runs ${s.next_run_at ? runTime(s.next_run_at, s.timezone) : 'never'}.`;
		await go('');
		await refresh();
	}
	async function templateSaved(t: Template) {
		notice = `Template ${t.name} saved.`;
		await go('tab=templates');
		await refresh();
	}

	let confirm = $state<{ title: string; description: string; run: () => Promise<void> } | null>(null);
	let confirmOpen = $state(false);
	function deleteSchedule(s: Schedule) {
		confirm = {
			title: `Delete the schedule for ${s.template_name}?`,
			description:
				'No more tickets are raised from it. Tickets it already raised stay. To stop it for a while, turn it off instead.',
			run: async () => {
				await api('DELETE', `/departments/${dept.id}/schedules/${s.id}`);
				notice = 'Schedule deleted.';
				await go('');
				await refresh();
			}
		};
		confirmOpen = true;
	}
	function deleteTemplate(t: Template) {
		const used = data.schedules.filter((s) => s.template_id === t.id).length;
		confirm = {
			title: `Delete the template ${t.name}?`,
			description: used
				? `${used === 1 ? 'A schedule uses' : `${used} schedules use`} it, so it can't be deleted until ${used === 1 ? 'that schedule is' : 'they are'} deleted.`
				: 'Tickets already raised from it stay.',
			run: async () => {
				await api('DELETE', `/departments/${dept.id}/templates/${t.id}`);
				notice = 'Template deleted.';
				await go('tab=templates');
				await refresh();
			}
		};
		confirmOpen = true;
	}

	function lastRun(s: Schedule) {
		if (!s.last_run_at) return null;
		return {
			when: runTime(s.last_run_at, s.timezone),
			key: s.last_ticket_number ? `${dept.ticket_prefix}-${s.last_ticket_number}` : null,
			skipped: s.last_result === 'skipped'
		};
	}
</script>

<svelte:head><title>Recurring tickets · {dept.name} · Linnet</title></svelte:head>

<PageHeader
	title="Recurring tickets"
	description="Templates say what goes on the ticket; schedules say when it's raised."
>
	{#snippet actions()}
		{#if data.tab === 'changes'}
			{#if can(dept, 'change.create')}
				<Button
					variant="primary"
					disabled={!data.changes?.templates.some((t) => t.status === 'approved')}
					onclick={() => go('tab=changes&s=new')}
				>
					New recurring change
				</Button>
			{/if}
		{:else}
			<Button onclick={() => go('tab=templates&t=new')}>New template</Button>
			<Button variant="primary" disabled={!data.templates.length} onclick={() => go('s=new')}>
				New schedule
			</Button>
		{/if}
	{/snippet}
</PageHeader>

{#if error}<Alert>{error}</Alert>{/if}
{#if notice}<Alert tone="success">{notice}</Alert>{/if}

<nav class="tabs" aria-label="Recurring tickets">
	<a href={here} aria-current={data.tab === 'schedules' ? 'page' : undefined} data-sveltekit-reset="false">
		Schedules <span class="count">{data.schedules.length}</span>
	</a>
	<a
		href="{here}?tab=templates"
		aria-current={data.tab === 'templates' ? 'page' : undefined}
		data-sveltekit-reset="false"
	>
		Templates <span class="count">{data.templates.length}</span>
	</a>
	{#if data.changes}
		<a
			href="{here}?tab=changes"
			aria-current={data.tab === 'changes' ? 'page' : undefined}
			data-sveltekit-reset="false"
		>
			Standard changes <span class="count">{data.changes.schedules.length}</span>
		</a>
	{/if}
</nav>

{#if data.tab === 'changes' && data.changes}
	<ChangeSchedules
		{dept}
		schedules={data.changes.schedules}
		templates={data.changes.templates}
		defaultTimezone={data.defaultTimezone}
		edit={data.editSchedule}
		preselect={data.preselect}
		{go}
		{refresh}
	/>
{:else if data.tab === 'schedules'}
	{#if !data.templates.length}
		<Alert tone="info">Start with a template: it holds what each ticket says. Then schedule it.</Alert>
	{/if}
	{#if data.schedules.length}
		<div class="table-wrap">
			<table class="data-table">
				<thead>
					<tr><th>Template</th><th>Repeats</th><th>Next run</th><th>Last run</th><th>Active</th></tr>
				</thead>
				<tbody>
					{#each data.schedules as s (s.id)}
						{@const last = lastRun(s)}
						<tr class:selected={s.id === data.editSchedule}>
							<td>
								<a href="{here}?s={s.id}" data-sveltekit-reset="false" class="tname">{s.template_name}</a>
							</td>
							<td>
								{describe(s.rrule, s.starts_at.slice(11)) ?? s.rrule}
								{#if s.skip_if_open}<span class="help block">Skips while the last one is open</span>{/if}
							</td>
							<td>
								{#if s.active && s.next_run_at}{runTime(s.next_run_at, s.timezone)}{:else}<span class="muted">
										{s.active ? 'None' : 'Off'}
									</span>{/if}
							</td>
							<td>
								{#if !last}<span class="muted">Not yet</span>
								{:else if last.skipped}<span class="warn">
										Skipped {last.when}{#if last.key}: <a href="/{dept.slug}/tickets/{last.key}">
												{last.key}
											</a> still open{/if}
									</span>
								{:else}Raised {#if last.key}<a href="/{dept.slug}/tickets/{last.key}">{last.key}</a>{/if}
									{last.when}{/if}
							</td>
							<td>
								<Switch
									label="{s.template_name} active"
									hideLabel
									checked={s.active}
									onchange={(v) => setActive(s, v)}
								/>
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{:else if data.templates.length}
		<p class="help">No schedules yet.</p>
	{/if}
	{#if scheduleOpen}
		<ScheduleEditor
			deptId={dept.id}
			schedule={editingSchedule ?? null}
			templates={data.templates}
			defaultTimezone={data.defaultTimezone}
			onsaved={scheduleSaved}
			ondelete={deleteSchedule}
			oncancel={() => go('')}
		/>
	{/if}
{:else}
	{#if data.templates.length}
		<div class="table-wrap">
			<table class="data-table">
				<thead>
					<tr><th>Template</th><th>Ticket title</th><th>Priority</th><th>Assignee</th><th>Schedules</th></tr>
				</thead>
				<tbody>
					{#each data.templates as t (t.id)}
						<tr class:selected={t.id === data.editTemplate}>
							<td>
								<a href="{here}?tab=templates&t={t.id}" data-sveltekit-reset="false" class="tname">
									{t.name}
								</a>
							</td>
							<td>{t.title}</td>
							<td>{priorityLabels[t.priority ?? matrixPriority(t.impact, t.urgency)]}</td>
							<td>
								{#if t.assignee_id}{names.get(t.assignee_id) ?? 'Someone'}{:else}<span class="muted">
										Unassigned
									</span>{/if}
							</td>
							<td>{data.schedules.filter((s) => s.template_id === t.id).length}</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{:else if !templateOpen}
		<p class="help">No templates yet.</p>
	{/if}
	{#if templateOpen}
		<TemplateEditor
			deptId={dept.id}
			template={editingTemplate ?? null}
			people={data.people}
			categories={data.categories}
			tags={data.tags}
			onsaved={templateSaved}
			ondelete={deleteTemplate}
			oncancel={() => go('tab=templates')}
		/>
	{/if}
{/if}

{#if confirm}
	<ConfirmDialog
		bind:open={confirmOpen}
		title={confirm.title}
		description={confirm.description}
		confirmLabel="Delete"
		danger
		onconfirm={confirm.run}
	/>
{/if}

<style>
	.tabs {
		display: flex;
		gap: 4px;
		border-bottom: 1px solid var(--border);
	}
	.tabs a {
		padding: 10px 12px;
		border-bottom: 2px solid transparent;
		color: var(--muted);
		font-weight: 500;
		text-decoration: none;
	}
	.tabs a[aria-current='page'] {
		color: var(--text);
		font-weight: 600;
		border-bottom-color: var(--accent);
	}
	.count {
		font-size: 12px;
		color: var(--muted);
	}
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
	tr.selected td {
		background: var(--accent-soft);
	}
</style>
