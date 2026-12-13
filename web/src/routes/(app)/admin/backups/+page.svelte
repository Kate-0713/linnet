<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import { describeSchedule, weekdays, type BackupSettings } from '#lib/backups.ts';
	import { formatSize } from '#lib/tickets.ts';
	import { dateTime } from '#lib/time.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Switch from '#lib/ui/Switch.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();

	// Filled from the settings at once: Select and Switch can't bind to
	// undefined. The effect refreshes it after saving.
	// svelte-ignore state_referenced_locally
	let f = $state<BackupSettings>({ ...data.settings });
	let keep = $state('');
	let weekday = $state('0');
	let secret = $state('');
	$effect(() => {
		f = { ...data.settings };
		keep = String(data.settings.keep);
		weekday = String(data.settings.weekday);
		secret = '';
	});
	const s3Moved = $derived(
		f.s3_endpoint?.trim().replace(/\/+$/, '') !== data.settings.s3_endpoint ||
			f.s3_access_key?.trim() !== data.settings.s3_access_key
	);
	const needSecret = $derived(f.s3_enabled && (!data.settings.s3_has_secret || s3Moved));

	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let notice = $state('');
	let saving = $state(false);
	async function save(e: SubmitEvent) {
		e.preventDefault();
		saving = true;
		errors = {};
		error = notice = '';
		try {
			const { s3_has_secret, updated_at, ...fields } = f;
			await api('PUT', '/settings/backups', {
				...fields,
				keep: Number(keep) || 0,
				weekday: Number(weekday),
				...(secret !== '' ? { s3_secret_key: secret } : {})
			});
			notice = 'Saved.';
			test = null;
			await invalidate('linnet:backups');
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) errors = e.fields;
			else error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			saving = false;
		}
	}

	let testing = $state(false);
	let test = $state<{ ok: boolean; lines: string[] } | null>(null);
	async function runTest() {
		testing = true;
		test = null;
		try {
			test = await api('POST', '/settings/backups/test');
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			testing = false;
		}
	}

	let starting = $state(false);
	const running = $derived(data.runs.some((r) => !r.finished_at));
	async function runNow() {
		starting = true;
		error = '';
		try {
			await api('POST', '/backups/run');
			await poll();
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			starting = false;
		}
	}
	async function poll() {
		const until = Date.now() + 6 * 60 * 60_000;
		do {
			await invalidate('linnet:backups');
			if (!data.runs.some((r) => !r.finished_at)) return;
			await new Promise((r) => setTimeout(r, 2000));
		} while (Date.now() < until);
	}
</script>

<svelte:head><title>Backups · Administration · Linnet</title></svelte:head>

<PageHeader
	title="Backups"
	description="Back up the database and attachments on a schedule, to a directory on this server and/or an S3-compatible bucket. The archive is the same as linnet backup makes; restore it with linnet restore."
