// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Change requests: a technician plans one and submits it, an approver
// rejects and then approves it, an emergency one is approved afterwards, a
// standard one is raised from an approved template, and a requester sees none
// of it.

import { expect, test, type Browser, type Page } from '@playwright/test';
import { adminState, requesterState, techState } from './global-setup.ts';
import { watchErrors } from './util.ts';

test.describe.configure({ mode: 'serial' });

let rory: Page;
let tess: Page;
let ada: Page; // the system admin, who Tess asks to approve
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
	ada = await open(browser, adminState, 'admin');
});
test.afterAll(async () => {
	for (const p of [rory, tess, ada]) await p.context().close();
});

const button = (name: string) => tess.getByRole('button', { name, exact: true });
const dialog = () => tess.getByRole('alertdialog');
const confirm = (name: string) => dialog().getByRole('button', { name, exact: true }).click();
const region = (name: string) => tess.getByRole('region', { name, exact: true });
const field = (name: string) => tess.getByLabel(name, { exact: true });
const approver = () => dialog().getByRole('checkbox', { name: 'E2E Admin' });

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
	// The change page has a section with this name too, so ask for the box.
	await expect(tess).toHaveURL(/\/edit$/);
	await tess.getByRole('textbox', { name: 'Rollback plan', exact: true }).fill('Restore the snapshot.');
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

test('submitting it names the approvers and records the note', async () => {
	await button('Submit for approval').click();
	await approver().check();
	await dialog().getByLabel('Note (optional)').fill('Ready for Saturday.');
	await confirm('Submit for approval');
	await expect(region('Details')).toContainText('Awaiting approval');
	await expect(region('History')).toContainText('Ready for Saturday.');
	await expect(region('Approval')).toContainText('E2E Admin · Waiting');
	await expect(button('Approve')).toHaveCount(0);
});

test('a rejection sends it back, and the rejecter stays on it', async () => {
	await ada.goto(change);
	await ada.getByRole('button', { name: 'Reject', exact: true }).click();
	const reject = ada.getByRole('alertdialog');
	await reject.getByRole('button', { name: 'Reject', exact: true }).click();
	await expect(reject).toContainText('say why');
	await reject.getByLabel('Why are you rejecting it?').fill('Say which DC goes first.');
	await reject.getByRole('button', { name: 'Reject', exact: true }).click();
	await expect(ada.getByRole('region', { name: 'Details' })).toContainText('Draft');

	await tess.goto(change);
	await expect(tess.getByRole('status').filter({ hasText: 'Rejected by E2E Admin.' })).toBeVisible();
	await expect(region('Approval')).toContainText('Say which DC goes first.');
	await button('Submit for approval').click();
	await expect(approver()).toBeChecked();
	await expect(approver()).toBeDisabled();
	await confirm('Submit for approval');
	await expect(region('Details')).toContainText('Awaiting approval');
});

test('requesters see nothing of changes', async () => {
	await rory.goto('/it/tickets');
	const sections = rory.getByRole('navigation', { name: 'Sections' });
	await expect(sections.getByRole('link', { name: 'Tickets' })).toBeVisible();
	await expect(sections.getByRole('link', { name: 'Changes' })).toHaveCount(0);
	for (const path of [
		'/it/changes',
		change,
		`${change}/edit`,
		'/it/changes/new',
		'/it/changes/templates',
		'/it/changes/templates/new'
	]) {
		await rory.goto(path);
		await expect(rory.locator('body')).toContainText('Page not found');
		await expect(rory.locator('body')).not.toContainText('domain controllers');
	}
});

test('an emergency change starts without approval, and is approved afterwards', async () => {
	await tess.goto('/it/changes/new');
	await field('Title').fill('Block the attacking address');
	await field('Type').selectOption('emergency');
	await button('Save draft').click();
	await button('Start emergency change').click();
	await approver().check();
	await confirm('Start emergency change');
	await expect(region('Details')).toContainText('In progress');
	await button('Mark completed').click();
	await confirm('Mark completed');
	await expect(region('Details')).toContainText('Completed');
	await expect(button('Mark reviewed')).toHaveCount(0);
	await expect(
		tess.getByRole('status').filter({ hasText: 'waiting for retrospective approval' })
	).toBeVisible();

	await ada.goto('/it/changes?approval=mine');
	await ada.getByRole('link', { name: 'Block the attacking address' }).click();
	await ada.getByRole('button', { name: 'Approve', exact: true }).click();
	await ada.getByRole('alertdialog').getByRole('button', { name: 'Approve', exact: true }).click();
	await expect(ada.getByRole('region', { name: 'Approval' })).toContainText('E2E Admin · Approved');
	await expect(ada.getByRole('button', { name: 'Mark reviewed', exact: true })).toBeVisible();
});

test('the list filters by status', async () => {
	await tess.goto('/it/changes');
	await field('Status').selectOption('awaiting_approval');
	await expect(tess).toHaveURL(/status=awaiting_approval/);
	await expect(tess.getByRole('link', { name: 'Patch both domain controllers' })).toBeVisible();
	await expect(tess.getByRole('link', { name: 'Block the attacking address' })).toHaveCount(0);
});

