<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import { session } from '#lib/session.svelte.ts';
	import { expiryChoices, offeredScopes, scopeInfo, type ApiToken } from '#lib/tokens.ts';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import TokenList from '#lib/admin/TokenList.svelte';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const isAdmin = $derived(session.current?.global_permissions.includes('system.admin') ?? false);
	const scopes = $derived(offeredScopes(data.scopes, isAdmin));
	const refresh = () => invalidate('linnet:tokens');

	let name = $state('');
	let chosen = $state<string[]>(['tickets:read']);
	let days = $state(90);
	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let creating = $state(false);
	let made = $state<ApiToken | null>(null);
	let copied = $state(false);

	async function create(e: SubmitEvent) {
		e.preventDefault();
		creating = true;
		errors = {};
		error = '';
		try {
			made = await api<ApiToken>('POST', '/tokens', {
				name: name.trim(),
				scopes: chosen,
				expires_in_days: days
			});
			copied = false;
			name = '';
			await refresh();
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) errors = e.fields;
			else error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			creating = false;
		}
	}
	async function copy(v: string) {
		try {
			await navigator.clipboard.writeText(v);
			copied = true;
		} catch {
			copied = false;
		}
	}

	let target = $state<ApiToken | null>(null);
	let confirmOpen = $state(false);
	async function revoke() {
		if (!target) return;
		error = '';
		try {
			await api('DELETE', `/tokens/${target.id}`);
			if (made?.id === target.id) made = null;
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		}
		await refresh();
	}
</script>

<svelte:head><title>API tokens · Linnet</title></svelte:head>

<div class="page">
	<PageHeader
		title="API tokens"
		description="Tokens let scripts and other tools use Linnet's API as you. A token can only do what its scopes allow and what you can do yourself, and stops working if your account is deactivated."
	/>

	{#if made?.token}
		<section class="card padded secret" aria-labelledby="secret-title">
			<h2 id="secret-title">Your new token</h2>
			<p class="help">
				Copy it now: it won't be shown again. Send it as <code>Authorization: Bearer …</code>.
			</p>
			<div class="secret-row">
				<code data-testid="new-token">{made.token}</code>
				<Button onclick={() => copy(made!.token!)}>{copied ? 'Copied' : 'Copy'}</Button>
				<Button onclick={() => (made = null)}>Done</Button>
			</div>
		</section>
	{/if}

	{#if error}<Alert>{error}</Alert>{/if}

	<form class="card padded" onsubmit={create} aria-labelledby="new-title">
		<h2 id="new-title">New token</h2>
		<TextField
			label="Name"
			bind:value={name}
			error={errors.name}
			placeholder="Backup report script"
			required
			maxlength={100}
		/>
		<fieldset>
			<legend>Scopes</legend>
			{#each scopes as s (s)}
				<label class="check">
					<input type="checkbox" value={s} bind:group={chosen} />
					<span>
						<strong>{scopeInfo[s]?.label ?? s}</strong> <code>{s}</code><br /><span class="help">
							{scopeInfo[s]?.help}
						</span>
					</span>
				</label>
			{/each}
			{#if errors.scopes}<span class="field-error">{errors.scopes}</span>{/if}
		</fieldset>
		<label class="field-label">
			Expires after
			<select bind:value={days}>
				{#each expiryChoices as c (c.days)}<option value={c.days}>{c.label}</option>{/each}
			</select>
			{#if errors.expires_in_days}<span class="field-error">{errors.expires_in_days}</span>{/if}
		</label>
		<div class="form-actions">
			<Button type="submit" variant="primary" loading={creating} disabled={!chosen.length}>
				Create token
			</Button>
		</div>
	</form>

	<section class="card list" aria-labelledby="list-title">
		<h2 id="list-title" class="list-title">Your tokens</h2>
		<TokenList
			tokens={data.tokens}
			onrevoke={(t) => {
				target = t;
				confirmOpen = true;
			}}
		/>
	</section>
</div>

<ConfirmDialog
	bind:open={confirmOpen}
	title="Revoke {target?.name ?? 'token'}?"
	description="Anything using it stops working straight away. This can't be undone."
	confirmLabel="Revoke"
	danger
	onconfirm={revoke}
/>

<style>
	.page {
		max-width: 760px;
		margin: 0 auto;
		padding: 24px 16px;
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	fieldset {
		margin: 0;
		padding: 0;
		border: 0;
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	legend {
		font-weight: 600;
		margin-bottom: 6px;
	}
	.check {
		display: inline-flex;
		align-items: flex-start;
		gap: 8px;
	}
	.check input {
		margin-top: 4px;
	}
	code {
		font-family: var(--mono);
		font-size: 12px;
	}
	.secret {
		border-color: var(--accent);
	}
	.secret-row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 8px;
	}
	.secret-row code {
		flex: 1;
		min-width: 0;
		overflow-wrap: anywhere;
		padding: 8px 10px;
		border-radius: var(--radius);
		background: var(--raised);
		font-size: 13px;
		user-select: all;
	}
	.list {
		overflow: hidden;
	}
	.list-title {
		padding: 16px 16px 8px;
		margin: 0;
	}
</style>
