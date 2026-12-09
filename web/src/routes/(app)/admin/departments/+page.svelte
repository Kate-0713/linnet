<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { invalidateAll } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import type { Department } from '#lib/departments.ts';
	import { suggestPrefix, suggestSlug } from '#lib/slug.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();

	let error = $state('');
	let notice = $state('');

	// New department: the address and prefix follow the name until edited.
	let creating = $state(false);
	let name = $state('');
	let slug = $state('');
	let prefix = $state('');
	let slugEdited = $state(false);
	let prefixEdited = $state(false);
	const shownSlug = $derived(slugEdited ? slug : suggestSlug(name));
	const shownPrefix = $derived(prefixEdited ? prefix : suggestPrefix(name));
	let errors = $state<Record<string, string>>({});
	let saving = $state(false);

	function openNew() {
		name = slug = prefix = '';
		slugEdited = prefixEdited = false;
		errors = {};
		creating = true;
	}

	async function create(e: SubmitEvent) {
		e.preventDefault();
		saving = true;
		errors = {};
		error = '';
		try {
			const d = await api<Department>('POST', '/departments', {
				name: name.trim(),
				slug: shownSlug,
				ticket_prefix: shownPrefix
			});
			creating = false;
			notice = `${d.name} created. Add its members and group mappings from its settings.`;
			await invalidateAll(); // the department switcher too
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) errors = e.fields;
			else error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			saving = false;
		}
	}

	let archiving = $state<Department | null>(null);
	let archiveOpen = $state(false);
	async function archive() {
		if (!archiving) return;
		await api('POST', `/departments/${archiving.id}/archive`);
		notice = `${archiving.name} archived.`;
		await invalidateAll();
	}
	async function restore(d: Department) {
		error = '';
		try {
			await api('POST', `/departments/${d.id}/restore`);
			notice = `${d.name} restored.`;
			await invalidateAll();
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		}
	}
</script>

<svelte:head><title>Departments · Administration · Linnet</title></svelte:head>

<PageHeader
	title="Departments"
	description="Each department has its own tickets, members and settings. Archiving hides a department and pauses its schedules; nothing is deleted."
>
	{#snippet actions()}
		{#if !creating}<Button variant="primary" onclick={openNew}>New department</Button>{/if}
	{/snippet}
</PageHeader>

{#if error}<Alert>{error}</Alert>{/if}
{#if notice}<Alert tone="success">{notice}</Alert>{/if}

{#if creating}
	<form class="card padded" onsubmit={create}>
		<h2>New department</h2>
		<div class="field-grid">
			<TextField label="Name" bind:value={name} error={errors.name} required maxlength={100} />
			<TextField
				label="Web address"
				class="mono"
				value={shownSlug}
				oninput={(e) => {
					slug = e.currentTarget.value;
					slugEdited = true;
				}}
				error={errors.slug}
				hint="Lowercase letters, numbers and hyphens: /{shownSlug || 'name'}/tickets"
				required
			/>
			<TextField
				label="Ticket prefix"
				class="mono"
				value={shownPrefix}
				oninput={(e) => {
					prefix = e.currentTarget.value.toUpperCase();
					prefixEdited = true;
				}}
				error={errors.ticket_prefix}
				hint="Tickets are numbered {shownPrefix || 'PREFIX'}-1, {shownPrefix || 'PREFIX'}-2…"
				required
			/>
		</div>
		<div class="form-actions">
			<Button onclick={() => (creating = false)}>Cancel</Button>
			<Button type="submit" variant="primary" loading={saving}>Create department</Button>
		</div>
	</form>
{/if}

<div class="table-wrap">
	<table class="data-table">
		<thead>
			<tr>
				<th>Department</th>
				<th>Web address</th>
				<th>Prefix</th>
				<th>Auto-close</th>
				<th>Status</th>
				<th><span class="visually-hidden">Actions</span></th>
			</tr>
		</thead>
		<tbody>
			{#each data.departments as d (d.id)}
				<tr class:archived={d.archived}>
					<td>
						{#if d.archived}{d.name}{:else}<a href="/{d.slug}/settings" class="dname">{d.name}</a>{/if}
					</td>
					<td class="mono">/{d.slug}</td>
					<td class="mono">{d.ticket_prefix}</td>
					<td>{d.auto_close_days ? `${d.auto_close_days} days` : 'Off'}</td>
					<td><span class="pill" class:ok={!d.archived}>{d.archived ? 'Archived' : 'Active'}</span></td>
					<td class="actions">
						{#if d.archived}
							<button type="button" class="small-btn" onclick={() => restore(d)}>Restore</button>
						{:else}
							<button
								type="button"
								class="small-btn"
								onclick={() => {
									archiving = d;
									archiveOpen = true;
								}}
							>
								Archive
							</button>
						{/if}
					</td>
				</tr>
			{/each}
		</tbody>
	</table>
</div>

<ConfirmDialog
	bind:open={archiveOpen}
	title="Archive {archiving?.name}?"
	description="Its tickets and settings are kept but hidden, and its recurring schedules stop. Members can't open it until it's restored."
	confirmLabel="Archive"
	danger
	onconfirm={archive}
/>

<style>
	.archived td {
		color: var(--muted);
	}
	.dname {
		font-weight: 500;
		color: var(--text);
	}
	:global(.card input.mono) {
		font-family: var(--mono);
		font-size: 13px;
	}
</style>
