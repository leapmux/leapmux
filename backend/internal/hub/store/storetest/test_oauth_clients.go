package storetest

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/keystore"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// testOAuthClients covers the app registry across every dialect.
//
// It runs on Postgres and MySQL with Docker as well as on SQLite,
// which is the point: the visibility rule is a NULL comparison, the half-vouch
// rule is a CHECK constraint, and the delete refusal is a RESTRICT foreign key.
// All three are things the dialects express differently and sqlite alone would
// not settle.
func (s *Suite) testOAuthClients(t *testing.T) {
	ctx := context.Background()
	for _, owned := range []bool{false, true} {
		for _, icon := range []bool{false, true} {
			for _, verified := range []bool{false, true} {
				t.Run(fmt.Sprintf("get and list preserve app fields owned=%v icon=%v verified=%v", owned, icon, verified), func(t *testing.T) {
					st := s.NewStore(t)
					user := SeedUser(t, st, "projection-user")
					owner := userid.MustNew(user.ID)
					params := store.CreateOAuthClientParams{
						ClientID: id.Generate(), ClientName: "Projection app", ClientURI: "https://app.example.com",
						SecretHash: []byte("client-secret-hash"), RedirectURIs: `["https://app.example.com/callback"]`,
						Scopes: "workspace:read agent:read", GrantTypes: `["authorization_code","refresh_token"]`,
						ElevationAllowed: true, RegistrationSource: store.OAuthClientSourceAdmin,
					}
					if owned {
						params.OwnerUserID, params.RegistrationSource = user.ID, store.OAuthClientSourceUser
					}
					if icon {
						params.IconBlob, params.IconMediaType = []byte{1, 2, 3}, "image/png"
					}
					if verified {
						at := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
						params.VerifiedAt, params.VerifiedBy = &at, "historical-verifier"
					}
					created, err := st.OAuthClients().Create(ctx, params)
					require.NoError(t, err)
					assert.Equal(t, icon, created.HasIcon, "the create mapper must retain its distinct icon projection")
					check := func(row store.OAuthClient) {
						t.Helper()
						assert.Equal(t, params.ClientID, row.ClientID)
						assert.Equal(t, params.OwnerUserID, row.OwnerUserID)
						assert.Equal(t, params.SecretHash, row.SecretHash)
						assert.Equal(t, params.ClientName, row.ClientName)
						assert.Equal(t, icon, row.HasIcon)
						assert.Equal(t, params.ClientURI, row.ClientURI)
						assert.Equal(t, params.RedirectURIs, row.RedirectURIs)
						assert.Equal(t, params.Scopes, row.Scopes)
						assert.Equal(t, params.GrantTypes, row.GrantTypes)
						assert.True(t, row.ElevationAllowed)
						assert.Equal(t, params.RegistrationSource, row.RegistrationSource)
						assert.Equal(t, params.VerifiedBy, row.VerifiedBy)
						assert.Equal(t, params.VerifiedAt, row.VerifiedAt)
						assert.False(t, row.CreatedAt.IsZero())
						assert.False(t, row.UpdatedAt.IsZero())
					}
					get, err := st.OAuthClients().Get(ctx, params.ClientID)
					require.NoError(t, err)
					check(*get)
					changed, err := st.OAuthClients().Revoke(ctx, store.OAuthClientOwnershipParams{
						ClientID: params.ClientID, CallerUserID: owner, CallerIsAdmin: !owned,
					})
					require.NoError(t, err)
					require.EqualValues(t, 1, changed)
					page, err := st.OAuthClients().List(ctx, store.ListOAuthClientsParams{
						UserID: owner, IncludeHubWide: true, IncludeRevoked: true, PageParams: store.PageParams{Limit: 100},
					})
					require.NoError(t, err)
					found := false
					for _, row := range page.Rows {
						if row.ClientID == params.ClientID {
							found = true
							check(row)
							assert.NotNil(t, row.RevokedAt)
							assert.Equal(t, get.CreatedAt, row.CreatedAt)
						}
					}
					assert.True(t, found)
				})
			}
		}
	}

	t.Run("every store open seeds the built-in registrations", func(t *testing.T) {
		st := s.NewStore(t)
		for _, clientID := range oauthapp.BuiltInClientIDs() {
			app, err := st.OAuthClients().Get(ctx, clientID)
			require.NoErrorf(t, err, "the store open must seed %s", clientID)
			assert.Equal(t, store.OAuthClientSourceBuiltin, app.RegistrationSource)
			assert.Empty(t, app.OwnerUserID, "a built-in registration is hub-wide")
			assert.Equalf(t, clientID == oauthapp.DesktopClientID, oauthapp.IssuesSession(clientID),
				"only the Desktop descriptor may issue sessions, checked %s", clientID)
			// Against the column's FALSE default, and stated by the seed on
			// purpose: a seeded row that lost it would take
			// `leapmux control admin ...` away with no error anybody could
			// trace back to its source.
			assert.Truef(t, app.ElevationAllowed,
				"%s must ship with the step-up leg available", clientID)
		}

		cli, err := st.OAuthClients().Get(ctx, oauthapp.ControlCLIClientID)
		require.NoError(t, err)
		assert.Equal(t, oauthapp.ControlCLIName, cli.ClientName)
		assert.Contains(t, cli.RedirectURIs, oauthapp.ControlCLIRedirectURI,
			"the CLI's loopback address is a constant of the build")
		// The ceiling and the flow set are as constant as the address: the ids
		// and names were pinned here already, but the SCOPE string was not --
		// so one dialect's migration could drift from the other two with no
		// test noticing, and a CLI credential would silently authenticate
		// against a narrower or wider set depending on the store engine.
		assert.Equal(t, oauthapp.ControlCLIScopes, cli.Scopes,
			"the CLI's seeded ceiling is a constant of the build")
		assert.Equal(t, oauthapp.ControlCLIGrantTypes, cli.GrantTypes,
			"the CLI's seeded flow set is a constant of the build")

		// The service account runs NO flow, which is what makes it an answer to
		// "which app holds this credential" rather than a client.
		svc, err := st.OAuthClients().Get(ctx, oauthapp.ServiceAccountClientID)
		require.NoError(t, err)
		assert.Empty(t, svc.RedirectURIs)
		assert.Empty(t, svc.GrantTypes)
		assert.Equal(t, oauthapp.ServiceAccountScopes, svc.Scopes,
			"the service account's seeded ceiling is a constant of the build")
	})

	t.Run("a boot reconciles the constants and preserves the operator's decisions", func(t *testing.T) {
		st := s.NewStore(t)
		admin := SeedUser(t, st, "builtin-reconcile-admin")
		adminUID, ok := userid.New(admin.ID)
		require.True(t, ok)

		// The operator's ONE decision on a built-in: turn the step-up leg off.
		//
		// Restore it on cleanup: TruncateAll preserves built-in rows, so on
		// the shared-database dialects a flag this subtest leaves flipped
		// survives into every later subtest.
		rows, _, err := st.OAuthClients().SetElevationAllowed(ctx, store.SetOAuthClientElevationAllowedParams{
			ClientID: oauthapp.ControlCLIClientID, ElevationAllowed: false,
			CallerUserID: adminUID, CallerIsAdmin: true,
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), rows)
		t.Cleanup(func() {
			_, _, restoreErr := st.OAuthClients().SetElevationAllowed(context.Background(),
				store.SetOAuthClientElevationAllowedParams{
					ClientID: oauthapp.ControlCLIClientID, ElevationAllowed: true,
					CallerUserID: adminUID, CallerIsAdmin: true,
				})
			require.NoError(t, restoreErr)
		})

		// Simulate a row an OLDER build seeded: stale constants, written the
		// way only the seed itself can write them (every editing verb refuses
		// a built-in, which is the point). The conflict branch leaves the
		// existing row's created_at alone, so record it as it stands.
		before, err := st.OAuthClients().Get(ctx, oauthapp.ControlCLIClientID)
		require.NoError(t, err)
		require.NoError(t, st.OAuthClients().UpsertBuiltIn(ctx, store.UpsertBuiltInClientParams{
			ClientID: oauthapp.ControlCLIClientID, ClientName: "LeapMux control CLI (old)",
			RedirectURIs:       oauthapp.ControlCLIRedirectURI,
			Scopes:             "workspace:read",
			GrantTypes:         "authorization_code",
			RegistrationSource: store.OAuthClientSourceBuiltin,
			ElevationAllowed:   true, // the older build's INSERT default; must NOT re-run
			CreatedAt:          time.Now().UTC(),
			UpdatedAt:          time.Now().UTC(),
		}))

		// The next boot reconciles today's constants.
		require.NoError(t, store.SeedBuiltIns(ctx, st, time.Now().UTC()))

		cli, err := st.OAuthClients().Get(ctx, oauthapp.ControlCLIClientID)
		require.NoError(t, err)
		assert.Equal(t, oauthapp.ControlCLIScopes, cli.Scopes, "a drifted ceiling is restored")
		assert.Equal(t, oauthapp.ControlCLIGrantTypes, cli.GrantTypes, "a drifted flow set is restored")
		// The OPERATOR's decision survives the boot. This is the property that
		// kept the upsert out of the migration in the first place: a
		// reconciliation that rewrote this column would silently re-enable
		// the step-up leg on every hub that turned it off.
		assert.False(t, cli.ElevationAllowed,
			"the operator's step-up decision survives the seed")
		// The row's own history survives too: a reconciliation that rewrote
		// created_at would make the registration look brand new on every
		// upgrade.
		assert.WithinDuration(t, before.CreatedAt, cli.CreatedAt, time.Minute,
			"the first boot's created_at survives the seed")
	})

	t.Run("visibility follows one column", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "alice")
		bob := SeedUser(t, st, "bob")

		private := seedApp(t, st, "alice's app", alice.ID, store.OAuthClientSourceUser)
		hubWide := seedApp(t, st, "everyone's app", "", store.OAuthClientSourceAdmin)

		// Alice AUTHORIZES her own app plus the catalogue.
		visible := listIDs(t, st.OAuthClients().List, ctx, alice.ID, true)
		assert.Contains(t, visible, private)
		assert.Contains(t, visible, hubWide)

		// Bob sees the catalogue and NOT Alice's app. This is the whole rule,
		// and it is a NULL comparison rather than a flag: owner_user_id IS NULL
		// means hub-wide, and there is no second column to disagree.
		bobVisible := listIDs(t, st.OAuthClients().List, ctx, bob.ID, true)
		assert.NotContains(t, bobVisible, private, "another user's private app must be invisible")
		assert.Contains(t, bobVisible, hubWide)

		// WITHOUT the hub-wide flag the listing answers a different question:
		// what may this account EDIT. The catalogue is authorizable by
		// everybody and editable by nobody through this listing.
		owned := listIDs(t, st.OAuthClients().List, ctx, alice.ID, false)
		assert.Contains(t, owned, private)
		assert.NotContains(t, owned, hubWide, "the hub-wide catalogue is not an account's own")
		assert.Empty(t, listIDs(t, st.OAuthClients().List, ctx, bob.ID, false))

		// And a ZERO caller owns nothing. An unminted id unwraps to "", which
		// would match every blank-owner row -- that is, the whole hub-wide
		// catalogue -- if the owner filter were not there.
		zero, err := st.OAuthClients().List(ctx, store.ListOAuthClientsParams{
			PageParams: store.PageParams{Limit: 50},
		})
		require.NoError(t, err)
		assert.Empty(t, zero.Rows, "an unminted caller owns nothing, not everything hub-wide")
	})

	t.Run("a vouch moves both columns or neither", func(t *testing.T) {
		st := s.NewStore(t)
		admin := SeedUser(t, st, "vouching-admin")
		clientID := seedApp(t, st, "unverified", "", store.OAuthClientSourceDynamic)

		app, err := st.OAuthClients().Get(ctx, clientID)
		require.NoError(t, err)
		assert.False(t, app.IsVerified(), "a self-registered app starts unverified")

		now := time.Now().UTC().Truncate(time.Second)
		_, err = st.OAuthClients().SetVerified(ctx, store.SetOAuthClientVerifiedParams{
			ClientID: clientID, VerifiedAt: &now, VerifiedBy: admin.ID, CallerIsAdmin: true,
		})
		require.NoError(t, err)
		app, err = st.OAuthClients().Get(ctx, clientID)
		require.NoError(t, err)
		require.NotNil(t, app.VerifiedAt)
		assert.Equal(t, admin.ID, app.VerifiedBy)

		// Withdrawing clears BOTH. The CHECK constraint refuses a half-vouch,
		// so a store that cleared one column would fail here on every dialect
		// rather than leaving a row the consent page cannot describe.
		_, err = st.OAuthClients().SetVerified(ctx, store.SetOAuthClientVerifiedParams{ClientID: clientID, CallerIsAdmin: true})
		require.NoError(t, err)
		app, err = st.OAuthClients().Get(ctx, clientID)
		require.NoError(t, err)
		assert.Nil(t, app.VerifiedAt)
		assert.Empty(t, app.VerifiedBy)
	})

	t.Run("deleting the vouching administrator leaves the vouch", func(t *testing.T) {
		st := s.NewStore(t)
		admin := SeedUser(t, st, "departing-admin")
		clientID := seedApp(t, st, "vouched-for", "", store.OAuthClientSourceAdmin)

		now := time.Now().UTC().Truncate(time.Second)
		_, err := st.OAuthClients().SetVerified(ctx, store.SetOAuthClientVerifiedParams{
			ClientID: clientID, VerifiedAt: &now, VerifiedBy: admin.ID, CallerIsAdmin: true,
		})
		require.NoError(t, err)

		// The delete must SUCCEED. verified_by_user_id carries no foreign key
		// precisely so it can: an ON DELETE SET NULL would clear it while
		// verified_at stayed set, which the half-vouch CHECK forbids -- so the
		// user delete would fail, on every dialect that accepted the schema at
		// all.
		require.NoError(t, st.Users().Delete(ctx, admin.ID))
		purged, err := st.Cleanup().HardDeleteUsersBefore(ctx, time.Now().Add(time.Hour))
		require.NoError(t, err)
		require.EqualValues(t, 1, purged)

		// The vouch SURVIVES, attributed to an id that no longer resolves. An
		// administrator vouched for this app on this date, and deleting their
		// account does not unmake that; the surface renders a name it cannot
		// resolve as no name.
		app, err := st.OAuthClients().Get(ctx, clientID)
		require.NoError(t, err)
		assert.True(t, app.IsVerified(), "the vouch is a fact, not a live reference")
		assert.Equal(t, admin.ID, app.VerifiedBy)
	})

	t.Run("deleting the owner takes the private app and leaves the catalogue", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "departing")
		private := seedApp(t, st, "alice's app", alice.ID, store.OAuthClientSourceUser)
		hubWide := seedApp(t, st, "the catalogue", "", store.OAuthClientSourceAdmin)

		// A HARD delete, because a soft delete leaves owner_user_id pointing at
		// a row the cascade never fires for. The cleanup sweep is the only
		// surface that performs one, so the test drives it the way production
		// does rather than reaching past it.
		require.NoError(t, st.Users().Delete(ctx, alice.ID))
		purged, err := st.Cleanup().HardDeleteUsersBefore(ctx, time.Now().Add(time.Hour))
		require.NoError(t, err)
		require.EqualValues(t, 1, purged)

		_, err = st.OAuthClients().Get(ctx, private)
		RequireNotFound(t, err)
		_, err = st.OAuthClients().Get(ctx, hubWide)
		assert.NoError(t, err, "a hub-wide app has no owner to lose")
	})

	t.Run("a revocation cascades to every account's credentials", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "one")
		bob := SeedUser(t, st, "two")
		clientID := seedApp(t, st, "shared", "", store.OAuthClientSourceAdmin)

		tokens := map[string]string{}
		for _, owner := range []string{alice.ID, bob.ID} {
			tokenID := id.Generate()
			require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
				Issuance: store.APITokenIssuanceAuthorizationCode,
				ID:       tokenID, UserID: userid.MustNew(owner), ClientID: clientID,
				InstallationName: "laptop", GrantedScopes: "workspace:read",
				SecretHash: []byte("hash"),
			}))
			tokens[owner] = tokenID
		}

		n, events, err := st.OAuthClients().RevokeTokens(ctx, clientID)
		require.NoError(t, err)
		assert.EqualValues(t, 2, n, "an app revocation reaches every account")
		assert.Len(t, events, 2, "RevokeTokens returns one committed event per revoked credential")

		for owner, tokenID := range tokens {
			row, err := st.APITokens().GetByID(ctx, tokenID)
			require.NoError(t, err)
			assert.NotNilf(t, row.RevokedAt, "the credential held for %s must be revoked", owner)
		}

		// A DISCONNECT specifies one user and takes that account's rows alone.
		other := seedApp(t, st, "second", "", store.OAuthClientSourceAdmin)
		for _, owner := range []string{alice.ID, bob.ID} {
			require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
				Issuance: store.APITokenIssuanceAuthorizationCode,
				ID:       id.Generate(), UserID: userid.MustNew(owner), ClientID: other,
				InstallationName: "laptop", GrantedScopes: "workspace:read",
				SecretHash: []byte("hash"),
			}))
		}
		n, events, err = st.OAuthClients().RevokeUserTokens(ctx, other, userid.MustNew(alice.ID))
		require.NoError(t, err)
		assert.EqualValues(t, 1, n, "a disconnect is one account's decision")
		assert.Len(t, events, 1, "RevokeUserTokens returns the committed event for the disconnected account")
	})

	// The app's REGISTERED ceiling, joined onto every credential read.
	//
	// loadBearer narrows a stored grant to it at validation, so a dialect whose
	// join dropped the column would hand every credential an EMPTY ceiling --
	// and an empty ceiling intersects every grant to nothing. The failure is
	// total and silent at the schema level, which is why it belongs here rather
	// than in a single-dialect test: three hand-written SELECTs must agree.
	t.Run("every credential read carries its app's permission ceiling", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "ceiling-reader")
		owner := userid.MustNew(alice.ID)
		clientID := seedApp(t, st, "ceilinged", alice.ID, store.OAuthClientSourceUser)

		tokenID := id.Generate()
		require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
			Issuance: store.APITokenIssuanceAuthorizationCode,
			ID:       tokenID, UserID: owner, ClientID: clientID,
			InstallationName: "laptop", GrantedScopes: "workspace:read",
			SecretHash: []byte("hash"),
		}))

		// seedApp registers workspace:read, so a blank answer here is the
		// dropped-join failure rather than an app that really reaches nothing.
		row, err := st.APITokens().GetByID(ctx, tokenID)
		require.NoError(t, err)
		assert.Equal(t, "workspace:read", row.ClientScopes,
			"the validation path reads the ceiling off this join")

		// And the LISTINGS carry it too, on the same join. A read that answered
		// it in one query and not another would make the ceiling depend on
		// which surface asked.
		page, err := st.APITokens().ListByUser(ctx, store.ListAPITokensByUserParams{
			UserID: owner, PageParams: store.PageParams{Limit: 50},
		})
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		assert.Equal(t, "workspace:read", page.Rows[0].ClientScopes)
	})

	t.Run("a delete is refused while any credential row exists", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "deleter")
		owner := userid.MustNew(alice.ID)
		clientID := seedApp(t, st, "held", alice.ID, store.OAuthClientSourceUser)
		authorizationCode := seedOAuthFlow(t, st, clientID, owner)

		tokenID := id.Generate()
		require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
			Issuance: store.APITokenIssuanceAuthorizationCode,
			ID:       tokenID, UserID: owner, ClientID: clientID,
			InstallationName: "laptop", GrantedScopes: "workspace:read", SecretHash: []byte("hash"),
		}))

		held, err := st.OAuthClients().CountTokens(ctx, clientID)
		require.NoError(t, err)
		assert.EqualValues(t, 1, held)

		// REVOKING does not release the foreign key, and CountTokens is what
		// says so. CountLiveTokens answers a different question, and using it
		// as the delete precondition told an operator to revoke and then
		// refused the delete anyway.
		_, err = st.APITokens().Revoke(ctx, tokenID)
		require.NoError(t, err)
		live, err := st.OAuthClients().CountLiveTokens(ctx, clientID)
		require.NoError(t, err)
		assert.Zero(t, live)
		held, err = st.OAuthClients().CountTokens(ctx, clientID)
		require.NoError(t, err)
		assert.EqualValues(t, 1, held, "a revoked credential is history and still holds the key")
		_, err = st.OAuthClients().Delete(ctx, store.OAuthClientOwnershipParams{
			ClientID: clientID, CallerUserID: owner,
		})
		require.Error(t, err)
		_, err = st.OAuthClients().Get(ctx, clientID)
		require.NoError(t, err)
		_, err = st.OAuthAuthorizationCodes().Get(ctx, FixtureSecretHash(authorizationCode))
		require.NoError(t, err, "a failed deletion must restore the authorization code")
		_, err = st.APITokens().GetByID(ctx, tokenID)
		require.NoError(t, err)
	})

	t.Run("a delete clears the flow's one-shot rows", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "flow-owner")
		owner := userid.MustNew(alice.ID)
		clientID := seedApp(t, st, "ran-a-flow", alice.ID, store.OAuthClientSourceUser)

		// An unredeemed authorization code refers to the app under the same
		// RESTRICT key as a credential, but is not history.
		authorizationCode := id.Generate()
		require.NoError(t, st.OAuthAuthorizationCodes().Create(ctx, store.CreateOAuthAuthorizationCodeParams{
			CodeHash: FixtureSecretHash(authorizationCode), UserID: owner, ClientID: clientID,
			CodeChallenge: "challenge", RedirectURI: "https://app.example.com/callback",
			GrantedScopes: "workspace:read", InstallationName: "laptop",
			ExpiresAt:  time.Now().Add(time.Minute),
			Redemption: store.RedemptionKindToken,
		}))

		rows, err := st.OAuthClients().Delete(ctx, store.OAuthClientOwnershipParams{
			ClientID: clientID, CallerUserID: owner,
		})
		require.NoError(t, err, "an abandoned flow must not make an app undeletable")
		assert.EqualValues(t, 1, rows)

		_, err = st.OAuthClients().Get(ctx, clientID)
		RequireNotFound(t, err)
		_, err = st.OAuthAuthorizationCodes().Get(ctx, FixtureSecretHash(authorizationCode))
		RequireNotFound(t, err)
	})

	for _, builtIn := range []bool{false, true} {
		for _, outerTransaction := range []bool{false, true} {
			name := "foreign app"
			if builtIn {
				name = "built-in app"
			}
			if outerTransaction {
				name += " inside an outer transaction"
			}
			t.Run("a refused delete preserves flow rows for a "+name, func(t *testing.T) {
				st := s.NewStore(t)
				alice := SeedUser(t, st, "flow-alice")
				bob := SeedUser(t, st, "flow-bob")
				clientID := oauthapp.ControlCLIClientID
				if !builtIn {
					clientID = seedApp(t, st, "private-flow", alice.ID, store.OAuthClientSourceUser)
				}
				authorizationCode := seedOAuthFlow(t, st, clientID, userid.MustNew(alice.ID))
				remove := func(tx store.Store) error {
					rows, err := tx.OAuthClients().Delete(ctx, store.OAuthClientOwnershipParams{
						ClientID: clientID, CallerUserID: userid.MustNew(bob.ID), CallerIsAdmin: builtIn,
					})
					if err == nil {
						assert.Zero(t, rows)
					}
					return err
				}
				var err error
				if outerTransaction {
					err = st.RunInTransaction(ctx, remove)
				} else {
					err = remove(st)
				}
				require.NoError(t, err)
				_, err = st.OAuthClients().Get(ctx, clientID)
				require.NoError(t, err)
				_, err = st.OAuthAuthorizationCodes().Get(ctx, FixtureSecretHash(authorizationCode))
				assert.NoError(t, err, "a refused app deletion must preserve the authorization code")
			})
		}
	}

	t.Run("a metadata update preserves the dedicated elevation policy", func(t *testing.T) {
		st := s.NewStore(t)
		owner := SeedUser(t, st, "metadata-policy")
		ownerID := userid.MustNew(owner.ID)
		clientID := seedApp(t, st, "metadata-policy-app", owner.ID, store.OAuthClientSourceUser)
		rows, _, err := st.OAuthClients().SetElevationAllowed(ctx, store.SetOAuthClientElevationAllowedParams{
			ClientID: clientID, CallerUserID: ownerID, ElevationAllowed: false,
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, rows)

		rows, _, err = st.OAuthClients().Update(ctx, store.UpdateOAuthClientParams{
			ClientID: clientID, ClientName: "renamed", CallerUserID: ownerID,
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, rows)
		app, err := st.OAuthClients().Get(ctx, clientID)
		require.NoError(t, err)
		assert.Equal(t, "renamed", app.ClientName)
		assert.False(t, app.ElevationAllowed)
	})

	t.Run("a built-in registration refuses every write but its elevation", func(t *testing.T) {
		st := s.NewStore(t)
		admin := SeedUser(t, st, "builtin-admin")
		owner := userid.MustNew(admin.ID)

		for _, write := range []struct {
			name string
			call func() (int64, error)
		}{
			{"update", func() (int64, error) {
				n, _, err := st.OAuthClients().Update(ctx, store.UpdateOAuthClientParams{
					ClientID: oauthapp.ControlCLIClientID, ClientName: "renamed",
					CallerUserID: owner, CallerIsAdmin: true,
				})
				return n, err
			}},
			{"revoke", func() (int64, error) {
				return st.OAuthClients().Revoke(ctx, store.OAuthClientOwnershipParams{
					ClientID: oauthapp.ControlCLIClientID, CallerUserID: owner, CallerIsAdmin: true,
				})
			}},
			{"delete", func() (int64, error) {
				return st.OAuthClients().Delete(ctx, store.OAuthClientOwnershipParams{
					ClientID: oauthapp.ControlCLIClientID, CallerUserID: owner, CallerIsAdmin: true,
				})
			}},
		} {
			rows, err := write.call()
			require.NoErrorf(t, err, "%s must refuse by matching no row, not by failing", write.name)
			assert.Zerof(t, rows, "%s must not touch a built-in registration", write.name)
		}

		app, err := st.OAuthClients().Get(ctx, oauthapp.ControlCLIClientID)
		require.NoError(t, err)
		assert.Equal(t, oauthapp.ControlCLIName, app.ClientName)
		assert.Nil(t, app.RevokedAt)

		// The ONE exception, and it has to be one: an operator who does not
		// want `leapmux control admin` to elevate must be able to say so.
		rows, _, err := st.OAuthClients().SetElevationAllowed(ctx, store.SetOAuthClientElevationAllowedParams{
			ClientID: oauthapp.ControlCLIClientID, ElevationAllowed: false,
			CallerUserID: owner, CallerIsAdmin: true,
		})
		require.NoError(t, err)
		assert.EqualValues(t, 1, rows)
		app, err = st.OAuthClients().Get(ctx, oauthapp.ControlCLIClientID)
		require.NoError(t, err)
		assert.False(t, app.ElevationAllowed)
	})

	t.Run("locks only live apps that can elevate", func(t *testing.T) {
		st := s.NewStore(t)
		owner := SeedUser(t, st, "elevation-lock")
		ownerID := userid.MustNew(owner.ID)
		appID := seedApp(t, st, "elevation-lock-app", owner.ID, store.OAuthClientSourceUser)
		retiredID := seedApp(t, st, "retired-elevation-lock", owner.ID, store.OAuthClientSourceUser)
		setAllowed := func(clientID string, allowed bool) {
			t.Helper()
			rows, _, err := st.OAuthClients().SetElevationAllowed(ctx, store.SetOAuthClientElevationAllowedParams{
				ClientID: clientID, CallerUserID: ownerID, CallerIsAdmin: true,
				ElevationAllowed: allowed,
			})
			require.NoError(t, err)
			require.EqualValues(t, 1, rows)
		}
		setAllowed(appID, true)
		setAllowed(retiredID, true)

		require.ErrorIs(t, st.OAuthClients().LockForElevation(ctx, appID), store.ErrLockingReadOutsideTransaction)
		lock := func(clientID string) error {
			return st.RunInTransaction(ctx, func(tx store.Store) error {
				return tx.OAuthClients().LockForElevation(ctx, clientID)
			})
		}
		require.NoError(t, lock(appID))
		assert.ErrorIs(t, lock("unknown-client"), store.ErrNotFound)

		setAllowed(appID, false)
		assert.ErrorIs(t, lock(appID), store.ErrNotFound)

		require.NoError(t, lock(retiredID))
		rows, err := st.OAuthClients().Revoke(ctx, store.OAuthClientOwnershipParams{
			ClientID: retiredID, CallerUserID: ownerID,
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, rows)
		assert.ErrorIs(t, lock(retiredID), store.ErrNotFound)

		require.ErrorIs(t, st.OAuthClients().LockActive(ctx, appID), store.ErrLockingReadOutsideTransaction)
		lockActive := func(clientID string) error {
			return st.RunInTransaction(ctx, func(tx store.Store) error {
				return tx.OAuthClients().LockActive(ctx, clientID)
			})
		}
		require.NoError(t, lockActive(appID))
		assert.ErrorIs(t, lockActive("unknown-client"), store.ErrNotFound)
		assert.ErrorIs(t, lockActive(retiredID), store.ErrNotFound)
	})

	t.Run("LockActive serializes concurrent token creation against client revocation", func(t *testing.T) {
		st := s.NewStore(t)
		owner := SeedUser(t, st, "lock-active-race")
		ownerID := userid.MustNew(owner.ID)
		raceCtx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()

		for i := range 10 {
			appID := seedApp(t, st, fmt.Sprintf("lock-active-race-app-%d", i), owner.ID, store.OAuthClientSourceUser)
			start := make(chan struct{})
			var (
				wg        sync.WaitGroup
				mintErr   error
				revokeErr error
			)
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				mintErr = st.RunInTransaction(raceCtx, func(tx store.Store) error {
					if err := tx.OAuthClients().LockActive(raceCtx, appID); err != nil {
						return err
					}
					return tx.APITokens().Create(raceCtx, store.CreateAPITokenParams{
						Issuance:         store.APITokenIssuanceDeviceCode,
						ID:               id.Generate(),
						UserID:           ownerID,
						ClientID:         appID,
						InstallationName: "race-client",
						GrantedScopes:    "workspace:read",
						SecretHash:       []byte("race-hash"),
					})
				})
			}()
			go func() {
				defer wg.Done()
				<-start
				revokeErr = st.RunInTransaction(raceCtx, func(tx store.Store) error {
					rows, err := tx.OAuthClients().Revoke(raceCtx, store.OAuthClientOwnershipParams{
						ClientID:     appID,
						CallerUserID: ownerID,
					})
					if err != nil {
						return err
					}
					if rows != 1 {
						return fmt.Errorf("expected 1 revoked app row, got %d", rows)
					}
					_, _, err = tx.OAuthClients().RevokeTokens(raceCtx, appID)
					return err
				})
			}()
			close(start)
			wg.Wait()

			require.NoError(t, revokeErr, "iteration %d: Revoke transaction must succeed", i)
			if mintErr != nil {
				assert.Truef(t, errors.Is(mintErr, store.ErrNotFound),
					"iteration %d: mint must succeed or fail with ErrNotFound, got %v", i, mintErr)
			}
			live, err := st.OAuthClients().CountLiveTokens(raceCtx, appID)
			require.NoError(t, err)
			assert.Zero(t, live, "iteration %d: no live api_tokens row may survive concurrent revocation", i)
		}
	})

	t.Run("a write refuses an unminted caller", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "guarded")
		clientID := seedApp(t, st, "guarded-app", alice.ID, store.OAuthClientSourceUser)

		// A ZERO caller id unwraps to "", which would MATCH every blank-owner
		// row -- the whole hub-wide catalogue -- rather than none. Each write
		// refuses it outright instead, which is what userid.OwnerFilter is for.
		for name, call := range map[string]func() (int64, error){
			"update": func() (int64, error) {
				n, _, err := st.OAuthClients().Update(ctx, store.UpdateOAuthClientParams{
					ClientID: clientID, ClientName: "stolen",
				})
				return n, err
			},
			"revoke": func() (int64, error) {
				return st.OAuthClients().Revoke(ctx, store.OAuthClientOwnershipParams{ClientID: clientID})
			},
			"delete": func() (int64, error) {
				return st.OAuthClients().Delete(ctx, store.OAuthClientOwnershipParams{ClientID: clientID})
			},
			"set elevation": func() (int64, error) {
				n, _, err := st.OAuthClients().SetElevationAllowed(ctx, store.SetOAuthClientElevationAllowedParams{
					ClientID: clientID, ElevationAllowed: true,
				})
				return n, err
			},
			"set icon": func() (int64, error) {
				return st.OAuthClients().SetIcon(ctx, store.SetOAuthClientIconParams{
					ClientID: clientID, IconBlob: []byte("x"), IconMediaType: "image/png",
				})
			},
		} {
			t.Run(name, func(t *testing.T) {
				_, err := call()
				assert.ErrorIs(t, err, store.ErrInvalidArgument)
			})
		}

		app, err := st.OAuthClients().Get(ctx, clientID)
		require.NoError(t, err)
		assert.Equal(t, "guarded-app", app.ClientName)
		assert.Nil(t, app.RevokedAt)
	})

	// One reference carries one kind and one id, so "at most one step-up
	// target" is structural: the old column pair that a CHECK had to guard
	// cannot be written at all. What the row CAN still get wrong is a
	// half-written reference, and the tie CHECK refuses each half.
	t.Run("a code row with a half-written step-up reference fails", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			step       store.CredentialRef
			redemption store.RedemptionKind
		}{
			{name: "a kind with no id", step: store.CredentialRef{Kind: store.CredentialRefKindSession}},
			{name: "an id with no kind", step: store.CredentialRef{ID: "some-token"}, redemption: store.RedemptionKindToken},
			{name: "a space id with no kind", step: store.CredentialRef{ID: " "}, redemption: store.RedemptionKindToken},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st := s.NewStore(t)
				alice := SeedUser(t, st, "stepup-both")
				owner := userid.MustNew(alice.ID)
				clientID := seedApp(t, st, "stepup-both-app", alice.ID, store.OAuthClientSourceUser)

				err := st.OAuthAuthorizationCodes().Create(ctx, store.CreateOAuthAuthorizationCodeParams{
					CodeHash:         FixtureSecretHash(id.Generate()),
					UserID:           owner,
					ClientID:         clientID,
					CodeChallenge:    "challenge",
					RedirectURI:      "https://app.example.com/callback",
					GrantedScopes:    "workspace:read",
					InstallationName: "laptop",
					ExpiresAt:        time.Now().Add(time.Minute),
					StepUp:           tc.step,
					Redemption:       tc.redemption,
				})
				require.Error(t, err,
					"the step-up reference CHECK must refuse a half-written reference")
			})
		}
	})

	// The row must state what it does: a code verifies OR redeems, never both
	// and never neither. Without the tie a forgotten redemption kind would
	// pass for a token redemption at the exchange.
	t.Run("a code row that neither verifies nor redeems, or does both, fails", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			step       store.CredentialRef
			redemption store.RedemptionKind
		}{
			{
				name:       "neither a step-up nor a redemption",
				redemption: store.RedemptionKindNone,
			},
			{
				name:       "both a step-up and a redemption",
				step:       store.CredentialRef{Kind: store.CredentialRefKindSession, ID: "sess-stepup-1"},
				redemption: store.RedemptionKindToken,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st := s.NewStore(t)
				alice := SeedUser(t, st, "stepup-xor")
				owner := userid.MustNew(alice.ID)
				clientID := seedApp(t, st, "stepup-xor-app", alice.ID, store.OAuthClientSourceUser)

				err := st.OAuthAuthorizationCodes().Create(ctx, store.CreateOAuthAuthorizationCodeParams{
					CodeHash:         FixtureSecretHash(id.Generate()),
					UserID:           owner,
					ClientID:         clientID,
					CodeChallenge:    "challenge",
					RedirectURI:      "https://app.example.com/callback",
					GrantedScopes:    "workspace:read",
					InstallationName: "laptop",
					ExpiresAt:        time.Now().Add(time.Minute),
					StepUp:           tc.step,
					Redemption:       tc.redemption,
				})
				require.Error(t, err,
					"CHECK ((redemption_kind IS NULL) = (step_up_kind IS NOT NULL)) must hold a code to exactly one of the two")
			})
		}
	})

	t.Run("a code row with one step-up reference round-trips", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			set      func(p *store.CreateOAuthAuthorizationCodeParams)
			expected store.CredentialRef
		}{
			{
				name: "a session target",
				set: func(p *store.CreateOAuthAuthorizationCodeParams) {
					p.StepUp = store.CredentialRef{Kind: store.CredentialRefKindSession, ID: "sess-stepup-1"}
				},
				expected: store.CredentialRef{Kind: store.CredentialRefKindSession, ID: "sess-stepup-1"},
			},
			{
				name: "a token target",
				set: func(p *store.CreateOAuthAuthorizationCodeParams) {
					p.StepUp = store.CredentialRef{Kind: store.CredentialRefKindToken, ID: "token-stepup-1"}
				},
				expected: store.CredentialRef{Kind: store.CredentialRefKindToken, ID: "token-stepup-1"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st := s.NewStore(t)
				alice := SeedUser(t, st, "stepup-one")
				owner := userid.MustNew(alice.ID)
				clientID := seedApp(t, st, "stepup-one-app", alice.ID, store.OAuthClientSourceUser)

				codeHash := FixtureSecretHash(id.Generate())
				params := store.CreateOAuthAuthorizationCodeParams{
					CodeHash:         codeHash,
					UserID:           owner,
					ClientID:         clientID,
					CodeChallenge:    "challenge",
					RedirectURI:      "https://app.example.com/callback",
					GrantedScopes:    "workspace:read",
					InstallationName: "laptop",
					ExpiresAt:        time.Now().Add(time.Minute),
					Redemption:       store.RedemptionKindNone,
				}
				tc.set(&params)
				require.NoError(t, st.OAuthAuthorizationCodes().Create(ctx, params))

				row, err := st.OAuthAuthorizationCodes().Get(ctx, codeHash)
				require.NoError(t, err)
				assert.Equal(t, tc.expected, row.StepUp, "the reference must round-trip as exactly one kind and one id")
				err = st.OAuthAuthorizationCodes().Consume(ctx, codeHash, time.Now().UTC())
				require.NoError(t, err)
				assert.ErrorIs(t, st.OAuthAuthorizationCodes().MarkMinted(ctx, codeHash,
					store.CredentialRef{Kind: store.CredentialRefKindSession, ID: "must-not-mint"}),
					store.ErrNotFound, "a step-up code cannot record a minted credential")
			})
		}
	})

	t.Run("MarkMinted stamps a session on a consumed code", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "mark-minted-sess")
		owner := userid.MustNew(alice.ID)
		clientID := seedApp(t, st, "mark-minted-sess-app", alice.ID, store.OAuthClientSourceUser)

		codeHash := FixtureSecretHash(id.Generate())
		require.NoError(t, st.OAuthAuthorizationCodes().Create(ctx, store.CreateOAuthAuthorizationCodeParams{
			CodeHash:         codeHash,
			UserID:           owner,
			AuthGeneration:   42,
			ClientID:         clientID,
			CodeChallenge:    "challenge",
			RedirectURI:      "https://app.example.com/callback",
			GrantedScopes:    "",
			InstallationName: "desktop",
			ExpiresAt:        time.Now().Add(time.Minute),
			Redemption:       store.RedemptionKindSession,
		}))
		minted := store.CredentialRef{Kind: store.CredentialRefKindSession, ID: "session-abc"}
		assert.ErrorIs(t, st.OAuthAuthorizationCodes().MarkMinted(ctx, codeHash, minted), store.ErrNotFound,
			"an active code cannot record a credential before consumption")

		err := st.OAuthAuthorizationCodes().Consume(ctx, codeHash, time.Now().UTC())
		require.NoError(t, err)

		for _, ref := range []store.CredentialRef{
			{Kind: store.CredentialRefKindSession},
			{ID: "session-abc"},
			{ID: " "},
		} {
			assert.Errorf(t, st.OAuthAuthorizationCodes().MarkMinted(ctx, codeHash, ref),
				"the minted reference CHECK must refuse a half-written reference: %#v", ref)
		}

		wrongKind := store.CredentialRef{Kind: store.CredentialRefKindToken, ID: "token-abc"}
		assert.ErrorIs(t, st.OAuthAuthorizationCodes().MarkMinted(ctx, codeHash, wrongKind), store.ErrNotFound,
			"the minted credential kind must match the consented redemption kind")

		require.NoError(t, st.OAuthAuthorizationCodes().MarkMinted(ctx, codeHash, minted))
		assert.ErrorIs(t, st.OAuthAuthorizationCodes().MarkMinted(ctx, codeHash, minted), store.ErrNotFound,
			"a consumed issuance accepts exactly one minted credential")
		assert.ErrorIs(t, st.OAuthAuthorizationCodes().MarkMinted(ctx, FixtureSecretHash("missing-code"), minted), store.ErrNotFound)

		row, err := st.OAuthAuthorizationCodes().Get(ctx, codeHash)
		require.NoError(t, err)
		assert.Equal(t, int64(42), row.AuthGeneration)
		assert.Equal(t, minted, row.Minted, "the minted reference must read back on the consumed code")
	})

	t.Run("RevokeTokens, RevokeUserTokens, Update, and SetElevationAllowed emit durable revocation events", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "oauth-ev-alice")
		bob := SeedUser(t, st, "oauth-ev-bob")
		aliceID := userid.MustNew(alice.ID)
		bobID := userid.MustNew(bob.ID)

		clientID := id.Generate()
		_, err := st.OAuthClients().Create(ctx, store.CreateOAuthClientParams{
			ClientID:           clientID,
			ClientName:         "events-app",
			RedirectURIs:       "https://app.example.com/callback",
			Scopes:             "workspace:read workspace:write",
			GrantTypes:         "authorization_code refresh_token",
			ElevationAllowed:   true,
			RegistrationSource: store.OAuthClientSourceAdmin,
		})
		require.NoError(t, err)

		var cursorSeq int64
		nextEvents := func() []store.RevocationEvent {
			_, err := st.RevocationEvents().PublishPending(ctx, 100)
			require.NoError(t, err)
			rows, err := st.RevocationEvents().ListPublishedAfter(ctx, cursorSeq, 100)
			require.NoError(t, err)
			out := make([]store.RevocationEvent, len(rows))
			for i, r := range rows {
				out[i] = r.Event
				cursorSeq = r.Seq
			}
			return out
		}

		tokAliceRO := id.Generate()
		tokAliceRW := id.Generate()
		tokBobRW := id.Generate()
		tokRevoked := id.Generate()
		for _, tc := range []struct {
			id, scopes string
			user       userid.UserID
		}{
			{tokAliceRO, "workspace:read", aliceID},
			{tokAliceRW, "workspace:read workspace:write", aliceID},
			{tokBobRW, "workspace:read workspace:write", bobID},
			{tokRevoked, "workspace:read workspace:write", bobID},
		} {
			require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
				Issuance:         store.APITokenIssuanceAuthorizationCode,
				ID:               tc.id,
				UserID:           tc.user,
				ClientID:         clientID,
				InstallationName: tc.id,
				GrantedScopes:    tc.scopes,
				SecretHash:       FixtureSecretHash(tc.id),
			}))
		}
		_, err = st.APITokens().Revoke(ctx, tokRevoked)
		require.NoError(t, err)
		_ = nextEvents() // drain single-token revoke baseline

		updateApp := func(name, scopes string) []store.CredentialEvent {
			t.Helper()
			n, returned, err := st.OAuthClients().Update(ctx, store.UpdateOAuthClientParams{
				ClientID:      clientID,
				ClientName:    name,
				RedirectURIs:  "https://app.example.com/callback",
				Scopes:        scopes,
				GrantTypes:    "authorization_code refresh_token",
				CallerUserID:  aliceID,
				CallerIsAdmin: true,
			})
			require.NoError(t, err)
			assert.EqualValues(t, 1, n)
			return returned
		}

		// 1. Name-only Update emits zero events.
		assert.Empty(t, updateApp("events-app-renamed", "workspace:read workspace:write"))
		assert.Empty(t, nextEvents())

		// 2. Narrowing scope ceiling emits APITokenNarrowed with the committed
		// policy generation only for tokens that lost workspace:write.
		returned := updateApp("events-app-renamed", "workspace:read")
		ev := nextEvents()
		require.Len(t, ev, 2)
		assert.Equal(t, map[string]leapmuxv1.RevocationEventKind{
			tokAliceRW: store.RevocationEventKindAPITokenNarrowed,
			tokBobRW:   store.RevocationEventKindAPITokenNarrowed,
		}, eventKindsBySubject(ev))
		assert.ElementsMatch(t, credentialEventsFromRevocation(ev), returned)
		tokRow, err := st.APITokens().GetByID(ctx, tokAliceRW)
		require.NoError(t, err)
		require.Positive(t, tokRow.ClientPolicyGeneration)
		for _, e := range ev {
			assert.Equal(t, tokRow.ClientPolicyGeneration, e.PolicyGeneration)
		}

		// 3. Widening scope ceiling emits APITokenPolicy only for tokens whose effective grant widened.
		returned = updateApp("events-app-renamed", "workspace:read workspace:write")
		ev = nextEvents()
		require.Len(t, ev, 2)
		assert.Equal(t, map[string]leapmuxv1.RevocationEventKind{
			tokAliceRW: store.RevocationEventKindAPITokenPolicy,
			tokBobRW:   store.RevocationEventKindAPITokenPolicy,
		}, eventKindsBySubject(ev))
		assert.ElementsMatch(t, credentialEventsFromRevocation(ev), returned)

		// 4. SetElevationAllowed no-op toggle (true -> true) emits zero events.
		n, returned, err := st.OAuthClients().SetElevationAllowed(ctx, store.SetOAuthClientElevationAllowedParams{
			ClientID:         clientID,
			ElevationAllowed: true,
			CallerUserID:     aliceID,
			CallerIsAdmin:    true,
		})
		require.NoError(t, err)
		assert.EqualValues(t, 1, n)
		assert.Empty(t, returned)
		assert.Empty(t, nextEvents())

		// 5. SetElevationAllowed flip (true -> false) emits APITokenPolicy for all 3 live tokens.
		n, returned, err = st.OAuthClients().SetElevationAllowed(ctx, store.SetOAuthClientElevationAllowedParams{
			ClientID:         clientID,
			ElevationAllowed: false,
			CallerUserID:     aliceID,
			CallerIsAdmin:    true,
		})
		require.NoError(t, err)
		assert.EqualValues(t, 1, n)
		ev = nextEvents()
		require.Len(t, ev, 3)
		assert.Equal(t, map[string]leapmuxv1.RevocationEventKind{
			tokAliceRO: store.RevocationEventKindAPITokenPolicy,
			tokAliceRW: store.RevocationEventKindAPITokenPolicy,
			tokBobRW:   store.RevocationEventKindAPITokenPolicy,
		}, eventKindsBySubject(ev))
		assert.ElementsMatch(t, credentialEventsFromRevocation(ev), returned)

		// 6. RevokeUserTokens refuses zero userid and emits nothing.
		_, returned, err = st.OAuthClients().RevokeUserTokens(ctx, clientID, userid.UserID{})
		require.ErrorIs(t, err, store.ErrInvalidArgument)
		assert.Nil(t, returned)
		assert.Empty(t, nextEvents())

		// 7. RevokeUserTokens revokes only Alice's 2 live tokens and emits 2 APIToken events.
		n, returned, err = st.OAuthClients().RevokeUserTokens(ctx, clientID, aliceID)
		require.NoError(t, err)
		assert.EqualValues(t, 2, n)
		ev = nextEvents()
		require.Len(t, ev, 2)
		for _, e := range ev {
			assert.Equal(t, alice.ID, e.UserID)
		}
		assert.Equal(t, map[string]leapmuxv1.RevocationEventKind{
			tokAliceRO: store.RevocationEventKindAPIToken,
			tokAliceRW: store.RevocationEventKindAPIToken,
		}, eventKindsBySubject(ev))
		assert.ElementsMatch(t, credentialEventsFromRevocation(ev), returned)

		// 8. RevokeTokens revokes remaining live token (Bob's) and emits 1 APIToken event; second call emits 0.
		n, returned, err = st.OAuthClients().RevokeTokens(ctx, clientID)
		require.NoError(t, err)
		assert.EqualValues(t, 1, n)
		ev = nextEvents()
		require.Len(t, ev, 1)
		assert.Equal(t, store.RevocationEventKindAPIToken, ev[0].Kind)
		assert.Equal(t, tokBobRW, ev[0].SubjectID)
		assert.Equal(t, bob.ID, ev[0].UserID)
		assert.Equal(t, credentialEventsFromRevocation(ev), returned)

		n, returned, err = st.OAuthClients().RevokeTokens(ctx, clientID)
		require.NoError(t, err)
		assert.Zero(t, n)
		assert.Empty(t, returned)
		assert.Empty(t, nextEvents())
	})

	t.Run("Update narrowing degrades fail-closed when a live token or prior ceiling fails decryption", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "oauth-corrupt-alice")
		aliceID := userid.MustNew(alice.ID)

		otherKS, err := keystore.LoadOrGenerate(filepath.Join(t.TempDir(), "other.key"))
		require.NoError(t, err)
		otherSt := st.TestHelper().WithKeystore(otherKS)

		// Case 1: App has one readable live token and one live token whose
		// granted_scopes was encrypted under a different key. Narrowing must
		// succeed and emit narrowing events for both the narrowed readable
		// token and the undecryptable token.
		clientID := id.Generate()
		_, err = st.OAuthClients().Create(ctx, store.CreateOAuthClientParams{
			ClientID:           clientID,
			ClientName:         "corrupt-token-app",
			RedirectURIs:       "https://app.example.com/callback",
			Scopes:             "workspace:read workspace:write",
			GrantTypes:         "authorization_code refresh_token",
			ElevationAllowed:   true,
			RegistrationSource: store.OAuthClientSourceAdmin,
		})
		require.NoError(t, err)

		tokReadable := id.Generate()
		tokCorrupt := id.Generate()
		require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
			Issuance: store.APITokenIssuanceAuthorizationCode,
			ID:       tokReadable, UserID: aliceID, ClientID: clientID,
			InstallationName: "ok", GrantedScopes: "workspace:read workspace:write",
			SecretHash: FixtureSecretHash(tokReadable),
		}))
		require.NoError(t, otherSt.APITokens().Create(ctx, store.CreateAPITokenParams{
			Issuance: store.APITokenIssuanceAuthorizationCode,
			ID:       tokCorrupt, UserID: aliceID, ClientID: clientID,
			InstallationName: "corrupt", GrantedScopes: "workspace:read",
			SecretHash: FixtureSecretHash(tokCorrupt),
		}))

		var cursorSeq int64
		nextEvents := func() []store.RevocationEvent {
			_, err := st.RevocationEvents().PublishPending(ctx, 100)
			require.NoError(t, err)
			rows, err := st.RevocationEvents().ListPublishedAfter(ctx, cursorSeq, 100)
			require.NoError(t, err)
			out := make([]store.RevocationEvent, len(rows))
			for i, r := range rows {
				out[i] = r.Event
				cursorSeq = r.Seq
			}
			return out
		}
		_ = nextEvents()

		n, returned, err := st.OAuthClients().Update(ctx, store.UpdateOAuthClientParams{
			ClientID:      clientID,
			ClientName:    "corrupt-token-app",
			RedirectURIs:  "https://app.example.com/callback",
			Scopes:        "workspace:read",
			GrantTypes:    "authorization_code refresh_token",
			CallerUserID:  aliceID,
			CallerIsAdmin: true,
		})
		require.NoError(t, err, "one undecryptable token must not block narrowing the app scope ceiling")
		assert.EqualValues(t, 1, n)
		published := nextEvents()
		assert.Equal(t, map[string]leapmuxv1.RevocationEventKind{
			tokReadable: store.RevocationEventKindAPITokenNarrowed,
			tokCorrupt:  store.RevocationEventKindAPITokenNarrowed,
		}, eventKindsBySubject(published))
		assert.ElementsMatch(t, credentialEventsFromRevocation(published), returned)

		// Case 2: App's own prior scopes ciphertext fails decryption. Update
		// must still succeed and fail closed across all live tokens.
		corruptAppID := id.Generate()
		_, err = otherSt.OAuthClients().Create(ctx, store.CreateOAuthClientParams{
			ClientID:           corruptAppID,
			ClientName:         "corrupt-ceiling-app",
			RedirectURIs:       "https://app.example.com/callback",
			Scopes:             "workspace:read workspace:write",
			GrantTypes:         "authorization_code refresh_token",
			ElevationAllowed:   true,
			RegistrationSource: store.OAuthClientSourceAdmin,
		})
		require.NoError(t, err)
		tokOnCorruptApp := id.Generate()
		require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
			Issuance: store.APITokenIssuanceAuthorizationCode,
			ID:       tokOnCorruptApp, UserID: aliceID, ClientID: corruptAppID,
			InstallationName: "live", GrantedScopes: "workspace:read",
			SecretHash: FixtureSecretHash(tokOnCorruptApp),
		}))
		n, returned, err = st.OAuthClients().Update(ctx, store.UpdateOAuthClientParams{
			ClientID:      corruptAppID,
			ClientName:    "corrupt-ceiling-app",
			RedirectURIs:  "https://app.example.com/callback",
			Scopes:        "workspace:read",
			GrantTypes:    "authorization_code refresh_token",
			CallerUserID:  aliceID,
			CallerIsAdmin: true,
		})
		require.NoError(t, err, "an undecryptable prior ceiling must not block overwriting the app scopes")
		assert.EqualValues(t, 1, n)
		published = nextEvents()
		assert.Equal(t, map[string]leapmuxv1.RevocationEventKind{
			tokOnCorruptApp: store.RevocationEventKindAPITokenNarrowed,
		}, eventKindsBySubject(published))
		assert.Equal(t, credentialEventsFromRevocation(published), returned)
	})
}

