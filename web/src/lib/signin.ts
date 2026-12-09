// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

/** What the sign-in page says for each /login?sso_error= code. */
const ssoMessages: Record<string, string> = {
	expired: 'That sign-in took too long or was started in another browser. Please try again.',
	denied: 'Sign-in was cancelled, or your account is deactivated.',
	provider_error:
		"The identity provider's response couldn't be verified. Try again, or ask an administrator.",
	unavailable: 'That sign-in method is no longer available.',
	no_access: 'Your account has no access to Linnet yet. Ask an administrator to add you to a department.',
	username_taken:
		'A Linnet account with your username already exists. Ask an administrator to link it to this sign-in method.',
	bad_username: "Your username from the identity provider can't be used in Linnet. Ask an administrator.",
	error: 'Something went wrong signing you in. Please try again.'
};

export function ssoErrorMessage(code: string | null): string {
	if (!code) return '';
	return ssoMessages[code] ?? ssoMessages.error;
}
