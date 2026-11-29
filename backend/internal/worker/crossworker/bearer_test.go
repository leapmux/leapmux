package crossworker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/userid"
)

// rotatingDelegationProvider hands out its bearers in order: the first one
// until a caller drops it, then the next one. It records each GetBearer and
// each drop.
type rotatingDelegationProvider struct {
	mu      sync.Mutex
	bearers []string
	getErr  error
	dropErr error
	gets    int
	drops   []string
}

func (p *rotatingDelegationProvider) GetBearer(context.Context, userid.UserID) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gets++
	if p.getErr != nil {
		return "", p.getErr
	}
	return p.bearers[0], nil
}

func (p *rotatingDelegationProvider) DropBearer(_ context.Context, _ userid.UserID, bearer string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.drops = append(p.drops, bearer)
	if len(p.bearers) > 1 && p.bearers[0] == bearer {
		p.bearers = p.bearers[1:]
	}
	return p.dropErr
}

var _ DelegationProvider = (*rotatingDelegationProvider)(nil)

// refusedBearer is the answer of the Hub to a token that it refuses.
func refusedBearer() error {
	return connect.NewError(connect.CodeUnauthenticated, "unauthenticated: token revoked")
}

// useRecorder answers each use with the next of its errors, and records the
// bearer of each use.
type useRecorder struct {
	errs    []error
	bearers []string
}

func (r *useRecorder) use(bearer string) (string, error) {
	r.bearers = append(r.bearers, bearer)
	err := r.errs[0]
	r.errs = r.errs[1:]
	if err != nil {
		return "", err
	}
	return "result of " + bearer, nil
}

var bearerTestUser = userid.MustNew("user-1")

// The Hub refuses a token that a change to its user's privileges fenced,
// although the token has time left. The refused token must leave the cache at
// once, and the call must run again with a new token.
func TestWithBearer_RunsAgainWithANewTokenAfterARefusal(t *testing.T) {
	provider := &rotatingDelegationProvider{bearers: []string{"fenced", "fresh"}}
	uses := &useRecorder{errs: []error{fmt.Errorf("get worker handshake params: %w", refusedBearer()), nil}}

	result, err := WithBearer(context.Background(), provider, bearerTestUser, uses.use)

	require.NoError(t, err)
	assert.Equal(t, "result of fresh", result)
	assert.Equal(t, []string{"fenced", "fresh"}, uses.bearers)
	assert.Equal(t, []string{"fenced"}, provider.drops)
}

// A second refusal is final, so a Hub that refuses every token gets two calls,
// not a loop. The second token leaves the cache too.
func TestWithBearer_ReturnsASecondRefusal(t *testing.T) {
	provider := &rotatingDelegationProvider{bearers: []string{"fenced", "fresh"}}
	uses := &useRecorder{errs: []error{refusedBearer(), refusedBearer()}}

	_, err := WithBearer(context.Background(), provider, bearerTestUser, uses.use)

	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	assert.Equal(t, []string{"fenced", "fresh"}, uses.bearers)
	assert.Equal(t, []string{"fenced", "fresh"}, provider.drops)
}

// Only a refusal of the token says that the token is bad.
func TestWithBearer_KeepsTheTokenAfterAnotherFailure(t *testing.T) {
	for name, failure := range map[string]error{
		"another code":  connect.NewError(connect.CodePermissionDenied, "permission denied"),
		"a plain error": errors.New("dial: connection refused"),
	} {
		t.Run(name, func(t *testing.T) {
			provider := &rotatingDelegationProvider{bearers: []string{"valid", "unused"}}
			uses := &useRecorder{errs: []error{failure}}

			_, err := WithBearer(context.Background(), provider, bearerTestUser, uses.use)

			require.ErrorIs(t, err, failure)
			assert.Equal(t, []string{"valid"}, uses.bearers)
			assert.Empty(t, provider.drops)
		})
	}
}

func TestWithBearer_ReportsAFailedMintWithoutAUse(t *testing.T) {
	mintErr := errors.New("mint refused: tab gone")
	provider := &rotatingDelegationProvider{getErr: mintErr}
	uses := &useRecorder{}

	_, err := WithBearer(context.Background(), provider, bearerTestUser, uses.use)

	require.ErrorIs(t, err, mintErr)
	assert.Contains(t, err.Error(), "delegation token")
	assert.Empty(t, uses.bearers)
	assert.Empty(t, provider.drops)
}

// A failed revoke of the refused token must not keep the call from running
// again: the provider forgot the token before it tried the revoke.
func TestWithBearer_RunsAgainAfterAFailedDrop(t *testing.T) {
	provider := &rotatingDelegationProvider{bearers: []string{"fenced", "fresh"}, dropErr: errors.New("revoke failed")}
	uses := &useRecorder{errs: []error{refusedBearer(), nil}}

	result, err := WithBearer(context.Background(), provider, bearerTestUser, uses.use)

	require.NoError(t, err)
	assert.Equal(t, "result of fresh", result)
}
