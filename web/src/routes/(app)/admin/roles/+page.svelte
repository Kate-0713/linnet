<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { Dialog } from 'bits-ui';
	import { goto, invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import {
		catalogue,
		explicitOnly,
		includedBy,
		permissionDescriptions,
		reviewChoices,
		type Role,
		type Scope
	} from '#lib/admin.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const cat = $derived(catalogue(data.permissions));
	const role = $derived(data.selected);
	const groups = $derived([
		{ title: 'Department roles', items: data.roles.filter((r) => r.scope === 'department') },
		{ title: 'Global roles', items: data.roles.filter((r) => r.scope === 'global') }
	]);

	// The editor works on the explicitly chosen permissions; the ones they
	// grant show ticked and greyed out.
	let name = $state('');
	let explicit = $state<string[]>([]);
	let requireMFA = $state(false);
	let shownId = '';
	$effect(() => {
		if (!role) return;
		name = role.name;
		explicit = explicitOnly(role.permissions, cat);
		requireMFA = role.require_mfa;
		if (role.id !== shownId) {
			// Another role: drop the last one's messages.
			shownId = role.id;
			errors = {};
			error = '';
			saved = false;
			picked = [];
		}
	});

	// New permissions on a custom role: nothing is ticked until the admin
	// ticks it.
	let picked = $state<string[]>([]);
	let reviewing = $state(false);
	const pickedGrants = $derived(includedBy(picked, cat));

	function pick(p: string, on: boolean) {
		picked = on ? [...picked, p] : picked.filter((x) => x !== p);
	}

	async function review() {
		if (!role) return;
		reviewing = true;
		error = '';
		try {
			await api('POST', `/roles/${role.id}/review`, reviewChoices(role.new_permissions, picked, cat));
			picked = [];
			await invalidate('linnet:roles');
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			reviewing = false;
		}
	}
	const granted = $derived(includedBy(explicit, cat));
	const order = Object.keys(permissionDescriptions);
	const shown = $derived(
		data.permissions
			.filter((p) => role?.scope === 'global' || p.scope === 'department')
			.map((p) => p.name)
			.sort((a, b) => (order.indexOf(a) + 1 || 99) - (order.indexOf(b) + 1 || 99) || a.localeCompare(b))
	);
	const dirty = $derived(
		!!role &&
			(name !== role.name ||
				requireMFA !== role.require_mfa ||
				explicit.slice().sort().join() !== explicitOnly(role.permissions, cat).join())
	);

	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let saving = $state(false);
	let saved = $state(false);

	function toggle(p: string, on: boolean) {
		explicit = on ? [...explicit, p] : explicit.filter((x) => x !== p);
		saved = false;
	}

	async function save(e: SubmitEvent) {
		e.preventDefault();
		if (!role) return;
		saving = true;
		errors = {};
		error = '';
		try {
			await api('PATCH', `/roles/${role.id}`, {
				name: name.trim(),
				permissions: explicit.slice().sort(),
				require_mfa: requireMFA
			});
			await invalidate('linnet:roles');
			saved = true;
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) errors = e.fields;
			else error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			saving = false;
		}
	}

	async function create(input: { name: string; scope: Scope; permissions: string[]; require_mfa: boolean }) {
		const r = await api<Role>('POST', '/roles', input);
		await goto(`?role=${r.id}`, { reset: false });
		await invalidate('linnet:roles');
	}

	// New role.
	let newOpen = $state(false);
	let newName = $state('');
	let newScope = $state<Scope>('department');
	let newErrors = $state<Record<string, string>>({});
	let creating = $state(false);
	async function submitNew(e: SubmitEvent) {
		e.preventDefault();
		creating = true;
		newErrors = {};
		try {
			await create({ name: newName.trim(), scope: newScope, permissions: [], require_mfa: false });
			newOpen = false;
		} catch (e) {
			newErrors =
				e instanceof ApiError && Object.keys(e.fields).length
					? e.fields
					: { name: e instanceof ApiError ? e.detail || e.message : String(e) };
		} finally {
			creating = false;
		}
	}

	async function duplicate() {
		if (!role) return;
		error = '';
		const taken = new Set(data.roles.map((r) => r.name.toLowerCase()));
		let copy = `${role.name} (copy)`;
		for (let n = 2; taken.has(copy.toLowerCase()); n++) copy = `${role.name} (copy ${n})`;
		try {
			await create({
				name: copy,
				scope: role.scope,
				permissions: explicitOnly(role.permissions, cat),
				require_mfa: role.require_mfa
			});
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		}
	}

	let deleteOpen = $state(false);
	async function remove() {
		if (!role) return;
		await api('DELETE', `/roles/${role.id}`);
		await goto('?', { reset: false });
		await invalidate('linnet:roles');
	}
