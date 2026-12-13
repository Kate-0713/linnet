<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto, invalidate } from '$app/navigation';
	import { api, ApiError, ifMatch, Retryable } from '#lib/api.ts';
	import ApprovalList from '#lib/changes/ApprovalList.svelte';
	import ApproverPicker from '#lib/changes/ApproverPicker.svelte';
	import History from '#lib/changes/History.svelte';
	import {
		fieldMessages,
		initialApprovers,
		riskLabels,
		windowText,
		type Approver,
		type Change
	} from '#lib/changes.ts';
	import {
		durationText,
		endsAt,
		nextHour,
		templateEventText,
		templateNotice,
		templatePath,
		templateStatusLabels
	} from '#lib/changeTemplates.ts';
	import { can } from '#lib/departments.ts';
	import { session } from '#lib/session.svelte.ts';
	import { fromLocalInput } from '#lib/time.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ConfirmDialog from '#lib/ui/ConfirmDialog.svelte';
	import Prose from '#lib/ui/Prose.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const t = $derived(data.template);
	const base = $derived(`/${dept.slug}/changes`);
	const path = $derived(templatePath(dept.id, t.id));
	const me = $derived(session.current?.user.id ?? '');
	const canRepeat = $derived(
		t.status === 'approved' && can(dept, 'recurring.manage') && can(dept, 'change.create')
	);
	const notice = $derived(templateNotice(t));
	const showApprovals = $derived(
		t.can_set_approvers ||
			(t.approvals.length > 0 && (t.status !== 'draft' || t.approvals.some((a) => a.decision !== 'pending')))
	);
	const plans = $derived([
		{ label: 'Implementation plan', text: t.implementation_md, html: t.implementation_html },
		{ label: 'Rollback plan', text: t.rollback_md, html: t.rollback_html }
	]);

	let error = $state('');
	const message = (e: unknown) =>
		e instanceof ApiError ? fieldMessages(e.fields) || e.detail || e.message : String(e);
	const refresh = () => invalidate('linnet:change-template');

	// One dialog for everything that needs confirming.
	type Ask = {
		title: string;
		description: string;
		confirmLabel: string;
		danger?: boolean;
		comment?: string;
		/** Ask when the change is planned to start. */
		raising?: boolean;
		/** Offer these people as approvers; submittedBy marks the submitter. */
		people?: Approver[];
		submittedBy?: string;
		run: () => Promise<unknown>;
	};
	let ask = $state<Ask | null>(null);
	let asking = $state(false);
	let comment = $state('');
	let chosen = $state<string[]>([]);
	function confirmThen(next: Ask) {
		error = '';
		comment = '';
		chosen = next.people ? initialApprovers(next.people, t.approvals) : [];
		ask = next;
		asking = true;
	}
	async function confirmed() {
		try {
			await ask!.run();
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length)
				throw new ApiError(e.status, message(e), e.fields);
			throw e;
		}
	}
	// Refreshes whether or not the action worked, to show how it now stands.
	const thenRefresh = (run: () => Promise<unknown>) => async () => {
		try {
			await run();
		} finally {
			await refresh();
		}
	};

	async function withPeople(open: (people: Approver[]) => void) {
		error = '';
		try {
			open((await api<{ items: Approver[] }>('GET', `${path}/approvers`)).items);
		} catch (e) {
			error = message(e);
		}
	}

	// The versions are the ones the person was looking at, so confirming again
	// after a refusal can't act on text they haven't read.
	function submit() {
		const version = t.version;
		withPeople((people) =>
			confirmThen({
				title: 'Submit for approval?',
				description:
					'Approving it pre-approves every change raised from it, so everyone you choose has to approve.',
				confirmLabel: 'Submit for approval',
				people,
				submittedBy: me,
				run: thenRefresh(() =>
					api('POST', `${path}/submit`, { approvers: chosen }, undefined, ifMatch(version))
				)
			})
		);
	}

	function changeApprovers() {
		const version = t.version;
		const submittedBy = t.submitted_by?.id ?? '';
		withPeople((people) =>
			confirmThen({
				title: 'Change approvers',
				description: 'Anyone you keep holds on to their decision.',
				confirmLabel: 'Save approvers',
				people,
				submittedBy,
				run: thenRefresh(() =>
					api('PUT', `${path}/approvers`, { approvers: chosen }, undefined, ifMatch(version))
				)
			})
		);
	}

	function decide(decision: 'approve' | 'reject') {
		const plan_version = t.plan_version;
		const approving = decision === 'approve';
		const own = t.submitted_by?.id === me;
		confirmThen({
			title: approving ? 'Approve this template?' : 'Reject this template?',
			description: approving
				? `Changes raised from it will be scheduled without further approval.${own ? ' You submitted it: you can approve it because nobody else in the department can.' : ''}`
				: 'It goes back to draft to be reworked.',
			confirmLabel: approving ? 'Approve' : 'Reject',
			danger: !approving,
			comment: approving ? 'Comment (optional)' : 'Why are you rejecting it?',
			run: thenRefresh(() => api('POST', `${path}/decision`, { decision, comment, plan_version }))
		});
	}

	const withdraw = () => {
		const version = t.version;
		confirmThen({
			title: 'Withdraw to draft?',
			description:
				t.status === 'approved'
					? 'It loses its approval: nothing can be raised from it, and its recurring schedules wait, until it’s approved again. Changes already raised stay scheduled.'
					: 'It leaves the approval queue so you can rework it.',
			confirmLabel: 'Withdraw to draft',
			danger: t.status === 'approved',
			run: thenRefresh(() => api('POST', `${path}/withdraw`, undefined, undefined, ifMatch(version)))
		});
	};

	const remove = () =>
		confirmThen({
			title: `Delete the template ${t.name}?`,
			description: 'Changes already raised from it stay. This can’t be undone.',
			confirmLabel: 'Delete',
			danger: true,
			run: async () => {
				await api('DELETE', path);
				await goto(`${base}/templates`);
			}
		});

	let start = $state('');
	const retry = new Retryable();
	function raise() {
		start = nextHour();
		confirmThen({
			title: 'Raise a change',
			description: `It’s scheduled straight away, with no further approval, and lasts ${durationText(t.duration_minutes)}.`,
			confirmLabel: 'Raise change',
			raising: true,
			run: async () => {
				const c = await retry.run((headers) =>
					api<Change>('POST', `${path}/raise`, { planned_start: fromLocalInput(start) }, undefined, headers)
				);
				await goto(`${base}/${c.key}`);
			}
		});
	}
