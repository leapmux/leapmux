package service

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
)

// The caller's own SESSIONS: the browsers and the desktop apps that are signed
// in to this account, and the two ways to end one from another device.
//
// AdminUserService holds the same verbs for every account. These differ in
// whom they admit (auth.RequireOwnSessionAccess), and in the owner check that
// an administrator does not need. The store calls and the effects are the
// same, so an ending here closes the live connections of a session exactly as
// an administrator's does.
//
// No RPC here requires a proven factor, by the rule that
// my_connections_service.go states: an ending only REDUCES access, and the
// owner of a stolen laptop must not search for a second factor first.

// requireOwnSessionAccess returns the caller when it may see and end the
// sessions of its account.
func requireOwnSessionAccess(ctx context.Context) (*auth.UserInfo, error) {
	userInfo, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := auth.RequireOwnSessionAccess(userInfo); err != nil {
		return nil, err
	}
	return userInfo, nil
}

// mySessionToProto maps one stored row to the wire shape. It copies METADATA
// only: SecretHash is deliberately absent, so no path through this RPC can
// leak a value that would authenticate.
func mySessionToProto(row store.UserSession, currentSessionID string) *leapmuxv1.MySession {
	return &leapmuxv1.MySession{
		Id:           row.ID,
		ClientLabel:  sessionClientLabel(row.UserAgent),
		UserAgent:    row.UserAgent,
		IpAddress:    row.IPAddress,
		CreatedAt:    timestamppb.New(row.CreatedAt),
		LastActiveAt: timestamppb.New(row.LastActiveAt),
		ExpiresAt:    timestamppb.New(row.ExpiresAt),
		Current:      currentSessionID != "" && row.ID == currentSessionID,
	}
}

func (s *UserService) ListMySessions(ctx context.Context, req *leapmuxv1.ListMySessionsRequest) (*leapmuxv1.ListMySessionsResponse, error) {
	userInfo, err := requireOwnSessionAccess(ctx)
	if err != nil {
		return nil, err
	}
	page, err := s.store.Sessions().ListByUserID(ctx, store.ListUserSessionsParams{
		UserID:     userInfo.ID,
		IDPrefix:   req.GetIdPrefix(),
		PageParams: pageParams(req.GetPage()),
	}, s.now().UTC())
	if err != nil {
		return nil, storeConnectError(err, "list sessions")
	}
	currentSessionID := userInfo.Credential.SessionID()
	sessions := make([]*leapmuxv1.MySession, 0, len(page.Rows))
	for _, row := range page.Rows {
		sessions = append(sessions, mySessionToProto(row, currentSessionID))
	}
	return &leapmuxv1.ListMySessionsResponse{
		Sessions: sessions,
		Page:     pageResponse(page.NextCursor),
	}, nil
}

// RevokeMySession ends one session of the caller.
//
// The owner check is a read before the delete rather than a predicate inside
// it. The two cannot race: no statement ever moves a session to another
// account. A session of somebody else answers exactly like a missing one, so
// this confirms no other account's session id.
func (s *UserService) RevokeMySession(ctx context.Context, req *leapmuxv1.RevokeMySessionRequest) (*leapmuxv1.RevokeMySessionResponse, error) {
	userInfo, err := requireOwnSessionAccess(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireField(req.GetId(), "id"); err != nil {
		return nil, err
	}
	row, err := s.store.Sessions().GetByID(ctx, req.GetId(), s.now().UTC())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, storeConnectError(err, "read session")
	}
	if err != nil || !userInfo.ID.Matches(row.UserID) {
		return nil, noSuchSessionError()
	}
	// Revoke, not Delete: the event kind tells a step-up mutation that waits on
	// the user-auth lock that its acting session was TAKEN AWAY, so a change
	// that a thief started on the ended session cannot commit after this.
	n, err := s.store.Sessions().Revoke(ctx, req.GetId())
	if err != nil {
		return nil, storeConnectError(err, "revoke session")
	}
	if n == 0 {
		return nil, noSuchSessionError()
	}
	s.finishSessionRevocation(userInfo, req.GetId())
	return &leapmuxv1.RevokeMySessionResponse{}, nil
}

func noSuchSessionError() error {
	return connect.Errorf(connect.CodeNotFound, "no such session")
}

// otherSessionsPageSize is how many sessions one pass of RevokeMyOtherSessions
// reads. It must exceed one, or a page could hold the caller's own session
// alone and hide the rest.
const otherSessionsPageSize = 100

// RevokeMyOtherSessions ends every session of the caller but its own.
//
// It ends SESSIONS alone. Sessions().DeleteOthers is not the call for this:
// its caller also advances the account's credential epoch, which would end the
// connected apps and the delegation tokens of every running tab.
//
// The user-auth lock is held across the whole pass, so a sign-in that commits
// before this one is ended too. Each pass reads the FIRST page again instead
// of following a cursor: the listing is ordered by the last use, so a session
// that is used between two pages would move past the cursor and survive. Every
// pass ends each session that it read except the caller's own, so the loop
// stops when only that one is left.
func (s *UserService) RevokeMyOtherSessions(ctx context.Context, _ *leapmuxv1.RevokeMyOtherSessionsRequest) (*leapmuxv1.RevokeMyOtherSessionsResponse, error) {
	userInfo, err := requireOwnSessionAccess(ctx)
	if err != nil {
		return nil, err
	}
	currentSessionID := userInfo.Credential.SessionID()
	var revoked []string
	err = s.store.RunInUserAuthTransaction(ctx, userInfo.ID, func(tx store.Store) error {
		// The store can run this function again, so a run starts empty.
		revoked = nil
		for {
			page, err := tx.Sessions().ListByUserID(ctx, store.ListUserSessionsParams{
				UserID:     userInfo.ID,
				PageParams: store.PageParams{Limit: otherSessionsPageSize},
			}, s.now().UTC())
			if err != nil {
				return fmt.Errorf("list sessions: %w", err)
			}
			ended := len(revoked)
			for _, row := range page.Rows {
				if row.ID == currentSessionID {
					continue
				}
				n, err := tx.Sessions().Revoke(ctx, row.ID)
				if err != nil {
					return fmt.Errorf("revoke session: %w", err)
				}
				if n > 0 {
					revoked = append(revoked, row.ID)
				}
			}
			if len(revoked) == ended {
				return nil
			}
		}
	})
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	if len(revoked) > 0 {
		s.finishSessionRevocation(userInfo, revoked...)
	}
	return &leapmuxv1.RevokeMyOtherSessionsResponse{RevokedSessionCount: int64(len(revoked))}, nil
}

// finishSessionRevocation runs what a committed revocation owes: it closes the
// live connections of each session, and it tells the account's other windows
// that their list is stale.
func (s *UserService) finishSessionRevocation(userInfo *auth.UserInfo, sessionIDs ...string) {
	for _, id := range sessionIDs {
		s.lifecycle.SessionRevoked(id)
	}
	publishSync(s.broadcaster, userInfo.ID, syncbus.Notification{
		AccountDomains: syncbus.AccountDomainCredentials,
	})
}
