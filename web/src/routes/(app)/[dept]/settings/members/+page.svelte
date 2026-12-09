<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import { initials, session } from '#lib/session.svelte.ts';
	import { dateOnly } from '#lib/time.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { Member } from './+page.ts';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const base = $derived(`/departments/${dept.id}/members`);
	const me = $derived(session.current?.user.id);
	const requester = $derived(data.roles.find((r) => r.key === 'requester')?.id ?? data.roles[0]?.id ?? '');

	let error = $state('');
	let notice = $state('');
	function fail(e: unknown) {
		error = e instanceof ApiError ? (Object.values(e.fields)[0] ?? e.detail ?? e.message) : String(e);
	}

	let username = $state('');
	let roleID = $state('');
	$effect(() => {
		if (!roleID) roleID = requester;
	});
	let adding = $state(false);
	async function add(e: SubmitEvent) {
		e.preventDefault();
		adding = true;
		error = notice = '';
		try {
			const m = await api<Member>('POST', base, { username: username.trim(), role_id: roleID });
			notice = `${m.display_name} added as ${m.role_name}.`;
			username = '';
			await invalidate('linnet:members');
		} catch (e) {
			fail(e);
		} finally {
			adding = false;
		}
	}

	async function setRole(m: Member, id: string) {
		error = notice = '';
		try {
			const out = await api<Member>('PUT', `${base}/${m.user_id}`, { role_id: id });
			notice = `${out.display_name} is now ${out.role_name}.`;
		} catch (e) {
			fail(e);
		} finally {
			await invalidate('linnet:members');
		}
	}

	let removing = $state<Member | null>(null);
	let removeOpen = $state(false);
	async function remove() {
		if (!removing) return;
		await api('DELETE', `${base}/${removing.user_id}`);
		notice = `${removing.display_name} removed.`;
		await invalidate('linnet:members');
	}
</script>

<svelte:head><title>Members · {dept.name} · Linnet</title></svelte:head>

<PageHeader
	title="Members"
	description="People who can use {dept.name} and what they can do there. Role changes save straight away."
/>

{#if error}<Alert>{error}</Alert>{/if}
{#if notice}<Alert tone="success">{notice}</Alert>{/if}

<form class="card add" onsubmit={add}>
	<label class="field-label grow">
		Add someone
		<input type="text" bind:value={username} placeholder="Username" autocomplete="off" required />
	</label>
	<label class="field-label">
		Role
		<select bind:value={roleID}>
			{#each data.roles as r (r.id)}<option value={r.id}>{r.name}</option>{/each}
		</select>
	</label>
	<Button type="submit" variant="primary" loading={adding}>Add member</Button>
</form>
<p class="help">
	They need a Linnet account first: invited by a system admin, or created when they first sign in through a
	directory with a group mapping.
</p>

<div class="table-wrap">
	<table class="data-table">
		<thead>
			<tr>
				<th>Member</th>
				<th>Role</th>
				<th>Since</th>
				<th><span class="visually-hidden">Actions</span></th>
			</tr>
		</thead>
		<tbody>
			{#each data.members as m (m.user_id)}
				<tr class:inactive={!m.active}>
					<td>
						<span class="person">
							<span class="avatar" aria-hidden="true">{initials(m.display_name)}</span>
							<span class="who">
								<span class="name">{m.display_name}{m.active ? '' : ' (deactivated)'}</span>
								<span class="muted small">{m.username}</span>
							</span>
						</span>
					</td>
					<td>
						<select
							class="input"
							aria-label="Role for {m.display_name}"
							value={m.role_id}
							onchange={(e) => setRole(m, e.currentTarget.value)}
							disabled={m.user_id === me}
						>
							{#each data.roles as r (r.id)}<option value={r.id}>{r.name}</option>{/each}
						</select>
						{#if m.source === 'group_sync'}
							<span class="help block">
								From a group mapping. Changing it here makes it manual: syncs leave it alone.
							</span>
						{:else if m.user_id === me}
							<span class="help block">Your own role can't be changed here.</span>
						{/if}
					</td>
					<td class="muted">{dateOnly(m.added_at)}</td>
					<td class="actions">
						{#if m.user_id !== me}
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
						{/if}
					</td>
				</tr>
			{:else}
				<tr><td colspan="4" class="muted">No members yet.</td></tr>
			{/each}
		</tbody>
	</table>
</div>

<ConfirmDialog
	bind:open={removeOpen}
	title="Remove {removing?.display_name} from {dept.name}?"
	description={removing?.source === 'group_sync'
		? 'Their tickets and messages stay. While they are in a mapped group, they join again at their next sign-in: change the group or its mapping to keep them out.'
		: 'Their tickets and messages stay. They can be added again at any time.'}
	confirmLabel="Remove"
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
		flex: 1 1 240px;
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
	.block {
		display: block;
		margin-top: 4px;
		max-width: 340px;
	}
	.inactive .name {
		color: var(--muted);
	}
</style>
