<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { invalidate } from '$app/navigation';
	import { api, ApiError, ifMatch } from '#lib/api.ts';
	import ApproverPicker from '#lib/changes/ApproverPicker.svelte';
	import {
		approvalLabel,
		approvalNotice,
		changePath,
		changeStatusLabels,
		eventText,
		fieldMessages,
		initialApprovers,
		moveDescription,
		moveLabel,
		riskLabels,
		typeLabels,
		windowText,
		type Approver,
		type ChangeEvent,
		type ChangeFile,
		type ChangeStatus
	} from '#lib/changes.ts';
	import { can } from '#lib/departments.ts';
	import { MAX_FILE_SIZE } from '#lib/kb.ts';
	import { session } from '#lib/session.svelte.ts';
	import { formatSize, statusLabels, ticketNumber, type Status } from '#lib/tickets.ts';
	import { dateTime, relative } from '#lib/time.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import Prose from '#lib/ui/Prose.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const c = $derived(data.change);
	const base = $derived(`/${dept.slug}/changes`);
	const path = $derived(changePath(dept.id, c.number));
	// May change this one: any change, or their own. The server decides.
	const owns = $derived(
		can(dept, 'change.manage') || (can(dept, 'change.create') && c.raised_by.id === session.current?.user.id)
	);
	const canLink = $derived(owns && c.status !== 'reviewed');
	const plans = $derived([
		{ label: 'Implementation plan', text: c.implementation_md, html: c.implementation_html },
		{ label: 'Rollback plan', text: c.rollback_md, html: c.rollback_html }
	]);

	const notice = $derived(approvalNotice(c));
	// A draft only shows approvals that say why it came back.
	const showApprovals = $derived(
		c.can_set_approvers ||
			(c.approvals.length > 0 && (c.status !== 'draft' || c.approvals.some((a) => a.decision !== 'pending')))
	);

	let error = $state('');
	const message = (e: unknown) =>
		e instanceof ApiError ? fieldMessages(e.fields) || e.detail || e.message : String(e);

	const refresh = () => invalidate('linnet:change');

	/** Runs one action, then shows the change as it now is. */
	async function act(run: () => Promise<unknown>) {
		error = '';
		try {
			await run();
		} catch (e) {
			error = message(e);
		}
		await refresh();
	}

	// One dialog for status moves, approval and removing a file.
	type Ask = {
		title: string;
		description: string;
		confirmLabel: string;
		danger?: boolean;
		/** A box to type in, under this label. */
		textLabel?: string;
		/** Offer these people as approvers. */
		people?: Approver[];
		run: () => Promise<unknown>;
	};
	let ask = $state<Ask | null>(null);
	let asking = $state(false);
	let note = $state('');
	let chosen = $state<string[]>([]);
	function confirmThen(next: Ask) {
		error = '';
		note = '';
		chosen = next.people ? initialApprovers(next.people, c.approvals) : [];
		ask = next;
		asking = true;
	}
	async function confirmed() {
		try {
			await ask!.run();
		} catch (e) {
			// Say which fields are missing, not just that some are.
			if (e instanceof ApiError && Object.keys(e.fields).length)
				throw new ApiError(e.status, message(e), e.fields);
			throw e;
		} finally {
			await refresh();
		}
	}

	/** Fetches who can be asked, then opens a dialog that offers them. */
	async function withPeople(open: (people: Approver[]) => void) {
		error = '';
		try {
			open((await api<{ items: Approver[] }>('GET', `${path}/approvers`)).items);
		} catch (e) {
			error = message(e);
		}
	}

	// In each of these, the version is the one the person was looking at. It's
	// held here, so confirming again after a refusal can't act on text they
	// haven't read.
	function move(to: ChangeStatus) {
		const version = c.version;
		const from = c.status;
		const open = (people?: Approver[]) =>
			confirmThen({
				title: `${moveLabel(from, to)}?`,
				description: moveDescription(from, to),
				confirmLabel: moveLabel(from, to),
				danger: to === 'failed' || to === 'rolled_back' || (from === 'draft' && to === 'in_progress'),
				textLabel: 'Note (optional)',
				people,
				run: () =>
					api(
						'POST',
						`${path}/status`,
						{ status: to, note, approvers: people ? chosen : undefined },
						undefined,
						ifMatch(version)
					)
			});
		// Submitting, or starting an emergency change, names the approvers.
		if (to === 'awaiting_approval' || (from === 'draft' && to === 'in_progress')) withPeople(open);
		else open();
	}

	function decide(decision: 'approve' | 'reject') {
		const plan_version = c.plan_version;
		const approving = decision === 'approve';
		const own = c.raised_by.id === session.current?.user.id;
		confirmThen({
			title: approving ? 'Approve this change?' : 'Reject this change?',
			description: approving
				? `You’re approving the plan as it is now.${own ? ' You raised it: you can approve it because nobody else in the department can.' : ''}`
				: c.type === 'emergency'
					? 'It can’t be marked reviewed until the write-up is updated and approved.'
					: 'It goes back to draft to be reworked.',
			confirmLabel: approving ? 'Approve' : 'Reject',
			danger: !approving,
			textLabel: approving ? 'Comment (optional)' : 'Why are you rejecting it?',
			run: () => api('POST', `${path}/decision`, { decision, comment: note, plan_version })
		});
	}

	function changeApprovers() {
		const version = c.version;
		withPeople((people) =>
			confirmThen({
				title: 'Change approvers',
				description: 'Anyone you keep holds on to their decision.',
				confirmLabel: 'Save approvers',
				people,
				run: () => api('PUT', `${path}/approvers`, { approvers: chosen }, undefined, ifMatch(version))
			})
		);
	}

	let fileInput = $state<HTMLInputElement>();
	let uploading = $state(false);
	async function upload(list: FileList | null) {
		if (!list) return;
		uploading = true;
		await act(async () => {
			for (const f of Array.from(list)) {
				if (f.size > MAX_FILE_SIZE)
					throw new ApiError(0, `${f.name} is too large: files may be at most 25 MiB each.`);
				const form = new FormData();
				form.append('file', f, f.name);
				await api<ChangeFile>('POST', `${path}/files`, form);
			}
		});
		uploading = false;
		if (fileInput) fileInput.value = '';
	}

	const removeFile = (f: ChangeFile) =>
		confirmThen({
			title: `Remove ${f.filename}?`,
			description:
				c.status === 'scheduled'
					? 'The file is deleted, and the change goes back for approval.'
					: 'The file is deleted. This can’t be undone.',
			confirmLabel: 'Remove',
			danger: true,
			run: () => api('DELETE', `${path}/files/${f.id}`)
		});

	let ticketKey = $state('');
	async function link(event: SubmitEvent) {
		event.preventDefault();
		const number = ticketNumber(ticketKey.trim());
		if (!number) {
			error = 'Give a ticket number, such as 1042.';
			return;
		}
		await act(async () => {
			try {
				await api('POST', `${path}/tickets`, { number });
			} catch (e) {
				if (e instanceof ApiError && e.status === 404)
					throw new ApiError(404, 'There’s no ticket with that number that you can open.');
				throw e;
			}
			ticketKey = '';
		});
	}

	let extra = $state<ChangeEvent[]>([]);
	let next = $state('');
	let loadingMore = $state(false);
	$effect(() => {
		extra = [];
		next = data.nextEvents;
	});
	const events = $derived([...data.events, ...extra]);
	async function more() {
		loadingMore = true;
		try {
			const res = await api<{ items: ChangeEvent[]; next_cursor?: string }>(
				'GET',
				`${path}/events?cursor=${encodeURIComponent(next)}`
			);
			extra = [...extra, ...res.items];
			next = res.next_cursor ?? '';
		} finally {
			loadingMore = false;
		}
	}
