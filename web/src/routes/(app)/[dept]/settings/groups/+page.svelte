<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { Mapping } from './+page.ts';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const base = $derived(`/departments/${dept.id}/group-mappings`);

	// One list per provider, highest precedence (the winner) first.
	const groups = $derived(
		data.providers
			.map((p) => ({
				provider: p,
				items: data.mappings.filter((m) => m.provider_id === p.id).sort((a, b) => b.precedence - a.precedence)
			}))
			.filter((g) => g.items.length)
	);

	let error = $state('');
	let notice = $state('');
	function fail(e: unknown) {
		error = e instanceof ApiError ? (Object.values(e.fields)[0] ?? e.detail ?? e.message) : String(e);
	}
	const refresh = () => invalidate('linnet:mappings');

	// Add, below the provider's existing mappings.
	let providerID = $state('');
	let groupName = $state('');
	let roleID = $state('');
	$effect(() => {
		if (!providerID) providerID = data.providers[0]?.id ?? '';
		if (!roleID) roleID = data.roles.find((r) => r.key === 'requester')?.id ?? data.roles[0]?.id ?? '';
	});
	const chosen = $derived(data.providers.find((p) => p.id === providerID));
	let adding = $state(false);
	async function add(e: SubmitEvent) {
		e.preventDefault();
		const mine = data.mappings.filter((m) => m.provider_id === providerID);
		const precedence = mine.length ? Math.min(...mine.map((m) => m.precedence)) - 1 : 1;
		adding = true;
		error = notice = '';
		try {
			await api('POST', base, {
				provider_id: providerID,
				group_name: groupName.trim(),
				role_id: roleID,
				precedence
			});
			notice = `Members of ${groupName.trim()} will join ${dept.name} at their next sign-in.`;
			groupName = '';
			await refresh();
		} catch (e) {
			fail(e);
		} finally {
			adding = false;
		}
	}

	async function setRole(m: Mapping, id: string) {
		error = notice = '';
		try {
			await api('PUT', `${base}/${m.id}`, {
				group_name: m.group_name,
				role_id: id,
				precedence: m.precedence
			});
		} catch (e) {
			fail(e);
		} finally {
			await refresh();
		}
	}

	let moving = $state(false);
	async function move(items: Mapping[], i: number, by: -1 | 1) {
		const ids = items.map((m) => m.id);
		const j = i + by;
		[ids[i], ids[j]] = [ids[j], ids[i]];
		moving = true;
		error = notice = '';
		try {
			await api('PUT', `${base}/order`, { provider_id: items[0].provider_id, ids });
		} catch (e) {
			fail(e);
		} finally {
			moving = false;
			await refresh();
		}
	}

	let removing = $state<Mapping | null>(null);
	let removeOpen = $state(false);
	async function remove() {
		if (!removing) return;
		await api('DELETE', `${base}/${removing.id}`);
		await refresh();
	}
</script>

<svelte:head><title>Group mappings · {dept.name} · Linnet</title></svelte:head>

<PageHeader
	title="Group mappings"
	description="Members of these directory groups join {dept.name} when they sign in, with the role shown. Someone who leaves every mapped group leaves {dept.name} at their next sign-in. People added by hand on the Members page are never changed."
/>

