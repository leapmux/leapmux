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

type userStore struct {
	conn *mysqlConn
}

var _ store.UserStore = (*userStore)(nil)

func (c *mysqlConn) fromDBUser(u gendb.User) (store.User, error) {
	passwordHash, err := c.ks.OpenString(u.PasswordHash, sqlutil.UserPasswordHashAAD(u.ID))
	if err != nil {
		return store.User{}, err
	}
	prefs, err := c.ks.OpenStringOrDefault(u.Prefs, sqlutil.UserPrefsAAD(u.ID), "{}")
	if err != nil {
		return store.User{}, err
	}
	pendingEmailToken, err := c.ks.OpenStringOrDefault(u.PendingEmailToken, sqlutil.UserPendingEmailTokenAAD(u.ID), "")
	if err != nil {
		return store.User{}, err
	}
	return store.User{
		ID:                         u.ID,
		Username:                   u.Username,
		PasswordHash:               passwordHash,
		DisplayName:                u.DisplayName,
		Email:                      u.Email,
		EmailVerified:              u.EmailVerified,
		PendingEmail:               u.PendingEmail,
		PendingEmailToken:          pendingEmailToken,
		PendingEmailExpiresAt:      u.PendingEmailExpiresAt.Ptr(),
		PendingEmailUnblockedAt:    u.PendingEmailUnblockedAt.Ptr(),
		PendingEmailAttempts:       int64(u.PendingEmailAttempts),
		PendingRecoveryToken:       u.PendingRecoveryToken,
		PendingRecoveryExpiresAt:   u.PendingRecoveryExpiresAt.Ptr(),
		PendingRecoveryUnblockedAt: u.PendingRecoveryUnblockedAt.Ptr(),
		PendingRecoveryAttempts:    int64(u.PendingRecoveryAttempts),
		FirstCredentialExempt:      u.FirstCredentialExempt,
		IsAdmin:                    u.IsAdmin,
		Prefs:                      prefs,
		CreatedAt:                  u.CreatedAt.Time,
		UpdatedAt:                  u.UpdatedAt.Time,
		AuthGeneration:             u.AuthGeneration,
		DeletedAt:                  u.DeletedAt.Ptr(),
	}, nil
}

func (s *userStore) Create(ctx context.Context, p store.CreateUserParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	passwordHash, err := s.conn.ks.SealString(p.PasswordHash, sqlutil.UserPasswordHashAAD(p.ID))
	if err != nil {
		return err
	}
	return s.conn.queryError(s.conn.q.CreateUser(ctx, gendb.CreateUserParams{
		ID:                    p.ID,
		Username:              store.NormalizeUsername(p.Username),
		PasswordHash:          passwordHash,
		DisplayName:           p.DisplayName,
		DisplayNameFolded:     store.FoldSearchText(p.DisplayName),
		Email:                 store.NormalizeEmail(p.Email),
		EmailVerified:         p.EmailVerified,
		FirstCredentialExempt: p.FirstCredentialExempt,
		IsAdmin:               p.IsAdmin,
	}))
}

func (s *userStore) GetByID(ctx context.Context, id string) (*store.User, error) {
	u, err := s.conn.q.GetUserByID(ctx, id)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBUser(u)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *userStore) GetAuthIdentity(ctx context.Context, id string) (*store.UserAuthIdentity, error) {
	u, err := s.conn.q.GetUserAuthIdentity(ctx, id)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return &store.UserAuthIdentity{
		ID:             u.ID,
		Username:       u.Username,
		Email:          u.Email,
		EmailVerified:  u.EmailVerified,
		IsAdmin:        u.IsAdmin,
		AuthGeneration: u.AuthGeneration,
		DeletedAt:      u.DeletedAt.Ptr(),
	}, nil
}