</script>

<svelte:head><title>{c.key} {c.title} · {dept.name} · Linnet</title></svelte:head>

<main class="page">
	<nav aria-label="Breadcrumb" class="crumbs">
		<a href={base}>Changes</a><span aria-hidden="true">/</span><span>{c.key}</span>
	</nav>

	<div class="head">
		<h1>{c.title}</h1>
		<div class="actions">
			{#if c.editable}<a class="link-button" href="{base}/{c.key}/edit">Edit</a>{/if}
			{#if c.can_decide}
				<Button variant="primary" onclick={() => decide('approve')}>Approve</Button>
				<Button onclick={() => decide('reject')}>Reject</Button>
			{/if}
			{#each c.next_statuses as to (to)}
				<Button
					variant={to === 'awaiting_approval' || to === 'completed' || to === 'reviewed'
						? 'primary'
						: 'secondary'}
					onclick={() => move(to)}
				>
					{moveLabel(c.status, to)}
				</Button>
			{/each}
		</div>
	</div>

	{#if error}<Alert>{error}</Alert>{/if}
	{#if notice}<Alert tone={notice.tone}>{notice.text}</Alert>{/if}

	<div class="columns">
		<div class="main">
			{#each plans as p (p.label)}
				<section class="card" aria-label={p.label}>
					<h2>{p.label}</h2>
					{#if p.text.trim()}<Prose html={p.html} />{:else}<p class="muted">Not written yet.</p>{/if}
				</section>
			{/each}

			{#if showApprovals}
				<section class="card" aria-label="Approval">
					<h2>Approval</h2>
					{#if c.approvals.length}
						<ul>
							{#each c.approvals as a (a.approver.id)}
								<li>
									<strong>{a.approver.display_name}</strong>
									{#if a.self}<span class="muted">(raised it)</span>{/if}
									· {approvalLabel(a)}
									{#if a.decided_at}
										<span class="muted" title={dateTime(a.decided_at)}>· {relative(a.decided_at)}</span>
									{/if}
									{#if a.comment}<p class="note">{a.comment}</p>{/if}
								</li>
							{/each}
						</ul>
					{:else}
						<p class="muted">Nobody yet.</p>
					{/if}
					{#if c.can_set_approvers}<div><Button onclick={changeApprovers}>Change approvers</Button></div>{/if}
				</section>
			{/if}

			<section class="card" aria-label="History">
				<h2>History</h2>
				<ol>
					{#each events as e (e.id)}
						<li>
							<strong>{e.actor.display_name}</strong>
							{eventText(e)}
							<span class="muted" title={dateTime(e.created_at)}>· {relative(e.created_at)}</span>
							{#if e.after?.note}<p class="note">{e.after.note}</p>{/if}
							{#if e.after?.comment}<p class="note">{e.after.comment}</p>{/if}
						</li>
					{/each}
				</ol>
				{#if next}<div><Button onclick={more} loading={loadingMore}>Load more</Button></div>{/if}
			</section>
		</div>

		<aside>
			<section class="card" aria-label="Details">
				<dl>
					<dt>Status</dt>
					<dd>{changeStatusLabels[c.status]}</dd>
					<dt>Type</dt>
					<dd>{typeLabels[c.type]}</dd>
					<dt>Risk</dt>
					<dd>{riskLabels[c.risk]}</dd>
					<dt>Planned</dt>
					<dd>{windowText(c.planned_start, c.planned_end)}</dd>
					<dt>Raised by</dt>
					<dd>{c.raised_by.display_name}</dd>
					{#if c.started_at}
						<dt>Started</dt>
						<dd>
							{dateTime(c.started_at)}{#if c.started_by}
								by {c.started_by.display_name}{/if}
						</dd>
					{/if}
					{#if c.finished_at}
						<dt>Finished</dt>
						<dd>{dateTime(c.finished_at)}</dd>
					{/if}
					{#if c.reviewed_at}
						<dt>Reviewed</dt>
						<dd>{dateTime(c.reviewed_at)}</dd>
					{/if}
				</dl>
			</section>

			<section class="card" aria-label="Files">
				<h2>Files</h2>
				{#if c.files.length}
					<ul>
						{#each c.files as f (f.id)}
							<li>
								<a href="/api/v1{path}/files/{f.id}" download={f.filename}>{f.filename}</a>
								<span class="muted">{formatSize(f.size)}</span>
								{#if c.files_removable}
									<Button variant="ghost" onclick={() => removeFile(f)} aria-label="Remove {f.filename}">
										Remove
									</Button>
								{/if}
							</li>
						{/each}
					</ul>
				{:else}
					<p class="muted">None.</p>
				{/if}
				{#if c.editable}
					<label class="add">
						Add files
						<input
							bind:this={fileInput}
							type="file"
							multiple
							disabled={uploading}
							onchange={(e) => upload(e.currentTarget.files)}
						/>
					</label>
				{/if}
			</section>

			<section class="card" aria-label="Tickets">
				<h2>Tickets</h2>
				{#if data.tickets.length}
					<ul>
						{#each data.tickets as t (t.number)}
							<li>
								<a href="/{dept.slug}/tickets/{t.key}">{t.key} {t.title}</a>
								<span class="muted">{statusLabels[t.status as Status] ?? t.status}</span>
								{#if canLink}
									<Button
										variant="ghost"
										aria-label="Unlink {t.key}"
										onclick={() => act(() => api('DELETE', `${path}/tickets/${t.number}`))}
									>
										Unlink
									</Button>
								{/if}
							</li>
						{/each}
					</ul>
				{:else}
					<p class="muted">None linked.</p>
				{/if}
				{#if canLink}
					<form onsubmit={link}>
						<input
							aria-label="Ticket number to link"
							placeholder="{dept.ticket_prefix}-1042"
							bind:value={ticketKey}
						/>
						<Button type="submit" disabled={!ticketKey.trim()}>Link</Button>
					</form>
				{/if}
			</section>
		</aside>
	</div>
</main>

{#if ask}
	<ConfirmDialog
		bind:open={asking}
		title={ask.title}
		description={ask.description}
		confirmLabel={ask.confirmLabel}
		danger={ask.danger}
		onconfirm={confirmed}
	>
		{#if ask.people}
			<ApproverPicker people={ask.people} bind:chosen raiser={c.raised_by.id} />
		{/if}
		{#if ask.textLabel}
			<label class="dialog-note">
				{ask.textLabel}
				<textarea bind:value={note} rows="3" maxlength="2000"></textarea>
			</label>
		{/if}
	</ConfirmDialog>
{/if}

<style>
	.page {
		width: 100%;
		max-width: 1100px;
		margin: 0 auto;
		padding: 20px 28px 40px;
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	.crumbs {
		display: flex;
		gap: 8px;
		color: var(--muted);
	}
	.crumbs a {
		color: inherit;
	}
	.head {
		display: flex;
		justify-content: space-between;
		align-items: flex-start;
		gap: 16px;
		flex-wrap: wrap;
	}
	h1 {
		font-size: 24px;
		font-weight: 600;
		overflow-wrap: anywhere;
		min-width: 0;
	}
	h2 {
		font-size: 13px;
		font-weight: 600;
		margin: 0 0 8px;
	}
	.actions {
		display: flex;
		gap: 8px;
		flex-wrap: wrap;
	}
	.link-button {
		display: inline-flex;
		align-items: center;
		height: 40px;
		padding: 0 16px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--surface);
		color: var(--text);
		font-weight: 500;
		text-decoration: none;
	}
	.link-button:hover {
		background: var(--raised);
	}
	.columns {
		display: flex;
		gap: 24px;
		flex-wrap: wrap;
		align-items: flex-start;
	}
	.main {
		flex: 999 1 560px;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	aside {
		flex: 1 1 260px;
		display: flex;
		flex-direction: column;
		gap: 16px;
		min-width: 0;
	}
	.card {
		border: 1px solid var(--border);
		border-radius: 10px;
		background: var(--surface);
		padding: 16px 18px;
		overflow-wrap: anywhere;
	}
	dl {
		margin: 0;
	}
	dt {
		color: var(--muted);
		font-size: 12px;
	}
	dd {
		margin: 0 0 10px;
		font-weight: 500;
	}
	ul,
	ol {
		list-style: none;
		margin: 0 0 8px;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	.note {
		margin: 2px 0 0;
		padding-left: 10px;
		border-left: 2px solid var(--border-strong);
		white-space: pre-wrap;
	}
	.add {
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	form {
		display: flex;
		gap: 8px;
	}
	form input {
		flex: 1;
		min-width: 0;
		padding: 0 10px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
	}
	.dialog-note {
		display: flex;
		flex-direction: column;
		gap: 6px;
		font-weight: 500;
	}
	.dialog-note textarea {
		padding: 8px 10px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
		resize: vertical;
	}
	p {
		margin: 0;
	}
	.muted {
		color: var(--muted);
		font-weight: 400;
	}
</style>
