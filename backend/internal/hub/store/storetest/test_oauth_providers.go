package storetest

import (
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/userid"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (s *Suite) testOAuthProviders(t *testing.T) {
	seedProvider := func(t *testing.T, st store.Store, name string, enabled bool) string {
		t.Helper()
		provID := id.Generate()
		err := st.OAuthProviders().Create(ctx, store.CreateOAuthProviderParams{
			ID:           provID,
			ProviderType: leapmuxv1.IdentityProviderType_IDENTITY_PROVIDER_TYPE_OIDC,
			Name:         name,
			IssuerURL:    "https://issuer.example.com",
			ClientID:     "client-" + name,
			ClientSecret: []byte("secret-" + name),
			Scopes:       "openid profile email",
			TrustEmail:   true,
			Enabled:      enabled,
		})
		require.NoError(t, err)
		return provID
	}

	t.Run("create and get by id", func(t *testing.T) {
		st := s.NewStore(t)
		provID := seedProvider(t, st, "test-prov", true)

		prov, err := st.OAuthProviders().GetByID(ctx, provID)
		require.NoError(t, err)
		assert.Equal(t, provID, prov.ID)
		assert.Equal(t, leapmuxv1.IdentityProviderType_IDENTITY_PROVIDER_TYPE_OIDC, prov.ProviderType)
		assert.Equal(t, "test-prov", prov.Name)
		assert.Equal(t, "https://issuer.example.com", prov.IssuerURL)
		assert.Equal(t, "client-test-prov", prov.ClientID)
		assert.Equal(t, []byte("secret-test-prov"), prov.ClientSecret)
		assert.Equal(t, "openid profile email", prov.Scopes)
		assert.True(t, prov.TrustEmail)
		assert.Equal(t, leapmuxv1.OAuthResponseMode_O_AUTH_RESPONSE_MODE_QUERY, prov.ResponseMode)
		assert.True(t, prov.Enabled)
		assert.False(t, prov.CreatedAt.IsZero())

		formPostID := id.Generate()
		require.NoError(t, st.OAuthProviders().Create(ctx, store.CreateOAuthProviderParams{
			ID:           formPostID,
			ProviderType: leapmuxv1.IdentityProviderType_IDENTITY_PROVIDER_TYPE_OIDC,
			Name:         "apple-prov",
			IssuerURL:    "https://appleid.apple.com",
			ClientID:     "client-apple",
			ClientSecret: []byte("secret-apple"),
			Scopes:       "openid name email",
			TrustEmail:   true,
			ResponseMode: leapmuxv1.OAuthResponseMode_O_AUTH_RESPONSE_MODE_FORM_POST,
			Enabled:      true,
		}))
		gotFP, err := st.OAuthProviders().GetByID(ctx, formPostID)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.OAuthResponseMode_O_AUTH_RESPONSE_MODE_FORM_POST, gotFP.ResponseMode)

		for _, tc := range []struct {
			name           string
			formPostOffset time.Duration
		}{
			{name: "form-post provider is older", formPostOffset: -time.Minute},
			{name: "providers share a creation timestamp"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				createdAt := prov.CreatedAt.Add(tc.formPostOffset)
				require.NoError(t, st.TestHelper().SetCreatedAt(ctx, store.EntityOAuthProviders, formPostID, createdAt))

				all, err := st.OAuthProviders().ListAll(ctx)
				require.NoError(t, err)
				require.Len(t, all, 2)
				modesByID := make(map[string]leapmuxv1.OAuthResponseMode, len(all))
				for _, listed := range all {
					modesByID[listed.ID] = listed.ResponseMode
				}
				assert.Equal(t, map[string]leapmuxv1.OAuthResponseMode{
					provID:     leapmuxv1.OAuthResponseMode_O_AUTH_RESPONSE_MODE_QUERY,
					formPostID: leapmuxv1.OAuthResponseMode_O_AUTH_RESPONSE_MODE_FORM_POST,
				}, modesByID)
			})
		}
	})

	t.Run("get by id not found", func(t *testing.T) {
		st := s.NewStore(t)
		_, err := st.OAuthProviders().GetByID(ctx, "nonexistent")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("list enabled", func(t *testing.T) {
		st := s.NewStore(t)
		seedProvider(t, st, "enabled-prov", true)
		seedProvider(t, st, "disabled-prov", false)

		enabled, err := st.OAuthProviders().ListEnabled(ctx)
		require.NoError(t, err)
		require.Len(t, enabled, 1)
		assert.Equal(t, "enabled-prov", enabled[0].Name)
	})

	t.Run("list all", func(t *testing.T) {
		st := s.NewStore(t)
		seedProvider(t, st, "prov-a", true)
		seedProvider(t, st, "prov-b", false)

		all, err := st.OAuthProviders().ListAll(ctx)
		require.NoError(t, err)
		assert.Len(t, all, 2)
	})

	t.Run("update enabled", func(t *testing.T) {
		st := s.NewStore(t)
		provID := seedProvider(t, st, "toggle-prov", true)

		err := st.OAuthProviders().UpdateEnabled(ctx, store.UpdateOAuthProviderEnabledParams{
			ID:      provID,
			Enabled: false,
		})
		require.NoError(t, err)

		prov, err := st.OAuthProviders().GetByID(ctx, provID)
		require.NoError(t, err)
		assert.False(t, prov.Enabled)
	})

	t.Run("delete", func(t *testing.T) {
		st := s.NewStore(t)
		provID := seedProvider(t, st, "del-prov", true)

		err := st.OAuthProviders().Delete(ctx, provID)
		require.NoError(t, err)

		_, err = st.OAuthProviders().GetByID(ctx, provID)
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("list enabled empty", func(t *testing.T) {
		st := s.NewStore(t)

		enabled, err := st.OAuthProviders().ListEnabled(ctx)
		require.NoError(t, err)
		require.NotNil(t, enabled)
		assert.Empty(t, enabled)
	})

	t.Run("list all empty", func(t *testing.T) {
		st := s.NewStore(t)

		all, err := st.OAuthProviders().ListAll(ctx)
		require.NoError(t, err)
		require.NotNil(t, all)
		assert.Empty(t, all)
	})

	t.Run("delete then get", func(t *testing.T) {
		st := s.NewStore(t)
		provID := seedProvider(t, st, "del-get-prov", true)

		err := st.OAuthProviders().Delete(ctx, provID)
		require.NoError(t, err)

		_, err = st.OAuthProviders().GetByID(ctx, provID)
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("delete cascades to user links", func(t *testing.T) {
		st := s.NewStore(t)
		prov := SeedOAuthProvider(t, st, "cascade-prov")
		user := SeedUser(t, st, "cascade-user")

		err := st.OAuthUserLinks().Create(ctx, store.CreateOAuthUserLinkParams{
			UserID:          userid.MustNew(user.ID),
			ProviderID:      prov.ID,
			ProviderSubject: "sub-cascade",
		})
		require.NoError(t, err)

		err = st.OAuthProviders().Delete(ctx, prov.ID)
		require.NoError(t, err)

		// User links should be gone.
		links, err := st.OAuthUserLinks().ListByUser(ctx, userid.MustNew(user.ID))
		require.NoError(t, err)
		assert.Empty(t, links)
	})

	t.Run("deleted provider excluded from list all and list enabled", func(t *testing.T) {
		st := s.NewStore(t)
		alive := SeedOAuthProvider(t, st, "alive-prov")
		dead := SeedOAuthProvider(t, st, "dead-prov")

		err := st.OAuthProviders().Delete(ctx, dead.ID)
		require.NoError(t, err)

		all, err := st.OAuthProviders().ListAll(ctx)
		require.NoError(t, err)
		for _, p := range all {
			assert.NotEqual(t, dead.ID, p.ID, "deleted provider should not appear in list all")
		}

		enabled, err := st.OAuthProviders().ListEnabled(ctx)
		require.NoError(t, err)
		for _, p := range enabled {
			assert.NotEqual(t, dead.ID, p.ID, "deleted provider should not appear in list enabled")
		}

		// Alive provider should still be there.
		assert.True(t, len(all) >= 1)
		found := false
		for _, p := range all {
			if p.ID == alive.ID {
				found = true
			}
		}
		assert.True(t, found, "alive provider should still appear in list all")
	})

	t.Run("update enabled reflected in list enabled", func(t *testing.T) {
		st := s.NewStore(t)
		p1 := SeedOAuthProvider(t, st, "toggle-prov1")
		p2 := SeedOAuthProvider(t, st, "toggle-prov2")

		// Disable p1.
		err := st.OAuthProviders().UpdateEnabled(ctx, store.UpdateOAuthProviderEnabledParams{
			ID: p1.ID, Enabled: false,
		})
		require.NoError(t, err)

		enabled, err := st.OAuthProviders().ListEnabled(ctx)
		require.NoError(t, err)
		for _, p := range enabled {
			assert.NotEqual(t, p1.ID, p.ID, "disabled provider should not appear")
		}
		found := false
		for _, p := range enabled {
			if p.ID == p2.ID {
				found = true
			}
		}
		assert.True(t, found, "enabled provider should still appear")
	})

	t.Run("update enabled toggle", func(t *testing.T) {
		st := s.NewStore(t)
		provID := seedProvider(t, st, "toggle2-prov", true)

		// Verify initially enabled.
		prov, err := st.OAuthProviders().GetByID(ctx, provID)
		require.NoError(t, err)
		assert.True(t, prov.Enabled)

		// Disable.
		err = st.OAuthProviders().UpdateEnabled(ctx, store.UpdateOAuthProviderEnabledParams{
			ID: provID, Enabled: false,
		})
		require.NoError(t, err)

		prov, err = st.OAuthProviders().GetByID(ctx, provID)
		require.NoError(t, err)
		assert.False(t, prov.Enabled)

		// Re-enable.
		err = st.OAuthProviders().UpdateEnabled(ctx, store.UpdateOAuthProviderEnabledParams{
			ID: provID, Enabled: true,
		})
		require.NoError(t, err)

		prov, err = st.OAuthProviders().GetByID(ctx, provID)
		require.NoError(t, err)
		assert.True(t, prov.Enabled)
	})

	t.Run("update client secret", func(t *testing.T) {
		st := s.NewStore(t)
		provID := seedProvider(t, st, "rotate-prov", true)

		err := st.OAuthProviders().UpdateClientSecret(ctx, store.UpdateOAuthProviderClientSecretParams{
			ID:           provID,
			ClientSecret: []byte("rotated-secret-value"),
		})
		require.NoError(t, err)

		prov, err := st.OAuthProviders().GetByID(ctx, provID)
		require.NoError(t, err)
		assert.Equal(t, []byte("rotated-secret-value"), prov.ClientSecret)
		assert.Equal(t, "rotate-prov", prov.Name)

		err = st.OAuthProviders().UpdateClientSecret(ctx, store.UpdateOAuthProviderClientSecretParams{
			ID:           "missing-provider-id",
			ClientSecret: []byte("rotated-secret-value"),
		})
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}