func (s *userStore) GetByIDIncludeDeleted(ctx context.Context, id string) (*store.User, error) {
	u, err := s.conn.q.GetUserByIDIncludeDeleted(ctx, id)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBUser(u)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *userStore) GetByUsername(ctx context.Context, username string) (*store.User, error) {
	u, err := s.conn.q.GetUserByUsername(ctx, store.NormalizeUsername(username))
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBUser(u)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *userStore) GetByEmail(ctx context.Context, email string) (*store.User, error) {
	u, err := s.conn.q.GetUserByEmail(ctx, store.NormalizeEmail(email))
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBUser(u)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *userStore) GetFirstAdmin(ctx context.Context) (*store.User, error) {
	u, err := s.conn.q.GetFirstAdmin(ctx)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBUser(u)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *userStore) ExistsByUsername(ctx context.Context, username string) (bool, error) {
	exists, err := s.conn.q.ExistsByUsername(ctx, store.NormalizeUsername(username))
	if err != nil {
		return false, s.conn.queryError(err)
	}
	return exists, nil
}

func (s *userStore) ExistsByEmail(ctx context.Context, email, excludeUserID string) (bool, error) {
	exists, err := s.conn.q.ExistsByEmail(ctx, gendb.ExistsByEmailParams{
		Email:         store.NormalizeEmail(email),
		ExcludeUserID: excludeUserID,
	})
	if err != nil {
		return false, s.conn.queryError(err)
	}
	return exists, nil
}

// ConsumeVerificationAttempt keeps MySQL's UPDATE and follow-up SELECT in one
// transaction so the row lock protects the exact post-increment state returned
// to this caller. PostgreSQL and SQLite use UPDATE ... RETURNING instead.
func (s *userStore) ConsumeVerificationAttempt(ctx context.Context, id string, now time.Time, maxAttempts int64) (*store.User, error) {
	var out *store.User
	err := s.conn.withTransaction(ctx, func(conn *mysqlConn) error {
		// Reset first: withTransaction repeats the whole callback after a
		// retryable conflict, and every path below the read can leave before
		// the assignment. A stale row from a rolled-back attempt must not
		// reach the caller. See the contract on store.Store.
		out = nil
		res, err := conn.q.ConsumeVerificationAttempt(ctx, gendb.ConsumeVerificationAttemptParams{
			ID:          id,
			Now:         sqltime.MySQLNullTimeOf(now),
			MaxAttempts: int32(maxAttempts),
		})
		if err != nil {
			return conn.queryError(err)
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return conn.queryError(err)
		}
		if rows == 0 {
			return store.ErrNotFound
		}
		u, err := conn.q.GetUserByID(ctx, id)
		if err != nil {
			return conn.queryError(err)
		}
		converted, err := conn.fromDBUser(u)
		if err != nil {
			return err
		}
		out = &converted
		return nil
	})
	return out, err
}

func (s *userStore) GetPrefs(ctx context.Context, id string) (string, error) {
	prefs, err := s.conn.q.GetUserPrefs(ctx, id)
	if err != nil {
		return "", s.conn.queryError(err)
	}
	return s.conn.ks.OpenStringOrDefault(prefs, sqlutil.UserPrefsAAD(id), "{}")
}

// See store.ErrLockingReadOutsideTransaction for the rule and its reason.
func (s *userStore) GetPrefsForUpdate(ctx context.Context, id string) (string, error) {
	if !s.conn.inTx() {
		return "", store.ErrLockingReadOutsideTransaction
	}
	prefs, err := s.conn.q.GetUserPrefsForUpdate(ctx, id)
	if err != nil {
		return "", s.conn.queryError(err)
	}
	return s.conn.ks.OpenStringOrDefault(prefs, sqlutil.UserPrefsAAD(id), "{}")
}

func (s *userStore) HasAny(ctx context.Context) (bool, error) {
	ok, err := s.conn.q.HasAnyUser(ctx)
	if err != nil {
		return false, s.conn.queryError(err)
	}
	return ok, nil
}

func (s *userStore) Count(ctx context.Context) (int64, error) {
	n, err := s.conn.q.CountUsers(ctx)
	return n, s.conn.queryError(err)
}

func (c *mysqlConn) fromDBUserListRow(u gendb.ListAllUsersRow) (store.UserListItem, error) {
	passwordHash, err := c.ks.OpenString(u.PasswordHash, sqlutil.UserPasswordHashAAD(u.ID))
	if err != nil {
		return store.UserListItem{}, err
	}
	return store.UserListItem{
		ID:                    u.ID,
		Username:              u.Username,
		PasswordHash:          passwordHash,
		DisplayName:           u.DisplayName,
		Email:                 u.Email,
		EmailVerified:         u.EmailVerified,
		PendingEmail:          u.PendingEmail,
		FirstCredentialExempt: u.FirstCredentialExempt,
		IsAdmin:               u.IsAdmin,
		CreatedAt:             u.CreatedAt.Time,
		UpdatedAt:             u.UpdatedAt.Time,
		AuthGeneration:        u.AuthGeneration,
		DeletedAt:             u.DeletedAt.Ptr(),
	}, nil
}

