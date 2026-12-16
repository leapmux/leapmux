package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/mysql/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type sessionStore struct{ conn *mysqlConn }

var _ store.SessionStore = (*sessionStore)(nil)

func (c *mysqlConn) fromDBSession(s gendb.UserSession) (store.UserSession, error) {
	userAgent, err := c.ks.OpenString(s.UserAgent, sqlutil.UserSessionUserAgentAAD(s.ID))
	if err != nil {
		return store.UserSession{}, err
	}
	ipAddress, err := c.ks.OpenString(s.IpAddress, sqlutil.UserSessionIPAddressAAD(s.ID))
	if err != nil {
		return store.UserSession{}, err
	}
	return store.UserSession{
		SecretHash:         s.SecretHash,
		ID:                 s.ID,
		UserID:             s.UserID,
		ExpiresAt:          s.ExpiresAt.Time,
		CreatedAt:          s.CreatedAt.Time,
		LastActiveAt:       s.LastActiveAt.Time,
		AuthGeneration:     s.AuthGeneration,
		ElevationProvenAt:  s.ElevationProvenAt.Ptr(),
		ElevationExpiresAt: s.ElevationExpiresAt.Ptr(),
		UserAgent:          userAgent,
		IPAddress:          ipAddress,
		IssuedToClient:     s.IssuedToClient.String,
	}, nil
}

func (c *mysqlConn) fromDBActiveSessionRow(r gendb.ListAllActiveSessionsRow) (store.ActiveSession, error) {
	userAgent, err := c.ks.OpenString(r.UserAgent, sqlutil.UserSessionUserAgentAAD(r.ID))
	if err != nil {
		return store.ActiveSession{}, err
	}
	ipAddress, err := c.ks.OpenString(r.IpAddress, sqlutil.UserSessionIPAddressAAD(r.ID))
	if err != nil {
		return store.ActiveSession{}, err
	}
	return store.ActiveSession{
		ID:           r.ID,
		UserID:       r.UserID,
		Username:     r.Username,
		UserDeleted:  r.UserDeleted,
		CreatedAt:    r.CreatedAt.Time,
		LastActiveAt: r.LastActiveAt.Time,
		ExpiresAt:    r.ExpiresAt.Time,
		IPAddress:    ipAddress,
		UserAgent:    userAgent,
	}, nil
}

func (s *sessionStore) Create(ctx context.Context, p store.CreateSessionParams) error {
	userAgent, err := s.conn.ks.SealString(p.UserAgent, sqlutil.UserSessionUserAgentAAD(p.ID))
	if err != nil {
		return err
	}
	ipAddress, err := s.conn.ks.SealString(p.IPAddress, sqlutil.UserSessionIPAddressAAD(p.ID))
	if err != nil {
		return err
	}
	lastActiveAt := p.LastActiveAt
	if lastActiveAt.IsZero() {
		lastActiveAt = time.Now().UTC()
	}
	return (&mysqlStore{conn: s.conn}).RunInUserAuthTransaction(ctx, p.UserID, func(tx store.Store) error {
		conn := tx.(*mysqlStore).conn
		return conn.queryError(conn.q.CreateUserSession(ctx, gendb.CreateUserSessionParams{
			SecretHash:         p.SecretHash,
			ID:                 p.ID,
			UserID:             p.UserID.String(),
			LastActiveAt:       sqltime.NewMySQLTime(lastActiveAt),
			ExpiresAt:          sqltime.NewMySQLTime(p.ExpiresAt),
			UserAgent:          userAgent,
			IpAddress:          ipAddress,
			IssuedToClient:     sqlutil.NullNonEmpty(p.IssuedToClient),
			ElevationProvenAt:  sqltime.NewMySQLNullTime(p.ElevationProvenAt),
			ElevationExpiresAt: sqltime.NewMySQLNullTime(p.ElevationExpiresAt),
		}))
	})
}

