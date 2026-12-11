<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import { timeZones } from '#lib/admin.ts';
	import {
		closureDate,
		dayNames,
		dayOrder,
		dayProblem,
		officeHours,
		splitClosureDate,
		type BusinessCalendar,
		type Hours,
		type Region
	} from '#lib/calendars.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import TextField from '#lib/ui/TextField.svelte';

	let {
		calendar,
		regions,
		defaultTimezone,
		onsaved,
		ondelete,
		oncancel
	}: {
		calendar: BusinessCalendar | null;
		regions: Region[];
		defaultTimezone: string;
		onsaved: (c: BusinessCalendar) => Promise<void>;
		ondelete: (c: BusinessCalendar) => void;
		oncancel: () => void;
	} = $props();

	type ClosureRow = { isoDate: string; yearly: boolean; name: string };

	let name = $state('');
	let timezone = $state('');
	let hours = $state<Hours>(officeHours());
	let chosenRegions = $state<string[]>([]);
	let closures = $state<ClosureRow[]>([]);
	let shown: string | null = null;
	$effect(() => {
		const key = calendar?.id ?? 'new';
		if (key === shown) return;
		shown = key;
		name = calendar?.name ?? '';
		timezone = calendar?.timezone ?? defaultTimezone;
		hours = calendar
			? calendar.hours.map((d) => d.map((s) => [s[0], s[1]] as [string, string]))
			: officeHours();
		chosenRegions = calendar
			? [...calendar.regions]
			: timezone === 'Europe/London'
				? ['england-and-wales']
				: [];
		closures = (calendar?.closures ?? []).map((c) => ({ ...splitClosureDate(c.date), name: c.name }));
		errors = {};
		error = '';
	});
	const zones = $derived(timeZones(timezone));
	const problems = $derived(hours.map((d) => dayProblem(d)));

	function toggleDay(d: number, open: boolean) {
		hours[d] = open ? [['09:00', '17:30']] : [];
	}
	function addStretch(d: number) {
		const last = hours[d][hours[d].length - 1];
		hours[d] = [...hours[d], [last?.[1] ?? '09:00', '24:00']];
	}
	function removeStretch(d: number, i: number) {
		hours[d] = hours[d].filter((_, j) => j !== i);
	}
	function copyMonday() {
		for (const d of [2, 3, 4, 5]) hours[d] = hours[1].map((s) => [s[0], s[1]] as [string, string]);
	}

	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let saving = $state(false);

	async function save(e: SubmitEvent) {
		e.preventDefault();
		if (problems.some(Boolean)) {
			error = 'Some days’ hours need fixing; see below.';
			return;
		}
		saving = true;
		errors = {};
		error = '';
		const body = {
			name: name.trim(),
			timezone,
			hours,
			regions: chosenRegions,
			closures: closures.map((c) => ({ date: closureDate(c.isoDate, c.yearly), name: c.name.trim() }))
		};
		try {
			const c = calendar
				? await api<BusinessCalendar>('PATCH', `/calendars/${calendar.id}`, body)
				: await api<BusinessCalendar>('POST', '/calendars', body);
			await onsaved(c);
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

<form class="card padded" onsubmit={save}>
	<h2>{calendar ? `Edit: ${calendar.name}` : 'New business calendar'}</h2>
	{#if error}<Alert>{error}</Alert>{/if}
	<div class="field-grid">
		<TextField label="Name" bind:value={name} error={errors.name} required maxlength={100} />
		<label class="field-label">
			Time zone
			<select bind:value={timezone} aria-invalid={errors.timezone ? 'true' : undefined}>
				{#each zones as z (z)}<option value={z}>{z.replaceAll('_', ' ')}</option>{/each}
			</select>
			{#if errors.timezone}<span class="field-error">{errors.timezone}</span>{/if}
		</label>
	</div>

	<fieldset>
		<legend>Business hours</legend>
		<p class="help">
			24-hour wall-clock times in the calendar’s time zone (24:00 for midnight). SLA clocks only run during
			these hours.
		</p>
		<div class="days">
			{#each dayOrder as d (d)}
				<div class="day" role="group" aria-label={dayNames[d]}>
					<label class="day-name">
						<input
							type="checkbox"
							checked={hours[d].length > 0}
							onchange={(e) => toggleDay(d, e.currentTarget.checked)}
						/>
						{dayNames[d]}
					</label>
					<div class="stretches">
						{#each hours[d] as s, i (i)}
							<span class="stretch">
								<input
									type="text"
									class="hhmm"
									aria-label="{dayNames[d]} from"
									bind:value={s[0]}
									pattern="([01][0-9]|2[0-3]):[0-5][0-9]"
									title="HH:MM, 24-hour"
									inputmode="numeric"
									required
								/>
								<span aria-hidden="true">to</span>
								<input
									type="text"
									class="hhmm"
									aria-label="{dayNames[d]} until"
									bind:value={s[1]}
									pattern="([01][0-9]|2[0-3]):[0-5][0-9]|24:00"
									title="HH:MM, 24-hour; 24:00 for midnight"
									inputmode="numeric"
									required
								/>
								{#if hours[d].length > 1}
									<button type="button" class="small-btn" onclick={() => removeStretch(d, i)}>
										Remove<span class="visually-hidden"> this stretch</span>
									</button>
								{/if}
							</span>
						{:else}
							<span class="muted">Closed</span>
						{/each}
						{#if hours[d].length && hours[d].length < 6}
							<button type="button" class="small-btn" onclick={() => addStretch(d)}>Add a stretch</button>
						{/if}
						{#if problems[d]}<span class="field-error">{problems[d]}</span>{/if}
					</div>
				</div>
			{/each}
		</div>
		<div>
			<button type="button" class="small-btn" onclick={copyMonday}>Copy Monday to Tuesday–Friday</button>
		</div>
		{#if errors.hours}<span class="field-error">{errors.hours}</span>{/if}
	</fieldset>

	<fieldset>
		<legend>Bank holidays</legend>
		<p class="help">
			Worked out by Linnet each year, Easter and substitute days included: nothing to update.
		</p>
		<div class="regions">
			{#each regions as r (r.id)}
				<label class="check">
					<input type="checkbox" value={r.id} bind:group={chosenRegions} />
					{r.name}
				</label>
			{/each}
		</div>
		{#if errors.regions}<span class="field-error">{errors.regions}</span>{/if}
	</fieldset>

	<fieldset>
		<legend>Your own closures</legend>
		<p class="help">Days you’re closed besides bank holidays: a Christmas shutdown, a training day.</p>
		{#each closures as c, i (i)}
			<div class="closure">
				<input type="date" aria-label="Date" bind:value={c.isoDate} required />
				<label class="check"><input type="checkbox" bind:checked={c.yearly} /> Every year</label>
				<input
					type="text"
					class="input"
					aria-label="What it is"
					placeholder="What it is"
					bind:value={c.name}
					maxlength={100}
					required
				/>
				<button
					type="button"
					class="small-btn"
					onclick={() => (closures = closures.filter((_, j) => j !== i))}
				>
					Remove
				</button>
			</div>
		{/each}
		<div>
			<button
				type="button"
				class="small-btn"
				onclick={() => (closures = [...closures, { isoDate: '', yearly: false, name: '' }])}
			>
				Add a closure
			</button>
		</div>
		{#if errors.closures}<span class="field-error">{errors.closures}</span>{/if}
	</fieldset>

	<div class="form-actions">
		<span class="grow"></span>
		{#if calendar}<Button variant="danger" onclick={() => ondelete(calendar)}>Delete</Button>{/if}
		<Button onclick={oncancel}>Cancel</Button>
		<Button type="submit" variant="primary" loading={saving}>
			{calendar ? 'Save calendar' : 'Create calendar'}
		</Button>
	</div>
</form>

<style>
	fieldset {
		margin: 0;
		padding: 16px 0 0;
		border: 0;
		border-top: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	legend {
		font-weight: 600;
		padding: 0;
		float: left;
		width: 100%;
	}
	.days {
		display: flex;
		flex-direction: column;
	}
	.day {
		display: grid;
		grid-template-columns: 150px 1fr;
		align-items: start;
		gap: 12px;
		padding: 8px 0;
		border-bottom: 1px solid var(--border);
	}
	.day-name,
	.check {
		display: inline-flex;
		align-items: center;
		gap: 8px;
		min-height: 34px;
	}
	.stretches {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 8px 14px;
		min-height: 34px;
	}
	.stretch {
		display: inline-flex;
		align-items: center;
		gap: 6px;
	}
	.stretch input {
		height: 34px;
		padding: 0 8px;
		border: 1px solid var(--border-strong);
		border-radius: var(--radius);
		background: var(--input);
	}
	.stretch .hhmm {
		width: 70px;
		font-variant-numeric: tabular-nums;
	}
	.regions {
		display: flex;
		flex-wrap: wrap;
		gap: 6px 20px;
	}
	.closure {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 10px;
	}
	.closure input[type='date'] {
		height: 40px;
		padding: 0 10px;
		border: 1px solid var(--border-strong);
		border-radius: var(--radius);
		background: var(--input);
	}
	.closure .input {
		flex: 1;
		min-width: 200px;
	}
	.grow {
		flex: 1;
	}
	.muted {
		color: var(--muted);
	}
</style>