func (s *userStore) ListAll(ctx context.Context, p store.ListAllUsersParams) (store.Page[store.UserListItem], error) {
	filter, hasPrefix, err := store.ParseIDPrefix(p.IDPrefix)
	if err != nil {
		return store.Page[store.UserListItem]{}, err
	}
	if !hasPrefix {
		return store.QueryPageErr(ctx, p.Limit,
			func() (gendb.ListAllUsersParams, error) { return listAllUsersParams(p.Cursor, p.Limit) },
			s.conn.q.ListAllUsers, s.conn.fromDBUserListRow, s.conn.queryError)
	}
	idGt, fetchLimit, empty, err := prepareIDPrefixPage(filter, p.Cursor, p.Limit)
	if err != nil || empty {
		return store.Page[store.UserListItem]{}, err
	}
	if filter.Exact {
		rows, err := s.conn.q.GetAllUsersByExactID(ctx, filter.Lower)
		if err != nil {
			return store.Page[store.UserListItem]{}, s.conn.queryError(err)
		}
		mapped, err := store.MapSliceErr(rows, func(r gendb.GetAllUsersByExactIDRow) (store.UserListItem, error) {
			return s.conn.fromDBUserListRow(gendb.ListAllUsersRow(r))
		})
		if err != nil {
			return store.Page[store.UserListItem]{}, err
		}
		return store.NewPage(mapped, p.Limit), nil
	}
	rows, err := s.conn.q.ListAllUsersByIDPrefix(ctx, gendb.ListAllUsersByIDPrefixParams{
		IDLo:  filter.Lower,
		IDHi:  filter.Upper,
		IDGt:  idGt,
		Limit: fetchLimit,
	})
	if err != nil {
		return store.Page[store.UserListItem]{}, s.conn.queryError(err)
	}
	mapped, err := store.MapSliceErr(rows, func(r gendb.ListAllUsersByIDPrefixRow) (store.UserListItem, error) {
		return s.conn.fromDBUserListRow(gendb.ListAllUsersRow(r))
	})
	if err != nil {
		return store.Page[store.UserListItem]{}, err
	}
	return store.NewPage(mapped, p.Limit), nil
}

func (s *userStore) Search(ctx context.Context, p store.SearchUsersParams) (store.Page[store.UserListItem], error) {
	return store.QueryPageErr(ctx, p.Limit,
		func() (gendb.SearchUsersParams, error) { return searchUsersParams(p.Query, p.Cursor, p.Limit) },
		s.conn.q.SearchUsers,
		func(r gendb.SearchUsersRow) (store.UserListItem, error) {
			return s.conn.fromDBUserListRow(gendb.ListAllUsersRow(r))
		},
		s.conn.queryError)
}

// loadUserInfoCacheFields reads the current cached-UserInfo projection for id.
// RunUserInfoMutation calls it before and after a mutation to derive whether a
// user_info event fires; a missing row reports exists=false.
func loadUserInfoCacheFields(ctx context.Context, conn *mysqlConn, id string) (store.UserInfoCacheFields, bool, error) {
	u, err := conn.q.GetLiveUserForUpdate(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return store.UserInfoCacheFields{}, false, nil
	}
	if err != nil {
		return store.UserInfoCacheFields{}, false, conn.queryError(err)
	}
	return store.UserInfoCacheFields{
		Username:      u.Username,
		Email:         u.Email,
		EmailVerified: u.EmailVerified,
		IsAdmin:       u.IsAdmin,
	}, true, nil
}

