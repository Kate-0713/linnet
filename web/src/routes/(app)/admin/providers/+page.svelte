<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto, invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import {
		emptyLDAP,
		emptyOIDC,
		providerPresets,
		type LDAPConfig,
		type OIDCConfig,
		type Provider,
		type ProviderTest
	} from '#lib/admin.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import Switch from '#lib/ui/Switch.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const editing = $derived(data.selected);
	const kind = $derived(editing?.kind ?? data.preset?.kind ?? null);
	const presetLabel = $derived(
		data.preset
			? data.preset.preset
				? data.preset.label
				: 'OpenID Connect'
			: editing?.kind === 'ldap'
				? 'LDAP'
				: 'OIDC'
	);

	// Form state, reset when another provider (or a new one) is shown.
	let name = $state('');
	let enabled = $state(true);
	let linkByUsername = $state(false);
	let ldap = $state<LDAPConfig>(emptyLDAP());
	let oidc = $state<OIDCConfig>(emptyOIDC());
	let scopes = $state('');
	let secret = $state('');
	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let notice = $state('');
	let saving = $state(false);
	let test = $state<ProviderTest | null>(null);
	let testUser = $state('');
	let testing = $state(false);

	let shownKey = '';
	$effect(() => {
		const key = editing
			? `p:${editing.id}:${editing.position}:${JSON.stringify(editing)}`
			: `n:${data.preset?.preset}`;
		const sameProvider = editing && shownKey.startsWith(`p:${editing.id}:`);
		if (key === shownKey) return;
		shownKey = key;
		if (editing) {
			name = editing.name;
			enabled = editing.enabled;
			linkByUsername = editing.link_by_username;
			if (editing.kind === 'ldap') ldap = { ...emptyLDAP(), ...(editing.config as LDAPConfig) };
			else {
				oidc = { ...emptyOIDC(), ...(editing.config as OIDCConfig) };
				scopes = oidc.scopes.join(' ');
			}
		} else {
			name = data.preset?.name ?? '';
			enabled = true;
			linkByUsername = false;
			ldap = emptyLDAP();
			oidc = emptyOIDC();
			scopes = '';
		}
		secret = '';
		errors = {};
		if (!sameProvider) {
			error = '';
			notice = '';
			test = null;
			testUser = '';
		}
	});

	function body(): Record<string, unknown> {
		const b: Record<string, unknown> = { name: name.trim(), enabled, link_by_username: linkByUsername };
		if (kind === 'ldap') {
			b.config = { ...ldap };
			if (secret) b.bind_password = secret;
		} else {
			b.config = { ...oidc, scopes: scopes.split(/[\s,]+/).filter(Boolean) };
			if (secret) b.client_secret = secret;
		}
		return b;
	}

	function fail(e: unknown) {
		if (e instanceof ApiError && Object.keys(e.fields).length) {
			errors = e.fields;
			error = 'Some settings need fixing; see below.';
		} else error = e instanceof ApiError ? e.detail || e.message : String(e);
	}

	async function save(e: SubmitEvent) {
		e.preventDefault();
		saving = true;
		errors = {};
		error = '';
		notice = '';
		try {
			if (editing) {
				await api('PATCH', `/auth-providers/${editing.id}`, body());
				await invalidate('linnet:providers');
				notice = 'Saved.';
			} else if (data.preset) {
				const last = data.providers.at(-1)?.position ?? 0;
				const created = await api<Provider>('POST', '/auth-providers', {
					...body(),
					kind: data.preset.kind,
					preset: data.preset.preset || undefined,
					position: last + 10
				});
				await goto(`?p=${created.id}`, { reset: false, replace: true });
				await invalidate('linnet:providers');
				notice = 'Created. Test it below before people rely on it.';
			}
		} catch (e) {
			fail(e);
		} finally {
			saving = false;
		}
	}

	async function runTest(e: Event) {
		e.preventDefault();
		if (!editing) return;
		testing = true;
		test = null;
		try {
			test = await api<ProviderTest>('POST', `/auth-providers/${editing.id}/test`, {
				username: testUser.trim()
			});
		} catch (e) {
			test = { ok: false, found: false, error: e instanceof ApiError ? e.detail || e.message : String(e) };
		} finally {
			testing = false;
		}
	}

	// Order: positions may tie (all 0 at first), so renumber everything and
	// save only what changed.
	let moving = $state(false);
	async function move(p: Provider, by: -1 | 1) {
		const list = data.providers.slice();
		const i = list.findIndex((x) => x.id === p.id);
		const j = i + by;
		if (j < 0 || j >= list.length) return;
		[list[i], list[j]] = [list[j], list[i]];
		moving = true;
		error = '';
		try {
			for (const [n, x] of list.entries()) {
				const want = (n + 1) * 10;
				if (x.position !== want) await api('PATCH', `/auth-providers/${x.id}`, { position: want });
			}
		} catch (e) {
			fail(e);
		} finally {
			moving = false;
			await invalidate('linnet:providers');
		}
	}

	let deleteOpen = $state(false);
	async function remove() {
		if (!editing) return;
		await api('DELETE', `/auth-providers/${editing.id}`);
		await goto('?', { reset: false, replace: true });
		await invalidate('linnet:providers');
	}

	let copied = $state(false);
	async function copyRedirect() {
		if (!editing?.redirect_uri) return;
		try {
			await navigator.clipboard.writeText(editing.redirect_uri);
			copied = true;
		} catch {
			/* select-and-copy by hand still works */
		}
	}

	const err = (k: string) => errors[k] ?? '';
	const secretHint = $derived(
		editing?.has_secret
			? 'Saved. Leave blank to keep it.'
			: kind === 'ldap'
				? 'Only with a service account.'
				: ''
	);
