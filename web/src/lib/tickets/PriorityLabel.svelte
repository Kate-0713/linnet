<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { priorityLabels, type Priority } from '#lib/tickets.ts';

	let { priority }: { priority: Priority } = $props();
</script>

<span class="priority">
	<span class="dot" style:background="var(--p-{priority})" aria-hidden="true"></span>{priorityLabels[
		priority
	]}
</span>

<style>
	.priority {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		white-space: nowrap;
	}
	.dot {
		width: 8px;
		height: 8px;
		border-radius: 50%;
	}
</style>