// runUserInfoMutation wires the shared RunUserInfoMutation to this dialect's
// projection read, locked clock reading, and user_info event insert, so the
// before/after cached-field projection derives the durable cache-invalidation
// rather than a hand-computed flag. Soft path only (nil fence):
// grants and non-gate changes stay on user_info. MySQL has no RETURNING, so it
// locks the row FOR UPDATE and reads the clock that the UPDATE stamps into
// updated_at before running update; a missing id is a no-op. update runs
// against the locked row and reports ok=false to force a no-op (e.g. a promote
// that matched no pending email).
func (s *userStore) runUserInfoMutation(ctx context.Context, id string, update func(ctx context.Context, conn *mysqlConn, updatedAt time.Time) (ok bool, err error)) error {
	return s.runCachedUserMutation(ctx, id, update, nil)
}

// runAuthGateMutation is the UpdateAdmin / UpdateEmailVerified sibling of
// runUserInfoMutation: a privilege reduction (is_admin / email_verified
// true→false) escalates to a generation-bearing user_tokens revocation that
// fences live streams and logs the user out; a grant stays on the soft
// user_info signal.
func (s *userStore) runAuthGateMutation(ctx context.Context, id string, update func(ctx context.Context, conn *mysqlConn, updatedAt time.Time) (ok bool, err error)) error {
	return s.runCachedUserMutation(ctx, id, update, fenceUserTokensLocked)
}

func (s *userStore) runCachedUserMutation(
	ctx context.Context,
	id string,
	update func(ctx context.Context, conn *mysqlConn, updatedAt time.Time) (ok bool, err error),
	fence func(context.Context, *mysqlConn, string) error,
) error {
	// Lock the user row before the before-read so a concurrent same-user mutation
	// cannot commit between the before and after cached-field projections and hide
	// a change (which would drop the durable user_info invalidation for that field).
	lockThenTx := func(ctx context.Context, fn func(*mysqlConn) error) error {
		return s.conn.withTransaction(ctx, func(conn *mysqlConn) error {
			if err := conn.q.LockUserRow(ctx, id); err != nil {
				return conn.queryError(err)
			}
			return fn(conn)
		})
	}
	return store.RunUserInfoMutation(ctx, lockThenTx,
		func(ctx context.Context, conn *mysqlConn) (store.UserInfoCacheFields, bool, error) {
			return loadUserInfoCacheFields(ctx, conn, id)
		},
		func(ctx context.Context, conn *mysqlConn) (string, bool, error) {
			row, err := conn.q.GetUserForUpdate(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				return "", false, nil
			}
			if err != nil {
				return "", false, conn.queryError(err)
			}
			ok, err := update(ctx, conn, row.NowAt.UTC())
			if err != nil || !ok {
				return "", false, err
			}
			return row.ID, true, nil
		},
		func(ctx context.Context, conn *mysqlConn, userID string) error {
			return emitCredentialEvent(ctx, conn, *store.UserInfoEvent(userID))
		},
		fence,
	)
}

// fenceUserTokensLocked bumps auth_generation and inserts a user_tokens event
// inside the already-open, row-locked transaction. Same effect as
// RevokeUserTokens's mutate body, done in-transaction so an auth-gate
// reduction and its fence share one commit. GetUserAuthGenerationForUpdate
// re-locks the row (re-entrant within the tx) to read the current generation.
func fenceUserTokensLocked(ctx context.Context, conn *mysqlConn, id string) error {
	event, err := bumpUserAuthGenerationLocked(ctx, conn, id)
	if err != nil {
		return err
	}
	if event == nil {
		return store.ErrNotFound
	}
	return emitCredentialEvent(ctx, conn, *event)
}

// bumpUserAuthGenerationLocked updates the generation and describes its event.
// The caller owns the transaction and publication. A missing user is a no-op.
func bumpUserAuthGenerationLocked(ctx context.Context, conn *mysqlConn, id string) (*store.CredentialEvent, error) {
	row, err := conn.q.GetUserAuthGenerationForUpdate(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, conn.queryError(err)
	}
	nextGeneration := row.AuthGeneration + 1
	changed, err := conn.rowsAffected(conn.q.SetUserAuthGeneration(ctx, gendb.SetUserAuthGenerationParams{
		ID: row.ID, AuthGeneration: nextGeneration, UpdatedAt: sqltime.NewMySQLTime(row.NowAt.UTC()),
	}))
	if err != nil {
		return nil, err
	}
	if changed != 1 {
		return nil, fmt.Errorf("bump user auth generation %q: updated %d rows after locking live row", row.ID, changed)
	}
	return &store.CredentialEvent{Kind: store.RevocationEventKindUserTokens, SubjectID: row.ID, UserID: row.ID, UserAuthGeneration: nextGeneration}, nil
}