func eventKindsBySubject(events []store.RevocationEvent) map[string]leapmuxv1.RevocationEventKind {
	subjects := make(map[string]leapmuxv1.RevocationEventKind, len(events))
	for _, e := range events {
		subjects[e.SubjectID] = e.Kind
	}
	return subjects
}

func credentialEventsFromRevocation(events []store.RevocationEvent) []store.CredentialEvent {
	out := make([]store.CredentialEvent, len(events))
	for i, e := range events {
		out[i] = store.CredentialEvent{
			Kind:               e.Kind,
			SubjectID:          e.SubjectID,
			UserID:             e.UserID,
			UserAuthGeneration: e.UserAuthGeneration,
			PolicyGeneration:   e.PolicyGeneration,
		}
	}
	return out
}

func seedOAuthFlow(t *testing.T, st store.Store, clientID string, owner userid.UserID) (authorizationCode string) {
	t.Helper()
	authorizationCode = id.Generate()
	ctx := context.Background()
	require.NoError(t, st.OAuthAuthorizationCodes().Create(ctx, store.CreateOAuthAuthorizationCodeParams{
		CodeHash: FixtureSecretHash(authorizationCode), UserID: owner, ClientID: clientID,
		CodeChallenge: "challenge", RedirectURI: "https://app.example.com/callback",
		GrantedScopes: "workspace:read", InstallationName: "laptop",
		ExpiresAt: time.Now().Add(time.Minute),
		// No step-up target, so the code redeems into an app credential.
		Redemption: store.RedemptionKindToken,
	}))
	return authorizationCode
}

