<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import { timeZones } from '#lib/admin.ts';
	import {
		defaultPicker,
		describe,
		fromRule,
		runTime,
		toRule,
		weekdayNames,
		weekdays,
		type Picker,
		type Weekday
	} from '#lib/recurrence.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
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

	// The form, filled once per schedule shown.
	let templateID = $state('');
	let picker = $state<Picker>(defaultPicker());
	let custom = $state(false);
	let customRule = $state('');
	let date = $state('');
	let time = $state('08:00');
	let timezone = $state('');
	let skipIfOpen = $state(true);
	let shown: string | null = null;
	$effect(() => {
		const key = schedule?.id ?? 'new';
		if (key === shown) return;
		shown = key;
		templateID = schedule?.template_id ?? templates[0]?.id ?? '';
		const parsed = schedule ? fromRule(schedule.rrule) : defaultPicker();
		picker = parsed ?? defaultPicker();
		custom = !parsed;
		customRule = schedule?.rrule ?? toRule(defaultPicker());
		[date, time] = schedule ? schedule.starts_at.split('T') : [today(), '08:00'];
		timezone = schedule?.timezone ?? defaultTimezone;
		skipIfOpen = schedule?.skip_if_open ?? true;
		errors = {};
		error = '';
	});

	const rule = $derived(custom ? customRule.trim() : toRule(picker));
	const startsAt = $derived(`${date}T${time}`);
	const summary = $derived(describe(rule, time));
	const zones = $derived(timeZones(timezone));

	function toggleDay(d: Weekday) {
		picker.days = picker.days.includes(d) ? picker.days.filter((x) => x !== d) : [...picker.days, d];
	}
	function switchToCustom() {
		customRule = toRule(picker);
		custom = true;
	}
	function switchToPicker() {
		const p = fromRule(customRule);
		if (p) {
			picker = p;
			custom = false;
		} else error = "The picker can't show this rule. Change it here, or start the picker afresh.";
	}

	// The next runs, as the server works them out, shortly after each change.
	let upcoming = $state<string[]>([]);
	let previewError = $state('');
	$effect(() => {
		const body = { rrule: rule, timezone, starts_at: startsAt };
		if (!rule || !date || !time) return;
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

	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let saving = $state(false);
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
	const ordinals = [
		[1, 'first'],
		[2, 'second'],
		[3, 'third'],
		[4, 'fourth'],
		[-1, 'last']
	] as const;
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

		{#if custom}
			<label class="field-label">
				Rule
				<input
					type="text"
					class="mono"
					bind:value={customRule}
					aria-invalid={errors.rrule ? 'true' : undefined}
					aria-describedby="rule-help"
				/>
				{#if errors.rrule}<span class="field-error">{errors.rrule}</span>{/if}
				<span class="help" id="rule-help">
					An iCalendar RRULE without DTSTART, such as FREQ=MONTHLY;BYDAY=2WE. Hourly is the most often
					allowed.
					<button type="button" class="link" onclick={switchToPicker}>Use the picker</button>
				</span>
			</label>
		{:else}
			<div class="row">
				<label class="field-label">
					Repeat
					<select bind:value={picker.freq}>
						<option value="DAILY">Daily</option>
						<option value="WEEKLY">Weekly</option>
						<option value="MONTHLY">Monthly</option>
						<option value="YEARLY">Yearly</option>
					</select>
				</label>
				<label class="field-label">
					Every
					<span class="inline">
						<input type="number" min="1" max="999" bind:value={picker.interval} class="interval" />
						{{ DAILY: 'day', WEEKLY: 'week', MONTHLY: 'month', YEARLY: 'year' }[
							picker.freq
						]}{picker.interval === 1 ? '' : 's'}
					</span>
				</label>
			</div>
			{#if picker.freq === 'WEEKLY'}
				<fieldset>
					<legend>On</legend>
					<div class="days">
						{#each weekdays as d (d)}
							<button
								type="button"
								class="day"
								aria-pressed={picker.days.includes(d)}
								aria-label={weekdayNames[d]}
								onclick={() => toggleDay(d)}
							>
								{weekdayNames[d].slice(0, 2)}
							</button>
						{/each}
					</div>
					{#if !picker.days.length}<span class="help">No days picked: the start date's weekday.</span>{/if}
				</fieldset>
			{:else if picker.freq === 'MONTHLY'}
				<fieldset>
					<legend>On</legend>
					<label class="check-row">
						<input
							type="radio"
							name="monthly"
							checked={picker.monthly.kind === 'day'}
							onchange={() => (picker.monthly = { kind: 'day', day: 1 })}
						/>
						<span class="inline">
							Day
							{#if picker.monthly.kind === 'day'}
								<input
									type="number"
									min="1"
									max="31"
									class="interval"
									aria-label="Day of the month"
									bind:value={picker.monthly.day}
								/>
							{/if}
							of the month
						</span>
					</label>
					<label class="check-row">
						<input
							type="radio"
							name="monthly"
							checked={picker.monthly.kind === 'nth'}
							onchange={() => (picker.monthly = { kind: 'nth', n: 1, weekday: 'MO' })}
						/>
						<span class="inline">
							The
							{#if picker.monthly.kind === 'nth'}
								<select aria-label="Which" bind:value={picker.monthly.n}>
									{#each ordinals as [n, label] (n)}<option value={n}>{label}</option>{/each}
								</select>
								<select aria-label="Weekday" bind:value={picker.monthly.weekday}>
									{#each weekdays as d (d)}<option value={d}>{weekdayNames[d]}</option>{/each}
								</select>
							{:else}
								weekday of the month
							{/if}
						</span>
					</label>
					{#if picker.monthly.kind === 'day' && picker.monthly.day > 28}
						<span class="help">Months without day {picker.monthly.day} are skipped.</span>
					{/if}
				</fieldset>
			{/if}
			<p class="help">
				{summary ?? ''}
				<button type="button" class="link" onclick={switchToCustom}>Write a rule instead</button>
			</p>
		{/if}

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

	<aside aria-label="Next runs" class="runs">
		<h3>Next runs</h3>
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
	.inline {
		display: inline-flex;
		flex-direction: row;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		font-weight: 400;
	}
	.interval {
		width: 80px;
		height: 40px;
		padding: 0 10px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
	}
	.inline select {
		height: 36px;
		padding: 0 8px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
	}
	fieldset {
		border: 0;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	legend {
		font-weight: 500;
		padding: 0 0 6px;
	}
	.days {
		display: flex;
		gap: 6px;
		flex-wrap: wrap;
	}
	.day {
		width: 44px;
		height: 44px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--surface);
		color: var(--text);
		font-weight: 600;
		cursor: pointer;
	}
	.day[aria-pressed='true'] {
		background: var(--accent);
		border-color: var(--accent);
		color: var(--on-accent);
	}
	.link {
		border: 0;
		padding: 0;
		background: none;
		color: var(--accent-strong);
		text-decoration: underline;
		cursor: pointer;
		font-size: inherit;
	}
	.mono {
		font-family: var(--mono);
		font-size: 13px;
	}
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
	.grow {
		flex: 1;
	}
</style>
