// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Inbound alert webhooks (ADR 26): /api/v1/departments/{dept}/alert-sources.

export type AlertFormat = 'generic' | 'grafana' | 'uptime_kuma' | 'beszel';
export type Level = 'high' | 'medium' | 'low';

export type AlertSource = {
	id: string;
	name: string;
	format: AlertFormat;
	requester_id: string;
	requester_name: string;
	impact: Level;
	urgency: Level;
	active: boolean;
	last_received_at: string | null;
	last_error: string;
	firing: number;
	/** Only straight after creating. */
	token?: string;
};

export type AlertItem = {
	id: string;
	key: string;
	state: 'firing' | 'resolved';
	count: number;
	opened_at: string;
	last_seen_at: string;
	ticket_key: string;
	ticket_title: string;
	ticket_status: string;
};

export const formatLabels: Record<AlertFormat, string> = {
	grafana: 'Grafana Alerting',
	uptime_kuma: 'Uptime Kuma',
	beszel: 'Beszel',
	generic: 'Generic JSON'
};

/** Where an alert source posts: the token is the only credential. */
export function alertURL(origin: string, token: string): string {
	return `${origin.replace(/\/+$/, '')}/api/v1/alerts/${token}`;
}

/** Each tool's setup, in a sentence or two. */
export function setupHint(f: AlertFormat, url: string): string {
	switch (f) {
		case 'grafana':
			return `In Grafana, add a contact point with the Webhook integration and this URL, then route alerts to it. Keep "Disable resolved message" off so recoveries reach Linnet.`;
		case 'uptime_kuma':
			return `In Uptime Kuma, add a notification of type Webhook with this URL and the request body "Preset - application/json", then turn it on for your monitors.`;
		case 'beszel':
			return `In Beszel's notification settings, add the URL generic+${url}?template=json (a Shoutrrr generic URL), then turn on alerts for your systems.`;
		default:
			return `POST JSON: {"key": "…", "status": "firing" or "resolved", "title": "…", "message": "…"}. Notifications with the same key update one ticket.`;
	}
}
