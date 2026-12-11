<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { goto, invalidate, invalidateAll } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';
	import type { Department } from '#lib/departments.ts';
	import type { Category } from '#lib/tickets.ts';
	import Alert from '#lib/ui/Alert.svelte';
	import Button from '#lib/ui/Button.svelte';
	import TextField from '#lib/ui/TextField.svelte';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);

	let name = $state('');
	let slug = $state('');
	let prefix = $state('');
	let autoClose = $state('');
	let calendarID = $state('');
	function fill(d: Department) {
		calendarID = d.business_calendar_id ?? '';
		name = d.name;
		slug = d.slug;
		prefix = d.ticket_prefix;
		autoClose = String(d.auto_close_days);
	}
	// Fill the form for each department shown; a reload of the same one
	// (after saving, say) keeps whatever is being typed.
	let shownId = '';
	$effect(() => {
		if (dept.id === shownId) return;
		shownId = dept.id;
		fill(dept);
	});
	const dirty = $derived(
		name !== dept.name ||
			slug !== dept.slug ||
			prefix !== dept.ticket_prefix ||
			autoClose.trim() !== String(dept.auto_close_days) ||
			calendarID !== (dept.business_calendar_id ?? '')
	);
	let errors = $state<Record<string, string>>({});
	let error = $state('');
	let notice = $state('');
	let saving = $state(false);

	async function save(e: SubmitEvent) {
		e.preventDefault();
		const days = Number(autoClose.trim());
		if (!/^\d+$/.test(autoClose.trim()) || days < 1 || days > 365) {
			errors = { auto_close_days: 'must be 1 to 365 days' };
			return;
		}
		saving = true;
		errors = {};
		error = notice = '';
		const body: Record<string, unknown> = {};
		if (name.trim() !== dept.name) body.name = name.trim();
		if (slug.trim() !== dept.slug) body.slug = slug.trim();
		if (prefix.trim().toUpperCase() !== dept.ticket_prefix) body.ticket_prefix = prefix.trim().toUpperCase();
		if (days !== dept.auto_close_days) body.auto_close_days = days;
		if (calendarID !== (dept.business_calendar_id ?? '')) body.business_calendar_id = calendarID || null;
		try {
			const d = await api<Department>('PATCH', `/departments/${dept.id}`, body);
			fill(d);
			notice = 'Saved.';
			if (d.slug !== dept.slug) {
				// The address changed: carry on from the new one.
				await goto(`/${d.slug}/settings/details`, { replace: true, refreshAll: true });
			} else {
				await invalidateAll(); // the switcher and every page's department
			}
		} catch (e) {
			if (e instanceof ApiError && Object.keys(e.fields).length) errors = e.fields;
			else error = e instanceof ApiError ? e.detail || e.message : String(e);
		} finally {
			saving = false;
		}
	}

	// Categories.
	let catError = $state('');
	let newCategory = $state('');
	let addingCat = $state(false);
	const refresh = () => invalidate('linnet:categories');
	async function addCategory(e: SubmitEvent) {
		e.preventDefault();
		addingCat = true;
		catError = '';
		try {
			await api('POST', `/departments/${dept.id}/categories`, { name: newCategory.trim() });
			newCategory = '';
			await refresh();
		} catch (e) {
			catError = e instanceof ApiError ? (e.fields.name ?? e.detail ?? e.message) : String(e);
		} finally {
			addingCat = false;
		}
	}
	async function patchCategory(c: Category, body: { name?: string; archived?: boolean }) {
		catError = '';
		try {
			await api('PATCH', `/departments/${dept.id}/categories/${c.id}`, body);
		} catch (e) {
			catError = e instanceof ApiError ? (e.fields.name ?? e.detail ?? e.message) : String(e);
		} finally {
			await refresh();
		}
	}
	function rename(c: Category, input: HTMLInputElement) {
		const v = input.value.trim();
		if (v && v !== c.name) patchCategory(c, { name: v });
		else input.value = c.name;
	}
</script>

<svelte:head><title>Details and categories · {dept.name} · Linnet</title></svelte:head>

<PageHeader title="Details and categories" description="How {dept.name} is named and set up." />

