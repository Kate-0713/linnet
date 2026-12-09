<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { Dialog } from 'bits-ui';
	import { ApiError } from '#lib/api.ts';
	import Alert from './Alert.svelte';
	import Button from './Button.svelte';

	// Asks before something that's hard to undo. onconfirm may throw an
	// ApiError; its detail shows in the dialog, which stays open.
	let {
		open = $bindable(false),
		title,
		description,
		confirmLabel,
		danger = false,
		onconfirm
	}: {
		open?: boolean;
		title: string;
		description: string;
		confirmLabel: string;
		danger?: boolean;
		onconfirm: () => Promise<void>;
	} = $props();

	let busy = $state(false);
	let error = $state('');

	$effect(() => {
		if (open) error = '';
	});

	async function confirm() {
		busy = true;
		error = '';
		try {
			await onconfirm();
			open = false;
		} catch (e) {
			error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Portal>
		<Dialog.Overlay class="overlay" />
		<Dialog.Content class="dialog">
			<Dialog.Title class="dialog-title">{title}</Dialog.Title>
			<Dialog.Description class="dialog-desc">{description}</Dialog.Description>
			{#if error}<Alert>{error}</Alert>{/if}
			<div class="dialog-actions">
				<Dialog.Close type="button" class="btn-plain">Cancel</Dialog.Close>
				<Button variant={danger ? 'danger' : 'primary'} loading={busy} onclick={confirm}>
					{confirmLabel}
				</Button>
			</div>
		</Dialog.Content>
	</Dialog.Portal>
</Dialog.Root>
