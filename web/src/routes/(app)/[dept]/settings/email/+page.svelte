<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { api, ApiError } from '#lib/api.ts';
	import type { DepartmentEmail, EmailTestResult } from '#lib/email.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Switch from '#lib/ui/Switch.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import IncomingMail from './IncomingMail.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);

	let current = $state<DepartmentEmail>({
		enabled: false,
		from_name: '',
		from_address: '',
		configured: false,
		default_from_address: ''
	});
	let enabled = $state(false);
	let fromName = $state('');
	let fromAddress = $state('');
	function reset(d: DepartmentEmail) {
		current = d;
		enabled = d.enabled;
		fromName = d.from_name;
		fromAddress = d.from_address;
	}
	$effect(() => reset(data.email));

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
			reset(
				await api<DepartmentEmail>('PATCH', `/departments/${dept.id}/email`, {
					enabled,
					from_name: fromName.trim(),
					from_address: fromAddress.trim()
				})
			);
			notice = 'Saved.';
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) errors = e.fields;
			else error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			saving = false;
		}
	}

	let testing = $state(false);
	let test = $state<EmailTestResult | null>(null);
	let testError = $state('');
	async function sendTest() {
		testing = true;
		test = null;
		testError = '';
		try {
			test = await api<EmailTestResult>('POST', `/departments/${dept.id}/email/test`);
		} catch (e) {
			testError = e instanceof ApiError ? (Object.values(e.fields)[0] ?? e.detail ?? e.message) : String(e);
		} finally {
			testing = false;
		}
	}
</script>

<svelte:head><title>Email · {dept.name} · Linnet</title></svelte:head>

<PageHeader
	title="Email"
	description="Email requesters about their tickets and approvers about changes, and turn incoming mail into tickets."
/>

<form class="card padded email" onsubmit={save} aria-labelledby="outgoing-title">
	<h2 id="outgoing-title">Email to requesters</h2>
	<p class="help">
		Tell requesters by email when a technician replies to their ticket, and when it's resolved or closed.
		Internal notes are never emailed.
	</p>
	{#if !current.configured}
		<Alert>Email isn't set up yet: a system admin adds the SMTP server under Administration, General.</Alert>
	{/if}
	{#if error}<Alert>{error}</Alert>{/if}
	{#if notice}<Alert tone="success">{notice}</Alert>{/if}
	<Switch label="Email requesters about their tickets" bind:checked={enabled} />
	<div class="field-grid">
		<TextField
			label="From name"
			bind:value={fromName}
			error={errors.from_name}
			placeholder={dept.name}
			hint="Empty: the department's name."
			maxlength={100}
		/>
		<TextField
			label="From address"
			type="email"
			bind:value={fromAddress}
			error={errors.from_address}
			placeholder={current.default_from_address || 'helpdesk@example.org'}
			hint="Empty: the instance's address. Otherwise one the SMTP server may send as."
			maxlength={254}
		/>
	</div>
	<div class="form-actions">
		<Button onclick={sendTest} loading={testing} disabled={!current.configured}>Send a test to me</Button>
		<span class="grow"></span>
		<Button type="submit" variant="primary" loading={saving}>Save</Button>
	</div>
	{#if testError}<Alert>{testError}</Alert>{/if}
	{#if test}
		<p role="status" class:bad={!test.ok}>
			{test.ok ? `Sent to ${test.to}. Check it arrived (and not in spam).` : `Not sent: ${test.error}`}
		</p>
	{/if}
	<p class="help">The test uses this page's saved From, so save first. It goes to your own address.</p>
</form>

<IncomingMail
	deptId={dept.id}
	deptSlug={dept.slug}
	mailbox={data.mailbox}
	messages={data.messages}
	fromAddress={current.from_address || current.default_from_address}
/>

<style>
	.email {
		max-width: 760px;
	}
	.email h2 {
		font-size: 1.1rem;
	}
	.grow {
		flex: 1;
	}
	.bad {
		color: var(--danger);
	}
</style>
