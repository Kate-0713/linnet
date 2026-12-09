<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { OneTimeLink } from '#lib/admin.ts';
	import { dateOnly } from '#lib/time.ts';

	// A one-time link the server shows exactly once. It lives only in this
	// component's state: gone on dismiss or navigation.
	let { link, name, ondismiss }: { link: OneTimeLink; name: string; ondismiss: () => void } = $props();
	let copied = $state(false);
	let input: HTMLInputElement | undefined = $state();

	async function copy() {
		try {
			await navigator.clipboard.writeText(link.url);
			copied = true;
		} catch {
			// No clipboard access (http, or denied): select it to copy by hand.
			input?.select();
		}
	}
	const what = $derived(link.kind === 'invite' ? 'set a password' : 'choose a new password');
</script>

<div class="callout" role="status">
	<div class="top">
		<strong>
			{link.kind === 'invite' ? `${name} is invited.` : `Password reset link for ${name}.`}
			Send them this link to {what}.
		</strong>
		<button type="button" class="dismiss" aria-label="Dismiss" onclick={ondismiss}>×</button>
	</div>
	<div class="row">
		<input
			bind:this={input}
			type="text"
			readonly
			aria-label="One-time link"
			value={link.url}
			onfocus={(e) => e.currentTarget.select()}
		/>
		<button type="button" class="btn-plain" onclick={copy}>{copied ? 'Copied' : 'Copy link'}</button>
	</div>
	<p>
		It works once and expires on {dateOnly(link.expires_at)}. Linnet won't show it again; if it's lost, make a
		new one from the user's menu.
	</p>
</div>

<style>
	.callout {
		padding: 14px 16px;
		border-radius: var(--radius-lg);
		border: 1px solid var(--border);
		background: var(--success-soft);
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	.top {
		display: flex;
		justify-content: space-between;
		gap: 12px;
	}
	strong {
		color: var(--success);
	}
	.dismiss {
		border: 0;
		background: transparent;
		color: var(--success);
		font-size: 20px;
		line-height: 1;
		cursor: pointer;
	}
	.row {
		display: flex;
		gap: 8px;
		flex-wrap: wrap;
	}
	input {
		flex: 1 1 360px;
		min-width: 0;
		height: 40px;
		padding: 0 12px;
		border-radius: var(--radius);
		border: 1px solid var(--border-strong);
		background: var(--input);
		font-family: var(--mono);
		font-size: 13px;
	}
	p {
		margin: 0;
		font-size: 13px;
	}
</style>
