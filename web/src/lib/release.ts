// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// New releases (ADR 28): /api/v1/system/release, for system admins.

export type ReleaseStatus = {
	current: string;
	release_build: boolean;
	latest: string;
	latest_url: string;
	published_at: string | null;
	update_available: boolean;
	check_enabled: boolean;
	checked_at: string | null;
	error: string;
	can_update: boolean;
	update_blocker: string;
	update_phase: UpdatePhase;
	update_to: string;
	update_error: string;
};

export type UpdatePhase = 'idle' | 'downloading' | 'backing_up' | 'installing' | 'restarting' | 'failed';

export const phaseLabels: Record<UpdatePhase, string> = {
	idle: '',
	downloading: 'Downloading and checking the release…',
	backing_up: 'Taking a backup…',
	installing: 'Installing…',
	restarting: 'Restarting…',
	failed: 'The update failed'
};

/** Whether an update is under way (poll until it isn't). */
export function updating(s: ReleaseStatus | null): boolean {
	return !!s && s.update_phase !== 'idle' && s.update_phase !== 'failed';
}

const dismissedKey = 'linnet.releaseDismissed';

/** The release whose banner was dismissed, if any. */
export function dismissedRelease(): string {
	try {
		return localStorage.getItem(dismissedKey) ?? '';
	} catch {
		return '';
	}
}

export function dismissRelease(version: string) {
	try {
		localStorage.setItem(dismissedKey, version);
	} catch {
		// Private browsing: the banner comes back next time.
	}
}

/** Whether to show the banner: a newer release, not dismissed. Dismissing
 * one release doesn't hide the next. */
export function showBanner(s: ReleaseStatus | null, dismissed: string): boolean {
	return !!s && s.check_enabled && s.update_available && s.latest !== dismissed;
}
