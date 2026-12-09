<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto } from '$app/navigation';
	import { renderSVG } from 'uqr';
	import { api, ApiError } from '#lib/api.ts';
	import { session } from '#lib/session.svelte.ts';
	import TextField from '#lib/ui/TextField.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Alert from '#lib/ui/Alert.svelte';

	type Step = 'start' | 'scan' | 'codes';

	const forced = $derived(session.current?.mfa_enrolment_required ?? false);
	const enabled = $derived(session.current?.mfa_enabled ?? false);

	let step = $state<Step>('start');
	let password = $state('');
	let secret = $state('');
	let otpauth = $state('');
	let code = $state('');
	let codes = $state<string[]>([]);
	let error = $state('');
	let notice = $state('');
	let busy = $state(false);
	let manageCode = $state('');

	// The QR code is drawn here as an image: the secret never leaves the page.
	const qr = $derived(
		otpauth ? `data:image/svg+xml;utf8,${encodeURIComponent(renderSVG(otpauth, { border: 2 }))}` : ''
	);

	function fail(e: unknown) {
		error = e instanceof ApiError ? e.detail || e.message : String(e);
	}

	async function begin(event: SubmitEvent) {
		event.preventDefault();
		error = '';
		busy = true;
		try {
			const r = await api<{ secret: string; otpauth_url: string }>('POST', '/auth/mfa/totp', { password });
			password = '';
			secret = r.secret;
			otpauth = r.otpauth_url;
			step = 'scan';
		} catch (e) {
			fail(e);
		} finally {
			busy = false;
		}
	}

	async function confirm(event: SubmitEvent) {
		event.preventDefault();
		error = '';
		busy = true;
		try {
			const r = await api<{ recovery_codes: string[] }>('POST', '/auth/mfa/totp/confirm', {
				code: code.trim()
			});
			codes = r.recovery_codes;
			secret = otpauth = code = '';
			step = 'codes';
		} catch (e) {
			fail(e);
		} finally {
			busy = false;
		}
	}

	async function done() {
		const wasForced = forced;
		await session.load();
		codes = [];
		step = 'start';
		if (wasForced) await goto('/');
	}

	async function regenerate() {
		error = notice = '';
		busy = true;
		try {
			const r = await api<{ recovery_codes: string[] }>('POST', '/auth/mfa/recovery-codes', {
				code: manageCode.trim()
			});
			manageCode = '';
			codes = r.recovery_codes;
			step = 'codes';
		} catch (e) {
			fail(e);
		} finally {
			busy = false;
		}
	}

	async function disable() {
		error = notice = '';
		busy = true;
		try {
			await api('POST', '/auth/mfa/totp/disable', { code: manageCode.trim() });
			manageCode = '';
			await session.load();
			notice = 'Two-factor authentication is off.';
		} catch (e) {
			fail(e);
		} finally {
			busy = false;
		}
	}

	function download() {
		const blob = new Blob(
			[`Linnet recovery codes for ${session.current?.user.username}\n\n${codes.join('\n')}\n`],
			{
				type: 'text/plain'
			}
		);
		const a = document.createElement('a');
		a.href = URL.createObjectURL(blob);
		a.download = 'linnet-recovery-codes.txt';
		a.click();
		URL.revokeObjectURL(a.href);
	}
</script>

<svelte:head><title>Security · Linnet</title></svelte:head>

<main class="page">
	<h1>Security</h1>
	{#if forced}
		<Alert tone="warn">
			One of your roles requires two-factor authentication. Set it up to continue using Linnet.
		</Alert>
	{/if}
	{#if error}<Alert>{error}</Alert>{/if}
	{#if notice}<Alert tone="success">{notice}</Alert>{/if}

	<section class="card">
		<h2>Two-factor authentication</h2>
		{#if step === 'codes'}
			<p>
				Save these recovery codes somewhere safe. Each one signs you in once if you lose your authenticator.
				They won't be shown again.
			</p>
			<ul class="codes">
				{#each codes as c (c)}<li>{c}</li>{/each}
			</ul>
			<div class="actions">
				<Button onclick={download}>Download</Button>
				<Button variant="primary" onclick={done}>I've saved them</Button>
			</div>
		{:else if enabled}
			<p><strong>On.</strong> You'll be asked for a code from your authenticator app when you sign in.</p>
			<div class="manage">
				<TextField
					label="Current code"
					bind:value={manageCode}
					autocomplete="one-time-code"
					hint="Needed to change these settings."
				/>
				<div class="actions">
					<Button onclick={regenerate} loading={busy} disabled={!manageCode}>New recovery codes</Button>
					<Button variant="danger" onclick={disable} loading={busy} disabled={!manageCode}>Turn off</Button>
				</div>
			</div>
		{:else if step === 'scan'}
			<ol>
				<li>
					Scan this code with an authenticator app (such as 2FAS, Aegis, Google or Microsoft Authenticator).
				</li>
				<li>Enter the 6-digit code it shows.</li>
			</ol>
			<div class="scan">
				<img src={qr} alt="QR code for your authenticator app" width="180" height="180" />
				<div class="secret">
					<span>Can't scan? Enter this key:</span>
					<code>{secret}</code>
				</div>
			</div>
			<form onsubmit={confirm} class="inline">
				<TextField label="Code" bind:value={code} autocomplete="one-time-code" inputmode="numeric" required />
				<Button type="submit" variant="primary" loading={busy}>Turn on</Button>
			</form>
		{:else}
			<p>Add a second step to signing in, with an authenticator app on your phone.</p>
			<form onsubmit={begin} class="inline">
				<TextField
					label="Your password"
					type="password"
					bind:value={password}
					autocomplete="current-password"
					hint="Directory accounts use their directory password."
					required
				/>
				<Button type="submit" variant="primary" loading={busy}>Set up</Button>
			</form>
		{/if}
	</section>
</main>

<style>
	.page {
		width: 100%;
		max-width: 720px;
		margin: 0 auto;
		padding: 28px 20px;
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	h1 {
		font-size: 22px;
		font-weight: 600;
	}
	.card {
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--radius-lg);
		padding: 24px;
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	h2 {
		font-size: 16px;
		font-weight: 600;
	}
	p,
	ol {
		margin: 0;
		line-height: 1.55;
	}
	ol {
		padding-left: 20px;
	}
	.inline {
		display: flex;
		align-items: flex-end;
		gap: 12px;
		flex-wrap: wrap;
	}
	.inline :global(.field) {
		flex: 1 1 240px;
	}
	.scan {
		display: flex;
		gap: 20px;
		align-items: center;
		flex-wrap: wrap;
	}
	.scan img {
		border-radius: var(--radius);
		background: #fff;
	}
	.secret {
		display: flex;
		flex-direction: column;
		gap: 4px;
		color: var(--muted);
		min-width: 0;
	}
	code {
		font-family: var(--mono);
		color: var(--text);
		word-break: break-all;
	}
	.codes {
		list-style: none;
		margin: 0;
		padding: 14px;
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		gap: 6px 20px;
		background: var(--raised);
		border-radius: var(--radius);
		font-family: var(--mono);
	}
	.actions {
		display: flex;
		gap: 10px;
		flex-wrap: wrap;
	}
	.manage {
		display: flex;
		flex-direction: column;
		gap: 12px;
		max-width: 360px;
	}
</style>
