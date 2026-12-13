<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { onMount } from 'svelte';
	import { api } from '#lib/api.ts';
	import { dismissRelease, dismissedRelease, showBanner, type ReleaseStatus } from '#lib/release.ts';

	// Shown to system admins only: they're the ones who can upgrade.
	let status = $state<ReleaseStatus | null>(null);
	let dismissed = $state('');
	onMount(async () => {
		dismissed = dismissedRelease();
		try {
			status = await api<ReleaseStatus>('GET', '/system/release');
		} catch {
			status = null; // never worth an error on every page
		}
	});
	function dismiss() {
		if (!status) return;
		dismissRelease(status.latest);
		dismissed = status.latest;
	}
</script>

{#if status && showBanner(status, dismissed)}
	<div class="banner" role="status">
		<span>
			Linnet {status.latest} is out (this server runs {status.current}).
			<a href={status.latest_url} target="_blank" rel="noopener noreferrer">Release notes</a>
			· <a href="/admin/general#updates">Updating</a>
		</span>
		<button type="button" class="close" onclick={dismiss} aria-label="Dismiss until the next release">
			×
		</button>
	</div>
{/if}

<style>
	.banner {
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 8px 20px;
		background: var(--accent-soft, var(--surface));
		border-bottom: 1px solid var(--border);
		font-size: 14px;
	}
	.banner span {
		flex: 1;
	}
	.close {
		border: none;
		background: none;
		font-size: 18px;
		line-height: 1;
		cursor: pointer;
		color: var(--muted);
	}
</style>
