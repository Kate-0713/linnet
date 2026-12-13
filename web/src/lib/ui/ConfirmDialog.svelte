<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import { AlertDialog } from 'bits-ui';
	import { ApiError } from '#lib/api.ts';
	import Alert from './Alert.svelte';
	import Button from './Button.svelte';

	// Asks before something that's hard to undo. onconfirm may throw an
	// ApiError; its detail shows in the dialog, which stays open.
	//
	// An alert dialog: screen readers announce it as needing a response, a
	// click outside doesn't dismiss it, and opening it focuses the dialog
	// rather than the confirm button. Escape and Cancel close it.
	let {
		open = $bindable(false),
		title,
		description,
		confirmLabel,
		danger = false,
		onconfirm,
		children
	}: {
		open?: boolean;
		title: string;
		description: string;
		confirmLabel: string;
		danger?: boolean;
		onconfirm: () => Promise<void>;
		/** Extra fields, such as a note, above the buttons. */
		children?: Snippet;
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

<AlertDialog.Root bind:open>
	<AlertDialog.Portal>
		<AlertDialog.Overlay class="overlay" />
		<AlertDialog.Content class="dialog">
			<AlertDialog.Title class="dialog-title">{title}</AlertDialog.Title>
			<AlertDialog.Description class="dialog-desc">{description}</AlertDialog.Description>
			{@render children?.()}
			{#if error}<Alert>{error}</Alert>{/if}
			<div class="dialog-actions">
				<AlertDialog.Cancel type="button" class="btn-plain">Cancel</AlertDialog.Cancel>
				<Button variant={danger ? 'danger' : 'primary'} loading={busy} onclick={confirm}>
					{confirmLabel}
				</Button>
			</div>
		</AlertDialog.Content>
	</AlertDialog.Portal>
</AlertDialog.Root>
