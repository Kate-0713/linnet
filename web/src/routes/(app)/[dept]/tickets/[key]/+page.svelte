<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { DropdownMenu } from 'bits-ui';
	import { tick } from 'svelte';
	import { invalidate } from '$app/navigation';
	import { api, ApiError, ifMatch, Retryable } from '#lib/api.ts';
	import { can } from '#lib/departments.ts';
	import { initials, session } from '#lib/session.svelte.ts';
	import {
		describeEvent,
		formatSize,
		isDone,
		levelLabels,
		manualStatuses,
		matrixPriority,
		priorityLabels,
		slaState,
		statusLabels,
		type Level,
		type Message,
		type Priority,
		type Status,
		type Ticket,
		type TicketEvent
	} from '#lib/tickets.ts';
	import { dateTime, fromLocalInput, relative, toLocalInput } from '#lib/time.ts';
	import StatusPill from '#lib/tickets/StatusPill.svelte';
	import PriorityLabel from '#lib/tickets/PriorityLabel.svelte';
	import TagChip from '#lib/tickets/TagChip.svelte';
	import { formatMins } from '#lib/sla.ts';
	import Button from '#lib/ui/Button.svelte';
	import Alert from '#lib/ui/Alert.svelte';
	import Prose from '#lib/ui/Prose.svelte';
	import TicketArticles from '#lib/kb/TicketArticles.svelte';
	import { unshareableLink } from '#lib/kb.ts';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const t = $derived(data.ticket);
	const me = $derived(session.current?.user.id ?? '');
	const api_base = $derived(`/departments/${dept.id}/tickets/${t.number}`);

	const canUpdate = $derived(can(dept, 'ticket.update'));
	const canAssign = $derived(can(dept, 'ticket.assign'));
	const canNote = $derived(can(dept, 'ticket.note'));
	const canReply = $derived(
		can(dept, 'ticket.reply') || (t.requester.id === me && can(dept, 'ticket.reply_own'))
	);
	const closed = $derived(t.status === 'closed');
	// Tags are staff-only: t.tags is absent for anyone who may not see them.
	const canTag = $derived(canUpdate && t.tags !== undefined && !closed);
	const tagIds = $derived(new Set((t.tags ?? []).map((g) => g.id)));
	function toggleTag(id: string, on: boolean) {
		const next = new Set(tagIds);
		if (on) next.add(id);
		else next.delete(id);
		patch({ tag_ids: [...next] });
	}

	// One timeline: the description, messages, and history lines.
	type Item =
		| { kind: 'message'; at: string; message: Message; description?: false }
		| { kind: 'description'; at: string }
		| { kind: 'event'; at: string; event: TicketEvent; text: string };
	const names = $derived(
		new Map(
			[...data.people, t.requester, ...(t.assignee ? [t.assignee] : [])].map((p) => [p.id, p.display_name])
		)
	);
	const timeline = $derived.by(() => {
		const items: Item[] = [{ kind: 'description', at: t.created_at }];
		for (const m of data.messages) items.push({ kind: 'message', at: m.created_at, message: m });
		for (const e of data.events) {
			const text = describeEvent(e, (id) => names.get(id));
			if (text) items.push({ kind: 'event', at: e.created_at, event: e, text });
		}
		return items.sort((a, b) => a.at.localeCompare(b.at));
	});

	let error = $state('');
	let saving = $state(false);

	async function refresh() {
		await invalidate('linnet:ticket');
	}

	function fail(e: unknown) {
		if (e instanceof ApiError && e.status === 412) {
			error =
				'Someone else changed this ticket while you had it open. It has been reloaded: check it and try again.';
			return;
		}
		error = e instanceof ApiError ? (Object.values(e.fields)[0] ?? e.detail ?? e.message) : String(e);
	}

	async function patch(body: Record<string, unknown>) {
		error = '';
		saving = true;
		try {
			// Only if nobody changed it since this page loaded (ADR 22).
			await api<Ticket>('PATCH', api_base, body, undefined, ifMatch(t.version));
			await refresh();
		} catch (e) {
			fail(e);
			await refresh();
		} finally {
			saving = false;
		}
	}

	// Composer.
	let mode = $state<'reply' | 'note'>('reply');
	$effect(() => {
		if (!canReply && canNote) mode = 'note';
	});
	let body = $state('');
	let files = $state<File[]>([]);
	let setStatus = $state('');
	let sending = $state(false);
	// A send retried after a dropped connection keeps its Idempotency-Key,
	// so it can't post twice.
	const sendRetry = new Retryable();
	let fileInput: HTMLInputElement | undefined = $state();
	const MAX_FILES = 10;
	const MAX_SIZE = 25 * 1024 * 1024;

	function addFiles(list: FileList | null) {
		if (!list) return;
		const next = [...files, ...Array.from(list)];
		const big = next.find((f) => f.size > MAX_SIZE);
		if (big) {
			error = `${big.name} is too large: files may be at most 25 MiB each.`;
			return;
		}
		if (next.length > MAX_FILES) {
			error = `At most ${MAX_FILES} files per message.`;
			return;
		}
		error = '';
		files = next;
		if (fileInput) fileInput.value = '';
	}

	let textarea: HTMLTextAreaElement | undefined = $state();
	async function insert(markdown: string) {
		const start = textarea?.selectionStart ?? body.length;
		const end = textarea?.selectionEnd ?? start;
		body = body.slice(0, start) + markdown + body.slice(end);
		await tick();
		textarea?.focus();
		textarea?.setSelectionRange(start + markdown.length, start + markdown.length);
	}

	async function send(event: SubmitEvent) {
		event.preventDefault();
		if (!body.trim() && files.length === 0) return;
		error = '';
		// A note's text carries over to the Reply tab: don't send requesters
		// a staff article's title that way.
		const hidden = mode === 'reply' ? unshareableLink(body, data.articles) : undefined;
		if (hidden) {
			error = `This reply links to “${hidden.title}”, which requesters can’t open. Remove the link to send it.`;
			return;
		}
		sending = true;
		const message: Record<string, unknown> = {
			body_md: body,
			visibility: mode === 'note' ? 'internal' : 'public'
		};
		if (mode === 'reply' && setStatus) message.status = setStatus;
		// A status change is based on what this page shows: only if it's
		// still current. A plain reply or note goes in regardless.
		const cond = message.status ? ifMatch(t.version) : {};
		try {
			await sendRetry.run(async (idem) => {
				const headers = { ...cond, ...idem };
				if (files.length) {
					// The message part first, as a plain field: the server checks it
					// before taking files, and rejects it if it looks like a file
					// (which a Blob would, with the filename "blob").
					const form = new FormData();
					form.append('message', JSON.stringify(message));
					for (const f of files) form.append('files', f, f.name);
					await api('POST', `${api_base}/messages`, form, undefined, headers);
				} else {
					await api('POST', `${api_base}/messages`, message, undefined, headers);
				}
			});
			body = '';
			files = [];
			setStatus = '';
			await refresh();
		} catch (e) {
			fail(e);
		} finally {
			sending = false;
		}
	}

	const levels = (Object.keys(levelLabels) as Level[]).map((l) => ({ value: l, label: levelLabels[l] }));
	const technicians = $derived(data.people.filter((p) => p.technician));
	const statusChoices = $derived(manualStatuses(t.status));
	const attachmentURL = (id: string) => `/api/v1${api_base}/attachments/${id}`;
