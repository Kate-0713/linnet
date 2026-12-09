<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { onMount } from 'svelte';
	import { api, ApiError } from '#lib/api.ts';
	import AuthLayout from '#lib/ui/AuthLayout.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Alert from '#lib/ui/Alert.svelte';

	type Link = { kind: 'invite' | 'reset'; username: string; display_name: string; expires_at: string };

	// The token is in the fragment, so it never reaches a server log or a
	// Referer header. It's taken out of the address bar straight away.
	let token = '';
	let link = $state<Link | null>(null);
	let view = $state<'loading' | 'form' | 'invalid' | 'done'>('loading');
	let password = $state('');
	let confirm = $state('');
	let error = $state('');
	let fields = $state<Record<string, string>>({});
	let busy = $state(false);

	onMount(async () => {
		token = new URLSearchParams(window.location.hash.slice(1)).get('token') ?? '';
		history.replaceState(history.state, '', window.location.pathname);
		if (!token) {
			view = 'invalid';
			return;
		}
		try {
			link = await api<Link>('POST', '/auth/links/inspect', { token });
			view = 'form';
		} catch {
			view = 'invalid';
		}
	});

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		error = '';
		fields = {};
		if (password !== confirm) {
			fields = { confirm: "The passwords don't match." };
			return;
		}
		busy = true;
		try {
			await api('POST', '/auth/links/redeem', { token, password });
			view = 'done';
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) {
				fields = e.fields;
			} else if (e instanceof ApiError && (e.status === 404 || e.status === 410)) {
				view = 'invalid';
			} else {
				error = (e as Error).message;
			}
		} finally {
			busy = false;
		}
	}
</script>

{#if view === 'invalid'}
	<AuthLayout
		title="This link doesn't work"
		subtitle="It may have expired or already been used. Ask your Linnet administrator for a new one."
	>
		<a href="/login">Go to sign in</a>
	</AuthLayout>
{:else if view === 'done'}
	<AuthLayout title="Password set" subtitle="You can now sign in with your new password.">
		<a class="primary-link" href="/login">Sign in</a>
	</AuthLayout>
{:else if link}
	<AuthLayout
		title={link.kind === 'invite' ? `Welcome, ${link.display_name}` : 'Choose a new password'}
		subtitle={link.kind === 'invite'
			? `Choose a password for your account, ${link.username}.`
			: `For ${link.username}.`}
	>
		{#if error}<Alert>{error}</Alert>{/if}
		<form onsubmit={submit} class="stack">
			<input type="text" name="username" autocomplete="username" value={link.username} hidden readonly />
			<TextField
				label="New password"
				type="password"
				bind:value={password}
				error={fields.password}
				hint="At least 12 characters."
				autocomplete="new-password"
				required
			/>
			<TextField
				label="Confirm password"
				type="password"
				bind:value={confirm}
				error={fields.confirm}
				autocomplete="new-password"
				required
			/>
			<Button type="submit" variant="primary" full loading={busy}>Set password</Button>
		</form>
	</AuthLayout>
{/if}

<style>
	.stack {
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	.primary-link {
		display: inline-flex;
		justify-content: center;
		align-items: center;
		height: 44px;
		border-radius: var(--radius);
		background: var(--accent);
		color: var(--on-accent);
		font-weight: 600;
		text-decoration: none;
	}
</style>
