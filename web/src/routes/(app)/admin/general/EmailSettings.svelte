<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import {
		defaultPort,
		securityLabels,
		type EmailSettings,
		type EmailTestResult,
		type Security
	} from '#lib/email.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import TextField from '#lib/ui/TextField.svelte';

	let { initial }: { initial: EmailSettings } = $props();

	let current = $state<EmailSettings>({
		host: '',
		port: 587,
		security: 'starttls',
		username: '',
		has_password: false,
		from_name: '',
		from_address: '',
		configured: false
	});
	let host = $state('');
	let port = $state('');
	let security = $state<Security>('starttls');
	let username = $state('');
	let password = $state('');
	let removePassword = $state(false);
	let fromName = $state('');
	let fromAddress = $state('');
	function reset(s: EmailSettings) {
		current = s;
		host = s.host;
		port = String(s.port);
		security = s.security;
		username = s.username;
		password = '';
		removePassword = false;
		fromName = s.from_name;
		fromAddress = s.from_address;
	}
	$effect(() => reset(initial));

	function pickSecurity(s: Security) {
		// Follow the mode's usual port unless one was typed.
		if (Number(port) === defaultPort[security]) port = String(defaultPort[s]);
		security = s;
	}

	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let notice = $state('');
	let saving = $state(false);
	async function save(e: SubmitEvent) {
		e.preventDefault();
		saving = true;
		errors = {};
		error = notice = '';
		const body: Record<string, unknown> = {
			host: host.trim(),
			port: Number(port),
			security,
			username: username.trim(),
			from_name: fromName.trim(),
			from_address: fromAddress.trim()
		};
		if (removePassword) body.password = '';
		else if (password) body.password = password;
		try {
			reset(await api<EmailSettings>('PATCH', '/settings/email', body));
			notice = 'Saved.';
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) errors = e.fields;
			else error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			saving = false;
		}
	}

	let testTo = $state('');
	let testing = $state(false);
	let test = $state<EmailTestResult | null>(null);
	let testError = $state('');
	async function sendTest() {
		testing = true;
		test = null;
		testError = '';
		try {
			test = await api<EmailTestResult>('POST', '/settings/email/test', { to: testTo.trim() });
		} catch (e) {
			testError = e instanceof ApiError ? (Object.values(e.fields)[0] ?? e.detail ?? e.message) : String(e);
		} finally {
			testing = false;
		}
	}
</script>

<form class="card padded email" onsubmit={save} aria-labelledby="email-title">
	<h2 id="email-title">Email</h2>
	<p class="help">
		The SMTP server Linnet sends requester emails through. Each department turns email on in its own settings
		and can use its own From address, which this server must be allowed to send as.
	</p>
	{#if error}<Alert>{error}</Alert>{/if}
	{#if notice}<Alert tone="success">{notice}</Alert>{/if}
	<div class="field-grid">
		<TextField
			label="SMTP server"
			bind:value={host}
			error={errors.host}
			placeholder="smtp.example.org"
			maxlength={253}
		/>
		<TextField label="Port" bind:value={port} error={errors.port} inputmode="numeric" maxlength={5} />
	</div>
	<label class="field-label">
		Security
		<select value={security} onchange={(e) => pickSecurity(e.currentTarget.value as Security)}>
			{#each Object.entries(securityLabels) as [v, l] (v)}<option value={v}>{l}</option>{/each}
		</select>
		{#if errors.security}<span class="field-error">{errors.security}</span>{/if}
	</label>
	<div class="field-grid">
		<TextField
			label="User name"
			bind:value={username}
			error={errors.username}
			autocomplete="off"
			maxlength={255}
		/>
		<TextField
			label="Password"
			type="password"
			bind:value={password}
			error={errors.password}
			autocomplete="new-password"
			placeholder={current.has_password ? 'Unchanged' : ''}
			disabled={removePassword}
			maxlength={1024}
		/>
	</div>
	{#if current.has_password}
		<label class="check">
			<input type="checkbox" bind:checked={removePassword} /> Remove the saved password
		</label>
	{/if}
	<div class="field-grid">
		<TextField
			label="Default From name"
			bind:value={fromName}
			error={errors.from_name}
			required
			maxlength={100}
		/>
		<TextField
			label="Default From address"
			type="email"
			bind:value={fromAddress}
			error={errors.from_address}
			placeholder="helpdesk@example.org"
			maxlength={254}
		/>
	</div>
	<div class="form-actions">
		<Button type="submit" variant="primary" loading={saving}>Save email settings</Button>
	</div>

	<div class="test">
		<label class="field-label grow">
			Send a test email to
			<input type="email" bind:value={testTo} placeholder="you@example.org" />
		</label>
		<Button onclick={sendTest} loading={testing} disabled={!current.configured || !testTo.trim()}>
			Send test
		</Button>
	</div>
	{#if testError}<Alert>{testError}</Alert>{/if}
	{#if test}
		<p role="status" class:bad={!test.ok}>
			{test.ok ? `Sent to ${test.to}. Check it arrived (and not in spam).` : `Not sent: ${test.error}`}
		</p>
	{/if}
</form>

<style>
	.email {
		max-width: 560px;
		margin-top: 16px;
	}
	.check {
		display: inline-flex;
		align-items: center;
		gap: 8px;
	}
	.test {
		display: flex;
		align-items: end;
		gap: 8px;
		padding-top: 16px;
		border-top: 1px solid var(--border);
	}
	.grow {
		flex: 1;
	}
	.bad {
		color: var(--danger);
	}
</style>
