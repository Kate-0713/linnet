<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { statusLabels, type Status } from '#lib/tickets.ts';

	let { status }: { status: Status } = $props();
</script>

<span class="pill {status}">{statusLabels[status]}</span>

<style>
	.pill {
		display: inline-block;
		font-size: 12px;
		font-weight: 500;
		padding: 2px 8px;
		border-radius: 999px;
		white-space: nowrap;
	}
	.new {
		background: var(--accent-soft);
		color: var(--accent-strong);
	}
	.open {
		background: var(--success-soft);
		color: var(--success);
	}
	.waiting_requester,
	.waiting_third_party {
		background: var(--warn-soft);
		color: var(--warn);
	}
	.resolved,
	.closed {
		background: var(--raised);
		color: var(--muted);
	}
</style>
