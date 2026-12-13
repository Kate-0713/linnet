<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';

	// Prometheus metrics (ADR 27): off until a scrape token exists.
	let { initial }: { initial: boolean } = $props();
	let enabled = $state(false);
	$effect(() => {
		enabled = initial;
	});
	let token = $state('');
	let copied = $state(false);
	let error = $state('');
	let busy = $state(false);
	let confirmOpen = $state(false);
	const url = $derived(typeof location === 'undefined' ? '/metrics' : `${location.origin}/metrics`);

	async function rotate() {
		busy = true;
		error = '';
		try {
			token = (await api<{ token: string }>('POST', '/settings/metrics/token')).token;
			enabled = true;
			copied = false;
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			busy = false;
		}
	}
	async function disable() {
		await api('DELETE', '/settings/metrics/token');
		enabled = false;
		token = '';
	}
	async function copy() {
		try {
			await navigator.clipboard.writeText(token);
			copied = true;
		} catch {
			copied = false;
		}
	}
</script>

<section class="card padded metrics" aria-labelledby="metrics-title">
	<h2 id="metrics-title">Prometheus metrics</h2>
	{#if error}<Alert>{error}</Alert>{/if}
	<p class="help">
		{#if enabled}
			On: <code>{url}</code> answers Prometheus when it sends the scrape token. It reports request rates, ticket
			counts per department, SLA breaches, notification backlog and memory use.
		{:else}
			Off: <code>{url}</code> answers 404. Turning it on makes a scrape token for Prometheus.
		{/if}
	</p>
	{#if token}
		<p class="help">Copy the token now: it won't be shown again. In Prometheus's scrape config:</p>
		<pre data-testid="metrics-config">authorization:
  credentials: {token}</pre>
		<div class="form-actions">
			<Button onclick={copy}>{copied ? 'Copied' : 'Copy token'}</Button>
			<Button onclick={() => (token = '')}>Done</Button>
		</div>
	{:else}
		<div class="form-actions">
			{#if enabled}
				<Button variant="danger" onclick={() => (confirmOpen = true)}>Turn off</Button>
				<Button onclick={rotate} loading={busy}>New token</Button>
			{:else}
				<Button variant="primary" onclick={rotate} loading={busy}>Turn on</Button>
			{/if}
		</div>
		{#if enabled}<p class="help">A new token replaces the old one at once.</p>{/if}
	{/if}
</section>

<ConfirmDialog
	bind:open={confirmOpen}
	title="Turn metrics off?"
	description="/metrics will answer 404 and the token stops working. Prometheus will report the target as down."
	confirmLabel="Turn off"
	danger
	onconfirm={disable}
/>

<style>
	.metrics {
		max-width: 560px;
		margin-top: 16px;
	}
	h2 {
		font-size: 1.1rem;
		margin: 0 0 8px;
	}
	pre {
		font-family: var(--mono);
		font-size: 13px;
		overflow-wrap: anywhere;
		white-space: pre-wrap;
		padding: 8px;
		background: var(--surface-2, var(--bg));
		border-radius: 6px;
	}
</style>
