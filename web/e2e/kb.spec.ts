// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Knowledge base: a technician writes, publishes and revises an article,
// and a requester only ever sees what was published for them.

import { expect, test, type Browser, type Page } from '@playwright/test';
import { requesterState, techState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.describe.configure({ mode: 'serial' });

let rory: Page;
let tess: Page;
let article = '';
let ticket = '';
const pageErrors: [string, string[]][] = [];

async function open(browser: Browser, state: string, who: string) {
	const page = await (await browser.newContext({ storageState: state })).newPage();
	pageErrors.push([who, watchErrors(page)]);
	return page;
}

test.beforeAll(async ({ browser }) => {
	rory = await open(browser, requesterState, 'rory');
	tess = await open(browser, techState, 'tess');
});
test.afterAll(async () => {
	for (const p of [rory, tess]) await p.context().close();
});

const button = (name: string) => tess.getByRole('button', { name, exact: true });
const confirm = (name: string) =>
	tess.getByRole('alertdialog').getByRole('button', { name, exact: true }).click();

test('a technician writes a draft with a file and publishes it', async () => {
	await tess.goto('/it/tickets');
	await tess
		.getByRole('navigation', { name: 'Sections' })
		.getByRole('link', { name: 'Knowledge base' })
		.click();
	await tess.getByRole('link', { name: 'New article' }).click();
	await tess.getByLabel('Title').fill('Connecting to the VPN');
	await tess.getByLabel('Text', { exact: true }).fill('Open the client.\nSign in.');
	await button('Save draft').click();
	await expect(tess).toHaveURL(/\/it\/kb\/[0-9a-f-]{36}$/);
	article = new URL(tess.url()).pathname;
	await expect(tess.locator('main')).toContainText('only editors can see this article');

	await tess.getByRole('link', { name: 'Edit' }).click();
	await tess.getByLabel('Add files').setInputFiles({
		name: 'profile.txt',
		mimeType: 'text/plain',
		buffer: Buffer.from('server=vpn.example.test')
	});
	await button('Insert profile.txt').click();
	await button('Save draft').click();
	await expect(tess).toHaveURL(new RegExp(`${article}$`));

	await button('Publish').click();
	await confirm('Publish');
	await expect(button('Publish')).toHaveCount(0);
	await expect(tess.getByRole('article', { name: 'Article' })).toContainText('profile.txt');
});

test('a staff-only article is hidden from requesters', async () => {
	await rory.goto('/it/tickets');
	const sections = rory.getByRole('navigation', { name: 'Sections' });
	await expect(sections.getByRole('link', { name: 'Knowledge base' })).toBeVisible();
	await rory.goto(article);
	await expect(rory.locator('main')).not.toContainText('Open the client');
});

test('requesters see the published version, not newer changes', async () => {
	await tess.getByLabel('Readers').selectOption({ label: 'Everyone in the department' });
	await confirm('Show to everyone');
	await expect(tess.getByLabel('Readers')).toHaveValue('requesters');

	await tess.getByRole('link', { name: 'Edit' }).click();
	const text = tess.getByLabel('Text', { exact: true });
	await text.fill((await text.inputValue()) + '\nSecret draft line.');
	await button('Save draft').click();
	await expect(tess.locator('main')).toContainText('These changes aren’t published');

	await rory.goto(article);
	await expect(rory.getByRole('article', { name: 'Article' })).toContainText('Open the client');
	await expect(rory.locator('main')).not.toContainText('Secret draft line');
	await expect(rory.getByRole('link', { name: 'Edit' })).toHaveCount(0);
	await expect(rory.getByRole('link', { name: 'History' })).toHaveCount(0);
	for (const page of ['edit', 'history']) {
		await rory.goto(`${article}/${page}`);
		await expect(rory.locator('main')).not.toContainText('Secret draft line');
	}
});

test('history shows the difference and restores a version', async () => {
	await tess.getByRole('link', { name: 'History' }).click();
	const diff = tess.getByRole('region', { name: 'Comparison' });
	await expect(diff.locator('li.added')).toContainText('Secret draft line.');

	await button('Restore version 2').click();
	await confirm('Restore');
	await expect(tess).toHaveURL(new RegExp(`${article}$`));
	await expect(tess.getByRole('article', { name: 'Article' })).not.toContainText('Secret draft line');
});

test('a requester raising a ticket is offered the article', async () => {
	await rory.goto('/it/tickets/new');
	await rory.getByLabel('Title').fill('The VPN will not connect');
	await expect(rory.getByRole('region', { name: 'These articles might help' })).toContainText(
		'Connecting to the VPN'
	);
	await rory.getByRole('button', { name: 'Create ticket' }).click();
	await expect(rory).toHaveURL(/\/it\/tickets\/IT-\d+$/);
	ticket = new URL(rory.url()).pathname;
});

test('a technician links the article and puts it in a reply', async () => {
	await tess.goto(ticket);
	const panel = tess.getByRole('region', { name: 'Articles', exact: true });
	await panel.getByLabel('Find an article to link').fill('VPN');
	await panel.getByLabel('Find an article to link').press('Enter');
	await button('Link Connecting to the VPN').click();
	await button('Insert link to Connecting to the VPN').click();
	const reply = tess.getByLabel('Reply', { exact: true });
	await expect(reply).toHaveValue(new RegExp(`^\\[Connecting to the VPN\\]\\(http.*${article}\\)$`));
	await button('Send reply').click();
	await expect(reply).toHaveValue('');

	await rory.goto(ticket);
	await expect(rory.getByRole('region', { name: 'Articles', exact: true })).toContainText(
		'Connecting to the VPN'
	);
	// Links in Markdown with a full address open in a new tab.
	const [tab] = await Promise.all([
		rory.waitForEvent('popup'),
		rory
			.getByRole('region', { name: 'Conversation' })
			.getByRole('link', { name: 'Connecting to the VPN' })
			.click()
	]);
	await expect(tab.getByRole('article', { name: 'Article' })).toContainText('Open the client');
	await tab.close();
});

test('a staff-only article never reaches the requester from a ticket', async () => {
	await tess.goto('/it/kb/new');
	await tess.getByLabel('Title').fill('Resetting the router');
	await tess.getByLabel('Text', { exact: true }).fill('Hold the button.');
	await button('Save draft').click();
	await button('Publish').click();
	await confirm('Publish');
	await expect(button('Publish')).toHaveCount(0);

	await tess.goto(ticket);
	const panel = tess.getByRole('region', { name: 'Articles', exact: true });
	await panel.getByLabel('Find an article to link').fill('router');
	await panel.getByLabel('Find an article to link').press('Enter');
	await button('Link Resetting the router').click();
	// Not offered for a reply, and a note's link can't be sent as one.
	await expect(button('Unlink Resetting the router')).toBeVisible();
	await expect(button('Insert link to Resetting the router')).toHaveCount(0);
	await tess.getByRole('tab', { name: 'Internal note' }).click();
	await button('Insert link to Resetting the router').click();
	await expect(tess.getByLabel('Internal note', { exact: true })).toHaveValue(/Resetting the router/);
	await tess.getByRole('tab', { name: 'Reply' }).click();
	await button('Send reply').click();
	await expect(tess.getByRole('alert')).toContainText('requesters can’t open');

	await rory.goto(ticket);
	await expect(rory.getByRole('region', { name: 'Conversation' })).toBeVisible();
	await expect(rory.locator('main')).not.toContainText('Resetting the router');
});

test('ticket search lists articles as their own group', async () => {
	await tess.goto('/it/tickets');
	const search = tess.getByLabel('Search tickets');
	await search.fill('VPN');
	await search.press('Enter');
	await expect(tess.getByRole('region', { name: 'Knowledge base' })).toContainText('Connecting to the VPN');
});

test('search finds it, and archiving hides it', async () => {
	await tess.goto('/it/kb');
	const box = tess.getByLabel('Search articles');
	await box.fill('VPN');
	await box.press('Enter');
	await tess.getByRole('link', { name: 'Connecting to the VPN' }).click();
	await button('Archive').click();
	await confirm('Archive');
	await expect(tess.locator('main')).toContainText('This article is archived');

	await rory.goto(article);
	await expect(rory.locator('main')).not.toContainText('Open the client');
});

test('no page errors along the way', async () => {
	const errors = pageErrors.flatMap(([who, list]) => list.map((e) => `${who}: ${e}`));
	expect(errors.filter((e) => !/Failed to load resource: .* (403|404) /.test(e))).toEqual([]);
});
