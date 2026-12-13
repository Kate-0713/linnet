// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Change requests: a technician plans one and submits it for approval,
// runs an emergency one, and a requester sees none of it.

import { expect, test, type Browser, type Page } from '@playwright/test';
import { requesterState, techState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.describe.configure({ mode: 'serial' });

let rory: Page;
let tess: Page;
let change = '';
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
const dialog = () => tess.getByRole('alertdialog');
const confirm = (name: string) => dialog().getByRole('button', { name, exact: true }).click();
const region = (name: string) => tess.getByRole('region', { name, exact: true });
const field = (name: string) => tess.getByLabel(name, { exact: true });

test('a technician drafts a change', async () => {
	await tess.goto('/it/tickets/new');
	await field('Title').fill('DC patching is overdue');
	await button('Create ticket').click();
	await expect(tess).toHaveURL(/\/it\/tickets\/IT-\d+$/);
	ticket = tess.url().split('/').pop()!;

	await tess.getByRole('navigation', { name: 'Sections' }).getByRole('link', { name: 'Changes' }).click();
	await tess.getByRole('link', { name: 'New change' }).click();
	await field('Title').fill('Patch the domain controllers');
	await field('Implementation plan').fill('**Patch** one, then the other.');
	await button('Save draft').click();
	await expect(tess).toHaveURL(/\/it\/changes\/IT-C\d+$/);
	change = new URL(tess.url()).pathname;
	await expect(region('Implementation plan').locator('strong')).toHaveText('Patch');
	await expect(region('Details')).toContainText('Draft');
});

test('it can’t be submitted until it has both plans and a window', async () => {
	await button('Submit for approval').click();
	await confirm('Submit for approval');
	await expect(dialog()).toContainText('Rollback plan: say how to undo it.');
	await confirm('Cancel');

	await tess.getByRole('link', { name: 'Edit' }).click();
	await field('Rollback plan').fill('Restore the snapshot.');
	await field('Planned start').fill('2027-01-09T09:00');
	await field('Planned end').fill('2027-01-09T11:00');
	await button('Save').click();
	await expect(tess).toHaveURL(new RegExp(`${change}$`));
});

test('files and tickets attach to it', async () => {
	await tess.getByLabel('Add files').setInputFiles({
		name: 'steps.txt',
		mimeType: 'text/plain',
		buffer: Buffer.from('1. snapshot')
	});
	await expect(region('Files').getByRole('link', { name: 'steps.txt' })).toBeVisible();

	await field('Ticket number to link').fill('999999');
	await button('Link').click();
	await expect(tess.getByRole('alert')).toContainText('no ticket with that number');
	await field('Ticket number to link').fill(ticket);
	await button('Link').click();
	await expect(region('Tickets')).toContainText('DC patching is overdue');
});

test('a stale page can’t submit it', async () => {
	const other = await tess.context().newPage();
	await other.goto(`${change}/edit`);
	await other.getByLabel('Title', { exact: true }).fill('Patch both domain controllers');
	await other.getByRole('button', { name: 'Save', exact: true }).click();
	await expect(other).toHaveURL(new RegExp(`${change}$`));
	await other.close();

	await button('Submit for approval').click();
	await confirm('Submit for approval');
	await expect(dialog()).toContainText('updated since you loaded it');
	await confirm('Cancel');
	await expect(tess.locator('h1')).toHaveText('Patch both domain controllers');
});

test('submitting it records the note', async () => {
	await button('Submit for approval').click();
	await dialog().getByLabel('Note (optional)').fill('Ready for Saturday.');
	await confirm('Submit for approval');
	await expect(region('Details')).toContainText('Awaiting approval');
	await expect(region('History')).toContainText('Ready for Saturday.');
});

test('requesters see nothing of changes', async () => {
	await rory.goto('/it/tickets');
	const sections = rory.getByRole('navigation', { name: 'Sections' });
	await expect(sections.getByRole('link', { name: 'Tickets' })).toBeVisible();
	await expect(sections.getByRole('link', { name: 'Changes' })).toHaveCount(0);
	for (const path of ['/it/changes', change, `${change}/edit`, '/it/changes/new']) {
		await rory.goto(path);
		await expect(rory.locator('body')).toContainText('Page not found');
		await expect(rory.locator('body')).not.toContainText('domain controllers');
	}
});

test('an emergency change starts without approval but can’t be reviewed', async () => {
	await tess.goto('/it/changes/new');
	await field('Title').fill('Block the attacking address');
	await field('Type').selectOption('emergency');
	await button('Save draft').click();
	await button('Start emergency change').click();
	await confirm('Start emergency change');
	await expect(region('Details')).toContainText('In progress');
	await button('Mark completed').click();
	await confirm('Mark completed');
	await expect(region('Details')).toContainText('Completed');
	await expect(button('Mark reviewed')).toHaveCount(0);
});

test('the list filters by status', async () => {
	await tess.goto('/it/changes');
	await field('Status').selectOption('awaiting_approval');
	await expect(tess).toHaveURL(/status=awaiting_approval/);
	await expect(tess.getByRole('link', { name: 'Patch both domain controllers' })).toBeVisible();
	await expect(tess.getByRole('link', { name: 'Block the attacking address' })).toHaveCount(0);
});

test('no page errors along the way', async () => {
	const errors = pageErrors.flatMap(([who, list]) => list.map((e) => `${who}: ${e}`));
	expect(errors.filter((e) => !/Failed to load resource: .* (403|404|412|422) /.test(e))).toEqual([]);
});