<div class="cols">
	<form class="card padded" onsubmit={save}>
		<h2>Details</h2>
		{#if error}<Alert>{error}</Alert>{/if}
		{#if notice && !dirty}<Alert tone="success">{notice}</Alert>{/if}
		<TextField label="Name" bind:value={name} error={errors.name} required maxlength={100} />
		<div class="field-grid">
			<TextField
				label="Web address"
				class="mono"
				bind:value={slug}
				error={errors.slug}
				hint="/{slug || 'name'}/tickets. Changing it breaks bookmarks to the old address."
				required
			/>
			<TextField
				label="Ticket prefix"
				class="mono"
				bind:value={prefix}
				error={errors.ticket_prefix}
				hint="Can't change once the department has tickets."
				required
			/>
		</div>
		<label class="field-label">
			Close resolved tickets after
			<span class="days">
				<input
					type="text"
					inputmode="numeric"
					pattern="[0-9]*"
					required
					bind:value={autoClose}
					aria-invalid={errors.auto_close_days ? 'true' : undefined}
					aria-describedby="auto-close-help"
				/>
				days
			</span>
			{#if errors.auto_close_days}<span class="field-error">{errors.auto_close_days}</span>{/if}
			<span class="help" id="auto-close-help">
				1 to 365. Until then, a reply from the requester reopens a resolved ticket.
			</span>
		</label>
		<label class="field-label">
			Business hours
			<select bind:value={calendarID} aria-invalid={errors.business_calendar_id ? 'true' : undefined}>
				<option value="">Round the clock (24/7)</option>
				{#each data.calendars as c (c.id)}<option value={c.id}>{c.name}</option>{/each}
			</select>
			{#if errors.business_calendar_id}<span class="field-error">{errors.business_calendar_id}</span>{/if}
			<span class="help">
				The hours SLA clocks count for this department. System admins set calendars up under Administration →
				Business hours.
			</span>
		</label>
		<div class="form-actions">
			<Button type="submit" variant="primary" loading={saving} disabled={!dirty}>Save</Button>
		</div>
	</form>

	<section class="card cats" aria-labelledby="cats-title">
		<div class="cats-head">
			<h2 id="cats-title">Categories</h2>
			<p class="help">Archived categories stay on old tickets but can't be picked for new ones.</p>
			{#if catError}<Alert>{catError}</Alert>{/if}
		</div>
		<ul>
			{#each data.categories as c (c.id)}
				<li class:archived={c.archived}>
					{#if c.archived}
						<span class="cname">{c.name}</span>
						<span class="pill">Archived</span>
						<button type="button" class="small-btn" onclick={() => patchCategory(c, { archived: false })}>
							Restore
						</button>
					{:else}
						<input
							class="cname-input"
							type="text"
							aria-label="Name of {c.name}"
							value={c.name}
							onchange={(e) => rename(c, e.currentTarget)}
						/>
						<button type="button" class="small-btn" onclick={() => patchCategory(c, { archived: true })}>
							Archive
						</button>
					{/if}
				</li>
			{:else}
				<li class="muted">No categories yet.</li>
			{/each}
		</ul>
		<form class="add-cat" onsubmit={addCategory}>
			<label for="new-category" class="visually-hidden">New category</label>
			<input
				id="new-category"
				class="input"
				type="text"
				placeholder="New category"
				bind:value={newCategory}
				required
			/>
			<Button type="submit" loading={addingCat}>Add</Button>
		</form>
	</section>
</div>

<style>
	.cols {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(360px, 1fr));
		gap: 20px;
		align-items: start;
	}
	.days {
		display: flex;
		align-items: center;
		gap: 8px;
		font-weight: 400;
	}
	.days input {
		width: 100px;
	}
	.cats {
		overflow: hidden;
	}
	.cats-head {
		padding: 20px 20px 14px;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	ul {
		list-style: none;
		margin: 0;
		padding: 0;
	}
	li {
		display: flex;
		align-items: center;
		gap: 10px;
		padding: 8px 14px;
		border-top: 1px solid var(--border);
	}
	.cname,
	.cname-input {
		flex: 1;
		min-width: 0;
	}
	.cname-input {
		height: 34px;
		padding: 0 8px;
		border: 1px solid transparent;
		border-radius: var(--radius);
		background: transparent;
	}
	.cname-input:hover,
	.cname-input:focus {
		border-color: var(--border-strong);
		background: var(--input);
	}
	.archived .cname {
		color: var(--muted);
		padding-left: 9px; /* lines up with the inputs' text */
	}
	.add-cat {
		display: flex;
		gap: 8px;
		padding: 14px;
		border-top: 1px solid var(--border);
		background: var(--raised);
	}
	.add-cat input {
		flex: 1;
	}
	:global(.card input.mono) {
		font-family: var(--mono);
		font-size: 13px;
	}
</style>