// requireSingleRowUpdate maps a rowsAffected result into the (changed, err) pair
// a cached-field mutate closure returns: it propagates a store error and treats
// anything but exactly one matched row as corruption (the row was locked live
// moments earlier under the same tx), so a cached-field Update* can never
// silently skip its invalidation event. action/id build the error message. The
// n==0-is-a-no-op case (PromotePendingEmail) keeps its own body.
func requireSingleRowUpdate(n int64, err error, action, id string) (bool, error) {
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, fmt.Errorf("%s %q: updated %d rows after locking live row", action, id, n)
	}
	return true, nil
}

// UpdateProfile changes the username/display name; RunUserInfoMutation emits a
// user_info cache-invalidation event iff a cached field (the username) actually
// changed, so a display-name-only edit updates the row without an event and a
// missing id is a no-op with no event.
func (s *userStore) UpdateProfile(ctx context.Context, p store.UpdateUserProfileParams) error {
	if err := p.Validate(); err != nil {
		return err
	}
	return s.runUserInfoMutation(ctx, p.ID, func(ctx context.Context, conn *mysqlConn, updatedAt time.Time) (bool, error) {
		n, err := conn.rowsAffected(conn.q.UpdateUserProfile(ctx, gendb.UpdateUserProfileParams{
			Username:          store.NormalizeUsername(p.Username),
			DisplayName:       p.DisplayName,
			DisplayNameFolded: store.FoldSearchText(p.DisplayName),
			UpdatedAt:         sqltime.NewMySQLTime(updatedAt),
			ID:                p.ID,
		}))
		return requireSingleRowUpdate(n, err, "update user profile", p.ID)
	})
}

func (s *userStore) UpdatePassword(ctx context.Context, p store.UpdateUserPasswordParams) error {
	passwordHash, err := s.conn.ks.SealString(p.PasswordHash, sqlutil.UserPasswordHashAAD(p.ID))
	if err != nil {
		return err
	}
	return s.conn.queryError(s.conn.q.UpdateUserPassword(ctx, gendb.UpdateUserPasswordParams{
		PasswordHash: passwordHash,
		ID:           p.ID,
	}))
}

// UpdateEmail changes the email and its verified flag; runUserInfoMutation emits
// a user_info cache-invalidation event iff a cached field (email/email_verified)
// actually changed. Stays on the soft path even when email_verified drops
// true→false: this is also the self-service email-change path
// (RequestEmailChange → SetEmailAndClearCompeting), and fencing would log the
// user out for changing their own address. The pure un-verify
// (UpdateEmailVerified false) is the canonical gate flip and does fence. A
// missing id is a no-op with no event.
func (s *userStore) UpdateEmail(ctx context.Context, p store.UpdateUserEmailParams) error {
	return s.runUserInfoMutation(ctx, p.ID, func(ctx context.Context, conn *mysqlConn, updatedAt time.Time) (bool, error) {
		n, err := conn.rowsAffected(conn.q.UpdateUserEmail(ctx, gendb.UpdateUserEmailParams{
			Email:         store.NormalizeEmail(p.Email),
			EmailVerified: p.EmailVerified,
			UpdatedAt:     sqltime.NewMySQLTime(updatedAt),
			ID:            p.ID,
		}))
		return requireSingleRowUpdate(n, err, "update user email", p.ID)
	})
}

// UpdateEmailVerified flips the email_verified auth gate. A reduction
// (true→false) escalates to a generation-bearing user_tokens revocation that
// fences the user's live streams and logs them out; a grant (false→true) stays
// on the soft user_info cache signal. A missing id is a no-op with no event.
func (s *userStore) UpdateEmailVerified(ctx context.Context, p store.UpdateUserEmailVerifiedParams) error {
	return s.runAuthGateMutation(ctx, p.ID, func(ctx context.Context, conn *mysqlConn, updatedAt time.Time) (bool, error) {
		n, err := conn.rowsAffected(conn.q.UpdateUserEmailVerified(ctx, gendb.UpdateUserEmailVerifiedParams{
			EmailVerified: p.EmailVerified,
			UpdatedAt:     sqltime.NewMySQLTime(updatedAt),
			ID:            p.ID,
		}))
		return requireSingleRowUpdate(n, err, "update user email verified", p.ID)
	})
}

