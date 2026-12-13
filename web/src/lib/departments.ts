// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

/** A department in the switcher. */
export type DepartmentBrief = { id: string; name: string; slug: string; ticket_prefix: string };

/** A department with what the viewer may do there. */
export type Department = DepartmentBrief & {
	auto_close_days: number;
	archived: boolean;
	/** The hours SLA clocks count; null: round the clock. */
	business_calendar_id: string | null;
	my_permissions: string[];
};

export function can(d: Department | null | undefined, permission: string): boolean {
	return !!d && d.my_permissions.includes(permission);
}

/** The settings pages of a department, with the permission each needs. */
export function settingsSections(slug: string) {
	return [
		{ href: `/${slug}/settings/members`, label: 'Members', permission: 'dept.admin' },
		{ href: `/${slug}/settings/groups`, label: 'Group mappings', permission: 'dept.admin' },
		{ href: `/${slug}/settings/details`, label: 'Details and categories', permission: 'dept.admin' },
		{ href: `/${slug}/settings/tags`, label: 'Tags', permission: 'dept.admin' },
		{ href: `/${slug}/settings/sla`, label: 'SLA policies', permission: 'dept.admin' },
		{ href: `/${slug}/settings/email`, label: 'Email', permission: 'dept.admin' },
		{ href: `/${slug}/settings/webhooks`, label: 'Webhooks and Matrix', permission: 'dept.admin' },
		{ href: `/${slug}/settings/alerts`, label: 'Alerts', permission: 'dept.admin' },
		{ href: `/${slug}/settings/recurring`, label: 'Recurring tickets', permission: 'recurring.manage' }
	];
}

/** The settings pages the viewer may open. */
export function mySettingsSections(d: Department) {
	return settingsSections(d.slug).filter((s) => can(d, s.permission));
}
