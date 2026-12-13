<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import { timeZones } from '#lib/admin.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import EmailSettings from './EmailSettings.svelte';
	import MetricsSettings from './MetricsSettings.svelte';
	import UpdateSettings from './UpdateSettings.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	let saved = $state('');
	let timezone = $state('');
	$effect(() => {
		timezone = data.settings.timezone;
		saved = data.settings.timezone;
	});
	const zones = $derived(timeZones(saved));
	let error = $state('');
	let notice = $state('');
	let saving = $state(false);

	// Private networks webhooks may reach (ADR 17), one per line.
	let destinations = $state('');
	let savedDestinations = $state('');
	$effect(() => {
		destinations = savedDestinations = data.privateDestinations.join('\n');
	});
	let destError = $state('');
	let destNotice = $state('');
	let savingDest = $state(false);
	async function saveDestinations(e: SubmitEvent) {
		e.preventDefault();
		savingDest = true;
		destError = destNotice = '';
		const list = destinations
			.split(/[\s,]+/)
			.map((x) => x.trim())
			.filter(Boolean);
		try {
			const r = await api<{ private_destinations: string[] }>('PUT', '/settings/private-destinations', {
				private_destinations: list
			});
			destinations = savedDestinations = r.private_destinations.join('\n');
			destNotice = 'Saved.';
		} catch (e) {
			destError = e instanceof ApiError ? (Object.values(e.fields)[0] ?? e.detail ?? e.message) : String(e);
		} finally {
			savingDest = false;
		}
	}

	async function save(e: SubmitEvent) {
		e.preventDefault();
		saving = true;
		error = notice = '';
		try {
			const s = await api<{ timezone: string }>('PATCH', '/settings', { timezone });
			saved = s.timezone;
			notice = 'Saved.';
		} catch (e) {
			error = e instanceof ApiError ? (e.fields.timezone ?? e.detail ?? e.message) : String(e);
		} finally {
			saving = false;
		}
	}
</script>

<svelte:head><title>General · Administration · Linnet</title></svelte:head>

<PageHeader title="General" description="Settings for the whole of Linnet." />

<form class="card padded general" onsubmit={save}>
	{#if error}<Alert>{error}</Alert>{/if}
	{#if notice}<Alert tone="success">{notice}</Alert>{/if}
	<label class="field-label">
		Time zone
		<select bind:value={timezone}>
			{#each zones as z (z)}<option value={z}>{z.replaceAll('_', ' ')}</option>{/each}
		</select>
		<span class="help">
			The default for new recurring schedules; each schedule can have its own. In the web app everyone sees
			times in their browser's time zone.
		</span>
	</label>
	<div class="form-actions">
		<Button type="submit" variant="primary" loading={saving} disabled={timezone === saved}>Save</Button>
	</div>
</form>

<form class="card padded general" onsubmit={saveDestinations} aria-labelledby="pd-title">
	<h2 id="pd-title">Webhooks and mailboxes on your network</h2>
	{#if destError}<Alert>{destError}</Alert>{/if}
	{#if destNotice}<Alert tone="success">{destNotice}</Alert>{/if}
	<label class="field-label">
		Allowed private addresses
		<textarea rows="4" bind:value={destinations} placeholder="192.168.10.0/24"></textarea>
		<span class="help">
			Webhooks, Matrix and department mailboxes can't reach private, loopback or link-local addresses unless
			they're listed here, one address or range per line (no wider than /8, or /16 for IPv6). Keep it to the
			hosts that receive webhooks.
		</span>
	</label>
	<div class="form-actions">
		<Button
			type="submit"
			variant="primary"
			loading={savingDest}
			disabled={destinations === savedDestinations}
		>
			Save addresses
		</Button>
	</div>
</form>

<EmailSettings initial={data.email} />

<MetricsSettings initial={data.metricsEnabled} />

<UpdateSettings initial={data.release} />

<style>
	.general + .general {
		margin-top: 16px;
	}
	textarea {
		font-family: var(--mono);
		font-size: 13px;
	}
	.general {
		max-width: 560px;
	}
</style>
