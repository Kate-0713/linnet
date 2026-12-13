<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto, invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import {
		alertURL,
		formatLabels,
		setupHint,
		type AlertFormat,
		type AlertSource,
		type Level
	} from '#lib/alerts.ts';
	import { dateTime } from '#lib/time.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Switch from '#lib/ui/Switch.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const here = $derived(`/${dept.slug}/settings/alerts`);
	const base = $derived(`/departments/${dept.id}/alert-sources`);
	const go = (q: string) => goto(q ? `${here}?${q}` : here, { reset: false });
	const refresh = () => invalidate('linnet:alert-sources');

	const editing = $derived(
		data.editing === 'new' ? null : (data.sources.find((s) => s.id === data.editing) ?? undefined)
	);
	const editorOpen = $derived(data.editing === 'new' || editing !== undefined);

	const levels: { value: Level; label: string }[] = [
		{ value: 'high', label: 'High' },
		{ value: 'medium', label: 'Medium' },
		{ value: 'low', label: 'Low' }
	];
	const formats = (Object.keys(formatLabels) as AlertFormat[]).map((f) => ({
		value: f,
		label: formatLabels[f]
	}));

	let name = $state('');
	let format = $state<AlertFormat>('grafana');
	let requester = $state('');
	let impact = $state<Level>('medium');
	let urgency = $state<Level>('medium');
	let active = $state(true);
	let errors = $state<Record<string, string>>({});
	$effect(() => {
		const s = editing;
		name = s?.name ?? '';
		format = s?.format ?? 'grafana';
		requester = s?.requester_id ?? '';
		impact = s?.impact ?? 'medium';
		urgency = s?.urgency ?? 'medium';
		active = s?.active ?? true;
		errors = {};
	});

	// A token is shown once, straight after it's made; it lives only here.
	let shown = $state<{ id: string; url: string } | null>(null);
	let copied = $state(false);
	let error = $state('');
	let saving = $state(false);

	function fail(e: unknown) {
		if (e instanceof ApiError && Object.keys(e.fields).length) errors = e.fields;
		else error = e instanceof ApiError ? e.detail || e.message : String(e);
	}
	function show(id: string, token: string) {
		shown = { id, url: alertURL(location.origin, token) };
		copied = false;
	}
	async function save(e: SubmitEvent) {
		e.preventDefault();
		saving = true;
		errors = {};
		error = '';
		const body = { name: name.trim(), format, requester_id: requester, impact, urgency, active };
		try {
			if (editing) {
				await api('PUT', `${base}/${editing.id}`, body);
				await refresh();
			} else {
				const s = await api<AlertSource>('POST', base, body);
				if (s.token) show(s.id, s.token);
				await refresh();
				await go(`s=${s.id}`);
			}
		} catch (e) {
			fail(e);
		} finally {
			saving = false;
		}
	}
	async function rotate(s: AlertSource) {
		error = '';
		try {
			const r = await api<{ token: string }>('POST', `${base}/${s.id}/rotate-token`);
			show(s.id, r.token);
		} catch (e) {
			fail(e);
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

	let confirmOpen = $state(false);
	async function remove() {
		if (!editing) return;
		await api('DELETE', `${base}/${editing.id}`);
		shown = null;
		await refresh();
		await go('');
	}

	const stateLabel = (s: string) => (s === 'firing' ? 'Firing' : 'Recovered');
</script>

<svelte:head><title>Alerts · {dept.name} · Linnet</title></svelte:head>

<PageHeader
	title="Alerts"
	description="Let monitoring tools open tickets in {dept.name}. Each alert gets one ticket: repeats are counted, a recovery resolves it if nobody has worked on it yet, and firing again reopens it."
>
	{#snippet actions()}
		{#if !editorOpen}<Button variant="primary" onclick={() => go('s=new')}>Add</Button>{/if}
	{/snippet}
</PageHeader>

{#if error}<Alert>{error}</Alert>{/if}

{#if editing && shown?.id === editing.id}
	<section class="card padded token" aria-labelledby="url-title">
		<h2 id="url-title">Webhook URL</h2>
		<p class="help">
			Copy it now: it won't be shown again. The URL is the password, so keep it out of tickets and chat.
		</p>
		<div class="token-row">
			<code data-testid="alert-url">{shown.url}</code>
			<Button onclick={() => copy(shown!.url)}>{copied ? 'Copied' : 'Copy'}</Button>
			<Button onclick={() => (shown = null)}>Done</Button>
		</div>
		<p class="help">{setupHint(editing.format, shown.url)}</p>
	</section>
{/if}

{#if editorOpen}
	<form class="card padded editor" onsubmit={save} aria-labelledby="editor-title">
		<h2 id="editor-title">{editing ? editing.name : 'New alert source'}</h2>
		{#if editing?.last_error}<Alert>Last request: {editing.last_error}</Alert>{/if}
		<div class="field-grid">
			<TextField label="Name" bind:value={name} error={errors.name} placeholder="Grafana" maxlength={100} />
			<Select label="Sent by" bind:value={format} error={errors.format} options={formats} />
			<Select
				label="Raise tickets for"
				bind:value={requester}
				error={errors.requester_id}
				options={[
					{ value: '', label: 'Choose an account…' },
					...data.members.map((m) => ({ value: m.user_id, label: `${m.display_name} (${m.username})` }))
				]}
			/>
			<Select label="Impact" bind:value={impact} error={errors.impact} options={levels} />
			<Select label="Urgency" bind:value={urgency} error={errors.urgency} options={levels} />
		</div>
		<p class="help">
			Alert tickets are raised for this account, and it's emailed like any requester. A dedicated account (say
			"monitoring", with no email address) keeps alerts apart from people's own tickets.
		</p>
		<Switch label="Accept alerts" bind:checked={active} />
		<div class="form-actions">
			{#if editing}
				<Button onclick={() => rotate(editing)}>New URL</Button>
				<Button variant="danger" onclick={() => (confirmOpen = true)}>Delete</Button>
			{/if}
			<span class="grow"></span>
			<Button onclick={() => go('')}>Cancel</Button>
			<Button type="submit" variant="primary" loading={saving}>{editing ? 'Save' : 'Create'}</Button>
		</div>
		{#if editing}
			<p class="help">
				A new URL replaces the old one at once; update the tool straight after.
				{editing.last_received_at
					? `Last request ${dateTime(editing.last_received_at)}.`
					: 'Nothing received yet.'}
			</p>
		{/if}
	</form>

	{#if editing}
		<section class="card list" aria-labelledby="alerts-title">
			<h2 id="alerts-title" class="padded-h">Alerts</h2>
			{#if data.alerts.length}
				<table>
					<thead>
						<tr><th>Alert</th><th>State</th><th>Ticket</th><th>Last seen</th></tr>
					</thead>
					<tbody>
						{#each data.alerts as a (a.id)}
							<tr>
								<td class="detail">{a.key}</td>
								<td><span class="pill {a.state}">{stateLabel(a.state)}</span></td>
								<td>
									<a href="/{dept.slug}/tickets/{a.ticket_key}">{a.ticket_key}</a>
									{a.ticket_title}
								</td>
								<td>
									{dateTime(a.last_seen_at)}
									{#if a.count > 1}<div class="detail">{a.count} notifications</div>{/if}
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			{:else}
				<p class="muted padded-h">No alerts yet.</p>
			{/if}
		</section>
	{/if}
{:else}
	<ul class="card sources">
		{#each data.sources as s (s.id)}
			<li class:inactive={!s.active}>
				<div class="body">
					<a href="{here}?s={s.id}" class="name">{s.name}</a>
					<span class="muted">{formatLabels[s.format]} · for {s.requester_name}</span>
					<span>
						{#if !s.active}<span class="pill">Inactive</span>{/if}
						{#if s.firing}<span class="pill firing">{s.firing} firing</span>{/if}
						{#if s.last_error}<span class="pill bad">Last request failed</span>{/if}
					</span>
				</div>
			</li>
		{:else}
			<li class="muted">No alert sources yet.</li>
		{/each}
	</ul>
{/if}

<ConfirmDialog
	bind:open={confirmOpen}
	title="Delete {editing?.name ?? 'alert source'}?"
	description="Its URL stops working and its alert list is forgotten. Tickets it opened stay. This can't be undone."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
/>

<style>
	.sources {
		list-style: none;
		margin: 0;
		padding: 0;
		overflow: hidden;
		max-width: 900px;
	}
	li {
		display: flex;
		align-items: center;
		gap: 14px;
		padding: 12px 16px;
		border-top: 1px solid var(--border);
	}
	li:first-child {
		border-top: none;
	}
	li.inactive .name {
		color: var(--muted);
	}
	.body {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}
	.name {
		font-weight: 500;
	}
	.editor,
	.token,
	.list {
		max-width: 760px;
		margin-bottom: 20px;
	}
	.editor {
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	h2 {
		font-size: 1.1rem;
		margin: 0;
	}
	.grow {
		flex: 1;
	}
	.token-row {
		display: flex;
		gap: 8px;
		align-items: center;
		flex-wrap: wrap;
	}
	.token-row code {
		flex: 1;
		min-width: 0;
		overflow-wrap: anywhere;
		padding: 8px;
		background: var(--surface-2, var(--bg));
		border-radius: 6px;
	}
	.padded-h {
		padding: 16px 16px 8px;
	}
	.list {
		overflow: hidden;
	}
	table {
		width: 100%;
		border-collapse: collapse;
	}
	th,
	td {
		text-align: left;
		padding: 8px 16px;
		border-top: 1px solid var(--border);
		vertical-align: top;
	}
	th {
		font-weight: 500;
		color: var(--muted);
	}
	.detail {
		overflow-wrap: anywhere;
		color: var(--muted);
		font-size: 13px;
	}
	.pill.firing,
	.pill.bad {
		color: var(--danger);
	}
	.pill.resolved {
		color: var(--success);
	}
</style>
