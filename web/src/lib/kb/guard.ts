// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

import { beforeNavigate } from '$app/navigation';

/** Asks before leaving a page with unsaved writing. Call during setup. */
export function guardUnsaved(dirty: () => boolean) {
	beforeNavigate((nav) => {
		if (!dirty()) return;
		// Closing or reloading the tab: cancel makes the browser ask.
		if (nav.willUnload || !confirm('Leave without saving your changes?')) nav.cancel();
	});
}
