<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import type { Tag } from '#lib/tickets.ts';

	let { tag }: { tag: Pick<Tag, 'name' | 'colour'> & { archived?: boolean } } = $props();
</script>

<span
	class="chip"
	class:archived={tag.archived}
	style:--c="var(--tag-{tag.colour}, var(--tag-grey))"
	title={tag.archived ? `${tag.name} (archived)` : undefined}
>
	<span class="dot" aria-hidden="true"></span>{tag.name}
</span>

<style>
	.chip {
		display: inline-flex;
		align-items: center;
		gap: 5px;
		max-width: 100%;
		padding: 1px 8px 1px 6px;
		border-radius: 999px;
		border: 1px solid color-mix(in srgb, var(--c) 45%, var(--surface));
		background: color-mix(in srgb, var(--c) 12%, var(--surface));
		color: var(--text);
		font-size: 12px;
		font-weight: 500;
		line-height: 18px;
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.dot {
		flex: none;
		width: 7px;
		height: 7px;
		border-radius: 50%;
		background: var(--c);
	}
	.archived {
		opacity: 0.7;
		border-style: dashed;
	}
</style>
