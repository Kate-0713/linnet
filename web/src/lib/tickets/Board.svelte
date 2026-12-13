<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { DropdownMenu } from 'bits-ui';
	import { invalidateAll } from '$app/navigation';
	import { api, ApiError, ifMatch } from '#lib/api.ts';
	import { slaFlag, statusLabels, type Status, type Ticket } from '#lib/tickets.ts';
	import { due } from '#lib/time.ts';
	import PriorityLabel from '#lib/tickets/PriorityLabel.svelte';
	import TagChip from '#lib/tickets/TagChip.svelte';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import { canMove, moveCard, moveTargets, replaceCard, type Column } from './board.ts';

	// One column per status (ADR 24). Cards move by drag and drop, or by
	// their "Move" menu (keyboard and touch); either way it's a status
	// change with If-Match, so a stale board can't overwrite someone else.
	let {
		deptId,
		base,
		q,
		initial,
		canUpdate,
		pageSize
	}: {
		deptId: string;
		base: string; // the ticket pages, e.g. /it/tickets
		q: string;
		initial: Column[];
		canUpdate: boolean;
		pageSize: number;
	} = $props();

	let columns = $state<Column[]>([]);
	$effect(() => {
		columns = initial;
	});

	let error = $state('');
	let announce = $state('');
	let dragging = $state<Ticket | null>(null);
	let over = $state<Status | null>(null);
	let busy = $state<string | null>(null); // a card being saved

	async function move(t: Ticket, to: Status) {
		if (!canMove(t.status, to) || busy) return;
		const before = columns;
		columns = moveCard(columns, t.id, to);
		error = '';
		busy = t.id;
		try {
			const updated = await api<Ticket>(
				'PATCH',
				`/departments/${deptId}/tickets/${t.number}`,
				{ status: to },
				undefined,
				ifMatch(t.version)
			);
			columns = replaceCard(columns, updated);
			announce = `${t.key} moved to ${statusLabels[to]}.`;
		} catch (e) {
			columns = before;
			if (e instanceof ApiError && e.status === 412) {
				error = `${t.key} changed since the board loaded. The board has been reloaded: check it and try again.`;
				await invalidateAll();
			} else if (e instanceof ApiError && e.status === 409) {
				error = `${t.key} can't move to ${statusLabels[to]}: ${e.detail || 'that status change isn’t allowed'}.`;
			} else {
				error = e instanceof ApiError ? e.detail || e.message : String(e);
			}
			announce = error;
		} finally {
			busy = null;
		}
	}

	function onDragStart(e: DragEvent, t: Ticket) {
		if (!canUpdate || !e.dataTransfer) return;
		dragging = t;
		e.dataTransfer.effectAllowed = 'move';
		e.dataTransfer.setData('text/plain', t.key);
	}
	function onDragOver(e: DragEvent, status: Status) {
		if (dragging && canMove(dragging.status, status)) {
			e.preventDefault();
			if (e.dataTransfer) e.dataTransfer.dropEffect = 'move';
			over = status;
		}
	}
	function onDrop(e: DragEvent, status: Status) {
		e.preventDefault();
		const t = dragging;
		dragging = null;
		over = null;
		if (t) move(t, status);
	}
	function onDragEnd() {
		dragging = null;
		over = null;
	}

	let loading = $state<Status | null>(null);
	async function more(c: Column) {
		loading = c.status;
		try {
			const params = new URLSearchParams({
				q,
				status: c.status,
				sort: 'priority',
				limit: String(pageSize),
				cursor: c.next
			});
			const res = await api<{ items: Ticket[]; next_cursor?: string }>(
				'GET',
				`/departments/${deptId}/tickets?${params}`
			);
			columns = columns.map((x) =>
				x.status === c.status
					? {
							...x,
							tickets: [...x.tickets, ...res.items.filter((n) => !x.tickets.some((o) => o.id === n.id))],
							next: res.next_cursor ?? ''
						}
					: x
			);
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			loading = null;
		}
	}

	const overdue = (t: Ticket) => !!t.due_at && new Date(t.due_at) < new Date() && t.status !== 'resolved';
</script>

