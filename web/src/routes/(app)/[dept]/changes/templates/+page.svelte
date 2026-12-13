<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { riskLabels } from '#lib/changes.ts';
	import { durationText, templateStatusLabels } from '#lib/changeTemplates.ts';
	import { can } from '#lib/departments.ts';
	import PageHeader from '#lib/admin/PageHeader.svelte';
	import type { PageData } from './$types';

	let { data }: { data: PageData } = $props();
	const dept = $derived(data.department);
	const base = $derived(`/${dept.slug}/changes`);
	const waiting = $derived(data.templates.filter((t) => t.can_decide));
	const shown = $derived(data.mine ? waiting : data.templates);
</script>

<svelte:head><title>Standard change templates · {dept.name} · Linnet</title></svelte:head>

<nav aria-label="Breadcrumb" class="crumbs">
	<a href={base}>Changes</a><span aria-hidden="true">/</span><span>Standard templates</span>
</nav>

<PageHeader
	title="Standard change templates"
	description="Routine work that’s approved once. Changes raised from a template are scheduled straight away."
>
	{#snippet actions()}
		{#if can(dept, 'change.create')}<a class="link-button primary" href="{base}/templates/new">
				New template
			</a>{/if}
	{/snippet}
</PageHeader>

{#if data.approves}
	<nav class="tabs" aria-label="Templates">
		<a href="{base}/templates" aria-current={data.mine ? undefined : 'page'} data-sveltekit-reset="false">
			All <span class="count">{data.templates.length}</span>
		</a>
		<a
			href="{base}/templates?tab=mine"
			aria-current={data.mine ? 'page' : undefined}
			data-sveltekit-reset="false"
		>
			Waiting for me <span class="count">{waiting.length}</span>
		</a>
	</nav>
{/if}

{#if shown.length}
	<div class="table-wrap">
		<table>
			<thead>
				<tr>
					<th scope="col">Name</th>
					<th scope="col">Change title</th>
					<th scope="col">Risk</th>
					<th scope="col">Duration</th>
					<th scope="col">Status</th>
				</tr>
			</thead>
			<tbody>
				{#each shown as t (t.id)}
					<tr>
						<td class="name"><a href="{base}/templates/{t.id}">{t.name}</a></td>
						<td>{t.title}</td>
						<td>{riskLabels[t.risk]}</td>
						<td>{durationText(t.duration_minutes)}</td>
						<td>{templateStatusLabels[t.status]}</td>
					</tr>
				{/each}
			</tbody>
		</table>
	</div>
{:else}
	<p class="muted">{data.mine ? 'Nothing is waiting for you.' : 'No templates yet.'}</p>
{/if}
