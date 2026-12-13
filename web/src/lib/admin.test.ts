// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, expect, it } from 'vitest';
import {
	catalogue,
	explicitOnly,
	includedBy,
	reviewChoices,
	signInLabel,
	timeZones,
	type AdminUser
} from './admin.ts';

// The server's rules as GET /permissions returns them (internal/rbac).
const cat = catalogue([
	{ name: 'ticket.create', scope: 'department', implies: [] },
	{ name: 'ticket.read_own', scope: 'department', implies: [] },
	{ name: 'ticket.reply_own', scope: 'department', implies: [] },
	{ name: 'ticket.read', scope: 'department', implies: ['ticket.read_own'] },
	{ name: 'ticket.read_internal', scope: 'department', implies: ['ticket.read'] },
	{ name: 'ticket.reply', scope: 'department', implies: ['ticket.read', 'ticket.reply_own'] },
	{ name: 'ticket.note', scope: 'department', implies: ['ticket.read_internal'] },
	{ name: 'ticket.assign', scope: 'department', implies: ['ticket.read'] },
	{ name: 'dept.admin', scope: 'department', implies: [] }
]);

describe('includedBy', () => {
	it('follows implications transitively', () => {
		const m = includedBy(['ticket.note'], cat);
		expect(m.get('ticket.read_internal')).toBe('ticket.note');
		expect(m.get('ticket.read')).toBe('ticket.note');
		expect(m.get('ticket.read_own')).toBe('ticket.note');
		expect(m.has('ticket.note')).toBe(false);
	});
	it('names the first granter alphabetically', () => {
		expect(includedBy(['ticket.reply', 'ticket.assign'], cat).get('ticket.read')).toBe('ticket.assign');
	});
	it('is empty for permissions that grant nothing', () => {
		expect(includedBy(['ticket.create', 'dept.admin'], cat).size).toBe(0);
	});
});

describe('explicitOnly', () => {
	it.each([
		[['ticket.note', 'ticket.read_internal', 'ticket.read', 'ticket.read_own'], ['ticket.note']],
		[
			['ticket.reply', 'ticket.reply_own', 'ticket.create'],
			['ticket.create', 'ticket.reply']
		],
		[['ticket.read_own'], ['ticket.read_own']],
		[[], []]
	])('%j → %j', (input, want) => expect(explicitOnly(input, cat)).toEqual(want));
});

describe('signInLabel', () => {
	const base = { source: 'local', providers: [] } as unknown as AdminUser;
	it.each([
		[{ ...base }, 'Local'],
		[{ ...base, source: 'external', providers: ['Entra ID'] }, 'Entra ID'],
		[{ ...base, source: 'external', providers: ['Contoso AD', 'Entra ID'] }, 'Contoso AD, Entra ID'],
		[{ ...base, source: 'external', providers: [] }, 'Directory']
	] as [AdminUser, string][])('%#', (u, want) => expect(signInLabel(u)).toBe(want));
});

describe('timeZones', () => {
	it('includes UTC and keeps an unknown current zone', () => {
		const z = timeZones('Mars/Olympus_Mons');
		expect(z[0]).toBe('Mars/Olympus_Mons');
		expect(z).toContain('UTC');
		expect(z).toContain('Europe/London');
	});
});

describe('reviewChoices', () => {
	const offered = ['kb.publish', 'kb.read_internal', 'kb.write', 'change.approve'];
	const kb = catalogue([
		{ name: 'kb.publish', scope: 'department', implies: ['kb.write'] },
		{ name: 'kb.write', scope: 'department', implies: ['kb.read_internal'] },
		{ name: 'kb.read_internal', scope: 'department', implies: [] },
		{ name: 'change.approve', scope: 'department', implies: [] }
	]);

	it.each([
		{ ticked: [], add: [], dismiss: offered },
		{ ticked: ['change.approve'], add: ['change.approve'], dismiss: offered.slice(0, 3) },
		// What a ticked permission includes is neither added nor dismissed.
		{ ticked: ['kb.publish'], add: ['kb.publish'], dismiss: ['change.approve'] }
	])('ticking $ticked', ({ ticked, add, dismiss }) => {
		expect(reviewChoices(offered, ticked, kb)).toEqual({ add, dismiss });
	});
});
