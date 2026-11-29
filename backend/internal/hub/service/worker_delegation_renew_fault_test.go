package service_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// renewFaultTokens fails the token lookup or the renewal of the renew route,
// and counts the renewals that reach it. A nil error passes the call through
// to the wrapped store.
type renewFaultTokens struct {
	store.DelegationTokenStore
	lookupErr error
	renewErr  error
	renews    atomic.Int32
}

func (s *renewFaultTokens) GetByID(ctx context.Context, id string) (*store.DelegationToken, error) {
	if s.lookupErr != nil {
		return nil, s.lookupErr
	}
	return s.DelegationTokenStore.GetByID(ctx, id)
}

func (s *renewFaultTokens) Renew(ctx context.Context, p store.RenewDelegationTokenParams) (int64, error) {
	s.renews.Add(1)
	if s.renewErr != nil {
		return 0, s.renewErr
	}
	return s.DelegationTokenStore.Renew(ctx, p)
}

// ownedTabLookupFault fails the tab-ownership lookup of the renew route. A nil
// error passes the call through to the wrapped store.
type ownedTabLookupFault struct {
	store.WorkspaceTabIndexStore
	err error
}

func (s ownedTabLookupFault) GetOwned(ctx context.Context, p store.GetOwnedTabParams) (*store.WorkspaceTabRow, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.WorkspaceTabIndexStore.GetOwned(ctx, p)
}

type renewFaultStore struct {
	store.Store
	tokens   *renewFaultTokens
	tabIndex ownedTabLookupFault
}

func (s renewFaultStore) DelegationTokens() store.DelegationTokenStore    { return s.tokens }
func (s renewFaultStore) WorkspaceTabIndex() store.WorkspaceTabIndexStore { return s.tabIndex }

// A store fault on any step of the renew route is the hub's failure. The route
// must answer 500 without the cause, keep the expiry of the token, and move
// the expiry of no channel.
func TestWorkerDelegation_Renew_ClassifiesStoreFaultsWithoutMutation(t *testing.T) {
	t.Parallel()
	fault := errors.New("database read unavailable")
	for _, tc := range []struct {
		name      string
		lookupErr error
		ownedErr  error
		renewErr  error
		// renews is the count of renewals that reach the store.
		renews int32
	}{
		{name: "token lookup fault", lookupErr: fault, renews: 0},
		{name: "tab ownership lookup fault", ownedErr: fault, renews: 0},
		{name: "renewal fault", renewErr: fault, renews: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := setupDelegation(t)
			tokenID, _ := mintDelegationToken(t, env, time.Minute)
			before := delegationTokenExpiry(t, env, tokenID)
			tokens := &renewFaultTokens{
				DelegationTokenStore: env.store.DelegationTokens(),
				lookupErr:            tc.lookupErr,
				renewErr:             tc.renewErr,
			}
			serveDelegationRoutesOver(t, env, renewFaultStore{
				Store:    env.store,
				tokens:   tokens,
				tabIndex: ownedTabLookupFault{WorkspaceTabIndexStore: env.store.WorkspaceTabIndex(), err: tc.ownedErr},
			})

			response := renewRequest(t, env, env.workerAuthToken, map[string]any{
				"token_id":          tokenID,
				"issued_for_tab_id": env.tabID,
			})
			defer func() { _ = response.Body.Close() }()
			assert.Equal(t, http.StatusInternalServerError, response.StatusCode)
			payload, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			assert.Equal(t, "internal error\n", string(payload))
			assert.Equal(t, tc.renews, tokens.renews.Load())
			assert.True(t, before.Equal(delegationTokenExpiry(t, env, tokenID)), "a failed renewal must keep the expiry")
			assert.False(t, env.closer.rescheduled(tokenID), "a failed renewal must move no channel expiry")
		})
	}
}
