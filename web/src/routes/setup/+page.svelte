<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import { session } from '#lib/session.svelte.ts';
	import { suggestPrefix, suggestSlug } from '#lib/slug.ts';
	import AuthLayout from '#lib/ui/AuthLayout.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Alert from '#lib/ui/Alert.svelte';

	let token = $state('');
	let displayName = $state('');
	let username = $state('');
	let email = $state('');
	let password = $state('');
	let confirm = $state('');
	let deptName = $state('IT');
	let slug = $state('');
	let prefix = $state('');
	// The slug and prefix follow the name until someone edits them.
	let slugEdited = $state(false);
	let prefixEdited = $state(false);
	const shownSlug = $derived(slugEdited ? slug : suggestSlug(deptName));
	const shownPrefix = $derived(prefixEdited ? prefix : suggestPrefix(deptName));

	let error = $state('');
	let fields = $state<Record<string, string>>({});
	let busy = $state(false);

	onMount(async () => {
		const s = await api<{ needed: boolean }>('GET', '/setup');
		if (!s.needed) await goto('/login', { replaceState: true });
	});

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		error = '';
		fields = {};
		if (password !== confirm) {
			fields = { confirm: "The passwords don't match." };
			return;
		}
		busy = true;
		try {
			await api('POST', '/setup', {
				setup_token: token.trim(),
				username,
				email,
				display_name: displayName,
				password,
				department: { name: deptName, slug: shownSlug, ticket_prefix: shownPrefix }
			});
			await session.load();
			await goto('/', { replaceState: true });
		} catch (e) {
			if (e instanceof ApiError) {
				fields = e.fields;
				error = Object.keys(e.fields).length ? 'Please fix the fields below.' : e.message;
			} else {
				error = String(e);
			}
		} finally {
			busy = false;
		}
	}
</script>

<AuthLayout title="Set up Linnet" subtitle="Create the first administrator and department." width={520}>
	{#if error}<Alert>{error}</Alert>{/if}
	<form onsubmit={submit} class="form">
		<TextField
			label="Setup token"
			bind:value={token}
			error={fields.setup_token}
			hint="Printed in the server log when Linnet starts."
			autocomplete="off"
			required
		/>
		<fieldset>
			<legend>Your account</legend>
			<TextField
				label="Your name"
				bind:value={displayName}
				error={fields.display_name}
				autocomplete="name"
				required
			/>
			<div class="row">
				<TextField
					label="Username"
					bind:value={username}
					error={fields.username}
					autocomplete="username"
					autocapitalize="none"
					required
				/>
				<TextField
					label="Email (optional)"
					type="email"
					bind:value={email}
					error={fields.email}
					autocomplete="email"
				/>
			</div>
			<div class="row">
				<TextField
					label="Password"
					type="password"
					bind:value={password}
					error={fields.password}
					hint="At least 12 characters."
					autocomplete="new-password"
					required
				/>
				<TextField
					label="Confirm password"
					type="password"
					bind:value={confirm}
					error={fields.confirm}
					autocomplete="new-password"
					required
				/>
			</div>
		</fieldset>
		<fieldset>
			<legend>First department</legend>
			<TextField label="Name" bind:value={deptName} error={fields['department.name']} required />
			<div class="row">
				<TextField
					label="Web address"
					value={shownSlug}
					oninput={(e) => ((slug = e.currentTarget.value), (slugEdited = true))}
					error={fields['department.slug']}
					hint="Used in links, like /{shownSlug || 'it'}/tickets"
					autocapitalize="none"
					required
				/>
				<TextField
					label="Ticket prefix"
					value={shownPrefix}
					oninput={(e) => ((prefix = e.currentTarget.value.toUpperCase()), (prefixEdited = true))}
					error={fields['department.ticket_prefix']}
					hint="Tickets are numbered {shownPrefix || 'IT'}-1, {shownPrefix || 'IT'}-2…"
					required
				/>
			</div>
		</fieldset>
		<Button type="submit" variant="primary" full loading={busy}>Create and sign in</Button>
	</form>
</AuthLayout>

<style>
	.form {
		display: flex;
		flex-direction: column;
		gap: 18px;
	}
	fieldset {
		border: 0;
		padding: 0;
		margin: 0;
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	legend {
		font-weight: 600;
		margin-bottom: 4px;
		padding: 0;
	}
	.row {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		gap: 14px;
	}
	@media (max-width: 520px) {
		.row {
			grid-template-columns: minmax(0, 1fr);
		}
	}
</style>
