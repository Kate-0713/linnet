<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, ApiError } from '#lib/api.ts';
	import { timeZones } from '#lib/admin.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import NextRuns from './NextRuns.svelte';
	import RulePicker from './RulePicker.svelte';
	import type { Schedule, Template } from './+page.ts';

	let {
		deptId,
		schedule,
		templates,
		defaultTimezone,
		onsaved,
		ondelete,
		oncancel
	}: {
		deptId: string;
		schedule: Schedule | null;
		templates: Template[];
		defaultTimezone: string;
		onsaved: (s: Schedule) => Promise<void>;
		ondelete: (s: Schedule) => void;
		oncancel: () => void;
	} = $props();

	const today = () => new Date().toISOString().slice(0, 10);

	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let saving = $state(false);

	// The form, filled once per schedule shown.
	let templateID = $state('');
	let rule = $state('');
	let date = $state('');
	let time = $state('08:00');
	let timezone = $state('');
	let skipIfOpen = $state(true);
	let shown = $state<string | null>(null);
	$effect.pre(() => {
		const key = schedule?.id ?? 'new';
		if (key === untrack(() => shown)) return;
		shown = key;
		templateID = schedule?.template_id ?? templates[0]?.id ?? '';
		rule = schedule?.rrule ?? '';
		[date, time] = schedule ? schedule.starts_at.split('T') : [today(), '08:00'];
		timezone = schedule?.timezone ?? defaultTimezone;
		skipIfOpen = schedule?.skip_if_open ?? true;
		errors = {};
		error = '';
	});

	const startsAt = $derived(`${date}T${time}`);
	const zones = $derived(timeZones(timezone));

	async function save(e: SubmitEvent) {
		e.preventDefault();
		saving = true;
		errors = {};
		error = '';
		const body = {
			template_id: templateID,
			rrule: rule,
			timezone,
			starts_at: startsAt,
			skip_if_open: skipIfOpen
		};
		try {
			const s = schedule
				? await api<Schedule>('PATCH', `/departments/${deptId}/schedules/${schedule.id}`, body)
				: await api<Schedule>('POST', `/departments/${deptId}/schedules`, body);
			await onsaved(s);
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) {
				errors = e.fields;
				error = 'Something needs fixing; see below.';
			} else error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			saving = false;
		}
	}
</script>

<form class="card padded editor" onsubmit={save}>
	<div class="main">
		<h2>{schedule ? `Edit schedule: ${schedule.template_name}` : 'New schedule'}</h2>
		{#if error}<Alert>{error}</Alert>{/if}
		<label class="field-label">
			Template
			<select bind:value={templateID} required aria-invalid={errors.template_id ? 'true' : undefined}>
				{#each templates as t (t.id)}<option value={t.id}>{t.name}</option>{/each}
			</select>
			{#if errors.template_id}<span class="field-error">{errors.template_id}</span>{:else}<span class="help">
					The ticket's title, description, priority, category and people come from the template.
				</span>{/if}
		</label>

		{#key shown}
			<RulePicker bind:rule {time} error={errors.rrule} />
		{/key}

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
		<p class="help">The time stays the same across clock changes: 08:00 is 08:00 in summer and winter.</p>

		<label class="check-row">
			<input type="checkbox" bind:checked={skipIfOpen} />
			<span>
				Skip while the last ticket from this schedule is still open<span class="help">
					Stops a pile of identical tickets building up if nobody has dealt with the last one.
				</span>
			</span>
		</label>
		<p class="help">
			If Linnet was down when runs were due, it raises one catch-up ticket for them, not one per missed run.
		</p>

		<div class="form-actions">
			<span class="grow"></span>
			{#if schedule}<Button variant="danger" onclick={() => ondelete(schedule)}>Delete</Button>{/if}
			<Button onclick={oncancel}>Cancel</Button>
			<Button type="submit" variant="primary" loading={saving} disabled={!templateID}>
				{schedule ? 'Save schedule' : 'Create schedule'}
			</Button>
		</div>
	</div>

	<NextRuns {deptId} {rule} {timezone} {startsAt} />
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