// seedApp registers one app. An EMPTY owner is hub-wide, which is the same
// convention the column carries.
func seedApp(t *testing.T, st store.Store, name, owner string, source leapmuxv1.AppRegistrationSource) string {
	t.Helper()
	clientID := id.Generate()
	_, err := st.OAuthClients().Create(context.Background(), store.CreateOAuthClientParams{
		ClientID:           clientID,
		OwnerUserID:        owner,
		ClientName:         name,
		RedirectURIs:       "https://app.example.com/callback",
		Scopes:             "workspace:read",
		GrantTypes:         "authorization_code refresh_token",
		RegistrationSource: source,
	})
	require.NoError(t, err)
	return clientID
}

// listIDs pages one listing to the end and returns the client ids, so a caller
// asserts on membership rather than on page boundaries.
func listIDs(
	t *testing.T,
	list func(context.Context, store.ListOAuthClientsParams) (store.Page[store.OAuthClient], error),
	ctx context.Context,
	userID string,
	includeHubWide bool,
) []string {
	t.Helper()
	var out []string
	cursor := ""
	for {
		page, err := list(ctx, store.ListOAuthClientsParams{
			UserID:         userid.MustNew(userID),
			IncludeHubWide: includeHubWide,
			PageParams:     store.PageParams{Cursor: cursor, Limit: 50},
		})
		require.NoError(t, err)
		for _, row := range page.Rows {
			out = append(out, row.ClientID)
		}
		if page.NextCursor == "" {
			return out
		}
		cursor = page.NextCursor
	}
}
