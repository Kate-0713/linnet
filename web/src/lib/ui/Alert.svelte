<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { Snippet } from 'svelte';

	let { tone = 'error', children }: { tone?: 'error' | 'info' | 'success' | 'warn'; children: Snippet } =
		$props();
</script>

<div class="alert {tone}" role={tone === 'error' ? 'alert' : 'status'}>
	{@render children()}
</div>

<style>
	.alert {
		padding: 10px 12px;
		border-radius: var(--radius);
		border: 1px solid;
		line-height: 1.45;
	}
	.error {
		background: var(--danger-soft);
		border-color: var(--danger-border);
		color: var(--danger);
	}
	.info {
		background: var(--accent-soft);
		border-color: transparent;
		color: var(--accent-strong);
	}
	.success {
		background: var(--success-soft);
		border-color: transparent;
		color: var(--success);
	}
	.warn {
		background: var(--warn-soft);
		border-color: transparent;
		color: var(--warn);
	}
</style>
