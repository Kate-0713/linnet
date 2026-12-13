<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { invalidateAll } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import type { EmailTestResult } from '#lib/email.ts';
	import {
		fromDiffers,
		mailboxDefaultPort,
		mailboxSecurityLabels,
		outcomeLabels,
		type InboundMessage,
		type Mailbox,
		type MailboxSecurity
	} from '#lib/mailbox.ts';
	import { dateTime } from '#lib/time.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Switch from '#lib/ui/Switch.svelte';
	import TextField from '#lib/ui/TextField.svelte';

	// Email to tickets (ADR 25): the department's IMAP mailbox.
	let {
		deptId,
		deptSlug,
		mailbox,
		messages,
		fromAddress
	}: {
		deptId: string;
		deptSlug: string;
		mailbox: Mailbox | null;
		messages: InboundMessage[];
		/** The From requesters see: the department's, or the instance's. */
		fromAddress: string;
	} = $props();

	let address = $state('');
	let host = $state('');
	let port = $state('');
	let security = $state<MailboxSecurity>('tls');
	let username = $state('');
	let password = $state('');
	let folder = $state('');
	let active = $state(true);
	let createRequesters = $state(false);
	let requireAuth = $state(true);
	let authservId = $state('');
	function reset(m: Mailbox | null) {
		address = m?.address ?? '';
		host = m?.host ?? '';
		port = m ? String(m.port) : '';
		security = m?.security ?? 'tls';
		username = m?.username ?? '';
		password = '';
		folder = m?.folder ?? 'INBOX';
		active = m?.active ?? true;
		createRequesters = m?.create_requesters ?? false;
		requireAuth = m?.require_auth ?? true;
		authservId = m?.authserv_id ?? '';
	}
	$effect(() => reset(mailbox));

	const base = $derived(`/departments/${deptId}/mailbox`);
	const differs = $derived(mailbox !== null && fromDiffers(fromAddress, mailbox.address));
	// A stored password goes only to the server it was entered for.
	const needsPassword = $derived(
		!mailbox ||
			host.trim().toLowerCase() !== mailbox.host ||
			(port.trim() !== '' && Number(port) !== mailbox.port) ||
			username.trim() !== mailbox.username
	);

	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let notice = $state('');
	let saving = $state(false);
	async function save(e: SubmitEvent) {
		e.preventDefault();
		saving = true;
		errors = {};
		error = notice = '';
		try {
			await api<Mailbox>('PUT', base, {
				address: address.trim(),
				host: host.trim(),
				port: port.trim() === '' ? 0 : Number(port),
				security,
				username: username.trim(),
				...(password !== '' ? { password } : {}),
				folder: folder.trim(),
				active,
				create_requesters: createRequesters,
				require_auth: requireAuth,
				authserv_id: authservId.trim()
			});
			notice = mailbox ? 'Saved.' : 'Saved. Mail arriving from now on is read about once a minute.';
			test = null;
			await invalidateAll();
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) errors = e.fields;
			else error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			saving = false;
		}
	}

	let testing = $state(false);
	let test = $state<EmailTestResult | null>(null);
	async function runTest() {
		testing = true;
		test = null;
		error = '';
		try {
			test = await api<EmailTestResult>('POST', `${base}/test`);
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			testing = false;
		}
	}

	let confirmOpen = $state(false);
	async function remove() {
		await api('DELETE', base);
		notice = 'Removed: the mailbox is no longer read.';
		await invalidateAll();
	}
</script>