func (s *sessionStore) GetByID(ctx context.Context, id string, now time.Time) (*store.UserSession, error) {
	sess, err := s.conn.q.GetUserSessionByID(ctx, gendb.GetUserSessionByIDParams{
		ID:  id,
		Now: sqltime.NewMySQLTime(now),
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBSession(sess)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *sessionStore) Touch(ctx context.Context, p store.TouchSessionParams, now time.Time) (int64, error) {
	n, err := s.conn.q.TouchUserSession(ctx, gendb.TouchUserSessionParams{
		ExpiresAt:    sqltime.NewMySQLTime(p.ExpiresAt),
		Now:          sqltime.NewMySQLTime(now),
		ID:           p.ID,
		LastActiveAt: sqltime.NewMySQLTime(p.LastActiveAt),
	})
	return n, s.conn.queryError(err)
}

func (s *sessionStore) Delete(ctx context.Context, id string) (int64, error) {
	return s.deleteEmitting(ctx, id, store.RevocationEventKindSession)
}

func (s *sessionStore) Revoke(ctx context.Context, id string) (int64, error) {
	return s.deleteEmitting(ctx, id, store.RevocationEventKindSessionRevoked)
}

// deleteEmitting removes one session row and records who ended it. The two
// callers differ in the event kind ALONE, so the delete stays one
// implementation and cannot drift between a sign-out and a revoke.
func (s *sessionStore) deleteEmitting(ctx context.Context, id string, kind leapmuxv1.RevocationEventKind) (int64, error) {
	return store.RunCredentialMutation(ctx, s.conn.withTransaction, func(ctx context.Context, conn *mysqlConn) (*store.CredentialEvent, error) {
		row, err := conn.q.GetUserSessionForUpdate(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, conn.queryError(err)
		}
		n, err := conn.rowsAffected(conn.q.DeleteUserSession(ctx, id))
		if err != nil {
			return nil, err
		}
		if n != 1 {
			return nil, fmt.Errorf("delete session %q: deleted %d rows after locking row", id, n)
		}
		return &store.CredentialEvent{Kind: kind, SubjectID: row.ID, UserID: row.UserID}, nil
	}, emitCredentialEvent)
}

func (s *sessionStore) DeleteByUser(ctx context.Context, userID userid.UserID) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		// An unminted caller specifies no user, so a bulk mutation must refuse
		// rather than address every blank-owner row -- or report success when
		// it changed nothing. See userid.OwnerFilter.
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteUserSessionsByUser(ctx, owner))
}

func (s *sessionStore) DeleteOthers(ctx context.Context, p store.DeleteOtherSessionsParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. This method reports only an error,
		// so returning nil would tell the caller the mutation SUCCEEDED while
		// addressing no row -- the shape a revocation must never have. See
		// userid.OwnerFilter.
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteOtherUserSessions(ctx, gendb.DeleteOtherUserSessionsParams{
		UserID: owner,
		ID:     p.KeepID,
	}))
}

// RefreshAuthGeneration stamps the kept session onto the user's current
// auth_generation. The UPDATE's SET touches no always-changing column, so a
// no-op re-stamp (session already at the target generation) changes zero rows;
// the shared caller (ChangePassword) asserts rows-affected == 1. That holds on
// MySQL because normalizeMySQLDSN forces CLIENT_FOUND_ROWS, so rowsAffected()
// counts MATCHED rows -- like sqlite changes() and postgres :execrows -- rather
// than CHANGED rows, and a matched row returns 1 even when its value is
// unchanged.
func (s *sessionStore) RefreshAuthGeneration(ctx context.Context, p store.RefreshSessionAuthGenerationParams) (int64, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return 0, nil
	}
	return s.conn.rowsAffected(s.conn.q.RefreshUserSessionAuthGeneration(ctx, gendb.RefreshUserSessionAuthGenerationParams{
		SessionID: p.SessionID,
		UserID:    owner,
	}))
}

