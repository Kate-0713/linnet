<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, ApiError, Retryable } from '#lib/api.ts';
	import { timeZones } from '#lib/admin.ts';
	import SpanField from '#lib/changes/SpanField.svelte';
	import {
		scheduleBody,
		scheduleFormFrom,
		schedulePatch,
		type ChangeSchedule,
		type ScheduleForm,
		type TemplateSummary
	} from '#lib/changeTemplates.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import NextRuns from './NextRuns.svelte';
	import RulePicker from './RulePicker.svelte';

	// One schedule's form. The page makes a new one for each schedule shown.
	let {
		deptId,
		schedule,
		templates,
		preselect,
		defaultTimezone,
		onsaved,
		oncancel
	}: {
		deptId: string;
		schedule: ChangeSchedule | null;
		templates: TemplateSummary[];
		preselect: string | null;
		defaultTimezone: string;
		onsaved: (s: ChangeSchedule) => Promise<void>;
		oncancel: () => void;
	} = $props();

	// Only approved templates can be chosen; a schedule keeps the one it has.
	const choices = $derived(
		templates.filter((t) => t.status === 'approved' || t.id === schedule?.template_id)
	);

	// Filled once: a reload of the list mustn't undo what's being typed.
	const before: ScheduleForm | null = untrack(() => (schedule ? scheduleFormFrom(schedule) : null));
	const initial: ScheduleForm = untrack(
		() =>
			(schedule && scheduleFormFrom(schedule)) || {
				template_id: (choices.find((t) => t.id === preselect) ?? choices[0])?.id ?? '',
				rrule: '',
				timezone: defaultTimezone,
				starts_at: `${new Date().toISOString().slice(0, 10)}T09:00`,
				lead: { value: 1, unit: 'days' }
			}
	);
	let templateID = $state(initial.template_id);
	let rule = $state(initial.rrule);
	let timezone = $state(initial.timezone);
	let date = $state(initial.starts_at.split('T')[0]);
	let time = $state(initial.starts_at.split('T')[1]);
	let lead = $state({ ...initial.lead });

	const startsAt = $derived(`${date}T${time}`);
	const zones = $derived(timeZones(timezone));

	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let saving = $state(false);
	const retry = new Retryable();

	async function save(e: SubmitEvent) {
		e.preventDefault();
		saving = true;
		errors = {};
		error = '';
		const form = { template_id: templateID, rrule: rule, timezone, starts_at: startsAt, lead };
		const base = `/departments/${deptId}/change-schedules`;
		try {
			const s = schedule
				? await api<ChangeSchedule>('PATCH', `${base}/${schedule.id}`, schedulePatch(before!, form))
				: await retry.run((headers) =>
						api<ChangeSchedule>('POST', base, scheduleBody(form), undefined, headers)
					);
			await onsaved(s);
		} catch (e) {
			if (!(e instanceof ApiError)) throw e;
			errors = e.fields;
			error = Object.keys(e.fields).length ? 'Something needs fixing; see below.' : e.detail || e.message;
		} finally {
			saving = false;
		}
	}
</script>

<form class="card padded editor" onsubmit={save}>
	<div class="main">
		<h2>{schedule ? `Edit schedule: ${schedule.template_name}` : 'New recurring change'}</h2>
		{#if error}<Alert>{error}</Alert>{/if}
		<label class="field-label">
			Template
			<select bind:value={templateID} required aria-invalid={errors.template_id ? 'true' : undefined}>
				{#each choices as t (t.id)}
					<option value={t.id}>{t.name}{t.status === 'approved' ? '' : ' (not approved)'}</option>
				{/each}
			</select>
			{#if errors.template_id}<span class="field-error">{errors.template_id}</span>{:else}<span class="help">
					The change’s title, risk, plans and length come from the template.
				</span>{/if}
		</label>

		<RulePicker bind:rule {time} error={errors.rrule} mostOften="Daily" />

		<div class="row">
			<label class="field-label">
				Starting
				<input type="date" bind:value={date} required aria-invalid={errors.starts_at ? 'true' : undefined} />
			</label>
			<label class="field-label">
				At
				<input type="time" bind:value={time} required />
			</label>
			<label class="field-label">
				Time zone
				<select bind:value={timezone} aria-invalid={errors.timezone ? 'true' : undefined}>
					{#each zones as z (z)}<option value={z}>{z.replaceAll('_', ' ')}</option>{/each}
				</select>
			</label>
		</div>
		{#if errors.starts_at || errors.timezone}
			<p class="field-error">{errors.starts_at ?? errors.timezone}</p>
		{/if}

		<SpanField
			label="Raise it this long ahead"
			bind:span={lead}
			error={errors.lead_minutes}
			hint="So it can be seen and planned around. At most 30 days; 0 raises it at the planned start."
		/>

		<p class="help">
			These times are when the work is planned. Changes are raised in the name of whoever last saved the
			schedule. While the template isn’t approved, nothing is raised.
		</p>

		<div class="form-actions">
			<span class="grow"></span>
			<Button onclick={oncancel}>Cancel</Button>
			<Button type="submit" variant="primary" loading={saving} disabled={!templateID}>
				{schedule ? 'Save schedule' : 'Create schedule'}
			</Button>
		</div>
	</div>

	<NextRuns {deptId} {rule} {timezone} {startsAt} title="Next planned starts" />
</form>

<style>
	.editor {
		flex-direction: row;
		flex-wrap: wrap;
		gap: 24px;
		align-items: flex-start;
	}
	.main {
		flex: 999 1 460px;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	.row {
		display: flex;
		gap: 14px;
		flex-wrap: wrap;
		align-items: flex-end;
	}
	.grow {
		flex: 1;
	}
</style>