</script>

<svelte:head><title>{t.key}: {t.title} · Linnet</title></svelte:head>

<main class="page">
	<nav aria-label="Breadcrumb" class="crumbs">
		<a href="/{dept.slug}/tickets">{dept.name}</a><span aria-hidden="true">/</span><span>{t.key}</span>
	</nav>

	<div class="head">
		<div class="heading">
			<div class="meta">
				{t.key}
				<StatusPill status={t.status} />
				{#if t.catch_up}<span class="tag warn">Catch-up</span>{/if}
			</div>
			<h1>{t.title}</h1>
		</div>
		<div class="actions">
			{#if canAssign && !closed && t.assignee?.id !== me && technicians.some((p) => p.id === me)}
				<Button onclick={() => patch({ assignee_id: me })} disabled={saving}>Assign to me</Button>
			{/if}
			{#if canUpdate && statusChoices.length}
				<DropdownMenu.Root>
					<DropdownMenu.Trigger class="status-trigger">Set status</DropdownMenu.Trigger>
					<DropdownMenu.Portal>
						<DropdownMenu.Content class="menu" align="end" sideOffset={6}>
							{#each statusChoices as s (s)}
								<DropdownMenu.Item class="menu-item" onSelect={() => patch({ status: s })}>
									{statusLabels[s]}
								</DropdownMenu.Item>
							{/each}
						</DropdownMenu.Content>
					</DropdownMenu.Portal>
				</DropdownMenu.Root>
			{/if}
			{#if canUpdate && !isDone(t.status)}
				<Button variant="primary" onclick={() => patch({ status: 'resolved' })} disabled={saving}>
					Resolve
				</Button>
			{/if}
		</div>
	</div>

	{#if error}<Alert>{error}</Alert>{/if}

	<div class="columns">
		<section class="timeline" aria-label="Conversation">
			{#each timeline as item (item.kind === 'description' ? 'd' : item.kind === 'message' ? item.message.id : item.event.id)}
				{#if item.kind === 'description'}
					<article class="message">
						<header>
							<span class="avatar" aria-hidden="true">{initials(t.requester.display_name)}</span>
							<strong>{t.requester.display_name}</strong>
							<span class="when" title={dateTime(t.created_at)}>Requester · {dateTime(t.created_at)}</span>
						</header>
						{#if t.description_md.trim()}
							<Prose html={t.description_html} />
						{:else}
							<p class="muted">No description.</p>
						{/if}
					</article>
				{:else if item.kind === 'message'}
					{@const m = item.message}
					<article class="message" class:note={m.visibility === 'internal'}>
						<header>
							<span class="avatar" aria-hidden="true">{initials(m.author.display_name)}</span>
							<strong>{m.author.display_name}</strong>
							<span class="when" title={dateTime(m.created_at)}>{relative(m.created_at)}</span>
							{#if m.visibility === 'internal'}
								<span class="note-label">
									<svg
										width="13"
										height="13"
										viewBox="0 0 24 24"
										fill="none"
										stroke="currentColor"
										stroke-width="2.2"
										aria-hidden="true"
									>
										<rect x="4" y="11" width="16" height="10" rx="2" /><path d="M8 11V7a4 4 0 0 1 8 0v4" />
									</svg>
									Internal note · not visible to the requester
								</span>
							{/if}
						</header>
						{#if m.body_md.trim()}<Prose html={m.body_html} />{/if}
						{#if m.attachments.length}
							<ul class="files" aria-label="Attachments">
								{#each m.attachments as a (a.id)}
									<li>
										<a href={attachmentURL(a.id)} download={a.filename}>
											<svg
												width="14"
												height="14"
												viewBox="0 0 24 24"
												fill="none"
												stroke="currentColor"
												stroke-width="2"
												aria-hidden="true"
											>
												<path
													d="M21 12.5 12.5 21a6 6 0 0 1-8.5-8.5L12.5 4a4 4 0 0 1 5.7 5.7L9.6 18.3a2 2 0 0 1-2.8-2.8l8-8"
												/>
											</svg>
											{a.filename}<span class="muted">{formatSize(a.size)}</span>
										</a>
									</li>
								{/each}
							</ul>
						{/if}
					</article>
				{:else}
					<p class="event"><span title={dateTime(item.at)}>{item.text} · {relative(item.at)}</span></p>
				{/if}
			{/each}

			{#if closed}
				<p class="closed">This ticket is closed. Raise a new ticket if the problem comes back.</p>
			{:else if canReply || canNote}
				<form class="composer" class:note={mode === 'note'} onsubmit={send}>
					{#if canReply && canNote}
						<div class="tabs" role="tablist" aria-label="Message type">
							<button
								type="button"
								role="tab"
								aria-selected={mode === 'reply'}
								class:active={mode === 'reply'}
								onclick={() => (mode = 'reply')}
							>
								Reply
							</button>
							<button
								type="button"
								role="tab"
								aria-selected={mode === 'note'}
								class:active={mode === 'note'}
								onclick={() => (mode = 'note')}
							>
								Internal note
							</button>
						</div>
					{/if}
					<label for="message-body" class="visually-hidden">
						{mode === 'note' ? 'Internal note' : 'Reply'}
					</label>
					<textarea
						id="message-body"
						bind:this={textarea}
						bind:value={body}
						rows="5"
						placeholder={mode === 'note'
							? 'Only technicians will see this note…'
							: t.requester.id === me
								? 'Add a reply…'
								: `Reply to ${t.requester.display_name}…`}></textarea>
					{#if files.length}
						<ul class="files pending" aria-label="Files to send">
							{#each files as f, i (f.name + i)}
								<li>
									{f.name}<span class="muted">{formatSize(f.size)}</span>
									<button
										type="button"
										class="remove"
										aria-label="Remove {f.name}"
										onclick={() => (files = files.filter((_, j) => j !== i))}
									>
										×
									</button>
								</li>
							{/each}
						</ul>
					{/if}
					<div class="composer-bar">
						<label class="attach">
							<input
								bind:this={fileInput}
								type="file"
								multiple
								onchange={(e) => addFiles(e.currentTarget.files)}
							/>
							<svg
								width="14"
								height="14"
								viewBox="0 0 24 24"
								fill="none"
								stroke="currentColor"
								stroke-width="2"
								aria-hidden="true"
							>
								<path
									d="M21 12.5 12.5 21a6 6 0 0 1-8.5-8.5L12.5 4a4 4 0 0 1 5.7 5.7L9.6 18.3a2 2 0 0 1-2.8-2.8l8-8"
								/>
							</svg>
							Attach
						</label>
						<span class="muted small">Markdown supported</span>
						<span class="spacer"></span>
						{#if mode === 'reply' && canUpdate && statusChoices.length}
							<label class="small muted">
								and set to
								<select bind:value={setStatus}>
									<option value="">Keep {statusLabels[t.status].toLowerCase()}</option>
									{#each statusChoices as s (s)}<option value={s}>{statusLabels[s]}</option>{/each}
								</select>
							</label>
						{/if}
						<Button
							type="submit"
							variant="primary"
							loading={sending}
							disabled={!body.trim() && files.length === 0}
						>
							{mode === 'note' ? 'Add internal note' : 'Send reply'}
						</Button>
					</div>
				</form>
			{/if}
		</section>

		<aside aria-label="Details" class="details">
			<dl>
				<dt>Status</dt>
				<dd>
					{#if canUpdate && statusChoices.length}
						<select
							aria-label="Status"
							value={t.status}
							onchange={(e) => patch({ status: e.currentTarget.value })}
							disabled={saving}
						>
							<option value={t.status}>{statusLabels[t.status]}</option>
							{#each statusChoices as s (s)}<option value={s}>{statusLabels[s]}</option>{/each}
						</select>
					{:else}<StatusPill status={t.status} />{/if}
				</dd>

				<dt>Priority</dt>
				<dd>
					{#if canUpdate}
						<select
							aria-label="Priority"
							value={t.priority_overridden ? t.priority : ''}
							onchange={(e) => patch({ priority: e.currentTarget.value || null })}
							disabled={saving}
						>
							<option value="">
								{priorityLabels[matrixPriority(t.impact, t.urgency)]} (from impact × urgency)
							</option>
							{#each Object.keys(priorityLabels) as p (p)}<option value={p}>
									{priorityLabels[p as Priority]}
								</option>{/each}
						</select>
					{:else}<PriorityLabel priority={t.priority} />{/if}
					{#if !t.priority_overridden}<span class="hint">From impact × urgency</span>{/if}
				</dd>

				<dt>Impact</dt>
				<dd>
					{#if canUpdate}
						<select
							aria-label="Impact"
							value={t.impact}
							onchange={(e) => patch({ impact: e.currentTarget.value })}
							disabled={saving}
						>
							{#each levels as l (l.value)}<option value={l.value}>{l.label}</option>{/each}
						</select>
					{:else}{levelLabels[t.impact]}{/if}
				</dd>

				<dt>Urgency</dt>
				<dd>
					{#if canUpdate}
						<select
							aria-label="Urgency"
							value={t.urgency}
							onchange={(e) => patch({ urgency: e.currentTarget.value })}
							disabled={saving}
						>
							{#each levels as l (l.value)}<option value={l.value}>{l.label}</option>{/each}
						</select>
					{:else}{levelLabels[t.urgency]}{/if}
				</dd>

				<dt>Assignee</dt>
				<dd>
					{#if canAssign && !closed}
						<select
							aria-label="Assignee"
							value={t.assignee?.id ?? ''}
							onchange={(e) => patch({ assignee_id: e.currentTarget.value || null })}
							disabled={saving}
						>
							<option value="">Unassigned</option>
							{#if t.assignee && !technicians.some((p) => p.id === t.assignee?.id)}
								<option value={t.assignee.id}>{t.assignee.display_name}</option>
							{/if}
							{#each technicians as p (p.id)}<option value={p.id}>{p.display_name}</option>{/each}
						</select>
					{:else}{t.assignee?.display_name ?? 'Unassigned'}{/if}
				</dd>

				<dt>Requester</dt>
				<dd>{t.requester.display_name}<span class="hint">{t.requester.username}</span></dd>

				<dt>Category</dt>
				<dd>
					{#if canUpdate && (data.categories.length || t.category)}
						<select
							aria-label="Category"
							value={t.category?.id ?? ''}
							onchange={(e) => patch({ category_id: e.currentTarget.value || null })}
							disabled={saving}
						>
							<option value="">None</option>
							{#if t.category && !data.categories.some((c) => c.id === t.category?.id)}
								<option value={t.category.id}>{t.category.name}</option>
							{/if}
							{#each data.categories as c (c.id)}<option value={c.id}>{c.name}</option>{/each}
						</select>
					{:else}{t.category?.name ?? 'None'}{/if}
				</dd>

				{#if t.tags !== undefined}
					<dt>Tags</dt>
					<dd class="tags">
						{#each t.tags as g (g.id)}<TagChip tag={g} />{/each}
						{#if canTag && data.tags.some((g) => !g.archived)}
							<DropdownMenu.Root>
								<DropdownMenu.Trigger class="tag-trigger" disabled={saving}>
									{t.tags.length ? 'Edit' : 'Add tags'}
								</DropdownMenu.Trigger>
								<DropdownMenu.Portal>
									<DropdownMenu.Content class="menu" align="end" sideOffset={6}>
										{#each data.tags.filter((g) => !g.archived) as g (g.id)}
											<DropdownMenu.CheckboxItem
												class="menu-item"
												closeOnSelect={false}
												checked={tagIds.has(g.id)}
												onCheckedChange={(on) => toggleTag(g.id, on)}
											>
												{#snippet children({ checked })}
													<span class="check" aria-hidden="true">{checked ? '✓' : ''}</span>
													<TagChip tag={g} />
												{/snippet}
											</DropdownMenu.CheckboxItem>
										{/each}
									</DropdownMenu.Content>
								</DropdownMenu.Portal>
							</DropdownMenu.Root>
						{:else if !t.tags.length}
							<span class="muted">None</span>
						{/if}
					</dd>
				{/if}

				{#if t.tags !== undefined}
					<dt>SLA policy</dt>
					<dd class:muted={!t.sla_policy}>{t.sla_policy?.name ?? 'None'}</dd>
					{#each [['First response', t.sla?.response], ['Resolution', t.sla?.resolution]] as const as [label, timer] (label)}
						{@const st = slaState(timer)}
						{#if timer && st}
							<dt>{label}</dt>
							<dd class="sla {st}">
								{#if st === 'met'}
									Met {timer.stopped_at ? relative(timer.stopped_at) : ''}
								{:else if st === 'missed'}
									Missed{timer.breached_at ? ` (due ${dateTime(timer.breached_at)})` : ''}
								{:else if st === 'paused'}
									Paused while waiting
								{:else if timer.due_at}
									Due {dateTime(timer.due_at)}{st === 'at_risk' ? ' (at risk)' : ''}
								{/if}
								<span class="hint">
									{formatMins(timer.elapsed_mins)} of {formatMins(timer.target_mins ?? 0)}
								</span>
							</dd>
						{/if}
					{/each}
				{/if}

				<dt>Due</dt>
				<dd>
					{#if canUpdate}
						<input
							aria-label="Due"
							type="datetime-local"
							value={toLocalInput(t.due_at)}
							onchange={(e) => patch({ due_at: fromLocalInput(e.currentTarget.value) })}
							disabled={saving}
						/>
					{:else}{t.due_at ? dateTime(t.due_at) : 'None'}{/if}
				</dd>

				<dt>Created</dt>
				<dd>{dateTime(t.created_at)}</dd>
				<dt>Updated</dt>
				<dd>{relative(t.updated_at)}</dd>
				{#if t.schedule_id || t.template_id}
					<dt>Recurring</dt>
					<dd>Raised by a schedule{t.catch_up ? ', for missed runs' : ''}</dd>
				{/if}
			</dl>
			{#if data.articles.length || (canUpdate && !closed)}
				{#key t.id}
					<TicketArticles
						{dept}
						ticket={t.number}
						links={data.articles}
						editable={canUpdate && !closed}
						composing={closed
							? null
							: can(dept, 'ticket.reply') && mode === 'reply'
								? 'reply'
								: canNote && mode === 'note'
									? 'note'
									: null}
						oninsert={insert}
						onchange={refresh}
					/>
				{/key}
			{/if}
		</aside>
	</div>
</main>

<style>
	.page {
		width: 100%;
		max-width: 1240px;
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
	.heading {
		display: flex;
		flex-direction: column;
		gap: 8px;
		min-width: 0;
	}
	.meta {
		display: flex;
		align-items: center;
		gap: 10px;
		color: var(--muted);
	}
	h1 {
		font-size: 24px;
		font-weight: 600;
		overflow-wrap: anywhere;
	}
	.actions {
		display: flex;
		gap: 8px;
		flex-wrap: wrap;
	}
	/* Bits renders the trigger, so the class reaches it unscoped. */
	.actions :global(.status-trigger) {
		height: 40px;
		padding: 0 16px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--surface);
		color: var(--text);
		font-weight: 500;
		cursor: pointer;
	}
	.actions :global(.status-trigger:hover) {
		background: var(--raised);
	}
	.columns {
		display: flex;
		gap: 24px;
		flex-wrap: wrap;
		align-items: flex-start;
	}
	.timeline {
		flex: 999 1 560px;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	.message {
		border: 1px solid var(--border);
		border-radius: 10px;
		background: var(--surface);
		padding: 16px 18px;
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	.message.note {
		background: var(--note-bg);
		border-color: var(--note-border);
	}
	.message header {
		display: flex;
		align-items: center;
		gap: 10px;
		flex-wrap: wrap;
	}
	.avatar {
		width: 28px;
		height: 28px;
		border-radius: 50%;
		background: var(--accent-soft);
		color: var(--accent-strong);
		display: grid;
		place-items: center;
		font-size: 12px;
		font-weight: 600;
	}
	.when,
	.muted,
	.hint {
		color: var(--muted);
	}
	.note-label {
		margin-left: auto;
		display: inline-flex;
		align-items: center;
		gap: 6px;
		font-size: 12px;
		font-weight: 600;
		color: var(--note-text);
	}
	.files {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-wrap: wrap;
		gap: 8px;
	}
	.files a,
	.files.pending li {
		display: inline-flex;
		align-items: center;
		gap: 8px;
		padding: 6px 10px;
		border: 1px solid var(--border);
		border-radius: var(--radius);
		background: var(--raised);
		color: var(--text);
		font-size: 13px;
		text-decoration: none;
	}
	.remove {
		border: 0;
		background: transparent;
		cursor: pointer;
		font-size: 16px;
		line-height: 1;
		color: var(--muted);
	}
	.event {
		margin: 0;
		padding: 0 6px;
		font-size: 13px;
		color: var(--muted);
	}
	.closed {
		padding: 14px 18px;
		border-radius: 10px;
		background: var(--raised);
		color: var(--muted);
		margin: 0;
	}
	.composer {
		border: 1px solid var(--border-strong);
		border-radius: 10px;
		background: var(--surface);
		overflow: hidden;
	}
	.composer.note {
		background: var(--note-bg);
		border-color: var(--note-border);
	}
	.tabs {
		display: flex;
		gap: 4px;
		padding: 8px 8px 0;
		border-bottom: 1px solid var(--border);
	}
	.tabs button {
		padding: 8px 12px;
		border: 0;
		border-bottom: 2px solid transparent;
		background: transparent;
		color: var(--muted);
		font-weight: 500;
		cursor: pointer;
	}
	.tabs button.active {
		color: var(--text);
		border-bottom-color: var(--accent);
	}
	.composer.note .tabs button.active {
		color: var(--note-text);
		border-bottom-color: var(--note-text);
	}
	textarea {
		display: block;
		width: 100%;
		padding: 12px 14px;
		border: 0;
		outline: 0;
		background: transparent;
		resize: vertical;
		line-height: 1.5;
	}
	.composer .files {
		padding: 0 14px 4px;
	}
	.composer-bar {
		display: flex;
		align-items: center;
		gap: 10px;
		padding: 10px 14px;
		flex-wrap: wrap;
	}
	.attach {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		height: 34px;
		padding: 0 10px;
		border-radius: var(--radius);
		border: 1px solid var(--border);
		background: var(--surface);
		cursor: pointer;
	}
	.attach:focus-within {
		outline: 2px solid var(--focus);
	}
	.attach input {
		position: absolute;
		width: 1px;
		height: 1px;
		opacity: 0;
	}
	.small {
		font-size: 13px;
	}
	.spacer {
		flex: 1;
	}
	select,
	input[type='datetime-local'] {
		height: 34px;
		padding: 0 8px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
		max-width: 100%;
	}
	.details {
		flex: 1 1 280px;
		max-width: 360px;
		border: 1px solid var(--border);
		border-radius: 10px;
		background: var(--surface);
		padding: 6px 18px;
	}
	dl {
		margin: 0;
		display: grid;
		grid-template-columns: minmax(0, 1fr) minmax(0, 1.8fr);
		column-gap: 12px;
	}
	dt,
	dd {
		padding: 10px 0;
		border-bottom: 1px solid var(--border);
	}
	dt:last-of-type,
	dd:last-of-type {
		border-bottom: 0;
	}
	dt {
		color: var(--muted);
	}
	dd {
		margin: 0;
		font-weight: 500;
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 2px;
		min-width: 0;
	}
	dd .hint {
		font-size: 12px;
		font-weight: 400;
	}
	dd select,
	dd input {
		width: 100%;
	}
	.tag.warn {
		font-size: 12px;
		padding: 1px 6px;
		border-radius: 4px;
		background: var(--warn-soft);
		color: var(--warn);
	}
	dd.tags {
		flex-direction: row;
		flex-wrap: wrap;
		align-items: center;
		gap: 4px;
	}
	:global(.tag-trigger) {
		font: inherit;
		font-size: 12px;
		padding: 1px 8px;
		border: 1px dashed var(--border-strong);
		border-radius: 999px;
		background: transparent;
		color: var(--muted);
		cursor: pointer;
	}
	:global(.tag-trigger:hover) {
		color: var(--text);
		border-color: var(--muted);
	}
	.check {
		width: 1em;
		text-align: center;
		color: var(--accent);
	}
	.sla.at_risk {
		color: var(--warn);
	}
	.sla.missed {
		color: var(--danger);
	}
	.sla.met {
		color: var(--success);
	}
	.sla.paused {
		color: var(--muted);
	}
</style>
