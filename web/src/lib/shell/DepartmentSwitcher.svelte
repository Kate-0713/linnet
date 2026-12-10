<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { DropdownMenu } from 'bits-ui';
	import { goto } from '$app/navigation';
	import type { DepartmentBrief } from '#lib/departments.ts';

	let { departments, current }: { departments: DepartmentBrief[]; current: DepartmentBrief | null } =
		$props();
</script>

{#if departments.length > 0}
	<DropdownMenu.Root>
		<DropdownMenu.Trigger class="switcher" aria-label="Switch department">
			{current?.name ?? 'Departments'}
			<svg
				width="14"
				height="14"
				viewBox="0 0 24 24"
				fill="none"
				stroke="currentColor"
				stroke-width="2"
				aria-hidden="true"
			>
				<path d="m6 9 6 6 6-6" />
			</svg>
		</DropdownMenu.Trigger>
		<DropdownMenu.Portal>
			<DropdownMenu.Content class="menu" align="start" sideOffset={6}>
				<DropdownMenu.Group>
					<DropdownMenu.GroupHeading class="menu-heading">Departments</DropdownMenu.GroupHeading>
					{#each departments as d (d.id)}
						<DropdownMenu.Item class="menu-item" onSelect={() => goto(`/${d.slug}/tickets`)}>
							<span class="name">{d.name}</span><span class="prefix">{d.ticket_prefix}</span>
						</DropdownMenu.Item>
					{/each}
				</DropdownMenu.Group>
			</DropdownMenu.Content>
		</DropdownMenu.Portal>
	</DropdownMenu.Root>
{/if}

<style>
	:global(.switcher) {
		display: inline-flex;
		align-items: center;
		gap: 8px;
		height: 36px;
		padding: 0 12px;
		border-radius: var(--radius);
		border: 1px solid var(--border);
		background: var(--raised);
		color: var(--text);
		font-weight: 500;
		cursor: pointer;
	}
	.name {
		flex: 1;
	}
	.prefix {
		font-size: 12px;
		color: var(--muted);
	}
</style>
