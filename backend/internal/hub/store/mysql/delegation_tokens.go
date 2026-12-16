package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/mysql/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type delegationTokenStore struct{ conn *mysqlConn }

var _ store.DelegationTokenStore = (*delegationTokenStore)(nil)

func (c *mysqlConn) fromDBDelegationToken(t gendb.DelegationToken) (store.DelegationToken, error) {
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
	return (&mysqlStore{conn: s.conn}).RunInUserAuthTransaction(ctx, p.UserID, func(tx store.Store) error {
		conn := tx.(*mysqlStore).conn
		return conn.queryError(conn.q.CreateDelegationToken(ctx, gendb.CreateDelegationTokenParams{
			ID:            p.ID,
			UserID:        p.UserID.String(),
			WorkerID:      p.WorkerID,
			GrantedScopes: grantedScopes,
			SecretHash:    p.SecretHash,
			ExpiresAt:     sqltime.NewMySQLTime(p.ExpiresAt),
		}))
	})
}

func (s *delegationTokenStore) GetByID(ctx context.Context, id string) (*store.DelegationToken, error) {
	t, err := s.conn.q.GetDelegationTokenByID(ctx, id)
	if err != nil {
		return nil, s.conn.queryError(err)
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
func (c *mysqlConn) delegationTokenWithOwner(t gendb.DelegationToken, ownerUsername string, ownerDeleted bool) (store.DelegationTokenWithOwner, error) {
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
		var userID string
		if p.UserID != nil {
			uid, ok := userid.New(*p.UserID)
			if !ok {
				return store.Page[store.DelegationTokenWithOwner]{}, nil
			}
			userID = uid.String()
		}
		includeRevoked := boolToInt64(p.IncludeRevoked)
		if filter.Exact {
			return store.QueryPageErr(ctx, p.Limit,
				func() (gendb.ListAllDelegationTokensByExactIDParams, error) {
					return gendb.ListAllDelegationTokensByExactIDParams{
						ID:             filter.Lower,
						UserID:         userID,
						IncludeRevoked: includeRevoked,
					}, nil
				},
				s.conn.q.ListAllDelegationTokensByExactID,
				func(r gendb.ListAllDelegationTokensByExactIDRow) (store.DelegationTokenWithOwner, error) {
					return s.conn.delegationTokenWithOwner(r.DelegationToken, r.OwnerUsername, r.OwnerDeleted)
				}, s.conn.queryError)
		}
		return store.QueryPageErr(ctx, p.Limit,
			func() (gendb.ListAllDelegationTokensByIDPrefixParams, error) {
				return gendb.ListAllDelegationTokensByIDPrefixParams{
					IDLo:           filter.Lower,
					IDHi:           filter.Upper,
					IDGt:           idGt,
					UserID:         userID,
					IncludeRevoked: includeRevoked,
					Limit:          fetchLimit,
				}, nil
			},
			s.conn.q.ListAllDelegationTokensByIDPrefix,
			func(r gendb.ListAllDelegationTokensByIDPrefixRow) (store.DelegationTokenWithOwner, error) {
				return s.conn.delegationTokenWithOwner(r.DelegationToken, r.OwnerUsername, r.OwnerDeleted)
			}, s.conn.queryError)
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
		return store.QueryPageErr(ctx, p.Limit,
			func() (gendb.ListAllDelegationTokensByUserIncludingRevokedParams, error) {
				return listAllDelegationTokensByUserIncludingRevokedParams(*p.UserID, p.Cursor, p.Limit)
			},
			s.conn.q.ListAllDelegationTokensByUserIncludingRevoked,
			func(r gendb.ListAllDelegationTokensByUserIncludingRevokedRow) (store.DelegationTokenWithOwner, error) {
				return s.conn.delegationTokenWithOwner(r.DelegationToken, r.OwnerUsername, r.OwnerDeleted)
			}, s.conn.queryError)
	case p.UserID != nil:
		return store.QueryPageErr(ctx, p.Limit,
			func() (gendb.ListAllDelegationTokensByUserParams, error) {
				return listAllDelegationTokensByUserParams(*p.UserID, p.Cursor, p.Limit)
			},
			s.conn.q.ListAllDelegationTokensByUser,
			func(r gendb.ListAllDelegationTokensByUserRow) (store.DelegationTokenWithOwner, error) {
				return s.conn.delegationTokenWithOwner(r.DelegationToken, r.OwnerUsername, r.OwnerDeleted)
			}, s.conn.queryError)
	case p.IncludeRevoked:
		return store.QueryPageErr(ctx, p.Limit,
			func() (gendb.ListAllDelegationTokensIncludingRevokedParams, error) {
				return listAllDelegationTokensIncludingRevokedParams(p.Cursor, p.Limit)
			},
			s.conn.q.ListAllDelegationTokensIncludingRevoked,
			func(r gendb.ListAllDelegationTokensIncludingRevokedRow) (store.DelegationTokenWithOwner, error) {
				return s.conn.delegationTokenWithOwner(r.DelegationToken, r.OwnerUsername, r.OwnerDeleted)
			}, s.conn.queryError)
	default:
		return store.QueryPageErr(ctx, p.Limit,
			func() (gendb.ListAllDelegationTokensParams, error) {
				return listAllDelegationTokensParams(p.Cursor, p.Limit)
			},
			s.conn.q.ListAllDelegationTokens,
			func(r gendb.ListAllDelegationTokensRow) (store.DelegationTokenWithOwner, error) {
				return s.conn.delegationTokenWithOwner(r.DelegationToken, r.OwnerUsername, r.OwnerDeleted)
			}, s.conn.queryError)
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
		Now:    sqltime.NewMySQLTime(now),
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSliceErr(rows, s.conn.fromDBDelegationToken)
}

func (s *delegationTokenStore) Touch(ctx context.Context, id string) error {
	return s.conn.queryError(s.conn.q.TouchDelegationToken(ctx, id))
}

func (s *delegationTokenStore) Renew(ctx context.Context, p store.RenewDelegationTokenParams) (int64, error) {
	return s.conn.rowsAffected(s.conn.q.RenewDelegationToken(ctx, gendb.RenewDelegationTokenParams{
		ExpiresAt: sqltime.NewMySQLTime(p.ExpiresAt),
		ID:        p.ID,
		Now:       sqltime.NewMySQLTime(p.Now),
	}))
}

func (s *delegationTokenStore) Revoke(ctx context.Context, id string) (int64, error) {
	return store.RunCredentialMutation(ctx, s.conn.withTransaction, func(ctx context.Context, conn *mysqlConn) (*store.CredentialEvent, error) {
		row, err := conn.q.GetLiveDelegationTokenForUpdate(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, conn.queryError(err)
		}
		n, err := conn.rowsAffected(conn.q.RevokeDelegationTokenAt(ctx, gendb.RevokeDelegationTokenAtParams{
			ID:        row.ID,
			RevokedAt: sqltime.MySQLNullTimeOf(time.Now().UTC()),
		}))
		if err != nil {
			return nil, err
		}
		if n != 1 {
			return nil, fmt.Errorf("revoke delegation token %q: updated %d rows after locking live row", row.ID, n)
		}
		return &store.CredentialEvent{Kind: store.RevocationEventKindDelegationToken, SubjectID: row.ID, UserID: row.UserID}, nil
	}, emitCredentialEvent)
}

func (s *delegationTokenStore) RevokeByUser(ctx context.Context, userID userid.UserID) (int64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		// An unminted caller names no user, so a bulk mutation must refuse
		// rather than address every blank-owner row -- or report success
		// having changed nothing. See userid.OwnerFilter.
		return 0, store.ErrInvalidArgument
	}
	return s.conn.rowsAffected(s.conn.q.RevokeDelegationTokensByUserFast(ctx, gendb.RevokeDelegationTokensByUserFastParams{
		Now:    sqltime.MySQLNullTimeOf(time.Now().UTC()),
		UserID: owner,
	}))
}