</script>

<svelte:head><title>Roles · Administration · Linnet</title></svelte:head>

<PageHeader
	title="Roles"
	description="A role is a named set of permissions. You can edit the built-in roles too, except System admin. When Linnet adds a permission to a built-in role in an update, your edits to it are kept."
>
	{#snippet actions()}
		{#if role}<Button onclick={duplicate}>Duplicate</Button>{/if}
		<Button
			variant="primary"
			onclick={() => {
				newName = '';
				newScope = 'department';
				newErrors = {};
				newOpen = true;
			}}
		>
			New role
		</Button>
	{/snippet}
</PageHeader>

<div class="layout">
	<nav class="card list" aria-label="Roles">
		{#each groups as g (g.title)}
			<div class="group">
				<h2>{g.title}</h2>
				{#each g.items as r (r.id)}
					<a
						href="?role={r.id}"
						aria-current={r.id === role?.id ? 'true' : undefined}
						data-sveltekit-replacestate
					>
						<span class="name">{r.name}</span>
						<span class="meta">
							{r.built_in ? 'Built in' : 'Custom'}{r.locked ? ' · locked' : ''}{r.require_mfa
								? ' · two-factor required'
								: ''}{r.new_permissions.length ? ' · new permissions to review' : ''}
						</span>
					</a>
				{/each}
			</div>
		{/each}
	</nav>

	{#if role}
		<form class="card padded editor" onsubmit={save}>
			{#if error}<Alert>{error}</Alert>{/if}
			{#if role.locked}
				<Alert tone="info">
					System admin always has every permission, so there's always a way back in. Only who holds it can
					change.
				</Alert>
			{/if}
			{#if role.new_permissions.length}
				<fieldset class="review">
					<legend>New permissions</legend>
					<p class="help">
						Linnet has added these since this role was last reviewed. It doesn't have them unless you add
						them.
					</p>
					{#each role.new_permissions as p (p)}
						{@const by = pickedGrants.get(p)}
						<label class="check-row">
							<input
								type="checkbox"
								checked={picked.includes(p) || !!by}
								disabled={!!by}
								onchange={(e) => pick(p, e.currentTarget.checked)}
							/>
							<span>
								<span class="mono">{p}</span>
								<span class="help">{permissionDescriptions[p] ?? ''}{by ? ` · included by ${by}` : ''}</span>
							</span>
						</label>
					{/each}
					<div class="form-actions">
						<span class="grow help">{dirty ? 'Save your other changes first.' : ''}</span>
						<Button onclick={review} loading={reviewing} disabled={dirty}>
							{picked.length ? 'Add ticked, dismiss the rest' : 'Dismiss all'}
						</Button>
					</div>
				</fieldset>
			{/if}
			<TextField
				label="Name"
				bind:value={name}
				error={errors.name}
				disabled={role.locked}
				required
				maxlength={100}
			/>
			<p class="help">
				{role.scope === 'department'
					? "A department role is given to people in one department at a time, on that department's Members page."
					: 'A global role applies everywhere, including administration. Give it to people on the Users page.'}
				The scope can't be changed after a role is made.
			</p>
			<fieldset>
				<legend>Permissions</legend>
				<p class="help">Ticked and greyed out means another ticked permission already includes it.</p>
				{#if errors.permissions}<p class="field-error">{errors.permissions}</p>{/if}
				{#each shown as p (p)}
					{@const by = granted.get(p)}
					<label class="check-row">
						<input
							type="checkbox"
							checked={role.locked || explicit.includes(p) || !!by}
							disabled={role.locked || !!by}
							onchange={(e) => toggle(p, e.currentTarget.checked)}
						/>
						<span>
							<span class="mono">{p}</span>
							<span class="help">{permissionDescriptions[p] ?? ''}{by ? ` · included by ${by}` : ''}</span>
						</span>
					</label>
				{/each}
			</fieldset>
			<label class="check-row">
				<input type="checkbox" bind:checked={requireMFA} disabled={role.locked} />
				<span>
					Require two-factor
					<span class="help">
						People with this role must set up two-factor before they can do anything else. A sign-in through
						an identity provider counts if the provider did MFA.
					</span>
				</span>
			</label>
			{#if !role.locked}
				<div class="form-actions">
					<span class="grow help" role="status">{saved && !dirty ? 'Saved.' : ''}</span>
					{#if !role.built_in}
						<Button variant="danger" onclick={() => (deleteOpen = true)}>Delete role</Button>
					{/if}
					<Button type="submit" variant="primary" loading={saving} disabled={!dirty}>Save changes</Button>
				</div>
			{/if}
		</form>
	{/if}
</div>

<Dialog.Root bind:open={newOpen}>
	<Dialog.Portal>
		<Dialog.Overlay class="overlay" />
		<Dialog.Content class="dialog">
			<Dialog.Title class="dialog-title">New role</Dialog.Title>
			<Dialog.Description class="dialog-desc">
				It starts with no permissions; tick them next.
			</Dialog.Description>
			<form class="dialog-form" onsubmit={submitNew}>
				<TextField label="Name" bind:value={newName} error={newErrors.name} required maxlength={100} />
				<fieldset class="scope">
					<legend>Applies to</legend>
					<label class="check-row">
						<input type="radio" name="scope" value="department" bind:group={newScope} />
						<span>
							One department at a time<span class="help">
								Given on a department's Members page or by a group mapping
							</span>
						</span>
					</label>
					<label class="check-row">
						<input type="radio" name="scope" value="global" bind:group={newScope} />
						<span>Everywhere<span class="help">Given on the Users page</span></span>
					</label>
				</fieldset>
				<div class="dialog-actions">
					<Dialog.Close type="button" class="btn-plain">Cancel</Dialog.Close>
					<Button type="submit" variant="primary" loading={creating}>Create role</Button>
				</div>
			</form>
		</Dialog.Content>
	</Dialog.Portal>
</Dialog.Root>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete {role?.name}?"
	description="Only a role nobody holds can be deleted. This can't be undone."
	confirmLabel="Delete role"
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
	.list {
		flex: 1 1 240px;
		max-width: 320px;
		padding: 12px;
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	.group {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.group h2 {
		font-size: 12px;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.06em;
		color: var(--muted);
		padding: 0 10px 6px;
	}
	.group a {
		display: flex;
		flex-direction: column;
		gap: 2px;
		padding: 8px 10px;
		border-radius: 6px;
		color: var(--text);
		text-decoration: none;
	}
	.group a:hover {
		background: var(--raised);
	}
	.group a[aria-current='true'] {
		background: var(--accent-soft);
		color: var(--accent-strong);
	}
	.name {
		font-weight: 500;
	}
	.meta {
		font-size: 12px;
		color: var(--muted);
	}
	.editor {
		flex: 999 1 480px;
		min-width: 0;
	}
	fieldset {
		border: 0;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
	}
	legend {
		font-weight: 600;
		padding: 0 0 4px;
	}
	.scope {
		gap: 4px;
	}
	.review {
		border: 1px solid var(--border-strong);
		border-radius: var(--radius);
		padding: 12px 14px;
	}
</style>
