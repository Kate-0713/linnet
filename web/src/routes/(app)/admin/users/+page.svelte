<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import TokenList from '#lib/admin/TokenList.svelte';
	import type { ApiToken } from '#lib/tokens.ts';
	import { Dialog, DropdownMenu } from 'bits-ui';
	import { goto, invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import { signInLabel, statusLabels, type AdminUser, type OneTimeLink } from '#lib/admin.ts';
	import { initials, session } from '#lib/session.svelte.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import LinkCallout from '#lib/admin/LinkCallout.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import { _PAGE_SIZE } from './+page.ts';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const me = $derived(session.current?.user.id);

	// Extra pages from "Load more"; reset whenever the first page reloads.
	let more = $state<AdminUser[]>([]);
	let next = $state<string | null>(null);
	$effect(() => {
		more = [];
		next = data.next;
	});
	const users = $derived([...data.users, ...more]);
	let loadingMore = $state(false);

	async function loadMore() {
		if (!next) return;
		loadingMore = true;
		try {
			const params = new URLSearchParams({ limit: String(_PAGE_SIZE), cursor: next });
			if (data.q) params.set('q', data.q);
			const page = await api<{ items: AdminUser[]; next_cursor?: string }>('GET', `/users?${params}`);
			more = [...more, ...page.items];
			next = page.next_cursor ?? null;
		} catch (e) {
			fail(e);
		} finally {
			loadingMore = false;
		}
	}

	let search = $state('');
	$effect(() => {
		search = data.q;
	});
	function submitSearch(e: SubmitEvent) {
		e.preventDefault();
		const q = search.trim();
		goto(q ? `?q=${encodeURIComponent(q)}` : '?', { reset: false, replace: true });
	}

	let error = $state('');
	function fail(e: unknown) {
		error = e instanceof ApiError ? e.detail || e.message : String(e);
	}
	async function refresh() {
		await invalidate('linnet:users');
	}

	// A one-time link, shown until dismissed.
	let link = $state<{ link: OneTimeLink; name: string } | null>(null);

	// Invite.
	let inviteOpen = $state(false);
	let invite = $state({ username: '', display_name: '', email: '' });
	let inviteErrors = $state<Record<string, string>>({});
	let inviteError = $state('');
	let inviting = $state(false);
	function openInvite() {
		invite = { username: '', display_name: '', email: '' };
		inviteErrors = {};
		inviteError = '';
		inviteOpen = true;
	}
	async function sendInvite(e: SubmitEvent) {
		e.preventDefault();
		inviting = true;
		inviteErrors = {};
		inviteError = '';
		try {
			const res = await api<{ user: AdminUser; link: OneTimeLink }>('POST', '/users', {
				username: invite.username.trim(),
				display_name: invite.display_name.trim(),
				email: invite.email.trim()
			});
			link = { link: res.link, name: res.user.display_name };
			inviteOpen = false;
			error = '';
			await refresh();
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) inviteErrors = e.fields;
			else inviteError = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			inviting = false;
		}
	}

	async function newLink(u: AdminUser, kind: 'invite' | 'password-reset') {
		error = '';
		try {
			const res = await api<{ link: OneTimeLink }>('POST', `/users/${u.id}/${kind}`);
			link = { link: res.link, name: u.display_name };
		} catch (e) {
			fail(e);
		}
	}

	async function activate(u: AdminUser) {
		error = '';
		try {
			await api('POST', `/users/${u.id}/activate`);
			await refresh();
		} catch (e) {
			fail(e);
		}
	}

	// Confirmations (reset two-factor, deactivate).
	let confirm = $state<{
		title: string;
		description: string;
		label: string;
		danger: boolean;
		run: () => Promise<void>;
	} | null>(null);
	let confirmOpen = $state(false);
	function ask(c: NonNullable<typeof confirm>) {
		confirm = c;
		confirmOpen = true;
	}
	const resetMFA = (u: AdminUser) =>
		ask({
			title: `Reset two-factor for ${u.display_name}?`,
			description:
				'Their authenticator app and recovery codes stop working. If a role requires two-factor, they set it up again at their next sign-in.',
			label: 'Reset two-factor',
			danger: true,
			run: async () => {
				await api('POST', `/users/${u.id}/mfa-reset`);
				await refresh();
			}
		});
	const deactivate = (u: AdminUser) =>
		ask({
			title: `Deactivate ${u.display_name}?`,
			description:
				"They're signed out everywhere and can't sign in. Their tickets and history stay. You can activate them again later.",
			label: 'Deactivate',
			danger: true,
			run: async () => {
				await api('POST', `/users/${u.id}/deactivate`);
				await refresh();
			}
		});

	// API tokens: see and revoke anyone's.
	let tokensFor = $state<AdminUser | null>(null);
	let tokensOpen = $state(false);
	let userTokens = $state<ApiToken[]>([]);
	let tokensError = $state('');
	async function loadTokens(u: AdminUser) {
		tokensError = '';
		try {
			userTokens = (await api<{ items: ApiToken[] }>('GET', `/users/${u.id}/tokens`)).items;
		} catch (e) {
			tokensError = e instanceof ApiError ? e.detail || e.message : String(e);
		}
	}
	async function showTokens(u: AdminUser) {
		tokensFor = u;
		userTokens = [];
		tokensOpen = true;
		await loadTokens(u);
	}
	async function revokeToken(t: ApiToken) {
		if (!tokensFor) return;
		try {
			await api('DELETE', `/users/${tokensFor.id}/tokens/${t.id}`);
		} catch (e) {
			tokensError = e instanceof ApiError ? e.detail || e.message : String(e);
		}
		await loadTokens(tokensFor);
	}

	// Global roles.
	let rolesFor = $state<AdminUser | null>(null);
	let rolesOpen = $state(false);
	let chosen = $state<string[]>([]);
	let rolesError = $state('');
	let savingRoles = $state(false);
	function editRoles(u: AdminUser) {
		rolesFor = u;
		chosen = u.global_roles.map((r) => r.id);
		rolesError = '';
		rolesOpen = true;
	}
	async function saveRoles(e: SubmitEvent) {
		e.preventDefault();
		if (!rolesFor) return;
		const u = rolesFor;
		const had = new Set(u.global_roles.map((r) => r.id));
		const want = new Set(chosen);
		savingRoles = true;
		rolesError = '';
		try {
			for (const id of want) if (!had.has(id)) await api('PUT', `/users/${u.id}/global-roles/${id}`);
			for (const id of had) if (!want.has(id)) await api('DELETE', `/users/${u.id}/global-roles/${id}`);
			rolesOpen = false;
		} catch (e) {
			rolesError = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			savingRoles = false;
			await refresh();
		}
	}