{#if error}<Alert>{error}</Alert>{/if}
<p class="visually-hidden" role="status" aria-live="polite">{announce}</p>

<div class="board" class:dragging={!!dragging}>
	{#each columns as c (c.status)}
		{@const droppable = !!dragging && canMove(dragging.status, c.status)}
		<section
			class="column"
			class:droppable
			class:over={over === c.status}
			class:blocked={!!dragging && !droppable && dragging.status !== c.status}
			aria-labelledby="col-{c.status}"
			data-status={c.status}
			ondragover={(e) => onDragOver(e, c.status)}
			ondragleave={() => (over = over === c.status ? null : over)}
			ondrop={(e) => onDrop(e, c.status)}
		>
			<h2 id="col-{c.status}">
				{statusLabels[c.status]}
				<span class="count">{c.tickets.length}{c.next ? '+' : ''}</span>
			</h2>
			<ul>
				{#each c.tickets as t (t.id)}
					<li
						class="card"
						class:saving={busy === t.id}
						draggable={canUpdate && !busy}
						ondragstart={(e) => onDragStart(e, t)}
						ondragend={onDragEnd}
						data-key={t.key}
					>
						<div class="top">
							<span class="key">{t.key}</span>
							<PriorityLabel priority={t.priority} />
							{#if canUpdate && moveTargets(t.status).length}
								<DropdownMenu.Root>
									<DropdownMenu.Trigger class="move" aria-label="Move {t.key}" disabled={!!busy}>
										⋯
									</DropdownMenu.Trigger>
									<DropdownMenu.Portal>
										<DropdownMenu.Content class="menu" align="end" sideOffset={4}>
											<DropdownMenu.Group>
												<DropdownMenu.GroupHeading class="menu-heading">Move to</DropdownMenu.GroupHeading>
												{#each moveTargets(t.status) as s (s)}
													<DropdownMenu.Item class="menu-item" onSelect={() => move(t, s)}>
														{statusLabels[s]}
													</DropdownMenu.Item>
												{/each}
											</DropdownMenu.Group>
										</DropdownMenu.Content>
									</DropdownMenu.Portal>
								</DropdownMenu.Root>
							{/if}
						</div>
						<a class="title" href="{base}/{t.key}">{t.title}</a>
						<div class="meta">
							<span class:muted={!t.assignee}>{t.assignee?.display_name ?? 'Unassigned'}</span>
							{#if t.due_at}<span class:overdue={overdue(t)}>Due {due(t.due_at)}</span>{/if}
							{#if slaFlag(t) === 'missed'}<span class="flag danger">SLA missed</span>
							{:else if slaFlag(t) === 'at_risk'}<span class="flag warn">SLA at risk</span>{/if}
						</div>
						{#if t.tags?.length}
							<div class="tags">
								{#each t.tags as g (g.id)}<TagChip tag={g} />{/each}
							</div>
						{/if}
					</li>
				{:else}
					<li class="empty">No tickets</li>
				{/each}
			</ul>
			{#if c.next}
				<div class="more">
					<Button onclick={() => more(c)} loading={loading === c.status}>Load more</Button>
				</div>
			{/if}
		</section>
	{/each}
</div>

<style>
	.board {
		display: grid;
		grid-auto-flow: column;
		grid-auto-columns: minmax(180px, 1fr);
		gap: 12px;
		overflow-x: auto;
		align-items: start;
		padding-bottom: 8px;
	}
	.column {
		background: var(--raised);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		padding: 10px;
		min-height: 200px;
		transition:
			opacity 0.15s,
			border-color 0.15s;
	}
	.column.droppable {
		border-style: dashed;
		border-color: var(--accent);
	}
	.column.over {
		background: var(--accent-soft);
	}
	.column.blocked {
		opacity: 0.5;
	}
	h2 {
		display: flex;
		align-items: center;
		justify-content: space-between;
		font-size: 13px;
		font-weight: 600;
		margin: 2px 4px 10px;
	}
	.count {
		color: var(--muted);
		font-weight: 500;
		font-variant-numeric: tabular-nums;
	}
	ul {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	.card {
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		padding: 8px 10px;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	.card[draggable='true'] {
		cursor: grab;
	}
	.card.saving {
		opacity: 0.6;
	}
	.top {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.key {
		font-size: 12px;
		color: var(--muted);
		font-variant-numeric: tabular-nums;
		flex: 1;
	}
	.top :global(.move) {
		border: 0;
		background: transparent;
		color: var(--muted);
		border-radius: 4px;
		width: 26px;
		height: 22px;
		cursor: pointer;
	}
	.top :global(.move:hover),
	.top :global(.move:focus-visible) {
		background: var(--border);
		color: var(--text);
	}
	.title {
		font-weight: 500;
		color: var(--text);
		text-decoration: none;
		overflow-wrap: anywhere;
	}
	.title:hover {
		text-decoration: underline;
	}
	.meta {
		display: flex;
		flex-wrap: wrap;
		gap: 4px 10px;
		font-size: 12px;
		color: var(--muted);
	}
	.muted {
		color: var(--muted);
	}
	.overdue {
		color: var(--danger);
		font-weight: 500;
	}
	.flag.danger {
		color: var(--danger);
	}
	.flag.warn {
		color: var(--warn);
	}
	.tags {
		display: flex;
		flex-wrap: wrap;
		gap: 4px;
	}
	.empty {
		color: var(--muted);
		font-size: 13px;
		padding: 8px 4px;
	}
	.more {
		margin-top: 8px;
		display: flex;
		justify-content: center;
	}
</style>