func (s *sessionStore) ListByUserID(ctx context.Context, p store.ListUserSessionsParams, now time.Time) (store.Page[store.UserSession], error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return store.Page[store.UserSession]{}, nil
	}
	filter, hasPrefix, err := store.ParseIDPrefix(p.IDPrefix)
	if err != nil {
		return store.Page[store.UserSession]{}, err
	}
	if !hasPrefix {
		return store.QueryPageErr(ctx, p.Limit,
			func() (gendb.ListUserSessionsByUserIDParams, error) {
				return listUserSessionsParams(owner, p.Cursor, p.Limit, now)
			},
			s.conn.q.ListUserSessionsByUserID, s.conn.fromDBSession, s.conn.queryError)
	}
	idGt, fetchLimit, empty, err := prepareIDPrefixPage(filter, p.Cursor, p.Limit)
	if err != nil || empty {
		return store.Page[store.UserSession]{}, err
	}
	var rows []gendb.UserSession
	if filter.Exact {
		rows, err = s.conn.q.ListUserSessionsByUserIDAndExactID(ctx, gendb.ListUserSessionsByUserIDAndExactIDParams{
			UserID: owner,
			Now:    sqltime.NewMySQLTime(now),
			ID:     filter.Lower,
		})
	} else {
		rows, err = s.conn.q.ListUserSessionsByUserIDAndIDPrefix(ctx, gendb.ListUserSessionsByUserIDAndIDPrefixParams{
			UserID: owner,
			Now:    sqltime.NewMySQLTime(now),
			IDLo:   filter.Lower,
			IDHi:   filter.Upper,
			IDGt:   idGt,
			Limit:  fetchLimit,
		})
	}
	if err != nil {
		return store.Page[store.UserSession]{}, s.conn.queryError(err)
	}
	mapped, err := store.MapSliceErr(rows, s.conn.fromDBSession)
	if err != nil {
		return store.Page[store.UserSession]{}, err
	}
	return store.NewPage(mapped, p.Limit), nil
}

func (s *sessionStore) ListAllActive(ctx context.Context, p store.ListAllActiveSessionsParams, now time.Time) (store.Page[store.ActiveSession], error) {
	filter, hasPrefix, err := store.ParseIDPrefix(p.IDPrefix)
	if err != nil {
		return store.Page[store.ActiveSession]{}, err
	}
	if !hasPrefix {
		return store.QueryPageErr(ctx, p.Limit,
			func() (gendb.ListAllActiveSessionsParams, error) {
				return listAllActiveSessionsParams(p.Cursor, p.Limit, now)
			},
			s.conn.q.ListAllActiveSessions, s.conn.fromDBActiveSessionRow, s.conn.queryError)
	}
	idGt, fetchLimit, empty, err := prepareIDPrefixPage(filter, p.Cursor, p.Limit)
	if err != nil || empty {
		return store.Page[store.ActiveSession]{}, err
	}
	if filter.Exact {
		rows, err := s.conn.q.ListAllActiveSessionsByExactID(ctx, gendb.ListAllActiveSessionsByExactIDParams{
			Now: sqltime.NewMySQLTime(now),
			ID:  filter.Lower,
		})
		if err != nil {
			return store.Page[store.ActiveSession]{}, s.conn.queryError(err)
		}
		mapped, err := store.MapSliceErr(rows, func(r gendb.ListAllActiveSessionsByExactIDRow) (store.ActiveSession, error) {
			return s.conn.fromDBActiveSessionRow(gendb.ListAllActiveSessionsRow(r))
		})
		if err != nil {
			return store.Page[store.ActiveSession]{}, err
		}
		return store.NewPage(mapped, p.Limit), nil
	}
	rows, err := s.conn.q.ListAllActiveSessionsByIDPrefix(ctx, gendb.ListAllActiveSessionsByIDPrefixParams{
		Now:   sqltime.NewMySQLTime(now),
		IDLo:  filter.Lower,
		IDHi:  filter.Upper,
		IDGt:  idGt,
		Limit: fetchLimit,
	})
	if err != nil {
		return store.Page[store.ActiveSession]{}, s.conn.queryError(err)
	}
	mapped, err := store.MapSliceErr(rows, func(r gendb.ListAllActiveSessionsByIDPrefixRow) (store.ActiveSession, error) {
		return s.conn.fromDBActiveSessionRow(gendb.ListAllActiveSessionsRow(r))
	})
	if err != nil {
		return store.Page[store.ActiveSession]{}, err
	}
	return store.NewPage(mapped, p.Limit), nil
}

