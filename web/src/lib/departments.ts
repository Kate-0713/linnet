// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

/** A department in the switcher. */
export type DepartmentBrief = { id: string; name: string; slug: string; ticket_prefix: string };

/** A department with what the viewer may do there. */
export type Department = DepartmentBrief & {
	auto_close_days: number;
	archived: boolean;
	my_permissions: string[];
};

export function can(d: Department | null | undefined, permission: string): boolean {
	return !!d && d.my_permissions.includes(permission);
}
