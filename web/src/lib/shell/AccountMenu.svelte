<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { DropdownMenu } from 'bits-ui';
	import { goto } from '$app/navigation';
	import { appearance } from '#lib/appearance.svelte.ts';
	import { session, initials } from '#lib/session.svelte.ts';
	import { families, modes, type Family, type Mode } from '#lib/theme.ts';

	const user = $derived(session.current?.user);

	async function signOut() {
		await session.signOut();
		await goto('/login');
	}
</script>

<DropdownMenu.Root>
	<DropdownMenu.Trigger class="avatar" aria-label="Account menu">
		{initials(user?.display_name ?? '')}
	</DropdownMenu.Trigger>
	<DropdownMenu.Portal>
		<DropdownMenu.Content class="menu" align="end" sideOffset={6}>
			<div class="who">
				<strong>{user?.display_name}</strong>
				<span>{user?.username}</span>
			</div>
			<DropdownMenu.Separator class="menu-separator" />
			<DropdownMenu.Group>
				<DropdownMenu.GroupHeading class="menu-heading">Theme</DropdownMenu.GroupHeading>
				<DropdownMenu.RadioGroup
					value={appearance.family}
					onValueChange={(v) => session.savePreferences(v as Family, appearance.mode)}
				>
					{#each families as f (f.value)}
						<DropdownMenu.RadioItem class="menu-item" value={f.value} closeOnSelect={false}>
							{#snippet children({ checked })}
								<span class="check" aria-hidden="true">{checked ? '✓' : ''}</span>{f.label}
							{/snippet}
						</DropdownMenu.RadioItem>
					{/each}
				</DropdownMenu.RadioGroup>
			</DropdownMenu.Group>
			<DropdownMenu.Group>
				<DropdownMenu.GroupHeading class="menu-heading">Mode</DropdownMenu.GroupHeading>
				<DropdownMenu.RadioGroup
					value={appearance.mode}
					onValueChange={(v) => session.savePreferences(appearance.family, v as Mode)}
				>
					{#each modes as m (m.value)}
						<DropdownMenu.RadioItem class="menu-item" value={m.value} closeOnSelect={false}>
							{#snippet children({ checked })}
								<span class="check" aria-hidden="true">{checked ? '✓' : ''}</span>{m.label}
							{/snippet}
						</DropdownMenu.RadioItem>
					{/each}
				</DropdownMenu.RadioGroup>
			</DropdownMenu.Group>
			<DropdownMenu.Separator class="menu-separator" />
			{#if session.current?.global_permissions.includes('system.admin')}
				<DropdownMenu.Item class="menu-item" onSelect={() => goto('/admin')}>
					Administration
				</DropdownMenu.Item>
			{/if}
			<DropdownMenu.Item class="menu-item" onSelect={() => goto('/account/security')}>
				Security
			</DropdownMenu.Item>
			<DropdownMenu.Item class="menu-item" onSelect={() => goto('/account/tokens')}>
				API tokens
			</DropdownMenu.Item>
			<DropdownMenu.Item class="menu-item" onSelect={signOut}>Sign out</DropdownMenu.Item>
		</DropdownMenu.Content>
	</DropdownMenu.Portal>
</DropdownMenu.Root>

<style>
	:global(.avatar) {
		width: 36px;
		height: 36px;
		border-radius: 50%;
		border: 0;
		background: var(--accent-soft);
		color: var(--accent-strong);
		font-weight: 600;
		font-size: 13px;
		cursor: pointer;
	}
	.who {
		display: flex;
		flex-direction: column;
		padding: 8px 10px;
	}
	.who span {
		color: var(--muted);
		font-size: 13px;
	}
	.check {
		width: 14px;
		color: var(--accent-strong);
	}
</style>