</script>

<svelte:head><title>Users · Administration · Linnet</title></svelte:head>

<PageHeader
	title="Users"
	description="Everyone who can sign in. Directory users appear here after their first sign-in, which only works when one of their groups is mapped to a department."
>
	{#snippet actions()}
		<Button variant="primary" onclick={openInvite}>Invite user</Button>
	{/snippet}
</PageHeader>

{#if link}
	<LinkCallout link={link.link} name={link.name} ondismiss={() => (link = null)} />
{/if}
{#if error}<Alert>{error}</Alert>{/if}

<form role="search" class="search" onsubmit={submitSearch}>
	<label for="user-search" class="visually-hidden">Search users</label>
	<input
		id="user-search"
		class="input"
		type="search"
		placeholder="Search by name, username or email"
		bind:value={search}
	/>
	<button type="submit" class="btn-plain">Search</button>
</form>

<div class="table-wrap">
	<table class="data-table">
		<thead>
			<tr>
				<th>User</th>
				<th>Signs in with</th>
				<th>Global roles</th>
				<th>Two-factor</th>
				<th>Status</th>
				<th><span class="visually-hidden">Actions</span></th>
			</tr>
		</thead>
		<tbody>
			{#each users as u (u.id)}
				<tr>
					<td>
						<span class="person">
							<span class="avatar" aria-hidden="true">{initials(u.display_name)}</span>
							<span class="who">
								<span class="name">{u.display_name}</span>
								<span class="muted small">{u.username}{u.email ? ` · ${u.email}` : ''}</span>
							</span>
						</span>
					</td>
					<td>{signInLabel(u)}</td>
					<td>
						{#if u.global_roles.length}{u.global_roles.map((r) => r.name).join(', ')}{:else}<span
								class="muted"
							>
								None
							</span>{/if}
					</td>
					<td>
						{#if u.mfa_enabled}On{:else if u.source === 'external'}<span class="muted">
								Linnet two-factor off
							</span>{:else if u.status === 'invited'}<span class="muted">Not set up</span>{:else}<span
								class="muted"
							>
								Off
							</span>{/if}
					</td>
					<td>
						<span class="pill" class:ok={u.status === 'active'} class:warn={u.status === 'invited'}>
							{statusLabels[u.status]}
						</span>
					</td>
					<td class="actions">
						<DropdownMenu.Root>
							<DropdownMenu.Trigger class="small-btn" aria-label="Actions for {u.display_name}">
								Actions
							</DropdownMenu.Trigger>
							<DropdownMenu.Portal>
								<DropdownMenu.Content class="menu" align="end" sideOffset={4}>
									{#if u.source === 'external'}
										<div class="menu-note">Password managed by {signInLabel(u)}</div>
									{/if}
									{#if u.status === 'invited'}
										<DropdownMenu.Item class="menu-item" onSelect={() => newLink(u, 'invite')}>
											New invite link
										</DropdownMenu.Item>
									{:else if u.source === 'local' && u.status === 'active'}
										<DropdownMenu.Item class="menu-item" onSelect={() => newLink(u, 'password-reset')}>
											Password reset link
										</DropdownMenu.Item>
									{/if}
									{#if u.mfa_enabled}
										<DropdownMenu.Item class="menu-item" onSelect={() => resetMFA(u)}>
											Reset two-factor
										</DropdownMenu.Item>
									{/if}
									<DropdownMenu.Item class="menu-item" onSelect={() => editRoles(u)}>
										Global roles…
									</DropdownMenu.Item>
									<DropdownMenu.Item class="menu-item" onSelect={() => showTokens(u)}>
										API tokens…
									</DropdownMenu.Item>
									{#if u.id !== me}
										<DropdownMenu.Separator class="menu-separator" />
										{#if u.status === 'deactivated'}
											<DropdownMenu.Item class="menu-item" onSelect={() => activate(u)}>
												Activate
											</DropdownMenu.Item>
										{:else}
											<DropdownMenu.Item class="menu-item danger" onSelect={() => deactivate(u)}>
												Deactivate
											</DropdownMenu.Item>
										{/if}
									{/if}
								</DropdownMenu.Content>
							</DropdownMenu.Portal>
						</DropdownMenu.Root>
					</td>
				</tr>
			{:else}
				<tr><td colspan="6" class="muted">{data.q ? 'Nobody matches that search.' : 'No users yet.'}</td></tr>
			{/each}
		</tbody>
	</table>
</div>
{#if next}
	<div class="more"><Button onclick={loadMore} loading={loadingMore}>Load more</Button></div>
{/if}
<p class="help">Department roles are set on each department's Members page. Global roles apply everywhere.</p>

<Dialog.Root bind:open={inviteOpen}>
	<Dialog.Portal>
		<Dialog.Overlay class="overlay" />
		<Dialog.Content class="dialog">
			<Dialog.Title class="dialog-title">Invite user</Dialog.Title>
			<Dialog.Description class="dialog-desc">
				For people without a directory account. You'll get a link to send them; they choose their own
				password.
			</Dialog.Description>
			<form class="dialog-form" onsubmit={sendInvite}>
				{#if inviteError}<Alert>{inviteError}</Alert>{/if}
				<TextField
					label="Username"
					bind:value={invite.username}
					error={inviteErrors.username}
					required
					autocomplete="off"
				/>
				<TextField
					label="Display name"
					bind:value={invite.display_name}
					error={inviteErrors.display_name}
					required
				/>
				<TextField
					label="Email (optional)"
					type="email"
					bind:value={invite.email}
					error={inviteErrors.email}
				/>
				<div class="dialog-actions">
					<Dialog.Close type="button" class="btn-plain">Cancel</Dialog.Close>
					<Button type="submit" variant="primary" loading={inviting}>Invite</Button>
				</div>
			</form>
		</Dialog.Content>
	</Dialog.Portal>
</Dialog.Root>

<Dialog.Root bind:open={rolesOpen}>
	<Dialog.Portal>
		<Dialog.Overlay class="overlay" />
		<Dialog.Content class="dialog">
			<Dialog.Title class="dialog-title">Global roles for {rolesFor?.display_name}</Dialog.Title>
			<Dialog.Description class="dialog-desc">
				Global roles apply in every department and to administration.
			</Dialog.Description>
			<form class="dialog-form" onsubmit={saveRoles}>
				{#if rolesError}<Alert>{rolesError}</Alert>{/if}
				<fieldset class="roles">
					<legend class="visually-hidden">Global roles</legend>
					{#each data.globalRoles as r (r.id)}
						<label class="check-row">
							<input type="checkbox" value={r.id} bind:group={chosen} />
							<span>
								{r.name}{#if r.require_mfa}<span class="help">Requires two-factor</span>{/if}
							</span>
						</label>
					{/each}
				</fieldset>
				<div class="dialog-actions">
					<Dialog.Close type="button" class="btn-plain">Cancel</Dialog.Close>
					<Button type="submit" variant="primary" loading={savingRoles}>Save</Button>
				</div>
			</form>
		</Dialog.Content>
	</Dialog.Portal>
</Dialog.Root>

<Dialog.Root bind:open={tokensOpen}>
	<Dialog.Portal>
		<Dialog.Overlay class="overlay" />
		<Dialog.Content class="dialog wide">
			<Dialog.Title class="dialog-title">API tokens of {tokensFor?.display_name}</Dialog.Title>
			<Dialog.Description class="dialog-desc">
				Revoking stops a token at once. Deactivating the user stops all of them.
			</Dialog.Description>
			{#if tokensError}<Alert>{tokensError}</Alert>{/if}
			<TokenList tokens={userTokens} onrevoke={revokeToken} />
			<div class="dialog-actions">
				<Dialog.Close type="button" class="btn-plain">Close</Dialog.Close>
			</div>
		</Dialog.Content>
	</Dialog.Portal>
</Dialog.Root>

{#if confirm}
	<ConfirmDialog
		bind:open={confirmOpen}
		title={confirm.title}
		description={confirm.description}
		confirmLabel={confirm.label}
		danger={confirm.danger}
		onconfirm={confirm.run}
	/>
{/if}

<style>
	.search {
		display: flex;
		gap: 8px;
	}
	.search input {
		flex: 1;
	}
	.person {
		display: flex;
		align-items: center;
		gap: 10px;
	}
	.avatar {
		width: 30px;
		height: 30px;
		flex: none;
		border-radius: 50%;
		background: var(--accent-soft);
		color: var(--accent-strong);
		display: grid;
		place-items: center;
		font-size: 12px;
		font-weight: 600;
	}
	.who {
		display: flex;
		flex-direction: column;
	}
	.name {
		font-weight: 500;
	}
	.small {
		font-size: 13px;
	}
	.more {
		display: flex;
		justify-content: center;
	}
	.roles {
		border: 0;
		margin: 0;
		padding: 0;
	}
	:global(.menu-note) {
		padding: 6px 10px 8px;
		font-size: 13px;
		color: var(--muted);
	}
	:global(.menu-item.danger) {
		color: var(--danger);
	}
</style>
