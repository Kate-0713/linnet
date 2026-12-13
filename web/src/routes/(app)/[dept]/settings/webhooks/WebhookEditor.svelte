<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import { eventLabels, isInternalOnly, type Webhook, type WebhookKind } from '#lib/webhooks.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import TextField from '#lib/ui/TextField.svelte';

	let {
		deptId,
		webhook,
		eventTypes,
		onsaved,
		ondelete,
		oncancel
	}: {
		deptId: string;
		webhook: Webhook | null;
		eventTypes: string[];
		onsaved: (w: Webhook) => Promise<void>;
		ondelete: (w: Webhook) => void;
		oncancel: () => void;
	} = $props();

	let kind = $state<WebhookKind>('generic');
	let name = $state('');
	let url = $state('');
	let room = $state('');
	let token = $state('');
	let events = $state<string[]>([]);
	let internal = $state(false);
	let active = $state(true);
	let shown: string | null = null;
	$effect(() => {
		const key = webhook?.id ?? 'new';
		if (key === shown) return;
		shown = key;
		kind = webhook?.kind ?? 'generic';
		name = webhook?.name ?? '';
		url = webhook?.url ?? '';
		room = webhook?.room ?? '';
		token = '';
		events = [...(webhook?.events ?? ['ticket.created'])];
		internal = webhook?.internal ?? false;
		active = webhook?.active ?? true;
		errors = {};
		error = '';
	});
	// Turning a webhook public drops the events it may no longer receive.
	$effect(() => {
		if (!internal && events.some(isInternalOnly)) events = events.filter((e) => !isInternalOnly(e));
	});

	const matrix = $derived(kind === 'matrix');
	// A new homeserver needs the token again (the server insists too).
	const needToken = $derived(matrix && (!webhook || url.trim().replace(/\/+$/, '') !== webhook.url));

	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let saving = $state(false);

	async function save(e: SubmitEvent) {
		e.preventDefault();
		if (!events.length) {
			errors = { events: 'Choose at least one event.' };
			return;
		}
		saving = true;
		errors = {};
		error = '';
		const body: Record<string, unknown> = { name: name.trim(), url: url.trim(), events, internal, active };
		if (!webhook) body.kind = kind;
		if (matrix) {
			body.room = room.trim();
			if (token.trim()) body.access_token = token.trim();
		}
		try {
			const saved = webhook
				? await api<Webhook>('PATCH', `/departments/${deptId}/webhooks/${webhook.id}`, body)
				: await api<Webhook>('POST', `/departments/${deptId}/webhooks`, body);
			await onsaved(saved);
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) {
				errors = e.fields;
				error = 'Something needs fixing; see below.';
			} else error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			saving = false;
		}
	}
</script>

<form class="card padded" onsubmit={save}>
	<h2>{webhook ? `Edit: ${webhook.name}` : matrix ? 'New Matrix room' : 'New webhook'}</h2>
	{#if error}<Alert>{error}</Alert>{/if}
	{#if !webhook}
		<fieldset class="kind">
			<legend>Send to</legend>
			<label class="check">
				<input type="radio" name="kind" value="generic" bind:group={kind} />
				<span><strong>Webhook</strong> <span class="help">Signed JSON to any URL.</span></span>
			</label>
			<label class="check">
				<input type="radio" name="kind" value="matrix" bind:group={kind} />
				<span>
					<strong>Matrix room</strong>
					<span class="help">A short notice in a room, posted by a bot account.</span>
				</span>
			</label>
			{#if errors.kind}<span class="field-error">{errors.kind}</span>{/if}
		</fieldset>
	{/if}
	<div class="field-grid">
		<TextField label="Name" bind:value={name} error={errors.name} required maxlength={100} />
		<label class="check end">
			<input type="checkbox" bind:checked={active} />
			Active
		</label>
	</div>
	{#if matrix}
		<TextField
			label="Homeserver"
			type="url"
			bind:value={url}
			error={errors.url}
			hint="The base address, such as https://matrix.example.org."
			placeholder="https://"
			required
			maxlength={2000}
		/>
		<TextField
			label="Room ID"
			bind:value={room}
			error={errors.room}
			hint="Starts with ! (in Element: Room settings, Advanced). Use a room without encryption, and invite the bot."
			placeholder="!abc123:example.org"
			required
			maxlength={255}
		/>
		<TextField
			label={webhook ? 'Replace access token' : 'Access token'}
			type="password"
			autocomplete="off"
			bind:value={token}
			error={errors.access_token}
			hint={needToken && webhook
				? 'Required again because the homeserver changed.'
				: webhook
					? 'Leave empty to keep the current token. It is never shown again.'
					: "The bot account's access token. Use a dedicated account: it can post as that account."}
			required={needToken}
			maxlength={1024}
		/>
	{:else}
		<TextField
			label="Payload URL"
			type="url"
			bind:value={url}
			error={errors.url}
			hint="Linnet POSTs JSON here, signed with the webhook's secret. Redirects aren't followed."
			placeholder="https://"
			required
			maxlength={2000}
		/>
	{/if}

	<fieldset>
		<legend>Who it's for</legend>
		<label class="check">
			<input type="radio" name="audience" value={false} bind:group={internal} />
			<span>
				<strong>Public</strong>
				<span class="help">
					Receives only what a requester could see. Private notes and tags are never sent.
				</span>
			</span>
		</label>
		<label class="check">
			<input type="radio" name="audience" value={true} bind:group={internal} />
			<span>
				<strong>Internal</strong>
				<span class="help">
					Staff systems only: also receives private notes, tags, SLA and change events. Use it only for a
					destination requesters can't read.
				</span>
			</span>
		</label>
	</fieldset>

	<fieldset>
		<legend>Events</legend>
		<div class="events" role="group" aria-label="Events">
			{#each eventTypes as ev (ev)}
				{@const locked = isInternalOnly(ev) && !internal}
				<label class="check" class:locked>
					<input type="checkbox" value={ev} bind:group={events} disabled={locked} />
					{eventLabels[ev] ?? ev}
					{#if locked}<span class="help">(internal only)</span>{/if}
				</label>
			{/each}
		</div>
		{#if errors.events}<span class="field-error">{errors.events}</span>{/if}
	</fieldset>

	<div class="form-actions">
		<span class="grow"></span>
		{#if webhook}<Button variant="danger" onclick={() => ondelete(webhook)}>Delete</Button>{/if}
		<Button onclick={oncancel}>Cancel</Button>
		<Button type="submit" variant="primary" loading={saving}>
			{webhook ? 'Save' : matrix ? 'Add room' : 'Create webhook'}
		</Button>
	</div>
</form>

<style>
	form {
		max-width: 760px;
	}
	fieldset {
		margin: 0;
		padding: 16px 0 0;
		border: 0;
		border-top: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	legend {
		font-weight: 600;
		padding: 0;
		float: left;
		width: 100%;
	}
	.check {
		display: inline-flex;
		align-items: flex-start;
		gap: 8px;
	}
	.check input {
		margin-top: 3px;
	}
	.check .help {
		display: block;
	}
	.end {
		align-self: end;
		min-height: 40px;
		align-items: center;
	}
	.kind {
		padding-top: 0;
		border-top: 0;
	}
	.events {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
		gap: 8px 16px;
	}
	.locked {
		color: var(--muted);
	}
	.grow {
		flex: 1;
	}
</style>