<section class="card padded incoming" aria-labelledby="incoming-title">
	<h2 id="incoming-title">Incoming mail</h2>
	<p class="help">
		Linnet reads a mailbox you give it: new mail becomes a ticket, and replies to Linnet's emails are added to
		their ticket as public replies. Only mail that arrives after saving is read; it's marked read once
		handled.
	</p>
	<form onsubmit={save}>
		{#if error}<Alert>{error}</Alert>{/if}
		{#if notice}<Alert tone="success">{notice}</Alert>{/if}
		{#if mailbox?.last_error}<Alert>Last check failed: {mailbox.last_error}</Alert>{/if}
		{#if differs}
			<Alert>
				Requesters get email from {fromAddress} but replies are read from {mailbox?.address}. Replies are sent
				there by a Reply-To header; to keep things simple, use the same address for both.
			</Alert>
		{/if}
		<Switch label="Read this mailbox" bind:checked={active} />
		<div class="field-grid">
			<TextField
				label="Address"
				type="email"
				bind:value={address}
				error={errors.address}
				placeholder="it@example.org"
				hint="Where people write to. Linnet's emails ask for replies here."
				maxlength={254}
			/>
			<TextField
				label="Folder"
				bind:value={folder}
				error={errors.folder}
				hint="Usually INBOX."
				maxlength={255}
			/>
			<TextField
				label="IMAP server"
				bind:value={host}
				error={errors.host}
				placeholder="imap.example.org"
				maxlength={253}
			/>
			<Select
				label="Security"
				bind:value={security}
				error={errors.security}
				options={(Object.keys(mailboxSecurityLabels) as MailboxSecurity[]).map((k) => ({
					value: k,
					label: mailboxSecurityLabels[k]
				}))}
			/>
			<TextField
				label="Port"
				inputmode="numeric"
				bind:value={port}
				error={errors.port}
				placeholder={String(mailboxDefaultPort[security])}
				maxlength={5}
			/>
			<TextField
				label="Username"
				bind:value={username}
				error={errors.username}
				autocomplete="off"
				maxlength={255}
			/>
			<TextField
				label="Password"
				type="password"
				bind:value={password}
				error={errors.password}
				autocomplete="new-password"
				placeholder={needsPassword ? '' : 'Unchanged'}
				hint={mailbox && needsPassword ? 'Needed again because the server or username changed.' : ''}
				maxlength={1000}
			/>
		</div>
		<Switch label="Create requester accounts for unknown senders" bind:checked={createRequesters} />
		<p class="help">
			Off: mail from addresses without an account in this department is ignored (and listed below). On: the
			sender gets a requester account with no password; send them an invite from Users so they can sign in.
		</p>
		<Switch label="Only accept mail the receiving server verified" bind:checked={requireAuth} />
		<p class="help">
			Uses the server's DMARC, DKIM and SPF results, so nobody can reply on a ticket by forging a requester's
			address. Turn off only if your mail server doesn't add Authentication-Results headers.
		</p>
		{#if requireAuth}
			<TextField
				label="Trusted server name (optional)"
				bind:value={authservId}
				error={errors.authserv_id}
				placeholder="mx.example.org"
				hint="The name your mail server puts first in its Authentication-Results headers. Empty: trust the topmost header."
				maxlength={253}
			/>
		{/if}
		<div class="form-actions">
			<Button onclick={runTest} loading={testing} disabled={!mailbox}>Test connection</Button>
			{#if mailbox}
				<Button variant="danger" onclick={() => (confirmOpen = true)}>Remove</Button>
			{/if}
			<span class="grow"></span>
			<Button type="submit" variant="primary" loading={saving}>Save incoming mail</Button>
		</div>
		{#if test}
			<p role="status" class:bad={!test.ok}>
				{test.ok ? 'Connected, signed in and opened the folder.' : `Couldn't connect: ${test.error}`}
			</p>
		{/if}
		{#if mailbox}
			<p class="help">
				{mailbox.last_polled_at ? `Last checked ${dateTime(mailbox.last_polled_at)}.` : 'Not checked yet.'}
				The test uses the saved settings, so save first.
			</p>
		{/if}
	</form>
</section>

{#if mailbox}
	<section class="card recent" aria-labelledby="recent-mail-title">
		<h2 id="recent-mail-title" class="padded-h">Recent mail</h2>
		{#if messages.length}
			<table>
				<thead>
					<tr><th>Received</th><th>From</th><th>Subject</th><th>Outcome</th></tr>
				</thead>
				<tbody>
					{#each messages as m (m.id)}
						<tr>
							<td>{dateTime(m.received_at)}</td>
							<td class="detail">{m.from}</td>
							<td>{m.subject}</td>
							<td>
								<span class="pill {m.outcome}">{outcomeLabels[m.outcome]}</span>
								{#if m.ticket_key}
									<a href="/{deptSlug}/tickets/{m.ticket_key}">{m.ticket_key}</a>
								{/if}
								{#if m.reason}<div class="detail">{m.reason}</div>{/if}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		{:else}
			<p class="muted padded-h">Nothing read yet.</p>
		{/if}
	</section>
{/if}

<ConfirmDialog
	bind:open={confirmOpen}
	title="Stop reading this mailbox?"
	description="Linnet forgets the settings and the list of recent mail. Tickets already made stay. Mail in the mailbox isn't touched."
	confirmLabel="Remove"
	danger
	onconfirm={remove}
/>

<style>
	.incoming,
	.recent {
		max-width: 760px;
		margin-top: 20px;
	}
	.incoming h2,
	.recent h2 {
		font-size: 1.1rem;
	}
	form {
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	.grow {
		flex: 1;
	}
	.bad {
		color: var(--danger);
	}
	.padded-h {
		padding: 16px 16px 8px;
		margin: 0;
	}
	.recent {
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
	.pill.created,
	.pill.replied {
		color: var(--success);
	}
	.pill.rejected {
		color: var(--danger);
	}
</style>
