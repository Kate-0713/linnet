<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { untrack } from 'svelte';
	import {
		defaultPicker,
		describe,
		fromRule,
		toRule,
		weekdayNames,
		weekdays,
		type Picker,
		type Weekday
	} from '#lib/recurrence.ts';

	// Builds a schedule's RRULE. It starts from the rule it's first given, so
	// the page using it has to make a new one for each schedule shown.
	let {
		rule = $bindable(),
		time,
		error = '',
		mostOften = 'Hourly'
	}: { rule: string; time: string; error?: string; mostOften?: string } = $props();

	const first = untrack(() => rule);
	const parsed = first ? fromRule(first) : defaultPicker();
	let picker = $state<Picker>(parsed ?? defaultPicker());
	let custom = $state(!parsed);
	let customRule = $state(first || toRule(defaultPicker()));
	let problem = $state('');

	const built = $derived(custom ? customRule.trim() : toRule(picker));
	// A rule nobody has touched is handed back as it was written, so that
	// saving something else doesn't count as changing how it repeats.
	const untouched = parsed && toRule(parsed);
	$effect(() => {
		rule = first && !custom && built === untouched ? first : built;
	});
	const summary = $derived(describe(built, time));

	function toggleDay(d: Weekday) {
		picker.days = picker.days.includes(d) ? picker.days.filter((x) => x !== d) : [...picker.days, d];
	}
	function switchToCustom() {
		customRule = toRule(picker);
		custom = true;
	}
	function switchToPicker() {
		const p = fromRule(customRule);
		problem = p ? '' : "The picker can't show this rule. Change it here, or start the picker afresh.";
		if (p) {
			picker = p;
			custom = false;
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

{#if custom}
	<label class="field-label">
		Rule
		<input
			type="text"
			class="mono"
			bind:value={customRule}
			aria-invalid={error ? 'true' : undefined}
			aria-describedby="rule-help"
		/>
		{#if error}<span class="field-error">{error}</span>{/if}
		<span class="help" id="rule-help">
			An iCalendar RRULE without DTSTART, such as FREQ=MONTHLY;BYDAY=2WE. {mostOften} is the most often allowed.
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
				{{ DAILY: 'day', WEEKLY: 'week', MONTHLY: 'month', YEARLY: 'year' }[picker.freq]}{picker.interval ===
				1
					? ''
					: 's'}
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
{#if problem && custom}<p class="field-error">{problem}</p>{/if}
{#if error && !custom}<p class="field-error">{error}</p>{/if}

<style>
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
</style>