func (s *sessionStore) ValidateWithUser(ctx context.Context, id string, now time.Time) (*store.SessionWithUser, error) {
	row, err := s.conn.q.ValidateSessionWithUser(ctx, gendb.ValidateSessionWithUserParams{
		ID:  id,
		Now: sqltime.NewMySQLTime(now),
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return &store.SessionWithUser{
		SecretHash:         row.SecretHash,
		UserID:             row.ID,
		Username:           row.Username,
		IsAdmin:            row.IsAdmin,
		EmailVerified:      row.EmailVerified,
		Email:              row.Email,
		CreatedAt:          row.CreatedAt.UTC(),
		ExpiresAt:          row.ExpiresAt.UTC(),
		AuthGeneration:     row.AuthGeneration,
		ElevationProvenAt:  row.ElevationProvenAt.Ptr(),
		ElevationExpiresAt: row.ElevationExpiresAt.Ptr(),
	}, nil
}

// Elevate, SlideElevation and DropElevation are the only writers of
// elevation_proven_at / elevation_expires_at. Elevate and DropElevation emit a user_info
// event so a cross-process UserInfo cache re-reads the deadline; the slide
// does not, because a stale SHORTER deadline fails closed.
func (s *sessionStore) Elevate(ctx context.Context, p store.ElevateSessionParams, now time.Time) (int64, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return 0, store.ErrInvalidArgument
	}
	return store.RunCredentialMutation(ctx, s.conn.withTransaction, func(ctx context.Context, conn *mysqlConn) (*store.CredentialEvent, error) {
		n, err := conn.rowsAffected(conn.q.ElevateUserSession(ctx, gendb.ElevateUserSessionParams{
			ElevationProvenAt:  sqltime.MySQLNullTimeOf(p.ElevationProvenAt),
			ElevationExpiresAt: sqltime.MySQLNullTimeOf(p.ClampedExpiresAt()),
			ID:                 p.SessionID,
			UserID:             owner,
			Now:                sqltime.NewMySQLTime(now),
		}))
		if err != nil || n == 0 {
			return nil, err
		}
		return store.UserInfoEvent(owner), nil
	}, emitCredentialEvent)
}

func (s *sessionStore) SlideElevation(ctx context.Context, p store.SlideSessionElevationParams, now time.Time) (int64, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		return 0, store.ErrInvalidArgument
	}
	// The statement adds the cap in microseconds because DATETIME(3) keeps
	// millisecond precision; a whole-second interval would quantize the
	// ceiling.
	return s.conn.rowsAffected(s.conn.q.SlideUserSessionElevation(ctx, gendb.SlideUserSessionElevationParams{
		WindowDeadline: sqltime.MySQLNullTimeOf(p.WindowDeadline),
		MaxTotalMicros: store.ElevationMaxTotal.Microseconds(),
		ID:             p.SessionID,
		UserID:         owner,
		Now:            sqltime.MySQLNullTimeOf(now),
	}))
}

func (s *sessionStore) DropElevation(ctx context.Context, p store.DropSessionElevationParams) (int64, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		return 0, store.ErrInvalidArgument
	}
	return store.RunCredentialMutation(ctx, s.conn.withTransaction, func(ctx context.Context, conn *mysqlConn) (*store.CredentialEvent, error) {
		n, err := conn.rowsAffected(conn.q.DropUserSessionElevation(ctx, gendb.DropUserSessionElevationParams{
			ID:     p.SessionID,
			UserID: owner,
		}))
		if err != nil || n == 0 {
			return nil, err
		}
		return store.UserInfoEvent(owner), nil
	}, emitCredentialEvent)
}
