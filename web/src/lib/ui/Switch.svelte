<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	// An on/off switch. The label is visible unless hideLabel (then it is
	// the accessible name, e.g. in a table row).
	let {
		label,
		checked = $bindable(false),
		hideLabel = false,
		disabled = false,
		onchange
	}: {
		label: string;
		checked?: boolean;
		hideLabel?: boolean;
		disabled?: boolean;
		onchange?: (checked: boolean) => void;
	} = $props();

	const uid = $props.id();

	function toggle() {
		checked = !checked;
		onchange?.(checked);
	}
</script>

<span class="switch">
	<button
		type="button"
		role="switch"
		aria-checked={checked}
		aria-label={hideLabel ? label : undefined}
		aria-labelledby={hideLabel ? undefined : `switch-${uid}`}
		{disabled}
		onclick={toggle}
	>
		<span class="knob"></span>
	</button>
	{#if !hideLabel}<span class="label" id="switch-{uid}">{label}</span>{/if}
</span>

<style>
	.switch {
		display: inline-flex;
		align-items: center;
		gap: 10px;
	}
	button {
		position: relative;
		width: 40px;
		height: 22px;
		flex: none;
		padding: 0;
		border: 0;
		border-radius: 999px;
		background: var(--border-strong);
		cursor: pointer;
	}
	button[aria-checked='true'] {
		background: var(--accent);
	}
	button:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}
	.knob {
		position: absolute;
		top: 2px;
		left: 2px;
		width: 18px;
		height: 18px;
		border-radius: 50%;
		background: #fff;
		transition: left 0.12s;
	}
	button[aria-checked='true'] .knob {
		left: 20px;
	}
</style>