{#if error}<Alert>{error}</Alert>{/if}
{#if notice}<Alert tone="success">{notice}</Alert>{/if}

{#if data.providers.length}
	<form class="card add" onsubmit={add}>
		<label class="field-label">
			Provider
			<select bind:value={providerID}>
				{#each data.providers as p (p.id)}<option value={p.id}>
						{p.name}{p.enabled ? '' : ' (disabled)'}
					</option>{/each}
			</select>
		</label>
		<label class="field-label grow">
			Group
			<input
				type="text"
				class="mono"
				bind:value={groupName}
				required
				autocomplete="off"
				placeholder={chosen?.kind === 'ldap' ? 'CN=IT Staff,OU=Groups,DC=example,DC=org' : 'Group name or ID'}
			/>
		</label>
		<label class="field-label">
			Role
			<select bind:value={roleID}>
				{#each data.roles as r (r.id)}<option value={r.id}>{r.name}</option>{/each}
			</select>
		</label>
		<Button type="submit" variant="primary" loading={adding}>Add mapping</Button>
	</form>
	{#if chosen?.kind === 'oidc'}
		<p class="help">
			Use the group exactly as the provider sends it. Entra ID sends group object IDs unless the app
			registration is set to send names. Keycloak may send paths such as /Staff/IT.
		</p>
	{:else if chosen?.kind === 'ldap'}
		<p class="help">Use the group's full DN, as the directory lists it in memberOf.</p>
	{/if}
{:else}
	<Alert tone="info">
		No directory or identity provider is set up yet. A system admin adds them in Administration.
	</Alert>
{/if}

{#each groups as g (g.provider.id)}
	<section class="card list" aria-labelledby="provider-{g.provider.id}">
		<div class="list-head">
			<h2 id="provider-{g.provider.id}">{g.provider.name}</h2>
			<span class="help">{g.items.length > 1 ? 'Top match wins' : ''}</span>
		</div>
		<ol>
			{#each g.items as m, i (m.id)}
				<li>
					<span class="order">
						<button
							type="button"
							class="small-btn"
							aria-label="Move {m.group_name} up"
							disabled={i === 0 || moving}
							onclick={() => move(g.items, i, -1)}
						>
							↑
						</button>
						<button
							type="button"
							class="small-btn"
							aria-label="Move {m.group_name} down"
							disabled={i === g.items.length - 1 || moving}
							onclick={() => move(g.items, i, 1)}
						>
							↓
						</button>
					</span>
					<span class="group mono">{m.group_name}</span>
					<select
						class="input"
						aria-label="Role for {m.group_name}"
						value={m.role_id}
						onchange={(e) => setRole(m, e.currentTarget.value)}
					>
						{#each data.roles as r (r.id)}<option value={r.id}>{r.name}</option>{/each}
					</select>
					<button
						type="button"
						class="small-btn"
						onclick={() => {
							removing = m;
							removeOpen = true;
						}}
					>
						Remove
					</button>
				</li>
			{/each}
		</ol>
	</section>
{/each}

{#if groups.some((g) => g.items.length > 1)}
	<p class="help">
		Order matters within a provider: someone in two mapped groups gets the role of whichever is higher in the
		list.
	</p>
{/if}

<ConfirmDialog
	bind:open={removeOpen}
	title="Remove the mapping for {removing?.group_name}?"
	description="People it added stay until their next sign-in, when they leave {dept.name} unless another mapping still applies."
	confirmLabel="Remove mapping"
	danger
	onconfirm={remove}
/>

<style>
	.add {
		padding: 14px;
		display: flex;
		gap: 10px;
		flex-wrap: wrap;
		align-items: flex-end;
	}
	.grow {
		flex: 2 1 260px;
	}
	.list {
		overflow: hidden;
	}
	.list-head {
		display: flex;
		justify-content: space-between;
		align-items: baseline;
		gap: 8px;
		padding: 14px 16px;
	}
	.list-head h2 {
		font-size: 16px;
	}
	ol {
		list-style: none;
		margin: 0;
		padding: 0;
	}
	li {
		display: flex;
		align-items: center;
		gap: 12px;
		flex-wrap: wrap;
		padding: 10px 16px;
		border-top: 1px solid var(--border);
	}
	.order {
		display: flex;
		gap: 4px;
	}
	.order .small-btn {
		width: 30px;
		padding: 0;
	}
	.group {
		flex: 2 1 240px;
		min-width: 0;
		overflow-wrap: anywhere;
	}
	li select {
		flex: 1 1 180px;
		max-width: 260px;
	}
</style>
