<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, ApiError } from '#lib/api.ts';
	import { safeReturnTo } from '#lib/returnTo.ts';
	import { session } from '#lib/session.svelte.ts';
	import { ssoErrorMessage } from '#lib/signin.ts';
	import AuthLayout from '#lib/ui/AuthLayout.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Alert from '#lib/ui/Alert.svelte';

	type Provider = { id: string; name: string };
	type Challenge = { mfa_required: true; mfa_token: string };

	const returnTo = $derived(safeReturnTo(page.url.searchParams.get('return_to')));

	let ready = $state(false);
	let providers = $state<Provider[]>([]);
	let username = $state('');
	let password = $state('');
	let code = $state('');
	let mfaToken = $state('');
	let error = $state('');
	let busy = $state(false);

	onMount(async () => {
		error = ssoErrorMessage(page.url.searchParams.get('sso_error'));
		try {
			const setup = await api<{ needed: boolean }>('GET', '/setup');
			if (setup.needed) {
				await goto('/setup', { replaceState: true });
				return;
			}
			if (await session.load()) {
				await goto(returnTo, { replaceState: true });
				return;
			}
			// Only enabled providers are listed, so with none the page is
			// just the username and password form.
			providers = (await api<{ items: Provider[] }>('GET', '/auth/oidc/providers')).items;
		} catch (e) {
			error = e instanceof ApiError ? e.message : String(e);
		}
		ready = true;
	});

	async function finish() {
		await session.load();
		await goto(returnTo, { replaceState: true });
	}

	async function signIn(event: SubmitEvent) {
		event.preventDefault();
		error = '';
		busy = true;
		try {
			const res = await api<Challenge | object>('POST', '/auth/login', { username, password });
			password = '';
			if ('mfa_required' in res && res.mfa_required) {
				mfaToken = res.mfa_token;
			} else {
				await finish();
			}
		} catch (e) {
			error =
				e instanceof ApiError && e.status === 401
					? 'Invalid username or password.'
					: String((e as Error).message);
		} finally {
			busy = false;
		}
	}

	async function verify(event: SubmitEvent) {
		event.preventDefault();
		error = '';
		busy = true;
		try {
			await api('POST', '/auth/login/mfa', { mfa_token: mfaToken, code: code.trim() });
			await finish();
		} catch (e) {
			if (e instanceof ApiError && e.status === 401 && e.detail === 'invalid code') {
				error = "That code didn't work. Try again.";
			} else if (e instanceof ApiError && e.status === 401) {
				// The challenge expired or ran out of attempts: start again.
				mfaToken = '';
				code = '';
				error = 'Your sign-in expired. Please enter your password again.';
			} else {
				error = String((e as Error).message);
			}
		} finally {
			busy = false;
		}
	}
</script>

{#if !mfaToken}
	<AuthLayout title="Sign in" subtitle="Use your Linnet or directory account.">
		{#if error}<Alert>{error}</Alert>{/if}
		<form onsubmit={signIn} class="stack">
			<TextField
				label="Username"
				bind:value={username}
				autocomplete="username"
				required
				autocapitalize="none"
				spellcheck={false}
			/>
			<TextField
				label="Password"
				type="password"
				bind:value={password}
				autocomplete="current-password"
				required
			/>
			<Button type="submit" variant="primary" full loading={busy} disabled={!ready}>Sign in</Button>
		</form>
		{#if providers.length > 0}
			<div class="divider" role="separator"><span>or</span></div>
			<div class="stack tight">
				{#each providers as p (p.id)}
					<a
						class="sso"
						data-sveltekit-reload
						href="/api/v1/auth/oidc/{p.id}/start?return_to={encodeURIComponent(returnTo)}"
					>
						<svg
							width="18"
							height="18"
							viewBox="0 0 24 24"
							fill="none"
							stroke="currentColor"
							stroke-width="2"
							stroke-linecap="round"
							stroke-linejoin="round"
							aria-hidden="true"
						>
							<rect x="3" y="11" width="18" height="10" rx="2" /><path d="M7 11V7a5 5 0 0 1 10 0v4" />
						</svg>
						Continue with {p.name}
					</a>
				{/each}
			</div>
		{/if}
		{#snippet footer()}Trouble signing in? Ask your Linnet administrator.{/snippet}
	</AuthLayout>
{:else}
	<AuthLayout
		title="Two-factor authentication"
		subtitle="Enter the 6-digit code from your authenticator app, or one of your recovery codes."
	>
		{#if error}<Alert>{error}</Alert>{/if}
		<form onsubmit={verify} class="stack">
			<TextField
				label="Code"
				bind:value={code}
				autocomplete="one-time-code"
				inputmode="text"
				required
				autocapitalize="none"
				spellcheck={false}
			/>
			<Button type="submit" variant="primary" full loading={busy}>Verify</Button>
		</form>
		<Button variant="ghost" onclick={() => ((mfaToken = ''), (code = ''), (error = ''))}>
			Use a different account
		</Button>
	</AuthLayout>
{/if}

<style>
	.stack {
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	.tight {
		gap: 10px;
	}
	.divider {
		display: flex;
		align-items: center;
		gap: 12px;
		font-size: 13px;
		color: var(--muted);
	}
	.divider::before,
	.divider::after {
		content: '';
		flex: 1;
		height: 1px;
		background: var(--border);
	}
	.sso {
		display: flex;
		align-items: center;
		justify-content: center;
		gap: 10px;
		height: 44px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--surface);
		color: var(--text);
		font-weight: 500;
		text-decoration: none;
	}
	.sso:hover {
		background: var(--raised);
	}
</style>
