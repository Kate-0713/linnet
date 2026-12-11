<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto, invalidate } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import { dateTime } from '#lib/time.ts';
	import { deliveryState, displayURL, eventLabels, type TestResult, type Webhook } from '#lib/webhooks.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import WebhookEditor from './WebhookEditor.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const here = $derived(`/${dept.slug}/settings/webhooks`);
	const go = (q: string) => goto(q ? `${here}?${q}` : here, { reset: false });
	const refresh = () => invalidate('linnet:webhooks');

	const editing = $derived(
		data.editing === 'new' ? null : (data.webhooks.find((w) => w.id === data.editing) ?? undefined)
	);
	const editorOpen = $derived(data.editing === 'new' || editing !== undefined);

	// A secret is shown once, straight after it's made; it lives only here.
	let secret = $state<{ id: string; value: string } | null>(null);
	let copied = $state(false);
	let error = $state('');
	let testing = $state(false);
	let test = $state<TestResult | null>(null);
	$effect(() => {
		void data.editing;
		test = null;
	});

	function fail(e: unknown) {
		error = e instanceof ApiError ? e.detail || e.message : String(e);
	}
	async function saved(w: Webhook) {
		if (w.secret) secret = { id: w.id, value: w.secret };
		await refresh();
		await go(w.secret ? `w=${w.id}` : '');
	}
	async function rotate(w: Webhook) {
		error = '';
		try {
			const r = await api<{ secret: string }>(
				'POST',
				`/departments/${dept.id}/webhooks/${w.id}/rotate-secret`
			);
			secret = { id: w.id, value: r.secret };
			copied = false;
		} catch (e) {
			fail(e);
		}
	}
	async function sendTest(w: Webhook) {
		testing = true;
		error = '';
		test = null;
		try {
			test = await api<TestResult>('POST', `/departments/${dept.id}/webhooks/${w.id}/test`);
		} catch (e) {
			fail(e);
		} finally {
			testing = false;
		}
	}
	async function setActive(w: Webhook, active: boolean) {
		error = '';
		try {
			await api('PATCH', `/departments/${dept.id}/webhooks/${w.id}`, { active });
		} catch (e) {
			fail(e);
		}
		await refresh();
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
	let target = $state<Webhook | null>(null);
	async function remove() {
		if (!target) return;
		error = '';
		try {
			await api('DELETE', `/departments/${dept.id}/webhooks/${target.id}`);
			secret = null;
			await refresh();
			await go('');
		} catch (e) {
			fail(e);
		}
	}
</script>

<svelte:head><title>Webhooks and Matrix · {dept.name} · Linnet</title></svelte:head>

<PageHeader
	title="Webhooks and Matrix"
	description="Send {dept.name} ticket events to other systems as signed JSON, or as notices in a Matrix room. Failed deliveries are retried for up to a day."
>
	{#snippet actions()}
		{#if !editorOpen}<Button variant="primary" onclick={() => go('w=new')}>Add</Button>{/if}
	{/snippet}
</PageHeader>

{#if error}<Alert>{error}</Alert>{/if}

{#if editing && secret?.id === editing.id}
	<section class="card padded secret" aria-labelledby="secret-title">
		<h2 id="secret-title">Signing secret</h2>
		<p class="help">
			Copy it now: it won't be shown again. Check the <code>X-Signature</code> header with it (see the API docs).
		</p>
		<div class="secret-row">
			<code data-testid="webhook-secret">{secret.value}</code>
			<Button onclick={() => copy(secret!.value)}>{copied ? 'Copied' : 'Copy'}</Button>
			<Button onclick={() => (secret = null)}>Done</Button>
		</div>
	</section>
{/if}

{#if editorOpen}
	<WebhookEditor
		deptId={dept.id}
		webhook={editing ?? null}
		eventTypes={data.eventTypes}
		onsaved={saved}
		ondelete={(w) => {
			target = w;
			confirmOpen = true;
		}}
		oncancel={() => go('')}
	/>
	{#if editing}
		<section class="card padded tools" aria-labelledby="tools-title">
			<h2 id="tools-title">{editing.kind === 'matrix' ? 'Test' : 'Test and secret'}</h2>
			<div class="row">
				<Button onclick={() => sendTest(editing)} loading={testing}>
					{editing.kind === 'matrix' ? 'Send test message' : 'Send test event'}
				</Button>
				{#if editing.kind !== 'matrix'}<Button onclick={() => rotate(editing)}>Rotate secret</Button>{/if}
			</div>
			{#if test}
				<p role="status" class:bad={!test.ok}>
					{#if test.ok}
						Delivered: the endpoint answered HTTP {test.status}.
					{:else}
						Not delivered: {test.error}
					{/if}
				</p>
			{/if}
			{#if editing.kind !== 'matrix'}
				<p class="help">Rotating replaces the secret at once; update the receiving end straight after.</p>
			{/if}
		</section>
		<section class="card deliveries" aria-labelledby="deliveries-title">
			<h2 id="deliveries-title" class="padded-h">Recent deliveries</h2>
			{#if data.deliveries.length}
				<table>
					<thead>
						<tr><th>Event</th><th>Queued</th><th>Outcome</th><th>Detail</th></tr>
					</thead>
					<tbody>
						{#each data.deliveries as d (d.event_id)}
							<tr>
								<td>{eventLabels[d.event_type] ?? d.event_type}</td>
								<td>{dateTime(d.created_at)}</td>
								<td><span class="pill {d.state}">{deliveryState(d)}</span></td>
								<td class="detail">{d.last_error ?? ''}</td>
							</tr>
						{/each}
					</tbody>
				</table>
			{:else}
				<p class="muted padded-h">Nothing sent yet.</p>
			{/if}
		</section>
	{/if}
{:else}
	<ul class="card hooks">
		{#each data.webhooks as w (w.id)}
			<li class:inactive={!w.active}>
				<div class="body">
					<a href="{here}?w={w.id}" class="name">{w.name}</a>
					<span class="muted">
						{w.kind === 'matrix' ? `${w.room} on ${displayURL(w.url)}` : displayURL(w.url)}
					</span>
					<span>
						{#if w.kind === 'matrix'}<span class="pill">Matrix</span>{/if}
						<span class="pill">{w.internal ? 'Internal' : 'Public'}</span>
						{#if !w.active}<span class="pill">Inactive</span>{/if}
						{w.events.map((e) => eventLabels[e] ?? e).join(', ')}
					</span>
				</div>
				<button
					type="button"
					class="small-btn"
					onclick={() => setActive(w, !w.active)}
					aria-label="{w.active ? 'Deactivate' : 'Activate'} {w.name}"
				>
					{w.active ? 'Deactivate' : 'Activate'}
				</button>
			</li>
		{:else}
			<li class="muted">No webhooks or Matrix rooms yet.</li>
		{/each}
	</ul>
{/if}

<ConfirmDialog
	bind:open={confirmOpen}
	title="Delete {target?.name ?? 'webhook'}?"
	description="Deliveries still queued for it are dropped. This can't be undone."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
/>

<style>
	.hooks {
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
		border-top: 0;
	}
	.body {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.name {
		font-weight: 600;
		color: inherit;
	}
	.inactive .body {
		opacity: 0.7;
	}
	.muted {
		color: var(--muted);
	}
	.secret,
	.tools,
	.deliveries {
		max-width: 760px;
		margin-bottom: 16px;
	}
	.tools,
	.deliveries {
		margin-top: 16px;
	}
	.secret {
		border-color: var(--accent);
	}
	.secret-row,
	.row {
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
		font-family: var(--mono);
		font-size: 13px;
		user-select: all;
	}
	code {
		font-family: var(--mono);
	}
	.bad {
		color: var(--danger);
	}
	.padded-h {
		padding: 16px 16px 8px;
		margin: 0;
	}
	.deliveries {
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
	.pill.delivered {
		color: var(--success);
	}
	.pill.failed {
		color: var(--danger);
	}
</style>
