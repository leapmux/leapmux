package crossworker

import (
	"context"
	"fmt"
	"log/slog"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/internal/util/userid"
)

// WithBearer runs use with the delegation token of userID, and returns its
// result. Every call that presents a delegation token to the Hub goes through
// it: a channel open to a sibling Worker, and a Hub call or a user event
// stream of a tab.
//
// The Hub refuses a token that a change to its user's privileges fenced,
// although the token has time left, and the cache would hand out that token
// until the last minutes of its life. So when use fails with
// connect.CodeUnauthenticated, WithBearer drops the token
// (DelegationProvider.DropBearer) and runs use once more with a new one. It
// drops a token that the Hub refuses again too, and returns that refusal. The
// Hub checks the token before it runs a method, so a refused call did nothing,
// and running it again is safe.
func WithBearer[T any](ctx context.Context, provider DelegationProvider, userID userid.UserID, use func(bearer string) (T, error)) (T, error) {
	result, err := useBearer(ctx, provider, userID, use)
	if !isRefusedBearer(err) {
		return result, err
	}
	return useBearer(ctx, provider, userID, use)
}

// useBearer runs use with the delegation token of userID, and drops that token
// when the Hub refused it.
func useBearer[T any](ctx context.Context, provider DelegationProvider, userID userid.UserID, use func(bearer string) (T, error)) (T, error) {
	bearer, err := provider.GetBearer(ctx, userID)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("delegation token: %w", err)
	}
	result, err := use(bearer)
	if isRefusedBearer(err) {
		// The provider forgets the token before it revokes it, so a failed
		// revoke still leaves the next GetBearer to mint a new token.
		if dropErr := provider.DropBearer(ctx, userID, bearer); dropErr != nil {
			slog.Warn("could not revoke a delegation token that the hub refused", "error", dropErr)
		}
	}
	return result, err
}

// isRefusedBearer reports whether err is the Hub's refusal of a delegation
// token.
func isRefusedBearer(err error) bool {
	return connect.CodeOf(err) == connect.CodeUnauthenticated
}