test('approving a change schedules it', async () => {
	await ada.goto('/it/changes?approval=needed');
	await ada.getByRole('link', { name: 'Patch both domain controllers' }).click();
	await ada.getByRole('button', { name: 'Approve', exact: true }).click();
	await ada.getByRole('alertdialog').getByRole('button', { name: 'Approve', exact: true }).click();
	await expect(ada.getByRole('region', { name: 'Details' })).toContainText('Scheduled');
	await expect(ada.getByRole('region', { name: 'History' })).toContainText('which scheduled it');
});

let template = '';

test('a standard change template is approved before it can be used', async () => {
	await tess.goto('/it/changes');
	await tess.getByRole('link', { name: 'Standard templates' }).click();
	await tess.getByRole('link', { name: 'New template' }).click();
	await field('Template name').fill('Monthly patching');
	await field('Change title').fill('Patch the print server');
	await field('Duration').fill('2');
	await field('Implementation plan').fill('Run the updates.');
	await field('Rollback plan').fill('Restore the snapshot.');
	await button('Save draft').click();
	await expect(tess).toHaveURL(/\/it\/changes\/templates\/[0-9a-f-]+$/);
	template = new URL(tess.url()).pathname;
	await expect(button('Raise change')).toHaveCount(0);

	await button('Submit for approval').click();
	await approver().check();
	await confirm('Submit for approval');
	await expect(region('Details')).toContainText('Awaiting approval');

	await ada.goto('/it/changes/templates');
	await ada.getByRole('link', { name: /^Waiting for me 1/ }).click();
	await expect(ada).toHaveURL(/tab=mine/);
	await ada.getByRole('link', { name: 'Monthly patching' }).click();
	await ada.getByRole('button', { name: 'Approve', exact: true }).click();
	await ada.getByRole('alertdialog').getByRole('button', { name: 'Approve', exact: true }).click();
	await expect(ada.getByRole('region', { name: 'Details' })).toContainText('Approved');
	await ada.goto('/it/changes/templates?tab=mine');
	await expect(ada.getByText('Nothing is waiting for you.')).toBeVisible();
});

test('a change raised from it is scheduled, with its plans fixed', async () => {
	await tess.goto(template);
	await button('Raise change').click();
	await dialog().getByLabel('Planned start').fill('2027-02-06T09:00');
	await confirm('Raise change');
	await expect(tess).toHaveURL(/\/it\/changes\/IT-C\d+$/);
	await expect(region('Details')).toContainText('Standard');
	await expect(region('Details')).toContainText('Scheduled');
	await expect(region('History')).toContainText('from the template Monthly patching');
	await expect(tess.getByLabel('Add files')).toHaveCount(0);

	await tess.getByRole('link', { name: 'Edit' }).click();
	await expect(tess).toHaveURL(/\/edit$/);
	await expect(field('Risk')).toHaveCount(0);
	await field('Planned start').fill('2027-02-13T09:00');
	await expect(field('Planned end')).toHaveValue('2027-02-13T11:00');
	await button('Save').click();
	await expect(region('History')).toContainText('changed the planned start, planned end');

	await button('Cancel change').click();
	await confirm('Cancel change');
	await expect(region('Details')).toContainText('Draft');
});

test('it can repeat, and waits while the template isn’t approved', async () => {
	await ada.goto(template);
	await ada.getByRole('link', { name: 'Repeat' }).click();
	await ada.getByRole('button', { name: 'Create schedule' }).click();
	const row = ada.getByRole('row', { name: /Monthly patching/ });
	await expect(row).toContainText('Raised: 1 day ahead');

	await ada.goto(template);
	await ada.getByRole('button', { name: 'Delete', exact: true }).click();
	const remove = ada.getByRole('alertdialog');
	await remove.getByRole('button', { name: 'Delete', exact: true }).click();
	await expect(remove).toContainText('schedule');
	await remove.getByRole('button', { name: 'Cancel', exact: true }).click();

	await ada.getByRole('button', { name: 'Withdraw to draft', exact: true }).click();
	await ada.getByRole('alertdialog').getByRole('button', { name: 'Withdraw to draft', exact: true }).click();
	await expect(ada.getByRole('region', { name: 'Details' })).toContainText('Draft');
	await ada.goto('/it/settings/recurring?tab=changes');
	await expect(row).toContainText('isn’t approved');
	await row.getByRole('button', { name: 'Delete' }).click();
	await ada.getByRole('alertdialog').getByRole('button', { name: 'Delete', exact: true }).click();
	await expect(ada.getByText('No recurring changes yet.')).toBeVisible();
});

test('no page errors along the way', async () => {
	const errors = pageErrors.flatMap(([who, list]) => list.map((e) => `${who}: ${e}`));
	expect(errors.filter((e) => !/Failed to load resource: .* (403|404|409|412|422) /.test(e))).toEqual([]);
});