>
	{#snippet actions()}
		<Button
			onclick={runNow}
			loading={starting || running}
			disabled={!data.settings.dir_enabled && !data.settings.s3_enabled}
		>
			Back up now
		</Button>
	{/snippet}
</PageHeader>

{#if error}<Alert>{error}</Alert>{/if}

<form class="card padded backups" onsubmit={save} aria-labelledby="schedule-title">
	<h2 id="schedule-title">Schedule</h2>
	{#if notice}<Alert tone="success">{notice}</Alert>{/if}
	<Switch label="Back up on a schedule" bind:checked={f.enabled} />
	{#if errors.enabled}<p class="error">{errors.enabled}</p>{/if}
	<div class="field-grid">
		<Select
			label="How often"
			bind:value={f.frequency}
			options={[
				{ value: 'daily', label: 'Every day' },
				{ value: 'weekly', label: 'Every week' }
			]}
		/>
		{#if f.frequency === 'weekly'}
			<Select
				label="On"
				bind:value={weekday}
				options={weekdays.map((d, i) => ({ value: String(i), label: d }))}
			/>
		{/if}
		<TextField
			label="At"
			type="time"
			bind:value={f.time_of_day}
			error={errors.time_of_day}
			hint="In {data.timezone.replaceAll('_', ' ')}, the instance time zone."
		/>
		<TextField
			label="Keep"
			inputmode="numeric"
			bind:value={keep}
			error={errors.keep}
			hint="Backups kept at each destination; older ones are deleted."
			maxlength={3}
		/>
	</div>

	<h2>Directory on this server</h2>
	<Switch label="Write backups to a directory" bind:checked={f.dir_enabled} />
	{#if f.dir_enabled}
		<TextField
			label="Directory"
			bind:value={f.dir}
			error={errors.dir}
			placeholder="/srv/backups/linnet"
			hint="An absolute path outside the data directory, writable by the account Linnet runs as: another disk or a NAS mount."
			maxlength={1000}
		/>
		<Switch label="Encrypt backups written here" bind:checked={f.dir_encrypt} />
	{/if}

	<h2>S3-compatible bucket</h2>
	<Switch label="Upload backups to a bucket" bind:checked={f.s3_enabled} />
	{#if f.s3_enabled}
		<p class="help">
			AWS S3, Backblaze B2, Cloudflare R2, Wasabi, MinIO and others. Uploads are always encrypted.
		</p>
		<div class="field-grid">
			<TextField
				label="Endpoint"
				bind:value={f.s3_endpoint}
				error={errors.s3_endpoint}
				placeholder="https://s3.eu-west-2.amazonaws.com"
				maxlength={300}
			/>
			<TextField
				label="Region"
				bind:value={f.s3_region}
				error={errors.s3_region}
				placeholder="eu-west-2"
				maxlength={100}
			/>
			<TextField label="Bucket" bind:value={f.s3_bucket} error={errors.s3_bucket} maxlength={63} />
			<TextField
				label="Folder (optional)"
				bind:value={f.s3_prefix}
				error={errors.s3_prefix}
				placeholder="linnet/"
				maxlength={300}
			/>
			<TextField
				label="Access key ID"
				bind:value={f.s3_access_key}
				error={errors.s3_access_key}
				autocomplete="off"
				maxlength={300}
			/>
			<TextField
				label="Secret access key"
				type="password"
				bind:value={secret}
				error={errors.s3_secret_key}
				autocomplete="new-password"
				placeholder={needSecret ? '' : 'Unchanged'}
				hint={data.settings.s3_has_secret && s3Moved
					? 'Needed again because the endpoint or access key changed.'
					: ''}
				maxlength={300}
			/>
		</div>
		<p class="help">
			Give the key access to this bucket only, allowed to list, upload and delete objects. A bucket with
			versioning or object lock keeps deleted backups too, which guards against a stolen key.
		</p>
	{/if}

	<p class="help">
		Encrypted backups use a passphrase derived from LINNET_SECRET_KEY: keep that key safe, away from the
		backups.
		<code>linnet restore</code> decrypts them when LINNET_SECRET_KEY is set; <code>linnet backup-key</code>
		prints the passphrase for <code>age -d</code>.
	</p>
	<div class="form-actions">
		<Button onclick={runTest} loading={testing}>Test destinations</Button>
		<span class="grow"></span>
		<Button type="submit" variant="primary" loading={saving}>Save</Button>
	</div>
	{#if test}
		<div role="status" class:bad={!test.ok} data-testid="backup-test">
			{#each test.lines as l (l)}<div>{l}</div>{/each}
		</div>
		<p class="help">The test uses the saved settings, so save first.</p>
	{/if}
</form>

<section class="card runs" aria-labelledby="runs-title">
	<h2 id="runs-title" class="padded-h">
		Recent backups <span class="muted">· {describeSchedule(data.settings)}</span>
	</h2>
	{#if data.runs.length}
		<table>
			<thead><tr><th>Started</th><th>Result</th><th>Details</th></tr></thead>
			<tbody>
				{#each data.runs as r (r.id)}
					<tr>
						<td>
							{dateTime(r.started_at)}
							<div class="detail">{r.trigger === 'schedule' ? 'Scheduled' : 'Manual'}</div>
						</td>
						<td>
							{#if !r.finished_at}
								<span class="pill">Running</span>
							{:else if r.ok}
								<span class="pill ok">OK</span>
								<div class="detail">{formatSize(r.size)}</div>
							{:else}
								<span class="pill bad">Failed</span>
							{/if}
						</td>
						<td class="detail lines">{r.detail}</td>
					</tr>
				{/each}
			</tbody>
		</table>
	{:else}
		<p class="muted padded-h">No backups yet.</p>
	{/if}
</section>

<style>
	.backups,
	.runs {
		max-width: 860px;
		margin-bottom: 20px;
	}
	.backups {
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	h2 {
		font-size: 1.1rem;
		margin: 8px 0 0;
	}
	.grow {
		flex: 1;
	}
	.error,
	.bad {
		color: var(--danger);
	}
	.padded-h {
		padding: 16px 16px 8px;
	}
	.runs {
		overflow: hidden;
	}
	table {
		width: 100%;
		border-collapse: collapse;
	}
	th,
	td {
		text-align: left;
		padding: 8px 16px;
		border-top: 1px solid var(--border);
		vertical-align: top;
	}
	th {
		font-weight: 500;
		color: var(--muted);
	}
	.detail {
		color: var(--muted);
		font-size: 13px;
		overflow-wrap: anywhere;
	}
	.lines {
		white-space: pre-line;
	}
	.pill.ok {
		color: var(--success);
	}
</style>
