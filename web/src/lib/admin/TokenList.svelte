<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { dateOnly, relative } from '#lib/time.ts';
	import { expired, scopeInfo, type ApiToken } from '#lib/tokens.ts';

	// A list of tokens with a revoke button each; used on the account page
	// and in user administration.
	let { tokens, onrevoke }: { tokens: ApiToken[]; onrevoke: (t: ApiToken) => void } = $props();
</script>

<ul class="tokens">
	{#each tokens as t (t.id)}
		<li class:expired={expired(t)}>
			<div class="body">
				<span class="name">{t.name}</span>
				<code class="muted">{t.prefix}…</code>
				<span class="scopes">{t.scopes.map((s) => scopeInfo[s]?.label ?? s).join(', ')}</span>
				<span class="muted small">
					{#if expired(t)}Expired {dateOnly(t.expires_at!)}{:else if t.expires_at}Expires {dateOnly(
							t.expires_at
						)}{:else}Never expires{/if}
					· {t.last_used_at ? `last used ${relative(t.last_used_at)}` : 'never used'}{t.last_used_ip
						? ` from ${t.last_used_ip}`
						: ''}
				</span>
			</div>
			<button type="button" class="small-btn" onclick={() => onrevoke(t)} aria-label="Revoke {t.name}">
				Revoke
			</button>
		</li>
	{:else}
		<li class="muted">No API tokens.</li>
	{/each}
</ul>

<style>
	.tokens {
		list-style: none;
		margin: 0;
		padding: 0;
	}
	li {
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 10px 16px;
		border-top: 1px solid var(--border);
	}
	li:first-child {
		border-top: 0;
	}
	.body {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.name {
		font-weight: 600;
	}
	code {
		font-family: var(--mono);
		font-size: 12px;
	}
	.muted {
		color: var(--muted);
	}
	.small {
		font-size: 13px;
	}
	.expired .body {
		opacity: 0.6;
	}
</style>
