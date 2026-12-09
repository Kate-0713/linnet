<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import { timeZones } from '#lib/admin.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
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

<style>
	.general {
		max-width: 560px;
	}
</style>
