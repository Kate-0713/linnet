<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import { phaseLabels, updating, type ReleaseStatus } from '#lib/release.ts';
	import { dateTime } from '#lib/time.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import Switch from '#lib/ui/Switch.svelte';

	// New releases (ADR 28).
	let { initial }: { initial: ReleaseStatus } = $props();
	let status = $state<ReleaseStatus | null>(null);
	$effect(() => {
		status = initial;
	});
	let error = $state('');
	let checking = $state(false);

	async function check() {
		checking = true;
		error = '';
		try {
			status = await api<ReleaseStatus>('POST', '/system/release/check');
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			checking = false;
		}
	}
	// In-app update (ADR 29): start, then poll until this server reports
	// the new version (the restart drops requests for a moment).
	let confirmOpen = $state(false);
	let polling = $state(false);
	async function install() {
		if (!status) return;
		error = '';
		try {
			status = await api<ReleaseStatus>('POST', '/system/update', { version: status.latest });
			void poll(status.latest);
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		}
	}
	async function poll(to: string) {
		polling = true;
		const until = Date.now() + 10 * 60_000;
		while (Date.now() < until) {
			await new Promise((r) => setTimeout(r, 1500));
			try {
				const s = await api<ReleaseStatus>('GET', '/system/release');
				status = s;
				if (s.current === to) {
					location.reload(); // the new version's UI
					return;
				}
				if (s.update_phase === 'failed') break;
			} catch {
				// restarting: try again
			}
		}
		polling = false;
	}

	async function setEnabled(on: boolean) {
		error = '';
		try {
			status = await api<ReleaseStatus>('PUT', '/settings/release-check', { enabled: on });
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		}
	}
</script>

{#if status}
	<section class="card padded updates" id="updates" aria-labelledby="updates-title">
		<h2 id="updates-title">Updates</h2>
		{#if error}<Alert>{error}</Alert>{/if}
		<p>
			This server runs <strong>{status.current}</strong>.
			{#if !status.release_build}
				That's a development build, so there's no release to compare it with.
			{:else if status.update_available}
				<strong>{status.latest}</strong> is out:
				<a href={status.latest_url} target="_blank" rel="noopener noreferrer">release notes</a>.
			{:else if status.latest}
				That's the latest release.
			{/if}
		</p>
		{#if status.error}<p class="help bad">The last check failed: {status.error}</p>{/if}
		{#if updating(status) || polling}
			<p role="status" class="phase">{phaseLabels[status.update_phase] || 'Restarting…'}</p>
		{:else if status.update_phase === 'failed'}
			<Alert>The update to {status.update_to} failed: {status.update_error}. Nothing was changed.</Alert>
		{/if}
		{#if status.update_available && !status.can_update && status.update_blocker}
			<p class="help">{status.update_blocker}</p>
		{/if}
		<Switch
			label="Check for new releases daily"
			checked={status.check_enabled}
			onchange={(on: boolean) => setEnabled(on)}
		/>
		<p class="help">
			Linnet asks GitHub for the latest release once a day and shows system admins a banner when there's a
			newer one. Nothing about this server is sent. Upgrading only ever happens when an admin installs a
			release here (native installs) or replaces the image; see OPERATIONS.md, Upgrades.
			{#if status.checked_at}Last checked {dateTime(status.checked_at)}.{/if}
		</p>
		<div class="form-actions">
			<Button onclick={check} loading={checking}>Check now</Button>
			{#if status.can_update && !updating(status) && !polling}
				<Button variant="primary" onclick={() => (confirmOpen = true)}>
					Install {status.latest} and restart
				</Button>
			{/if}
		</div>
	</section>
{/if}

<ConfirmDialog
	bind:open={confirmOpen}
	title="Install {status?.latest} and restart?"
	description="Linnet downloads the release, checks its signature, takes a backup into the data directory's backups folder, keeps the current binary beside the new one as .previous, and restarts. Everyone is disconnected for a few seconds. Read the release notes first."
	confirmLabel="Install and restart"
	onconfirm={install}
/>

<style>
	.updates {
		max-width: 560px;
		margin-top: 16px;
	}
	h2 {
		font-size: 1.1rem;
		margin: 0 0 8px;
	}
	.bad {
		color: var(--danger);
	}
	.phase {
		font-weight: 500;
	}
</style>
