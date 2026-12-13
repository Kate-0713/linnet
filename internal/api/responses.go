// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"time"

	"github.com/kate-0713/linnet/internal/openapi"
)

// Response bodies that used to be ad-hoc maps or anonymous structs, named
// so the OpenAPI document can describe them (ADR 23). Each is written by
// exactly the handler that documents it.

type sessionWithPermissionsJSON struct {
	sessionJSON
	GlobalPermissions []string `json:"global_permissions"`
}

type setupStatusJSON struct {
	Needed bool `json:"needed" doc:"true until the first admin has been created"`
}

type totpEnrolmentJSON struct {
	Secret     string `json:"secret" doc:"base32 TOTP secret, for manual entry"`
	OtpauthURL string `json:"otpauth_url" doc:"otpauth:// URL, for a QR code"`
}

type recoveryCodesJSON struct {
	RecoveryCodes []string `json:"recovery_codes" doc:"shown once; each works once"`
}

type privateDestinationsJSON struct {
	PrivateDestinations []string `json:"private_destinations" doc:"CIDR ranges webhooks and mailboxes may reach on private networks"`
}

type schedulePreviewJSON struct {
	Upcoming []time.Time `json:"upcoming"`
}

type secretJSON struct {
	Secret string `json:"secret" doc:"shown once"`
}

type inviteJSON struct {
	User adminUserJSON `json:"user"`
	Link linkJSON      `json:"link" doc:"send this to the person; it's shown once"`
}

type linkResultJSON struct {
	Link linkJSON `json:"link" doc:"send this to the person; it's shown once"`
}

type messageCreatedJSON struct {
	Message messageJSON `json:"message"`
	Ticket  ticketJSON  `json:"ticket"`
}

type tokenListJSON struct {
	Items  []tokenJSON `json:"items"`
	Scopes []string    `json:"scopes" doc:"every scope a token may have"`
}

type webhookListJSON struct {
	Items      []webhookJSON `json:"items"`
	EventTypes []string      `json:"event_types" doc:"every event a webhook can subscribe to"`
}

type deliveryTestJSON struct {
	OK        bool   `json:"ok"`
	Status    int    `json:"status,omitempty" doc:"the receiver's HTTP status, when it answered"`
	To        string `json:"to,omitempty" doc:"the address a test email went to"`
	Error     string `json:"error,omitempty"`
	Permanent bool   `json:"permanent,omitempty" doc:"retrying won't help"`
}

type providerTestUserJSON struct {
	DN          string   `json:"dn"`
	Subject     string   `json:"subject"`
	Username    string   `json:"username"`
	DisplayName string   `json:"display_name"`
	Email       string   `json:"email"`
	Groups      []string `json:"groups"`
}

type providerTestJSON struct {
	OK    bool                  `json:"ok"`
	Error *string               `json:"error"`
	Found bool                  `json:"found"`
	User  *providerTestUserJSON `json:"user,omitempty"`
}

type linkInfoJSON struct {
	Kind        string    `json:"kind" enum:"invite,password_reset"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type oidcOptionJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// OpenAPIOptional describes a PATCH field: absent, null or a value.
func (optional[T]) OpenAPIOptional() any {
	var z T
	return z
}

var _ openapi.Optional = optional[string]{}
