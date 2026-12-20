package service_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// Both OAuth flows require explicit consent to configure a Worker or administer the Hub.
func TestOAuthScopeRequiresExplicitConsent(t *testing.T) {
	t.Parallel()

	adminTokens := func() []string {
		var out []string
		for _, scope := range authscope.AdminScopes() {
			token, ok := authscope.Token(scope)
			require.True(t, ok)
			out = append(out, token)
		}
		return out
	}()
	require.NotEmpty(t, adminTokens)

	for _, requested := range []string{"", "worker:setup", "terminal:write", "terminal:read", "worker:exec"} {
		assertGrant := func(t *testing.T, raw string) {
			t.Helper()
			granted := strings.Fields(raw)
			require.Contains(t, granted, "worker:read")
			switch requested {
			case "":
				assert.NotContains(t, granted, "worker:setup")
				assert.Contains(t, granted, "workspace:read")
			case "terminal:write":
				assert.ElementsMatch(t, []string{"worker:read", "worker:exec", "terminal:read", "terminal:write"}, granted)
			default:
				assert.ElementsMatch(t, []string{requested, "worker:read"}, granted)
			}
			for _, token := range adminTokens {
				assert.NotContains(t, granted, token)
			}
		}
		t.Run("consent "+requested, func(t *testing.T) {
			t.Parallel()
			env := setupAPIAuth(t)
			verifier, challenge := pkceVerifierAndChallenge()

			form := url.Values{
				"client_id":             {oauthapp.ControlCLIClientID},
				"response_type":         {"code"},
				"code_challenge_method": {"S256"},
				"redirect_uri":          {"http://127.0.0.1:54321/callback"},
				"state":                 {"state-1"},
				"code_challenge":        {challenge},
				"decision":              {"allow"},
				"installation_name":     {"laptop"},
			}
			if requested != "" {
				form.Set("scope", requested)
			}
			resp := postConsentForm(t, env.server.URL+"/oauth/consent", form, env.elevatedAdminCookie(t))
			require.Equal(t, http.StatusFound, resp.StatusCode)
			loc, err := url.Parse(resp.Header.Get("Location"))
			require.NoError(t, err)

			token, err := http.PostForm(env.server.URL+"/oauth/token", url.Values{
				"grant_type":    {"authorization_code"},
				"client_id":     {oauthapp.ControlCLIClientID},
				"redirect_uri":  {"http://127.0.0.1:54321/callback"},
				"code":          {loc.Query().Get("code")},
				"code_verifier": {verifier},
			})
			require.NoError(t, err)
			defer func() { _ = token.Body.Close() }()
			require.Equal(t, http.StatusOK, token.StatusCode)
			body := decodeJSONBody(t, token)
			granted, _ := body["scope"].(string)
			assertGrant(t, granted)
		})

		t.Run("device "+requested, func(t *testing.T) {
			t.Parallel()
			env := setupAPIAuth(t)
			cookie := env.elevatedAdminCookie(t)

			form := url.Values{}
			if requested != "" {
				form.Set("scope", requested)
			}
			deviceCode, userCode := startDeviceAuthorization(t, env, form)
			approve, err := postForm(env.server.URL+"/oauth/device",
				url.Values{"user_code": {userCode}, "decision": {"allow"}}, cookie)
			require.NoError(t, err)
			defer func() { _ = approve.Body.Close() }()
			require.Equal(t, http.StatusOK, approve.StatusCode)

			row, ok := env.deviceAuths.Get(hubtestutil.TestSecretHasher().Hash(deviceCode))
			require.True(t, ok)
			assertGrant(t, row.GrantedScopes)
		})

	}

	// An app that ASKS still gets it, so the default is a default and not a
	// ceiling nobody can reach.
	t.Run("a named admin scope is still granted", func(t *testing.T) {
		t.Parallel()
		env := setupAPIAuth(t)
		cookie := env.elevatedAdminCookie(t)

		deviceCode, userCode := startDeviceAuthorization(t, env, url.Values{"scope": {"admin:read"}})
		// An admin-reaching ask takes the SECOND step the confirm flow adds:
		// the first Allow answers with the confirmation page and binds
		// nothing, and the Allow that carries admin_confirmed grants.
		first, err := postForm(env.server.URL+"/oauth/device",
			url.Values{"user_code": {userCode}, "decision": {"allow"}}, cookie)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, first.StatusCode)
		_ = first.Body.Close()
		approve, err := postForm(env.server.URL+"/oauth/device",
			url.Values{"user_code": {userCode}, "decision": {"allow"}, "admin_confirmed": {"1"}}, cookie)
		require.NoError(t, err)
		defer func() { _ = approve.Body.Close() }()
		require.Equal(t, http.StatusOK, approve.StatusCode)

		row, ok := env.deviceAuths.Get(hubtestutil.TestSecretHasher().Hash(deviceCode))
		require.True(t, ok)
		assert.Equal(t, "admin:read", row.GrantedScopes)

		// And it reaches the stored credential, not just the grant row.
		token, err := http.PostForm(env.server.URL+"/oauth/token", url.Values{
			"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
			"client_id":   {oauthapp.ControlCLIClientID},
			"device_code": {deviceCode},
		})
		require.NoError(t, err)
		defer func() { _ = token.Body.Close() }()
		require.Equal(t, http.StatusOK, token.StatusCode)

		page, err := env.store.APITokens().ListByUser(context.Background(), store.ListAPITokensByUserParams{
			UserID: userid.MustNew(env.userID), PageParams: store.PageParams{Limit: 50},
		})
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		assert.Equal(t, "admin:read", page.Rows[0].GrantedScopes)
	})
}