</script>

<svelte:head><title>{t.name} · {dept.name} · Linnet</title></svelte:head>

<nav aria-label="Breadcrumb" class="crumbs">
	<a href={base}>Changes</a><span aria-hidden="true">/</span>
	<a href="{base}/templates">Standard templates</a><span aria-hidden="true">/</span><span>{t.name}</span>
</nav>

<div class="head">
	<h1>{t.name}</h1>
	<div class="actions">
		{#if t.editable}<a class="link-button" href="{base}/templates/{t.id}/edit">Edit</a>{/if}
		{#if canRepeat}
			<a class="link-button" href="/{dept.slug}/settings/recurring?tab=changes&s=new&template={t.id}">
				Repeat
			</a>
		{/if}
		{#if t.can_raise}<Button variant="primary" onclick={raise}>Raise change</Button>{/if}
		{#if t.can_submit}<Button variant="primary" onclick={submit}>Submit for approval</Button>{/if}
		{#if t.can_decide}
			<Button variant="primary" onclick={() => decide('approve')}>Approve</Button>
			<Button onclick={() => decide('reject')}>Reject</Button>
		{/if}
		{#if t.can_withdraw}<Button onclick={withdraw}>Withdraw to draft</Button>{/if}
		{#if t.editable}<Button variant="danger" onclick={remove}>Delete</Button>{/if}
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
				<ApprovalList approvals={t.approvals} selfNote="submitted it" />
				{#if t.can_set_approvers}<div><Button onclick={changeApprovers}>Change approvers</Button></div>{/if}
			</section>
		{/if}
		<section class="card" aria-label="History">
			<h2>History</h2>
			<History first={data.events} cursor={data.nextEvents} path="{path}/events" text={templateEventText} />
		</section>
	</div>

	<aside>
		<section class="card" aria-label="Details">
			<dl>
				<dt>Status</dt>
				<dd>{templateStatusLabels[t.status]}</dd>
				<dt>Change title</dt>
				<dd>{t.title}</dd>
				<dt>Risk</dt>
				<dd>{riskLabels[t.risk]}</dd>
				<dt>Duration</dt>
				<dd>{durationText(t.duration_minutes)}</dd>
				<dt>Written by</dt>
				<dd>{t.created_by.display_name}</dd>
			</dl>
		</section>
	</aside>
</div>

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
			<ApproverPicker
				people={ask.people}
				bind:chosen
				raiser={ask.submittedBy ?? ''}
				selfNote={ask.submittedBy === me ? 'You’re submitting it' : 'Submitted it'}
			/>
		{/if}
		{#if ask.comment}
			<label class="dialog-field">
				{ask.comment}
				<textarea bind:value={comment} rows="3" maxlength="2000"></textarea>
			</label>
		{/if}
		{#if ask.raising}
			<label class="dialog-field">
				Planned start
				<input type="datetime-local" bind:value={start} required />
			</label>
			<p class="muted">
				{windowText(fromLocalInput(start), endsAt(start, t.duration_minutes))}
			</p>
		{/if}
	</ConfirmDialog>
{/if}
