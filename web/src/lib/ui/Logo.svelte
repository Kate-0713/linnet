<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	let { size = 22 }: { size?: number } = $props();
</script>

<span class="logo">
	<svg
		width={size}
		height={size}
		viewBox="0 0 24 24"
		fill="none"
		stroke="var(--accent)"
		stroke-width="2"
		stroke-linecap="round"
		stroke-linejoin="round"
		aria-hidden="true"
	>
		<path d="M3 14c4-1 6-4 8-8 1 4 4 6 10 6-3 3-7 6-12 6-3 0-5-1-6-4z" />
	</svg>
	<span>Linnet</span>
</span>

<style>
	.logo {
		display: inline-flex;
		align-items: center;
		gap: 8px;
		font-weight: 700;
		font-size: 16px;
		letter-spacing: -0.01em;
	}
</style>
