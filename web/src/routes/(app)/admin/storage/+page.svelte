<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { onDestroy } from 'svelte';
	import { invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import { backendName, describeMove, moveProgress, type StorageBackend } from '#lib/storage.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();

	const s = $derived(data.settings);
	const moving = $derived(s.move.state === 'moving');
	// While files are in the bucket, only its credentials may change.
	const locked = $derived(s.backend === 's3' || moving);

	let f = $state({ s3_endpoint: '', s3_region: '', s3_bucket: '', s3_prefix: '', s3_access_key: '' });
	let secret = $state('');
	$effect(() => {
		const { s3_endpoint, s3_region, s3_bucket, s3_prefix, s3_access_key } = data.settings;
		f = { s3_endpoint, s3_region, s3_bucket, s3_prefix, s3_access_key };
		secret = '';
	});
	const keyMoved = $derived(
		f.s3_endpoint.trim().replace(/\/+$/, '') !== s.s3_endpoint || f.s3_access_key.trim() !== s.s3_access_key
	);
	const needSecret = $derived(!s.s3_has_secret || keyMoved);

	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let notice = $state('');
	let saving = $state(false);
	function fail(e: unknown) {
		if (e instanceof ApiError && Object.keys(e.fields).length) errors = e.fields;
		else error = e instanceof ApiError ? e.detail || e.message : String(e);
	}
	async function save(e: SubmitEvent) {
		e.preventDefault();
		saving = true;
		errors = {};
		error = notice = '';
		test = null;
		try {
			await api('PUT', '/settings/storage', { ...f, ...(secret !== '' ? { s3_secret_key: secret } : {}) });
			notice = 'Saved.';
			await invalidate('linnet:storage');
		} catch (e) {
			fail(e);
		} finally {
			saving = false;
		}
	}

	let testing = $state(false);
	let test = $state<{ ok: boolean; error: string } | null>(null);
	async function runTest() {
		testing = true;
		test = null;
		error = '';
		try {
			test = await api('POST', '/settings/storage/test');
		} catch (e) {
			fail(e);
		} finally {
			testing = false;
		}
	}

	let busy = $state(false);
	async function move(to: StorageBackend) {
		busy = true;
		errors = {};
		error = notice = '';
		try {
			await api('POST', '/settings/storage/move', { to });
			await invalidate('linnet:storage');
		} catch (e) {
			fail(e);
			if (errors.to) error = errors.to;
		} finally {
			busy = false;
		}
	}
	async function stop() {
		busy = true;
		try {
			await api('POST', '/settings/storage/move/stop');
			await invalidate('linnet:storage');
		} catch (e) {
			fail(e);
		} finally {
			busy = false;
		}
	}

	// Follow a move while this page is open.
	let timer: ReturnType<typeof setInterval> | undefined;
	$effect(() => {
		if (moving && !timer) timer = setInterval(() => invalidate('linnet:storage'), 1500);
		if (!moving && timer) {
			clearInterval(timer);
			timer = undefined;
		}
	});
	onDestroy(() => clearInterval(timer));

	const other = $derived<StorageBackend>(s.backend === 'fs' ? 's3' : 'fs');
	const canMove = $derived(other === 'fs' || (s.s3_bucket !== '' && s.s3_has_secret));
</script>

<svelte:head><title>Attachment storage · Administration · Linnet</title></svelte:head>

<PageHeader
	title="Attachment storage"
	description="Keep attachments in the data directory on this server, or in an S3-compatible bucket. Linnet encrypts each file before it leaves the server."
/>

{#if error}<Alert>{error}</Alert>{/if}

<section class="card padded storage" aria-labelledby="where-title">
	<h2 id="where-title">Attachments are stored on {backendName[s.backend]}</h2>
	{#if describeMove(s.move)}
		<p role="status" data-testid="storage-move" class:bad={s.move.state === 'failed'}>
			{describeMove(s.move)}
		</p>
	{/if}
	{#if moving}
		<progress max="1" value={moveProgress(s.move)} aria-label="Move progress"></progress>
		<p class="help">
			Attachments are read from {backendName[s.backend]} until the copy finishes; new uploads go to both. You can
			leave this page. A restart carries on where it left off.
		</p>
	{/if}
	<div class="form-actions">
		{#if moving}
			<Button onclick={stop} loading={busy}>Stop</Button>
		{:else}
			<Button variant="primary" onclick={() => move(other)} loading={busy} disabled={!canMove}>
				{other === 's3' ? 'Move attachments to the bucket' : 'Move attachments back to this server'}
			</Button>
		{/if}
	</div>
	<p class="help">
		Moving copies every file, then switches over. The old copies are left where they were; delete them
		yourself once you're happy.
		{#if s.backend === 'fs' && !canMove}Set up and save the bucket below first.{/if}
	</p>
</section>

<form class="card padded storage" onsubmit={save} aria-labelledby="bucket-title">
	<h2 id="bucket-title">S3-compatible bucket</h2>
	{#if notice}<Alert tone="success">{notice}</Alert>{/if}
	<p class="help">
		AWS S3, Backblaze B2, Cloudflare R2, Wasabi, MinIO and others. Use a bucket of its own, not the backups
		one.
		{#if s.backend === 's3'}
			Attachments are in this bucket, so only the keys can change: move them back to this server to use
			another bucket.
		{/if}
	</p>
	<div class="field-grid">
		<TextField
			label="Endpoint"
			bind:value={f.s3_endpoint}
			error={errors.s3_endpoint}
			placeholder="https://s3.eu-west-2.amazonaws.com"
			readonly={locked}
			maxlength={300}
		/>
		<TextField
			label="Region"
			bind:value={f.s3_region}
			error={errors.s3_region}
			placeholder="eu-west-2"
			readonly={locked}
			maxlength={100}
		/>
		<TextField
			label="Bucket"
			bind:value={f.s3_bucket}
			error={errors.s3_bucket}
			readonly={locked}
			maxlength={63}
		/>
		<TextField
			label="Folder (optional)"
			bind:value={f.s3_prefix}
			error={errors.s3_prefix}
			placeholder="linnet/attachments/"
			readonly={locked}
			maxlength={300}
		/>
		<TextField
			label="Access key ID"
			bind:value={f.s3_access_key}
			error={errors.s3_access_key}
			autocomplete="off"
			readonly={moving}
			maxlength={300}
		/>
		<TextField
			label="Secret access key"
			type="password"
			bind:value={secret}
			error={errors.s3_secret_key}
			autocomplete="new-password"
			placeholder={needSecret ? '' : 'Unchanged'}
			hint={s.s3_has_secret && keyMoved ? 'Needed again because the endpoint or access key changed.' : ''}
			readonly={moving}
			maxlength={300}
		/>
	</div>
	<p class="help">
		Give the key access to this bucket only, allowed to list, read, upload and delete objects. Backups hold
		the database only while attachments are in the bucket, so turn on the bucket's versioning (or replication)
		to keep deleted and overwritten files recoverable. Files are encrypted with a key derived from
		LINNET_SECRET_KEY: without it they can't be read, so keep it safe.
	</p>
	<div class="form-actions">
		<Button onclick={runTest} loading={testing} disabled={!s.s3_bucket}>Test bucket</Button>
		<span class="grow"></span>
		<Button type="submit" variant="primary" loading={saving} disabled={moving}>Save</Button>
	</div>
	{#if test}
		<p role="status" class:bad={!test.ok} data-testid="storage-test">
			{test.ok ? 'Wrote, read back and deleted a test file.' : test.error}
		</p>
		<p class="help">The test uses the saved settings, so save first.</p>
	{/if}
</form>

<style>
	.storage {
		max-width: 860px;
		margin-bottom: 20px;
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	h2 {
		font-size: 1.1rem;
		margin: 0;
	}
	.grow {
		flex: 1;
	}
	.bad {
		color: var(--danger);
	}
	progress {
		width: 100%;
		accent-color: var(--accent);
	}
	p {
		margin: 0;
	}
</style>