</script>

<svelte:head><title>Sign-in providers · Administration · Linnet</title></svelte:head>

<PageHeader
	title="Sign-in providers"
	description="Directories and identity providers people can sign in with. Enabled OIDC providers get a button on the sign-in page, in this order; LDAP users use the username and password form."
/>

<div class="layout">
	<div class="side">
		{#if data.providers.length}
			<ol class="providers" aria-label="Providers, in sign-in page order">
				{#each data.providers as p, i (p.id)}
					<li class:current={p.id === editing?.id}>
						<a
							href="?p={p.id}"
							data-sveltekit-replacestate
							aria-current={p.id === editing?.id ? 'true' : undefined}
						>
							<span class="pname">{p.name}</span>
							<span class="meta">
								{p.kind === 'ldap' ? 'LDAP' : 'OIDC'} · {p.identity_count === 1
									? '1 user'
									: `${p.identity_count} users`}
							</span>
						</a>
						<span class="pill" class:ok={p.enabled}>{p.enabled ? 'Enabled' : 'Disabled'}</span>
						<span class="order">
							<button
								type="button"
								class="small-btn"
								aria-label="Move {p.name} up"
								disabled={i === 0 || moving}
								onclick={() => move(p, -1)}
							>
								↑
							</button>
							<button
								type="button"
								class="small-btn"
								aria-label="Move {p.name} down"
								disabled={i === data.providers.length - 1 || moving}
								onclick={() => move(p, 1)}
							>
								↓
							</button>
						</span>
					</li>
				{/each}
			</ol>
		{:else}
			<p class="help">No providers yet. Everyone signs in with a Linnet password.</p>
		{/if}
		<div class="card add">
			<h2 class="section-title">Add a provider</h2>
			<div class="presets">
				{#each providerPresets as p (p.label)}
					<a
						class="small-btn"
						href="?new={p.preset}"
						data-sveltekit-replacestate
						aria-current={data.preset === p ? 'true' : undefined}
					>
						{p.label}
					</a>
				{/each}
			</div>
		</div>
	</div>

	{#if kind}
		<div class="editor-col">
			<form class="card padded editor" onsubmit={save} novalidate>
				<div class="title">
					<h2 class="section-title">
						{editing ? editing.name : `New ${presetLabel} provider`}
						<span class="muted">· {kind === 'ldap' ? 'LDAP' : 'OIDC'}</span>
					</h2>
					<Switch label="Enabled" bind:checked={enabled} />
				</div>
				{#if error}<Alert>{error}</Alert>{/if}
				{#if notice}<Alert tone="success">{notice}</Alert>{/if}
				{#if data.preset && kind === 'ldap'}
					<Alert tone="info">
						Leave the user and group settings empty to use the {presetLabel} defaults.
					</Alert>
				{/if}

				<div class="field-grid">
					<TextField
						label="Name"
						bind:value={name}
						error={err('name')}
						hint={kind === 'oidc' ? 'On the sign-in button: "Sign in with …"' : 'Shown to admins only.'}
						required
					/>
				</div>

				{#if kind === 'ldap'}
					<fieldset>
						<legend>Connection</legend>
						<TextField
							label="Server URL"
							class="mono"
							bind:value={ldap.url}
							error={err('config.url')}
							placeholder="ldaps://dc1.example.org:636"
							hint="Use ldaps://, or ldap:// with StartTLS."
						/>
						<label class="check-row">
							<input type="checkbox" bind:checked={ldap.start_tls} />
							<span>Use StartTLS<span class="help">Only for ldap:// URLs.</span></span>
						</label>
						{#if err('config.start_tls')}<p class="field-error">{err('config.start_tls')}</p>{/if}
						<label class="check-row">
							<input type="checkbox" bind:checked={ldap.allow_plaintext} />
							<span>
								Allow unencrypted connections<span class="help">
									Sends passwords in the clear. Only for a directory on the same machine.
								</span>
							</span>
						</label>
						<label class="field-label">
							CA certificate
							<textarea
								rows="4"
								class="mono"
								bind:value={ldap.ca_cert}
								placeholder="-----BEGIN CERTIFICATE-----"
								aria-invalid={err('config.ca_cert') ? 'true' : undefined}></textarea>
							{#if err('config.ca_cert')}<span class="field-error">{err('config.ca_cert')}</span>{:else}<span
									class="help"
								>
									Only if the server's certificate isn't from a public CA. Certificates are always checked.
								</span>{/if}
						</label>
						<div class="field-grid">
							<TextField
								label="Service account DN"
								class="mono"
								bind:value={ldap.bind_dn}
								error={err('config.bind_dn')}
								placeholder="CN=svc-linnet,OU=Service,DC=example,DC=org"
							/>
							<TextField
								label="Service account password"
								type="password"
								autocomplete="new-password"
								bind:value={secret}
								error={err('bind_password')}
								hint={secretHint}
							/>
						</div>
					</fieldset>
					<fieldset>
						<legend>Users</legend>
						<TextField
							label="Search base"
							class="mono"
							bind:value={ldap.user_base_dn}
							error={err('config.user_base_dn')}
							placeholder="OU=Staff,DC=example,DC=org"
						/>
						<TextField
							label="Filter"
							class="mono"
							bind:value={ldap.user_filter}
							error={err('config.user_filter')}
							hint={'{username} is replaced with what the person typed, escaped.'}
						/>
						<div class="field-grid">
							<TextField
								label="Username attribute"
								class="mono"
								bind:value={ldap.username_attr}
								error={err('config.username_attr')}
							/>
							<TextField
								label="Display name attribute"
								class="mono"
								bind:value={ldap.display_name_attr}
								error={err('config.display_name_attr')}
							/>
							<TextField
								label="Email attribute"
								class="mono"
								bind:value={ldap.email_attr}
								error={err('config.email_attr')}
							/>
							<TextField
								label="Unique ID attribute"
								class="mono"
								bind:value={ldap.id_attr}
								error={err('config.id_attr')}
								hint="Never changes, so renames don't make a second account."
							/>
						</div>
					</fieldset>
					<fieldset>
						<legend>Groups</legend>
						<p class="help">
							Read at every sign-in for department group mappings. With no search base, groups come from the
							person's memberOf attribute.
						</p>
						<div class="field-grid">
							<TextField
								label="Search base"
								class="mono"
								bind:value={ldap.group_base_dn}
								error={err('config.group_base_dn')}
							/>
							<TextField
								label="Filter"
								class="mono"
								bind:value={ldap.group_filter}
								error={err('config.group_filter')}
								hint={'{dn} is the person’s DN.'}
							/>
						</div>
					</fieldset>
				{:else}
					<fieldset>
						<legend>Connection</legend>
						<TextField
							label="Issuer URL"
							class="mono"
							bind:value={oidc.issuer}
							error={err('config.issuer')}
							placeholder={data.preset?.preset === 'entra'
								? 'https://login.microsoftonline.com/<tenant-id>/v2.0'
								: 'https://'}
						/>
						<div class="field-grid">
							<TextField
								label="Client ID"
								class="mono"
								bind:value={oidc.client_id}
								error={err('config.client_id')}
							/>
							<TextField
								label="Client secret"
								type="password"
								autocomplete="new-password"
								bind:value={secret}
								error={err('client_secret')}
								hint={secretHint}
							/>
						</div>
						{#if editing?.redirect_uri}
							<div class="field-label">
								Redirect URI
								<div class="copy-row">
									<input
										class="input mono"
										readonly
										aria-label="Redirect URI"
										value={editing.redirect_uri}
										onfocus={(e) => e.currentTarget.select()}
									/>
									<button type="button" class="btn-plain" onclick={copyRedirect}>
										{copied ? 'Copied' : 'Copy'}
									</button>
								</div>
								<span class="help">Register this with the provider.</span>
							</div>
						{:else}
							<p class="help">The redirect URI to register with the provider is shown once this is saved.</p>
						{/if}
					</fieldset>
					<fieldset>
						<legend>Claims</legend>
						{#if data.preset?.preset}
							<p class="help">Leave these empty to use the {presetLabel} defaults.</p>
						{/if}
						<div class="field-grid">
							<TextField
								label="Scopes"
								class="mono"
								bind:value={scopes}
								error={err('config.scopes')}
								hint="Space-separated. openid is always included."
							/>
							<TextField
								label="Username claim"
								class="mono"
								bind:value={oidc.username_claim}
								error={err('config.username_claim')}
							/>
							<TextField
								label="Display name claim"
								class="mono"
								bind:value={oidc.display_name_claim}
								error={err('config.display_name_claim')}
							/>
							<TextField
								label="Email claim"
								class="mono"
								bind:value={oidc.email_claim}
								error={err('config.email_claim')}
							/>
							<TextField
								label="Groups claim"
								class="mono"
								bind:value={oidc.groups_claim}
								error={err('config.groups_claim')}
								hint="Dots reach nested claims, as in realm_access.roles."
							/>
						</div>
						<label class="check-row">
							<input type="checkbox" bind:checked={oidc.strip_domain} />
							<span>
								Remove the domain from usernames<span class="help">kate@example.org becomes kate.</span>
							</span>
						</label>
					</fieldset>
				{/if}

				<fieldset>
					<legend>Existing accounts</legend>
					<label class="check-row">
						<input type="checkbox" bind:checked={linkByUsername} />
						<span>
							Link local accounts with the same username
							<span class="help">
								Someone with a Linnet password who signs in here is linked to their account, and the password
								is removed. Turn this off once everyone has moved over.
							</span>
						</span>
					</label>
				</fieldset>

				<div class="form-actions">
					<span class="grow help">
						{#if editing && editing.identity_count > 0}
							Can't be deleted while people sign in with it. Disable it instead.
						{/if}
					</span>
					{#if editing}
						<Button
							variant="danger"
							disabled={editing.identity_count > 0}
							onclick={() => (deleteOpen = true)}
						>
							Delete
						</Button>
					{:else}
						<a class="btn-plain cancel" href="?" data-sveltekit-replacestate>Cancel</a>
					{/if}
					<Button type="submit" variant="primary" loading={saving}>
						{editing ? 'Save changes' : 'Create provider'}
					</Button>
				</div>
			</form>

			{#if editing}
				<form class="card padded test" onsubmit={runTest}>
					<h2 class="section-title">Test</h2>
					<p class="help">
						{editing.kind === 'ldap'
							? 'Connects with the saved settings and, given a username, looks the person up the way sign-in would. No password is needed or sent.'
							: "Fetches the provider's discovery document with the saved settings."}
					</p>
					<div class="test-row">
						{#if editing.kind === 'ldap'}
							<TextField label="Username (optional)" bind:value={testUser} autocomplete="off" />
						{/if}
						<Button type="submit" loading={testing}>Test connection</Button>
					</div>
					{#if test}
						<div class="result" class:bad={!test.ok} role="status">
							{#if !test.ok}
								<strong>Failed.</strong> {test.error}
							{:else if test.user}
								<strong>Connected.</strong>
								{test.user.username} is {test.user.display_name}{test.user.email
									? ` (${test.user.email})`
									: ''}.
								{test.user.groups.length ? `Groups: ${test.user.groups.join(', ')}.` : 'No groups.'}
								<span class="mono dn">{test.user.dn}</span>
							{:else if testUser.trim() && !test.found}
								<strong>Connected,</strong> but nobody called {testUser.trim()} was found.
							{:else}
								<strong>Connected.</strong>
							{/if}
						</div>
					{/if}
				</form>
			{/if}
		</div>
	{/if}
</div>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete {editing?.name}?"
	description="Its group mappings in every department are deleted too. This can't be undone."
	confirmLabel="Delete provider"
	danger
	onconfirm={remove}
/>

<style>
	.layout {
		display: flex;
		gap: 20px;
		flex-wrap: wrap;
		align-items: flex-start;
	}
	.side {
		flex: 1 1 280px;
		max-width: 360px;
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	.providers {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	.providers li {
		display: flex;
		align-items: center;
		gap: 10px;
		padding: 10px 12px;
		border: 1px solid var(--border);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}
	.providers li.current {
		border-color: var(--accent);
		background: var(--accent-soft);
	}
	.providers a {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 2px;
		color: var(--text);
		text-decoration: none;
	}
	.pname {
		font-weight: 600;
		overflow-wrap: anywhere;
	}
	.meta {
		font-size: 13px;
		color: var(--muted);
	}
	.order {
		display: flex;
		gap: 4px;
	}
	.order .small-btn {
		width: 30px;
		padding: 0;
	}
	.add {
		padding: 14px;
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	.presets {
		display: flex;
		gap: 6px;
		flex-wrap: wrap;
	}
	.presets a {
		display: inline-flex;
		align-items: center;
		text-decoration: none;
	}
	.presets a[aria-current='true'] {
		border-color: var(--accent);
		color: var(--accent-strong);
	}
	.editor-col {
		flex: 999 1 520px;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 20px;
	}
	.title {
		display: flex;
		justify-content: space-between;
		align-items: center;
		gap: 12px;
		flex-wrap: wrap;
	}
	fieldset {
		border: 0;
		border-top: 1px solid var(--border);
		margin: 0;
		padding: 16px 0 0;
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	legend {
		font-size: 15px;
		font-weight: 600;
		padding: 0 0 6px;
		float: left;
		width: 100%;
	}
	:global(.editor input.mono) {
		font-family: var(--mono);
		font-size: 13px;
	}
	.copy-row {
		display: flex;
		gap: 8px;
	}
	.copy-row input {
		flex: 1;
	}
	.cancel {
		display: inline-flex;
		align-items: center;
		text-decoration: none;
	}
	.test-row {
		display: flex;
		gap: 8px;
		align-items: flex-end;
		flex-wrap: wrap;
	}
	.result {
		padding: 12px 14px;
		border-radius: var(--radius);
		background: var(--success-soft);
		line-height: 1.5;
	}
	.result strong {
		color: var(--success);
	}
	.result.bad {
		background: var(--danger-soft);
	}
	.result.bad strong {
		color: var(--danger);
	}
	.dn {
		display: block;
		margin-top: 4px;
		color: var(--muted);
		overflow-wrap: anywhere;
	}
</style>