// UpdateAdmin flips the IsAdmin flag. A reduction (true→false) escalates to a
// generation-bearing user_tokens revocation that fences the user's live streams
// and logs them out; a grant (false→true) stays on the soft user_info cache
// signal. A missing id is a no-op with no event.
func (s *userStore) UpdateAdmin(ctx context.Context, p store.UpdateUserAdminParams) error {
	apply := func(target *userStore) error {
		return target.runAuthGateMutation(ctx, p.ID, func(ctx context.Context, conn *mysqlConn, updatedAt time.Time) (bool, error) {
			n, err := conn.rowsAffected(conn.q.UpdateUserAdmin(ctx, gendb.UpdateUserAdminParams{
				IsAdmin:   p.IsAdmin,
				UpdatedAt: sqltime.NewMySQLTime(updatedAt),
				ID:        p.ID,
			}))
			return requireSingleRowUpdate(n, err, "update user admin", p.ID)
		})
	}
	if p.IsAdmin {
		return apply(s)
	}
	return s.adminMembershipGuard().Remove(ctx, p.ID, func(_ context.Context, conn *mysqlConn) error {
		return apply(&userStore{conn: conn})
	})
}

func (s *userStore) UpdatePrefs(ctx context.Context, p store.UpdateUserPrefsParams) error {
	prefs, err := s.conn.ks.SealNonEmptyString(p.Prefs, sqlutil.UserPrefsAAD(p.ID))
	if err != nil {
		return err
	}
	return s.conn.queryError(s.conn.q.UpdateUserPrefs(ctx, gendb.UpdateUserPrefsParams{
		Prefs: prefs,
		ID:    p.ID,
	}))
}

