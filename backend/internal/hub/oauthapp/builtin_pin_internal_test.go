package oauthapp

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
)

// The built-in ceilings hand-spell the grantable vocabulary, and nothing else
// links them to it: a scope added to scope.proto would silently never reach
// the control CLI's or the service account's registration. This pin makes
// that day a test failure instead, so widening a built-in ceiling stays a
// conscious decision.
func TestBuiltInCeilingsMatchTheGrantableVocabulary(t *testing.T) {
	// Order-insensitive: the constant stays in enum order (its own doc calls
	// it a constant of the build), while SortedTokens is alphabetical. What
	// must not drift is the SET of tokens.
	want := strings.Join(authscope.EveryGrantableScope().SortedTokens(), " ")
	got := ControlCLIScopes
	assert.ElementsMatch(t, strings.Fields(want), strings.Fields(got),
		"the control CLI's ceiling must list every grantable token; update it beside scope.proto")
	wantService := authscope.EveryGrantableScope().Without(
		leapmuxv1.Scope_SCOPE_COMPUTER_READ,
		leapmuxv1.Scope_SCOPE_COMPUTER_WRITE,
		leapmuxv1.Scope_SCOPE_COMPUTER_ADMIN,
	).SortedTokens()
	assert.ElementsMatch(t, wantService, strings.Fields(ServiceAccountScopes),
		"the service account's ceiling must cover every grantable token except computer:*")
	require.NotEmpty(t, want)
}

// The desktop handoff's constants pin its registration shape: a public
// loopback client, the authorization_code grant alone, no scope, and the one
// built-in whose authorization mints a Hub session. The consent page reads
// the authorization capability, which IssuesSession reads from
// DesktopIssuesSessions, so exactly one built-in may carry it.
func TestDesktopBuiltInConstants(t *testing.T) {
	assert.Equal(t, "leapmux-desktop", DesktopClientID)
	assert.Equal(t, "LeapMux Desktop", DesktopName)
	assert.Equal(t, "http://127.0.0.1/callback", DesktopRedirectURI)
	assert.Equal(t, "authorization_code", DesktopGrantTypes)
	assert.Empty(t, DesktopScopes)

	require.True(t, IsBuiltIn(DesktopClientID))
	assert.Contains(t, BuiltInClientIDs(), DesktopClientID)

	assert.True(t, DesktopIssuesSessions,
		"the desktop's authorization mints a session, which is the whole point of its handoff")
}
