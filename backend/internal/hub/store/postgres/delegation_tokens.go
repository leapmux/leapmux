package postgres

import (
	"context"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/postgres/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/sqltime/pgtime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type delegationTokenStore struct{ conn *pgConn }

var _ store.DelegationTokenStore = (*delegationTokenStore)(nil)

func (c *pgConn) fromDBDelegationToken(t gendb.DelegationToken) (store.DelegationToken, error) {
	grantedScopes, err := c.ks.OpenString(t.GrantedScopes, sqlutil.DelegationTokenGrantedScopesAAD(t.ID))
	if err != nil {
		return store.DelegationToken{}, err
	}
	return store.DelegationToken{
		ID:             t.ID,
		UserID:         t.UserID,
		WorkerID:       t.WorkerID,
		GrantedScopes:  grantedScopes,
		SecretHash:     t.SecretHash,
		CreatedAt:      t.CreatedAt.Time,
		AuthGeneration: t.AuthGeneration,
		LastUsedAt:     t.LastUsedAt.Ptr(),
		ExpiresAt:      t.ExpiresAt.Time,
		RevokedAt:      t.RevokedAt.Ptr(),
	}, nil
}

func (s *delegationTokenStore) Create(ctx context.Context, p store.CreateDelegationTokenParams) error {
	grantedScopes, err := s.conn.ks.SealString(p.GrantedScopes, sqlutil.DelegationTokenGrantedScopesAAD(p.ID))
	if err != nil {
		return err
	}
	return (&pgStore{conn: s.conn}).RunInUserAuthTransaction(ctx, p.UserID, func(tx store.Store) error {
		return mapErr(tx.(*pgStore).conn.q.CreateDelegationToken(ctx, gendb.CreateDelegationTokenParams{
			ID:            p.ID,
			UserID:        p.UserID.String(),
			WorkerID:      p.WorkerID,
			GrantedScopes: grantedScopes,
			SecretHash:    p.SecretHash,
			ExpiresAt:     pgtime.New(p.ExpiresAt),
		}))
	})
}

func (s *delegationTokenStore) GetByID(ctx context.Context, id string) (*store.DelegationToken, error) {
	t, err := s.conn.q.GetDelegationTokenByID(ctx, id)
	if err != nil {
		return nil, mapErr(err)
	}
	out, err := s.conn.fromDBDelegationToken(t)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// delegationTokenWithOwner assembles the JOINed listing row shared by the
// ListAll and ListAllByUser query twins (mirroring workerWithOwner), so a
// field addition to DelegationTokenWithOwner edits one site instead of one
// closure per query.
func (c *pgConn) delegationTokenWithOwner(t gendb.DelegationToken, ownerUsername string, ownerDeleted bool) (store.DelegationTokenWithOwner, error) {
	tok, err := c.fromDBDelegationToken(t)
	if err != nil {
		return store.DelegationTokenWithOwner{}, err
	}
	return store.DelegationTokenWithOwner{DelegationToken: tok, OwnerUsername: ownerUsername, OwnerDeleted: ownerDeleted}, nil
}

func (s *delegationTokenStore) ListAll(ctx context.Context, p store.ListAllDelegationTokensParams) (store.Page[store.DelegationTokenWithOwner], error) {
	filter, hasPrefix, err := store.ParseIDPrefix(p.IDPrefix)
	if err != nil {
		return store.Page[store.DelegationTokenWithOwner]{}, err
	}
	if hasPrefix {
		idGt, fetchLimit, empty, err := prepareIDPrefixPage(filter, p.Cursor, p.Limit)
		if err != nil || empty {
			return store.Page[store.DelegationTokenWithOwner]{}, err
		}
		userID := ""
		if p.UserID != nil {
			if *p.UserID == "" {
				return store.Page[store.DelegationTokenWithOwner]{}, nil
			}
			userID = *p.UserID
		}
		if filter.Exact {
			return queryPageErr(ctx, p.Limit,
				func() (gendb.ListAllDelegationTokensByIDExactParams, error) {
					return gendb.ListAllDelegationTokensByIDExactParams{
						UserID:         userID,
						IncludeRevoked: p.IncludeRevoked,
						ID:             filter.Lower,
					}, nil
				},
				s.conn.q.ListAllDelegationTokensByIDExact,
				func(r gendb.ListAllDelegationTokensByIDExactRow) (store.DelegationTokenWithOwner, error) {
					return s.conn.delegationTokenWithOwner(r.DelegationToken, r.OwnerUsername, r.OwnerDeleted)
				})
		}
		return queryPageErr(ctx, p.Limit,
			func() (gendb.ListAllDelegationTokensByIDPrefixParams, error) {
				return gendb.ListAllDelegationTokensByIDPrefixParams{
					UserID:         userID,
					IncludeRevoked: p.IncludeRevoked,
					IDLo:           filter.Lower,
					IDHi:           filter.Upper,
					IDGt:           idGt,
					Limit:          fetchLimit,
				}, nil
			},
			s.conn.q.ListAllDelegationTokensByIDPrefix,
			func(r gendb.ListAllDelegationTokensByIDPrefixRow) (store.DelegationTokenWithOwner, error) {
				return s.conn.delegationTokenWithOwner(r.DelegationToken, r.OwnerUsername, r.OwnerDeleted)
			})
	}
	// The admin token listing is a 2x2 matrix over (user_id nil/set) x
	// (include_revoked false/true), dispatched to four generated queries
	// (mirroring workers.go ListAdmin). The revoked dimension is split rather
	// than an `(narg IS NULL OR revoked_at IS NULL)` probe because the live
	// listings' partial keyset indexes are only planner-eligible when the query
	// textually filters `revoked_at IS NULL`; the probe would deoptimize the
	// COMMON live path. The IncludingRevoked forensics variants intentionally
	// have no matching index -- see delegation_tokens.sql.
	switch {
	case p.UserID != nil && p.IncludeRevoked:
		return queryPageErr(ctx, p.Limit,
			func() (gendb.ListAllDelegationTokensByUserIncludingRevokedParams, error) {
				return listAllDelegationTokensByUserIncludingRevokedParams(*p.UserID, p.Cursor, p.Limit)
			},
			s.conn.q.ListAllDelegationTokensByUserIncludingRevoked,
			func(r gendb.ListAllDelegationTokensByUserIncludingRevokedRow) (store.DelegationTokenWithOwner, error) {
				return s.conn.delegationTokenWithOwner(r.DelegationToken, r.OwnerUsername, r.OwnerDeleted)
			})
	case p.UserID != nil:
		return queryPageErr(ctx, p.Limit,
			func() (gendb.ListAllDelegationTokensByUserParams, error) {
				return listAllDelegationTokensByUserParams(*p.UserID, p.Cursor, p.Limit)
			},
			s.conn.q.ListAllDelegationTokensByUser,
			func(r gendb.ListAllDelegationTokensByUserRow) (store.DelegationTokenWithOwner, error) {
				return s.conn.delegationTokenWithOwner(r.DelegationToken, r.OwnerUsername, r.OwnerDeleted)
			})
	case p.IncludeRevoked:
		return queryPageErr(ctx, p.Limit,
			func() (gendb.ListAllDelegationTokensIncludingRevokedParams, error) {
				return listAllDelegationTokensIncludingRevokedParams(p.Cursor, p.Limit)
			},
			s.conn.q.ListAllDelegationTokensIncludingRevoked,
			func(r gendb.ListAllDelegationTokensIncludingRevokedRow) (store.DelegationTokenWithOwner, error) {
				return s.conn.delegationTokenWithOwner(r.DelegationToken, r.OwnerUsername, r.OwnerDeleted)
			})
	default:
		return queryPageErr(ctx, p.Limit,
			func() (gendb.ListAllDelegationTokensParams, error) {
				return listAllDelegationTokensParams(p.Cursor, p.Limit)
			},
			s.conn.q.ListAllDelegationTokens,
			func(r gendb.ListAllDelegationTokensRow) (store.DelegationTokenWithOwner, error) {
				return s.conn.delegationTokenWithOwner(r.DelegationToken, r.OwnerUsername, r.OwnerDeleted)
			})
	}
}

func (s *delegationTokenStore) ListActiveByUser(ctx context.Context, userID userid.UserID, now time.Time) ([]store.DelegationToken, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return nil, nil
	}
	rows, err := s.conn.q.ListActiveDelegationTokensByUser(ctx, gendb.ListActiveDelegationTokensByUserParams{
		UserID: owner,
		Now:    pgtime.New(now),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return store.MapSliceErr(rows, s.conn.fromDBDelegationToken)
}

func (s *delegationTokenStore) Touch(ctx context.Context, id string) error {
	return mapErr(s.conn.q.TouchDelegationToken(ctx, id))
}

func (s *delegationTokenStore) Renew(ctx context.Context, p store.RenewDelegationTokenParams) (int64, error) {
	n, err := s.conn.q.RenewDelegationToken(ctx, gendb.RenewDelegationTokenParams{
		ExpiresAt: pgtime.New(p.ExpiresAt),
		ID:        p.ID,
		Now:       pgtime.New(p.Now),
	})
	return n, mapErr(err)
}

func (s *delegationTokenStore) Revoke(ctx context.Context, id string) (int64, error) {
	return store.RunCredentialMutation(ctx, s.conn.withTransaction, func(ctx context.Context, conn *pgConn) (*store.CredentialEvent, error) {
		row, err := conn.q.RevokeDelegationToken(ctx, gendb.RevokeDelegationTokenParams{
			Now: pgtime.NullOf(time.Now().UTC()),
			ID:  id,
		})
		return revokedCredentialEvent(row.ID, row.UserID, store.RevocationEventKindDelegationToken, err)
	}, emitCredentialEvent)
}

func (s *delegationTokenStore) RevokeByUser(ctx context.Context, userID userid.UserID) (int64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		// An unminted caller specifies no user, so a bulk mutation must refuse
		// rather than address every blank-owner row -- or report success
		// having changed nothing. See userid.OwnerFilter.
		return 0, store.ErrInvalidArgument
	}
	n, err := s.conn.q.RevokeDelegationTokensByUserFast(ctx, gendb.RevokeDelegationTokensByUserFastParams{
		Now:    pgtime.NullOf(time.Now().UTC()),
		UserID: owner,
	})
	return n, mapErr(err)
}