func (s *userStore) SetPendingEmail(ctx context.Context, p store.SetPendingEmailParams) (bool, error) {
	if err := store.ValidatePendingUnblockedAt(p.PendingEmailUnblockedAt); err != nil {
		return false, err
	}
	token, err := s.conn.ks.SealNonEmptyString(p.PendingEmailToken, sqlutil.UserPendingEmailTokenAAD(p.ID))
	if err != nil {
		return false, err
	}
	n, err := s.conn.rowsAffected(s.conn.q.SetPendingEmail(ctx, gendb.SetPendingEmailParams{
		PendingEmail:            store.NormalizeEmail(p.PendingEmail),
		PendingEmailToken:       token,
		PendingEmailExpiresAt:   sqltime.NewMySQLNullTime(p.PendingEmailExpiresAt),
		PendingEmailUnblockedAt: sqltime.MySQLNullTimeOf(p.PendingEmailUnblockedAt),
		ID:                      p.ID,
		Now:                     sqltime.MySQLNullTimeOf(p.Now),
	}))
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ClearPendingEmailCode drops an undelivered code and keeps the pending
// address; see the query comment for why the address must survive.
func (s *userStore) ClearPendingEmailCode(ctx context.Context, p store.ClearPendingEmailCodeParams) error {
	return s.conn.queryError(s.conn.q.ClearPendingEmailCode(ctx, gendb.ClearPendingEmailCodeParams{
		UnblockedAt: sqltime.NewMySQLNullTime(store.UnblockedAtPtr(p.UnblockedAt)),
		Now:         sqltime.NewMySQLTime(time.Now().UTC()),
		ID:          p.ID,
	}))
}

// PromotePendingEmail moves pending_email into email (email_verified=1). A row
// with no pending email matches zero rows and is a no-op; otherwise
// runUserInfoMutation emits a user_info cache-invalidation event iff the
// promotion changed a cached field (email/email_verified, an auth gate). Like
// UpdateEmail, it stays on the soft path (runUserInfoMutation, nil fence): a
// promotion only grants email_verified (false→true), so it never reduces an
// auth gate and never fences.
func (s *userStore) PromotePendingEmail(ctx context.Context, id string) error {
	return s.runUserInfoMutation(ctx, id, func(ctx context.Context, conn *mysqlConn, updatedAt time.Time) (bool, error) {
		n, err := conn.rowsAffected(conn.q.PromotePendingEmail(ctx, gendb.PromotePendingEmailParams{
			UpdatedAt: sqltime.NewMySQLTime(updatedAt),
			ID:        id,
		}))
		if err != nil {
			return false, err
		}
		// A row with no pending email matches zero rows -- a no-op with no event
		// (unlike the Update* siblings, which treat n != 1 as an error).
		if n == 0 {
			return false, nil
		}
		return true, nil
	})
}

func (s *userStore) ClearPendingEmail(ctx context.Context, id string) error {
	return s.conn.queryError(s.conn.q.ClearPendingEmail(ctx, id))
}

func (s *userStore) ClearCompetingPendingEmails(ctx context.Context, p store.ClearCompetingPendingEmailsParams) error {
	return s.conn.queryError(s.conn.q.ClearCompetingPendingEmails(ctx, gendb.ClearCompetingPendingEmailsParams{
		PendingEmail: store.NormalizeEmail(p.PendingEmail),
		ID:           p.ExcludeID,
	}))
}

func (s *userStore) LockInitialSetup(ctx context.Context) error {
	if !s.conn.inTx() {
		return store.ErrLockingReadOutsideTransaction
	}
	_, err := s.conn.q.LockInitialSetup(ctx)
	return s.conn.queryError(err)
}

func (s *userStore) Delete(ctx context.Context, id string) error {
	return s.adminMembershipGuard().Remove(ctx, id, func(ctx context.Context, conn *mysqlConn) error {
		err := conn.q.DeleteUser(ctx, gendb.DeleteUserParams{
			Now: sqltime.MySQLNullTimeOf(time.Now().UTC()),
			ID:  id,
		})
		return conn.queryError(err)
	})
}

func (s *userStore) SetPendingRecovery(ctx context.Context, p store.SetPendingRecoveryParams) (bool, error) {
	if err := store.ValidatePendingUnblockedAt(p.PendingRecoveryUnblockedAt); err != nil {
		return false, err
	}
	n, err := s.conn.rowsAffected(s.conn.q.SetPendingRecovery(ctx, gendb.SetPendingRecoveryParams{
		PendingRecoveryToken:       p.PendingRecoveryToken,
		PendingRecoveryExpiresAt:   sqltime.MySQLNullTimeOf(p.PendingRecoveryExpiresAt),
		PendingRecoveryUnblockedAt: sqltime.MySQLNullTimeOf(p.PendingRecoveryUnblockedAt),
		Now:                        sqltime.MySQLNullTimeOf(p.Now),
		ID:                         p.ID,
	}))
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *userStore) ClearPendingRecovery(ctx context.Context, p store.ClearPendingRecoveryParams) error {
	return s.conn.queryError(s.conn.q.ClearPendingRecovery(ctx, gendb.ClearPendingRecoveryParams{
		UnblockedAt: sqltime.NewMySQLNullTime(store.UnblockedAtPtr(p.UnblockedAt)),
		ID:          p.ID,
	}))
}

// ConsumeRecoveryAttemptByToken keeps MySQL's UPDATE and follow-up SELECT
// in one transaction so the row lock protects the exact post-increment state
// returned to this caller. PostgreSQL and SQLite use UPDATE ... RETURNING
// instead.
func (s *userStore) ConsumeRecoveryAttemptByToken(ctx context.Context, tokenHash string, now time.Time, maxAttempts int64) (*store.User, error) {
	var out *store.User
	err := s.conn.withTransaction(ctx, func(conn *mysqlConn) error {
		// Reset first: a retried attempt that fails after an earlier attempt
		// filled this variable would otherwise report a row the backend
		// rolled back. See ConsumeVerificationAttempt.
		out = nil
		res, err := conn.q.ConsumeRecoveryAttemptByToken(ctx, gendb.ConsumeRecoveryAttemptByTokenParams{
			PendingRecoveryToken: tokenHash,
			Now:                  sqltime.MySQLNullTimeOf(now),
			MaxAttempts:          int32(maxAttempts),
		})
		if err != nil {
			return conn.queryError(err)
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return conn.queryError(err)
		}
		if rows == 0 {
			return store.ErrNotFound
		}
		u, err := conn.q.GetUserAfterRecoveryAttemptByToken(ctx, tokenHash)
		if err != nil {
			return conn.queryError(err)
		}
		converted, err := conn.fromDBUser(u)
		if err != nil {
			return err
		}
		out = &converted
		return nil
	})
	return out, err
}

func (s *userStore) GetByLiveRecoveryToken(ctx context.Context, tokenHash string, now time.Time) (*store.User, error) {
	u, err := s.conn.q.GetUserByLiveRecoveryToken(ctx, gendb.GetUserByLiveRecoveryTokenParams{
		Token: tokenHash,
		Now:   sqltime.MySQLNullTimeOf(now),
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBUser(u)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *userStore) CompleteRecovery(ctx context.Context, p store.CompleteRecoveryParams) (*store.RecoveryRevocation, error) {
	passwordHash, err := s.conn.ks.SealString(p.PasswordHash, sqlutil.UserPasswordHashAAD(p.ID))
	if err != nil {
		return nil, err
	}
	var out *store.RecoveryRevocation
	err = s.conn.withTransaction(ctx, func(conn *mysqlConn) error {
		// Reset first: a retried attempt that fails must not report the
		// revocation an earlier, rolled-back attempt computed. The caller
		// tears down live streams from this value.
		out = nil
		row, err := conn.q.GetUserAuthGenerationForUpdate(ctx, p.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return store.ErrNotFound
		}
		if err != nil {
			return conn.queryError(err)
		}
		nextGeneration := row.AuthGeneration + 1
		n, err := conn.rowsAffected(conn.q.CompleteRecovery(ctx, gendb.CompleteRecoveryParams{
			PasswordHash:          passwordHash,
			FirstCredentialExempt: p.FirstCredentialExempt,
			AuthGeneration:        nextGeneration,
			UpdatedAt:             sqltime.NewMySQLTime(row.NowAt.UTC()),
			ID:                    p.ID,
			PendingRecoveryToken:  p.PendingRecoveryToken,
		}))
		if err != nil {
			return err
		}
		if n == 0 {
			return store.ErrNotFound
		}
		if err := emitCredentialEvent(ctx, conn, store.CredentialEvent{
			Kind:               store.RevocationEventKindUserTokens,
			SubjectID:          p.ID,
			UserID:             p.ID,
			UserAuthGeneration: nextGeneration,
		}); err != nil {
			return err
		}
		out = &store.RecoveryRevocation{AuthGeneration: nextGeneration}
		return nil
	})
	return out, err
}

func (s *userStore) RevokeUserTokens(ctx context.Context, userID userid.UserID) (int64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		// An unminted caller specifies no user, so a bulk mutation must refuse
		// rather than address every blank-owner row -- or report success when
		// it changed nothing. See userid.OwnerFilter.
		return 0, store.ErrInvalidArgument
	}
	return store.RunCredentialMutation(ctx, s.conn.withTransaction, func(ctx context.Context, conn *mysqlConn) (*store.CredentialEvent, error) {
		return bumpUserAuthGenerationLocked(ctx, conn, owner)
	}, emitCredentialEvent)
}

// adminMembershipGuard requires ordered membership locking only for administrators.
func (s *userStore) adminMembershipGuard() store.AdminMembershipGuard[*mysqlConn] {
	return store.AdminMembershipGuard[*mysqlConn]{
		InTransaction: s.conn.withTransaction,
		RequireLock:   func(conn *mysqlConn) error { return store.RequireAdminMembershipLock(conn.adminMembershipLocked) },
		ReadTarget:    loadUserInfoCacheFields,
		HasOtherAdmin: func(ctx context.Context, conn *mysqlConn, userID string) (bool, error) {
			_, err := conn.q.LockOtherAdministrator(ctx, userID)
			err = conn.queryError(err)
			if errors.Is(err, store.ErrNotFound) {
				return false, nil
			}
			return err == nil, err
		},
	}
}

// LockForRemoval holds the current role stable through account cleanup.
func (s *userStore) LockForRemoval(ctx context.Context, id string) (bool, error) {
	if !s.conn.inTx() {
		return false, store.ErrLockingReadOutsideTransaction
	}
	return s.adminMembershipGuard().LockForRemoval(ctx, s.conn, id)
}
