<!-- SPDX-FileCopyrightText: 2026 Kate O'Grady -->
<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
	import { page } from '$app/state';
	import AuthLayout from '#lib/ui/AuthLayout.svelte';
</script>

<AuthLayout
	title={page.status === 404
		? 'Page not found'
		: page.status === 403
			? 'Not allowed'
			: 'Something went wrong'}
	subtitle={page.status === 404 ? "There's nothing at this address." : (page.error?.message ?? '')}
>
	<a href="/">Go to Linnet</a>
</AuthLayout>
