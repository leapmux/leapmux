package webauthn

import (
	"encoding/json"

	"github.com/go-webauthn/webauthn/protocol"
	gowebauthn "github.com/go-webauthn/webauthn/webauthn"

	"github.com/leapmux/leapmux/internal/hub/store"
)

// user adapts a LeapMux account to go-webauthn's User interface. source
// carries the loaded store row so callers can reuse it without a second
// query after a ceremony.
type user struct {
	id          []byte
	name        string
	displayName string
	credentials []gowebauthn.Credential
	// credentialRowIDs relates authenticator IDs to the loaded registrations.
	// The mapping lives only for this verification and is never cached.
	credentialRowIDs map[string]string
	source           *store.User
}

// newUser adapts the account and the given ones of its passkeys.
func newUser(source *store.User, stored []store.PasskeyCredential) *user {
	credentials := make([]gowebauthn.Credential, 0, len(stored))
	rowIDs := make(map[string]string, len(stored))
	for _, c := range stored {
		rowIDs[string(c.CredentialID)] = c.ID
		var transports []protocol.AuthenticatorTransport
		if c.Transports != "" && c.Transports != "[]" {
			_ = json.Unmarshal([]byte(c.Transports), &transports)
		}
		credentials = append(credentials, gowebauthn.Credential{
			ID:        c.CredentialID,
			PublicKey: c.PublicKey,
			Transport: transports,
			Flags: gowebauthn.CredentialFlags{
				BackupEligible: c.BackupEligible,
				BackupState:    c.BackupState,
			},
			Authenticator: gowebauthn.Authenticator{
				AAGUID:    c.AAGUID,
				SignCount: uint32(c.SignCount),
			},
		})
	}
	return &user{
		id:               userIDBytes(source.ID),
		name:             source.Username,
		displayName:      source.DisplayName,
		credentials:      credentials,
		credentialRowIDs: rowIDs,
		source:           source,
	}
}

func (u *user) WebAuthnID() []byte                           { return u.id }
func (u *user) WebAuthnName() string                         { return u.name }
func (u *user) WebAuthnDisplayName() string                  { return u.displayName }
func (u *user) WebAuthnCredentials() []gowebauthn.Credential { return u.credentials }

// userIDBytes is the WebAuthn user handle of an account: its ID, which is random. So
// the handle reveals neither the username nor the email address, and it stays the same
// when these change.
func userIDBytes(userID string) []byte {
	return []byte(userID)
}
