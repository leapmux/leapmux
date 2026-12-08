package service

import (
	"errors"
	"net/http"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
)

// credentialDescription is the answer of GET /oauth/credential: what the
// presented credential is.
type credentialDescription struct {
	TokenID  string `json:"token_id"`
	ClientID string `json:"client_id"`
	UserID   string `json:"user_id"`
	// Username is present only when the grant reaches account:read, the scope
	// that reads the account's profile.
	Username string `json:"username,omitempty"`
	// Scope is the grant in the RFC 6749 section 3.3 form that /oauth/token
	// returns.
	Scope string `json:"scope"`
	// ExpiresIn is the number of seconds until the presented access token
	// expires. Every API token ends within auth.AbsoluteTokenLifetime, so the
	// field is absent only for a deadline that the validator reports as never.
	// A pointer, so that a token that expires during this request reads as 0
	// rather than as a credential that never expires.
	ExpiresIn *int `json:"expires_in,omitempty"`
}

// handleDescribeCredential answers GET /oauth/credential with the account, the
// app, the grant and the expiry of the credential that calls it. `leapmux auth
// login --with-token` reads it to write the credential file of the CLI.
//
// It requires no scope, for the reason /oauth/revoke requires none: the caller
// presents the credential that it asks about, and the answer describes that
// credential alone. The username is the one exception. It belongs to the
// account's profile, which account:read guards, so a narrower grant learns the
// ID of its account and not its name.
func (h *OAuthServerHandler) handleDescribeCredential(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	user, err := auth.AuthenticateHTTP(r.Context(), r, auth.HTTPAuthOpts{
		Store:     h.store,
		Validator: h.validator,
	})
	if err != nil && !errors.Is(err, auth.ErrHTTPUnauthenticated) {
		writeInternalError(w, "credential description authentication failed", err)
		return
	}
	if err != nil || user == nil {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_token", "an API token is required")
		return
	}
	tokenID := user.Credential.APITokenID()
	if tokenID == "" {
		writeOAuthError(w, http.StatusBadRequest, "unsupported_credential", "only an API token can be described")
		return
	}
	scope, err := user.Scopes.Storable()
	if err != nil {
		writeInternalError(w, "credential description scope", err)
		return
	}
	description := credentialDescription{
		TokenID:  tokenID,
		ClientID: user.Credential.ClientID(),
		UserID:   user.ID.String(),
		Scope:    scope,
	}
	if user.Scopes.Allows(leapmuxv1.Scope_SCOPE_ACCOUNT_READ) {
		description.Username = user.Username
	}
	if expiresAt, ok := user.CredentialExpiresAt.At(); ok {
		expiresIn := remainingExpiresIn(expiresAt, h.now())
		description.ExpiresIn = &expiresIn
	}
	writeJSON(w, http.StatusOK, description)
}
