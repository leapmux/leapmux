package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// This file holds the rules for the order of the changes of an account (see
// account_store.proto), once for all dialects. The Hub reads no content. It knows which
// change stands at which position, the revision of each object, and how far each Worker is.
//
// Each exported function that takes a transaction takes the lock of the user first, so
// the steps of two Workers of one user never mix.

const (
	// AccountStoreRetention is how long a change and a complete copy wait for a Worker. One
	// that no active machine can send to the others waits longer.
	AccountStoreRetention = contracts.MemoryLimitsRecoverDays * 24 * time.Hour
	// AccountCopyClaim is how long an unfinished copy keeps every other source away.
	AccountCopyClaim = 10 * time.Minute
	// MaxAccountStoreWaitingBytes is the most that the waiting changes of one user take.
	// Above it, the oldest ones go, and a Worker that lacks one gets a full copy later.
	MaxAccountStoreWaitingBytes = 64 << 20
	// MaxAccountStoreAnswerBytes is the most that one answer holds of the changes.
	MaxAccountStoreAnswerBytes = 8 << 20
	// MaxAccountCopyPages is the largest number of pages of one full copy.
	MaxAccountCopyPages = 128

	// maxAccountStoreAnswerChanges follows from the answer and the smallest envelope.
	maxAccountStoreAnswerChanges = MaxAccountStoreAnswerBytes / seal.MinChangeEnvelopeSize
	accountStoreCleanupBatch     = CleanupBatchLimit
)

var (
	// ErrAccountStoreCaller refuses a caller that is no active Worker of a user who exists.
	ErrAccountStoreCaller = errors.New("the caller is no active Worker of this account")
	// ErrLastAccountCopy refuses the removal of the only machine with the account store.
	ErrLastAccountCopy = errors.New("no other machine holds the workspace titles and the shared memory")
)

// AccountStoreHead is the end of the order of one user. The zero value is the position 0.
type AccountStoreHead struct {
	Position uint64
	Hash     seal.HistoryHash // Covers every change up to Position.
	// The last change that the Hub deleted.
	DroppedPosition uint64
	DroppedHash     seal.HistoryHash
}

// AccountStoreChange is one change that some Worker does not have yet.
type AccountStoreChange struct {
	Position    uint64
	ChangeID    string
	Hash        seal.HistoryHash // Only for a write.
	CommittedAt time.Time        // In whole milliseconds.
	Sealed      []byte
	// WrappedKey is the key for the Worker that asks. It is empty when the writer sealed
	// none for this Worker. Only for a read.
	WrappedKey []byte
}

// AccountObjectRevision is what the Hub knows of one object.
type AccountObjectRevision struct {
	ObjectID string
	Revision uint64
	Deleted  bool
}

// AccountStoreProgress is how far one Worker is.
type AccountStoreProgress struct {
	WorkerID string
	// ConfirmedPosition is the last position that the Hub recognized, also of a Worker that
	// needs a copy.
	ConfirmedPosition uint64
	// StatedPosition is the last position that the Worker stated, also an unknown one.
	StatedPosition uint64
	NeedsCopy      bool
	ContactAt      time.Time
}

// AccountStoreCopy is a full copy on its way to one Worker.
type AccountStoreCopy struct {
	ForWorkerID    string
	SourceWorkerID string
	CopyID         string
	Position       uint64
	Hash           seal.HistoryHash
	Pages          uint32
	Complete       bool
	StartedAt      time.Time
	WrappedKey     []byte
}

// AccountStoreChangeSize is the position and the size of one waiting change.
type AccountStoreChangeSize struct {
	Position uint64
	Size     int64
}

// WorkspaceState says who owns a workspace, and whether it is deleted.
type WorkspaceState struct {
	WorkspaceID string
	OwnerUserID string
	Deleted     bool
}

// AccountStoreCleanupParams are the limits of ListToClean.
type AccountStoreCleanupParams struct {
	ChangesBefore time.Time // A change that is older waits too long.
	CopiesBefore  time.Time // The same for a complete copy.
	ClaimsBefore  time.Time // The same for an unfinished copy.
	Limit         int64
}

// AccountStoreRows reads and writes the rows of the account store. It holds no rule: write
// through the functions of this file, which take the lock of the user.
type AccountStoreRows interface {
	// GetHead returns the zero value for a user without a change.
	GetHead(ctx context.Context, userID userid.UserID) (AccountStoreHead, error)
	PutHead(ctx context.Context, userID userid.UserID, head AccountStoreHead) error
	DeleteHead(ctx context.Context, userID userid.UserID) error

	// ListRevisions returns only the objects that exist.
	ListRevisions(ctx context.Context, userID userid.UserID, objectIDs []string) ([]AccountObjectRevision, error)
	// HasPresentObject reports whether an object exists that is not deleted.
	HasPresentObject(ctx context.Context, userID userid.UserID) (bool, error)
	PutRevision(ctx context.Context, userID userid.UserID, object AccountObjectRevision) error
	DeleteRevisions(ctx context.Context, userID userid.UserID) error

	CreateChange(ctx context.Context, userID userid.UserID, change AccountStoreChange) error
	CreateChangeKey(ctx context.Context, userID userid.UserID, position uint64, workerID string, wrappedKey []byte) error
	// GetChangeByID returns the position and the time of a waiting change, or ErrNotFound.
	GetChangeByID(ctx context.Context, userID userid.UserID, changeID string) (AccountStoreChange, error)
	// GetChangeHash returns the hash after a waiting change, or ErrNotFound.
	GetChangeHash(ctx context.Context, userID userid.UserID, position uint64) (seal.HistoryHash, error)
	// ListChangeSizes returns the changes after a position, in their order.
	ListChangeSizes(ctx context.Context, userID userid.UserID, after uint64, limit int64) ([]AccountStoreChangeSize, error)
	SumChangeSizes(ctx context.Context, userID userid.UserID) (int64, error)
	// ListChanges returns the changes from after+1 to last with the key for workerID.
	ListChanges(ctx context.Context, userID userid.UserID, workerID string, after, last uint64) ([]AccountStoreChange, error)
	// FirstChangeSince returns the lowest position with a commit at since or later, or 0.
	FirstChangeSince(ctx context.Context, userID userid.UserID, since time.Time) (uint64, error)
	// CountChangesWithoutKey counts the changes after a position that workerID cannot open.
	CountChangesWithoutKey(ctx context.Context, userID userid.UserID, workerID string, after uint64) (int64, error)
	// HasChangeOnlyFor reports whether a change after a position has a key for workerID and
	// none for otherID.
	HasChangeOnlyFor(ctx context.Context, userID userid.UserID, workerID, otherID string, after uint64) (bool, error)
	// DeleteChangesTo deletes the changes up to a position with their keys.
	DeleteChangesTo(ctx context.Context, userID userid.UserID, position uint64) error
	DeleteChangeKeysOfWorker(ctx context.Context, userID userid.UserID, workerID string) error

	ListProgress(ctx context.Context, userID userid.UserID) ([]AccountStoreProgress, error)
	PutProgress(ctx context.Context, userID userid.UserID, progress AccountStoreProgress) error
	DeleteProgress(ctx context.Context, workerID string) error

	// ListCopies returns each copy for a Worker of the user, also for a removed one.
	ListCopies(ctx context.Context, userID userid.UserID) ([]AccountStoreCopy, error)
	CreateCopy(ctx context.Context, claim AccountStoreCopy) error
	CompleteCopy(ctx context.Context, forWorkerID string) error
	// DeleteCopy deletes a copy with its pages.
	DeleteCopy(ctx context.Context, forWorkerID string) error
	PutCopyPage(ctx context.Context, forWorkerID string, page uint32, sealed []byte) error
	CountCopyPages(ctx context.Context, forWorkerID string) (int64, error)
	// GetCopyPage returns ErrNotFound for a page that did not arrive.
	GetCopyPage(ctx context.Context, forWorkerID string, page uint32) ([]byte, error)

	// ListDeletedWorkspacesWithTitle returns the deleted workspaces of the user whose title
	// is not deleted.
	ListDeletedWorkspacesWithTitle(ctx context.Context, userID userid.UserID) ([]string, error)
	// ListWorkspaceStates returns the workspaces that have a row, of any owner.
	ListWorkspaceStates(ctx context.Context, workspaceIDs []string) ([]WorkspaceState, error)

	// ListToClean returns users with a change or a copy that waits too long.
	ListToClean(ctx context.Context, p AccountStoreCleanupParams) ([]userid.UserID, error)
}

// AccountStoreCaller is the Worker that makes a call, and the time of the Hub.
type AccountStoreCaller struct {
	UserID   userid.UserID
	WorkerID string
	Now      time.Time
}

// accountStore is the state of one user inside a transaction that holds the lock.
type accountStore struct {
	ctx    context.Context
	rows   AccountStoreRows
	userID userid.UserID
	now    time.Time

	head     AccountStoreHead
	workers  []Worker // The active ones, by ID.
	progress map[string]AccountStoreProgress
	copies   map[string]AccountStoreCopy // By the Worker that waits for it.
}

func openAccountStore(ctx context.Context, tx Store, userID userid.UserID, now time.Time) (*accountStore, error) {
	if _, err := tx.UserSync().EnsureAndLockRev(ctx, userID); err != nil {
		return nil, fmt.Errorf("lock the account store: %w", err)
	}
	s := &accountStore{ctx: ctx, rows: tx.AccountStore(), userID: userID, now: now.UTC().Truncate(time.Millisecond)}
	var err error
	if s.head, err = s.rows.GetHead(ctx, userID); err != nil {
		return nil, fmt.Errorf("read the head of the account store: %w", err)
	}
	for cursor := ""; ; {
		page, err := tx.Workers().ListByUserID(ctx, ListWorkersByUserIDParams{RegisteredBy: userID, Cursor: cursor, Limit: SearchPageSize})
		if err != nil {
			return nil, fmt.Errorf("list the Workers of the account: %w", err)
		}
		s.workers = append(s.workers, page.Rows...)
		if !page.HasMore() {
			break
		}
		cursor = page.NextCursor
	}
	slices.SortFunc(s.workers, func(a, b Worker) int { return cmp.Compare(a.ID, b.ID) })
	progress, err := s.rows.ListProgress(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list the positions of the Workers: %w", err)
	}
	s.progress = make(map[string]AccountStoreProgress, len(progress))
	for _, p := range progress {
		s.progress[p.WorkerID] = p
	}
	copies, err := s.rows.ListCopies(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list the copies of the account store: %w", err)
	}
	s.copies = make(map[string]AccountStoreCopy, len(copies))
	for _, c := range copies {
		s.copies[c.ForWorkerID] = c
	}
	return s, nil
}

// openAccountStoreFor also checks that the caller may use the store. The deletion of a user
// takes only the lock of the users row, so this function takes that lock also. Every
// removal of a Worker takes the two locks in the same order.
func openAccountStoreFor(ctx context.Context, tx Store, caller AccountStoreCaller) (*accountStore, error) {
	s, err := openAccountStore(ctx, tx, caller.UserID, caller.Now)
	if err != nil {
		return nil, err
	}
	if err := tx.RunInUserAuthTransaction(ctx, caller.UserID, func(Store) error { return nil }); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrAccountStoreCaller
		}
		return nil, fmt.Errorf("lock the owner of the account store: %w", err)
	}
	if !s.isActive(caller.WorkerID) {
		return nil, ErrAccountStoreCaller
	}
	return s, nil
}

func (s *accountStore) isActive(workerID string) bool {
	return slices.ContainsFunc(s.workers, func(w Worker) bool { return w.ID == workerID })
}

// others returns the active Workers of the user without workerID.
func (s *accountStore) others(workerID string) []string {
	var ids []string
	for _, w := range s.workers {
		if w.ID != workerID {
			ids = append(ids, w.ID)
		}
	}
	return ids
}

// known reports whether a history with this position and this hash is a part of the order.
func (s *accountStore) known(position uint64, hash seal.HistoryHash) (bool, error) {
	switch {
	case position == s.head.DroppedPosition:
		return hash == s.head.DroppedHash, nil
	case position == s.head.Position:
		return hash == s.head.Hash, nil
	case position < s.head.DroppedPosition || position > s.head.Position:
		return false, nil
	}
	stored, err := s.rows.GetChangeHash(s.ctx, s.userID, position)
	if err != nil {
		return false, fmt.Errorf("read the history of the account store: %w", err)
	}
	return hash == stored, nil
}

func (s *accountStore) knownPosition(p *leapmuxv1.AccountStorePosition) (bool, error) {
	hash, err := seal.ParseHistoryHash(p.GetHistoryHash())
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	return s.known(p.GetPosition(), hash)
}

// usableCopy returns the copy for a Worker while it can continue the order: when it is
// complete, or when its source still works on it. Otherwise it returns nil.
func (s *accountStore) usableCopy(workerID string) (*AccountStoreCopy, error) {
	c, ok := s.copies[workerID]
	if !ok || (!c.Complete && s.now.Sub(c.StartedAt) > AccountCopyClaim) {
		return nil, nil
	}
	known, err := s.known(c.Position, c.Hash)
	if err != nil || !known {
		return nil, err
	}
	return &c, nil
}

// reads returns the position after which a Worker still needs the changes. ok is false for
// a Worker that needs a full copy first and gets none now.
func (s *accountStore) reads(workerID string) (after uint64, ok bool, err error) {
	c, err := s.usableCopy(workerID)
	if err != nil {
		return 0, false, err
	}
	if c != nil {
		return c.Position, true, nil
	}
	p := s.progress[workerID]
	return p.ConfirmedPosition, !p.NeedsCopy && p.ConfirmedPosition >= s.head.DroppedPosition, nil
}

// hasEverything reports whether a Worker has the whole store, or the Hub still holds what it
// misses. A change without a key for this Worker counts as missing: the writer withheld the
// key, or it did not know the Worker yet.
func (s *accountStore) hasEverything(workerID string) (bool, error) {
	after, ok, err := s.reads(workerID)
	if err != nil || !ok {
		return false, err
	}
	if s.progress[workerID].NeedsCopy && !s.copies[workerID].Complete {
		return false, nil
	}
	if after == s.head.Position {
		return true, nil
	}
	missing, err := s.rows.CountChangesWithoutKey(s.ctx, s.userID, workerID, after)
	if err != nil {
		return false, fmt.Errorf("count the changes without a key: %w", err)
	}
	return missing == 0, nil
}

// completeWorkers returns the active Workers that have everything.
func (s *accountStore) completeWorkers() (map[string]bool, error) {
	complete := make(map[string]bool, len(s.workers))
	for _, w := range s.workers {
		has, err := s.hasEverything(w.ID)
		if err != nil {
			return nil, err
		}
		complete[w.ID] = has
	}
	return complete, nil
}

// isOnlyCopy reports whether the removal of a Worker can lose something, for a store with
// at least one object that is not deleted. It loses nothing when one other Worker has
// everything, or everything that this one has.
//
// One case stays without a question. A new order can start without a change that this Worker has
// (see mayRebuild), and this Worker sends the change again when it joins the order. Until then, the
// Hub does not know of the change any more, so a removal in between loses it.
func (s *accountStore) isOnlyCopy(workerID string, complete map[string]bool) (bool, error) {
	for _, other := range s.others(workerID) {
		if complete[other] {
			return false, nil
		}
		replaces, err := s.replaces(other, workerID)
		if err != nil || replaces {
			return false, err
		}
	}
	return true, nil
}

// replaces reports whether another Worker has or can open everything of a Worker: what stands
// in its database, the copy that waits for it, and each change that it can open.
//
// Nobody knows what stands in the database of a Worker with an unknown history. Such a Worker
// counts by the position that it states, so a new machine that waits for its first copy has
// nothing. A known history needs a known one: after the Hub returned from a backup, a machine
// with a higher position can lack the present changes.
func (s *accountStore) replaces(other, workerID string) (bool, error) {
	has, err := s.has(other)
	if err != nil {
		return false, err
	}
	c, err := s.usableCopy(workerID)
	if err != nil || (c != nil && c.Complete && c.Position > has) {
		return false, err
	}
	switch p := s.progress[workerID]; {
	case !p.NeedsCopy && p.ConfirmedPosition > has:
		return false, nil
	case p.NeedsCopy && p.StatedPosition > s.progress[other].StatedPosition:
		return false, nil
	}
	opensMore, err := s.opensMore(workerID, other, has)
	return !opensMore, err
}

// has returns the last position up to which an active Worker has everything: it confirmed the
// position, or a complete copy waits for it.
func (s *accountStore) has(workerID string) (uint64, error) {
	var position uint64
	if p := s.progress[workerID]; !p.NeedsCopy {
		position = p.ConfirmedPosition
	}
	c, err := s.usableCopy(workerID)
	if err != nil {
		return 0, err
	}
	if c != nil && c.Complete {
		position = max(position, c.Position)
	}
	return position, nil
}

// had returns the last position that a Worker confirmed, while it states no lower one. Its database
// still has everything up to there, also when the Hub does not know its history any more. A Worker
// whose database returned from a backup states a lower position.
func (s *accountStore) had(workerID string) uint64 {
	if p := s.progress[workerID]; p.StatedPosition >= p.ConfirmedPosition {
		return p.ConfirmedPosition
	}
	return 0
}

// opensMore reports whether a Worker has a key for a change after a position that another
// Worker cannot open.
func (s *accountStore) opensMore(workerID, other string, after uint64) (bool, error) {
	more, err := s.rows.HasChangeOnlyFor(s.ctx, s.userID, workerID, other, after)
	if err != nil {
		return false, fmt.Errorf("compare the keys of two Workers: %w", err)
	}
	return more, nil
}

// covered returns the last position whose changes some active machine has and can send to the
// others. Only a Worker that can open each later change reaches the head, and only from there it
// sends a copy. So another one does not count: the order can start again without its changes.
// After the removal of a writer, only the Hub can have a change above the returned position.
// Without an active machine, nobody has a key for any change, so all of them count as covered.
func (s *accountStore) covered() (uint64, error) {
	if len(s.workers) == 0 {
		return s.head.Position, nil
	}
	complete, err := s.completeWorkers()
	if err != nil {
		return 0, err
	}
	var position uint64
	for _, w := range s.workers {
		if !complete[w.ID] {
			continue
		}
		has, err := s.has(w.ID)
		if err != nil {
			return 0, err
		}
		position = max(position, has)
	}
	return position, nil
}

// expiredCopies returns the Workers whose copy goes at the cleanup: an unfinished one after
// AccountCopyClaim, and a complete one after AccountStoreRetention. A complete copy stays
// while no active machine that has everything confirmed its position, because then nobody can
// send another one (see covered). A copy below the last deleted change is of no use, so it goes.
func (s *accountStore) expiredCopies() ([]string, error) {
	complete, err := s.completeWorkers()
	if err != nil {
		return nil, err
	}
	var confirmed uint64
	for _, w := range s.workers {
		if p := s.progress[w.ID]; complete[w.ID] && !p.NeedsCopy {
			confirmed = max(confirmed, p.ConfirmedPosition)
		}
	}
	var expired []string
	for forWorkerID, c := range s.copies {
		age := s.now.Sub(c.StartedAt)
		replaceable := c.Position <= confirmed || c.Position < s.head.DroppedPosition
		if (!c.Complete && age > AccountCopyClaim) || (age > AccountStoreRetention && replaceable) {
			expired = append(expired, forWorkerID)
		}
	}
	return expired, nil
}

// drop deletes the changes that nobody needs any more, and the ones that wait too long or
// take too much space. It deletes only the oldest ones, so no gap can come. Only the limit
// of the space deletes a change above the covered ones. Otherwise nobody would ever read
// it: a machine that comes back later, and one that must start the order again, need it.
func (s *accountStore) drop() (bool, error) {
	from := s.head.DroppedPosition
	for s.head.DroppedPosition < s.head.Position {
		// Each change up to the lowest position goes. A Worker that needs a full copy
		// first holds nothing back, because the copy of another one has these changes.
		upTo, err := s.covered()
		if err != nil {
			return false, err
		}
		covered := upTo
		for _, w := range s.workers {
			after, ok, err := s.reads(w.ID)
			if err != nil {
				return false, err
			}
			if ok {
				upTo = min(upTo, after)
			}
		}
		old, err := s.lastExpired()
		if err != nil {
			return false, err
		}
		tooMuch, err := s.lastAboveTheSpace()
		if err != nil {
			return false, err
		}
		upTo = max(upTo, min(old, covered), tooMuch)
		if upTo <= s.head.DroppedPosition {
			break
		}
		hash := s.head.Hash
		if upTo < s.head.Position {
			if hash, err = s.rows.GetChangeHash(s.ctx, s.userID, upTo); err != nil {
				return false, fmt.Errorf("read the last deleted change: %w", err)
			}
		}
		if err := s.rows.DeleteChangesTo(s.ctx, s.userID, upTo); err != nil {
			return false, fmt.Errorf("delete the oldest changes: %w", err)
		}
		// A Worker whose position lies below the new one holds nothing back any more, so
		// the next round can delete more.
		s.head.DroppedPosition, s.head.DroppedHash = upTo, hash
	}
	if s.head.DroppedPosition == from {
		return false, nil
	}
	if err := s.rows.PutHead(s.ctx, s.userID, s.head); err != nil {
		return false, fmt.Errorf("store the last deleted change: %w", err)
	}
	return true, nil
}

// lastExpired returns the last change that waits too long.
func (s *accountStore) lastExpired() (uint64, error) {
	first, err := s.rows.FirstChangeSince(s.ctx, s.userID, s.now.Add(-AccountStoreRetention))
	if err != nil {
		return 0, fmt.Errorf("find the first change that is young enough: %w", err)
	}
	if first == 0 {
		return s.head.Position, nil
	}
	return first - 1, nil
}

// lastAboveTheSpace returns the last change that goes because the waiting changes take too
// much space, or 0.
func (s *accountStore) lastAboveTheSpace() (uint64, error) {
	size, err := s.rows.SumChangeSizes(s.ctx, s.userID)
	if err != nil {
		return 0, fmt.Errorf("measure the waiting changes: %w", err)
	}
	last := uint64(0)
	for after := s.head.DroppedPosition; size > MaxAccountStoreWaitingBytes; {
		sizes, err := s.rows.ListChangeSizes(s.ctx, s.userID, after, SearchPageSize)
		if err != nil {
			return 0, fmt.Errorf("list the waiting changes: %w", err)
		}
		if len(sizes) == 0 {
			break
		}
		for _, change := range sizes {
			if size <= MaxAccountStoreWaitingBytes {
				break
			}
			size -= change.Size
			after = change.Position
			last = after
		}
	}
	return last, nil
}

// changesAfter returns the next changes for a Worker, at most
// MaxAccountStoreAnswerBytes, and whether more follow.
func (s *accountStore) changesAfter(workerID string, after uint64) (changes []*leapmuxv1.SealedAccountChange, more bool, err error) {
	sizes, err := s.rows.ListChangeSizes(s.ctx, s.userID, after, maxAccountStoreAnswerChanges)
	if err != nil {
		return nil, false, fmt.Errorf("list the next changes: %w", err)
	}
	last, total := after, int64(0)
	for _, change := range sizes {
		if total += change.Size; total > MaxAccountStoreAnswerBytes {
			break
		}
		last = change.Position
	}
	if last == after {
		return nil, false, nil
	}
	rows, err := s.rows.ListChanges(s.ctx, s.userID, workerID, after, last)
	if err != nil {
		return nil, false, fmt.Errorf("read the next changes: %w", err)
	}
	changes = MapSlice(rows, func(c AccountStoreChange) *leapmuxv1.SealedAccountChange {
		return &leapmuxv1.SealedAccountChange{
			Position: c.Position, ChangeId: c.ChangeID, CommittedAt: timestamppb.New(c.CommittedAt), WrappedKey: c.WrappedKey, Sealed: c.Sealed,
		}
	})
	return changes, last < s.head.Position, nil
}

func (s *accountStore) putProgress(p AccountStoreProgress) error {
	p.ContactAt = s.now
	if err := s.rows.PutProgress(s.ctx, s.userID, p); err != nil {
		return fmt.Errorf("store the position of the Worker: %w", err)
	}
	s.progress[p.WorkerID] = p
	return nil
}

func (s *accountStore) deleteCopy(forWorkerID string) error {
	if _, ok := s.copies[forWorkerID]; !ok {
		return nil
	}
	if err := s.rows.DeleteCopy(s.ctx, forWorkerID); err != nil {
		return fmt.Errorf("delete the copy for the Worker: %w", err)
	}
	delete(s.copies, forWorkerID)
	return nil
}

// deleteUnfinishedCopies deletes the copies that a Worker began for others.
func (s *accountStore) deleteUnfinishedCopies(sourceWorkerID string) error {
	for forWorkerID, c := range s.copies {
		if c.SourceWorkerID == sourceWorkerID && !c.Complete {
			if err := s.deleteCopy(forWorkerID); err != nil {
				return err
			}
		}
	}
	return nil
}

// lacksKeys reports whether a Worker must wait for another active one, because that one can open a
// change that this Worker neither has nor can open. A change that the other one already holds does
// not count: it sends the change again when it joins a new order (see mayRebuild).
func (s *accountStore) lacksKeys(workerID string) (bool, error) {
	had := s.had(workerID)
	for _, other := range s.others(workerID) {
		has, err := s.has(other)
		if err != nil {
			return false, err
		}
		more, err := s.opensMore(other, workerID, max(has, had, s.had(other)))
		if err != nil || more {
			return more, err
		}
	}
	return false, nil
}

// mayRebuild reports whether the order can start again from this Worker, by the position that it
// stated last. Either it has more than the Hub, which returned from a backup. Or nobody can send
// it a copy: every other Worker also needs one, and this one comes first. A Worker that never asked
// has nothing, so it counts only while it can open more than this one. An old registration that
// nobody uses then holds nobody back.
//
// A rebuild deletes every change and every copy that waits at the Hub. So the Worker must not
// take away what only another one can still get from there: that one comes first, or it reads
// its changes first (see lacksKeys). A change that another one already holds does not hold this
// Worker back, because its holder sends the change again after it got a copy of the new order. It
// gets no copy from a Worker that cannot confirm its keys. The Hub does not know whether a Worker
// can, so Store.rebuild of the Worker checks that.
//
// Between the Workers that wait for no other one because of a key, the higher position counts, and
// then the smaller ID. A Worker that must wait itself holds nobody back. So the Workers wait for
// each other in a ring only when the keys alone form one, such as when two writers withheld a key
// from different machines. Then nobody rebuilds, and the user decides with the removal of a
// machine, which asks first.
func (s *accountStore) mayRebuild(workerID string) (bool, error) {
	position, had := s.progress[workerID].StatedPosition, s.had(workerID)
	aboveHead := position > s.head.Position
	for _, other := range s.others(workerID) {
		c, err := s.usableCopy(other)
		if err != nil || (c != nil && (!aboveHead || (c.Complete && c.Position > had))) {
			return false, err
		}
	}
	waits, err := s.lacksKeys(workerID)
	if err != nil || waits {
		return false, err
	}
	if aboveHead {
		return true, nil
	}
	for _, other := range s.others(workerID) {
		p, asked := s.progress[other]
		if !asked {
			continue
		}
		if !p.NeedsCopy {
			return false, nil
		}
		if p.StatedPosition < position || (p.StatedPosition == position && other > workerID) {
			continue
		}
		if otherWaits, err := s.lacksKeys(other); err != nil || !otherWaits {
			return false, err
		}
	}
	return true, nil
}

// SyncAccountStore confirms what a Worker holds, and returns the next step. nudge lists the
// Workers that must ask the Hub again after the commit.
func SyncAccountStore(ctx context.Context, tx Store, caller AccountStoreCaller, req *leapmuxv1.SyncAccountStoreRequest) (resp *leapmuxv1.SyncAccountStoreResponse, nudge []string, err error) {
	s, err := openAccountStoreFor(ctx, tx, caller)
	if err != nil {
		return nil, nil, err
	}
	resp = &leapmuxv1.SyncAccountStoreResponse{HubTime: timestamppb.New(s.now)}
	held, needsCopy := req.GetHeld(), req.GetNeedsCopy()
	if req.GetProposed() != nil {
		if resp.ProposalAccepted, err = s.knownPosition(req.GetProposed()); err != nil {
			return nil, nil, err
		}
		if resp.ProposalAccepted {
			held, needsCopy = req.GetProposed(), false
		}
	}
	if _, err := s.drop(); err != nil {
		return nil, nil, err
	}
	if c, ok := s.copies[caller.WorkerID]; ok && req.GetRefusedCopyId() != "" && c.CopyID == req.GetRefusedCopyId() {
		if err := s.deleteCopy(caller.WorkerID); err != nil {
			return nil, nil, err
		}
		// Another source, or the same one, must make a new copy.
		nudge = s.others(caller.WorkerID)
	}
	progress := s.progress[caller.WorkerID]
	progress.WorkerID, progress.StatedPosition = caller.WorkerID, held.GetPosition()
	known, err := s.knownPosition(held)
	if err != nil {
		return nil, nil, err
	}
	if known {
		progress.ConfirmedPosition = held.GetPosition()
	}
	if known && !needsCopy {
		progress.NeedsCopy = false
		if err := s.putProgress(progress); err != nil {
			return nil, nil, err
		}
		if err := s.deleteCopy(caller.WorkerID); err != nil {
			return nil, nil, err
		}
		if _, err := s.drop(); err != nil {
			return nil, nil, err
		}
		changes, more, err := s.changesAfter(caller.WorkerID, held.GetPosition())
		if err != nil {
			return nil, nil, err
		}
		answer := &leapmuxv1.AccountChanges{Changes: changes, HasMore: more}
		if !more {
			if answer.DeletedWorkspaceIds, err = s.deletedWorkspaces(req.GetUntitledWorkspaceIds()); err != nil {
				return nil, nil, err
			}
		}
		resp.Step = &leapmuxv1.SyncAccountStoreResponse_Changes{Changes: answer}
	} else {
		if !progress.NeedsCopy {
			nudge = s.others(caller.WorkerID)
		}
		progress.NeedsCopy = true
		if err := s.putProgress(progress); err != nil {
			return nil, nil, err
		}
		// This Worker has no known position to finish a copy for another one.
		if err := s.deleteUnfinishedCopies(caller.WorkerID); err != nil {
			return nil, nil, err
		}
		if err := s.nextStepWithoutHistory(caller.WorkerID, req.GetLeftAfter(), resp); err != nil {
			return nil, nil, err
		}
	}
	if resp.Workers, err = s.workerList(caller.WorkerID); err != nil {
		return nil, nil, err
	}
	return resp, nudge, nil
}

// nextStepWithoutHistory sets the step for a Worker that cannot continue from its position.
func (s *accountStore) nextStepWithoutHistory(workerID string, leftAfter uint64, resp *leapmuxv1.SyncAccountStoreResponse) error {
	c, err := s.usableCopy(workerID)
	if err != nil {
		return err
	}
	if c != nil && c.Complete {
		resp.Step = &leapmuxv1.SyncAccountStoreResponse_Copy{Copy: &leapmuxv1.AccountCopyOffer{
			CopyId: c.CopyID, Pages: c.Pages, WrappedKey: c.WrappedKey,
			Held: &leapmuxv1.AccountStorePosition{Position: c.Position, HistoryHash: c.Hash[:]},
		}}
		return nil
	}
	rebuild, err := s.mayRebuild(workerID)
	if err != nil {
		return err
	}
	if !rebuild {
		resp.Step = &leapmuxv1.SyncAccountStoreResponse_WaitForCopy{WaitForCopy: &emptypb.Empty{}}
		return nil
	}
	// The Worker has every change up to had already, and a full copy brought some of them without a key.
	left, more, err := s.changesAfter(workerID, max(leftAfter, s.head.DroppedPosition, s.had(workerID)))
	if err != nil {
		return err
	}
	resp.Step = &leapmuxv1.SyncAccountStoreResponse_Rebuild{Rebuild: &leapmuxv1.AccountRebuild{HeadPosition: s.head.Position, Left: left, HasMore: more}}
	return nil
}

// deletedWorkspaces returns the deleted workspaces whose title is not deleted, and the ones
// of untitled that are deleted. A workspace without any row is in neither list, because a
// Hub that returned from a backup does not know the newest workspaces.
func (s *accountStore) deletedWorkspaces(untitled []string) ([]string, error) {
	ids, err := s.rows.ListDeletedWorkspacesWithTitle(s.ctx, s.userID)
	if err != nil {
		return nil, fmt.Errorf("list the deleted workspaces: %w", err)
	}
	states, err := s.workspaceStates(untitled)
	if err != nil {
		return nil, err
	}
	for _, state := range states {
		if state.Deleted && state.OwnerUserID == s.userID.String() {
			ids = append(ids, state.WorkspaceID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

func (s *accountStore) workspaceStates(ids []string) ([]WorkspaceState, error) {
	var states []WorkspaceState
	for batch := range slices.Chunk(ids, SearchPageSize) {
		rows, err := s.rows.ListWorkspaceStates(s.ctx, batch)
		if err != nil {
			return nil, fmt.Errorf("read the workspaces of the titles: %w", err)
		}
		states = append(states, rows...)
	}
	return states, nil
}

// workerList returns every active Worker for the answer to the Worker asks. A source that
// stopped in the middle of a copy sees that its receiver still wants one, because it is the
// only one that can replace this copy at once.
func (s *accountStore) workerList(asks string) ([]*leapmuxv1.AccountStoreWorker, error) {
	present, err := s.rows.HasPresentObject(s.ctx, s.userID)
	if err != nil {
		return nil, fmt.Errorf("read the objects of the account store: %w", err)
	}
	complete, err := s.completeWorkers()
	if err != nil {
		return nil, err
	}
	out := make([]*leapmuxv1.AccountStoreWorker, 0, len(s.workers))
	for _, w := range s.workers {
		p, asked := s.progress[w.ID]
		c, err := s.usableCopy(w.ID)
		if err != nil {
			return nil, err
		}
		onlyCopy, err := s.isOnlyCopy(w.ID, complete)
		if err != nil {
			return nil, err
		}
		entry := &leapmuxv1.AccountStoreWorker{
			WorkerId: w.ID, Keys: w.PublicKeys.Proto(), HasCopy: complete[w.ID], OnlyCopy: present && onlyCopy,
			UpToDate:  !p.NeedsCopy && p.ConfirmedPosition == s.head.Position,
			WantsCopy: p.NeedsCopy && (c == nil || (!c.Complete && c.SourceWorkerID == asks)),
		}
		if asked {
			entry.LastContactAt = timestamppb.New(p.ContactAt)
		}
		out = append(out, entry)
	}
	return out, nil
}

// CommitAccountChange gives a change the next position. The caller checked the form of the
// request.
func CommitAccountChange(ctx context.Context, tx Store, caller AccountStoreCaller, req *leapmuxv1.CommitAccountChangeRequest) (resp *leapmuxv1.CommitAccountChangeResponse, nudge []string, err error) {
	s, err := openAccountStoreFor(ctx, tx, caller)
	if err != nil {
		return nil, nil, err
	}
	first, err := s.rows.GetChangeByID(ctx, s.userID, req.GetChangeId())
	switch {
	case err == nil:
		return committedAccountChange(first.Position, first.CommittedAt), nil, nil
	case !errors.Is(err, ErrNotFound):
		return nil, nil, fmt.Errorf("look for the change: %w", err)
	}
	if _, err := s.drop(); err != nil {
		return nil, nil, err
	}
	known, err := s.knownPosition(req.GetHeld())
	if err != nil {
		return nil, nil, err
	}
	if !known {
		return &leapmuxv1.CommitAccountChangeResponse{Outcome: &leapmuxv1.CommitAccountChangeResponse_UnknownPosition{UnknownPosition: &emptypb.Empty{}}}, nil, nil
	}
	if !s.coversEveryWorker(req) {
		return &leapmuxv1.CommitAccountChangeResponse{Outcome: &leapmuxv1.CommitAccountChangeResponse_WorkersChanged{WorkersChanged: &emptypb.Empty{}}}, nil, nil
	}
	missing, err := s.missingWorkspaces(req.GetObjects())
	if err != nil {
		return nil, nil, err
	}
	if len(missing) > 0 {
		return &leapmuxv1.CommitAccountChangeResponse{Outcome: &leapmuxv1.CommitAccountChangeResponse_MissingWorkspaces{
			MissingWorkspaces: &leapmuxv1.MissingWorkspaces{WorkspaceIds: missing},
		}}, nil, nil
	}
	conflicts, err := s.conflicts(req.GetObjects())
	if err != nil {
		return nil, nil, err
	}
	if len(conflicts) > 0 {
		return &leapmuxv1.CommitAccountChangeResponse{Outcome: &leapmuxv1.CommitAccountChangeResponse_Conflict{
			Conflict: &leapmuxv1.AccountChangeConflict{ObjectIds: conflicts},
		}}, nil, nil
	}
	if err := s.append(req); err != nil {
		return nil, nil, err
	}
	// Above the limit of the size, the oldest changes go now and not at the next cleanup.
	if _, err := s.drop(); err != nil {
		return nil, nil, err
	}
	return committedAccountChange(s.head.Position, s.now), s.others(""), nil
}

func committedAccountChange(position uint64, at time.Time) *leapmuxv1.CommitAccountChangeResponse {
	return &leapmuxv1.CommitAccountChangeResponse{Outcome: &leapmuxv1.CommitAccountChangeResponse_Committed{
		Committed: &leapmuxv1.CommittedAccountChange{Position: position, CommittedAt: timestamppb.New(at)},
	}}
}

// append stores a change at the next position, with the keys and the new revisions.
func (s *accountStore) append(req *leapmuxv1.CommitAccountChangeRequest) error {
	change := AccountStoreChange{
		Position: s.head.Position + 1, ChangeID: req.GetChangeId(), CommittedAt: s.now, Sealed: req.GetSealed(),
		Hash: seal.NextHistoryHash(s.head.Hash, req.GetChangeId(), s.now),
	}
	if err := s.rows.CreateChange(s.ctx, s.userID, change); err != nil {
		return fmt.Errorf("store the change: %w", err)
	}
	for _, key := range req.GetKeys() {
		if err := s.rows.CreateChangeKey(s.ctx, s.userID, change.Position, key.GetWorkerId(), key.GetWrappedKey()); err != nil {
			return fmt.Errorf("store the key for Worker %s: %w", key.GetWorkerId(), err)
		}
	}
	for _, object := range req.GetObjects() {
		if err := s.rows.PutRevision(s.ctx, s.userID, revisionOf(object)); err != nil {
			return fmt.Errorf("store the revision of an object: %w", err)
		}
	}
	s.head.Position, s.head.Hash = change.Position, change.Hash
	if err := s.rows.PutHead(s.ctx, s.userID, s.head); err != nil {
		return fmt.Errorf("move the head of the account store: %w", err)
	}
	return nil
}

func revisionOf(object *leapmuxv1.AccountChangeObject) AccountObjectRevision {
	return AccountObjectRevision{ObjectID: object.GetObjectId(), Revision: object.GetRevision(), Deleted: object.GetDeleted()}
}

// coversEveryWorker reports whether the change has a key for each active Worker, or states
// that it withholds the key, and nothing for another Worker.
func (s *accountStore) coversEveryWorker(req *leapmuxv1.CommitAccountChangeRequest) bool {
	ids := MapSlice(req.GetKeys(), (*leapmuxv1.WrappedAccountKey).GetWorkerId)
	ids = append(ids, req.GetWithheldWorkerIds()...)
	slices.Sort(ids)
	return slices.EqualFunc(ids, s.workers, func(id string, w Worker) bool { return id == w.ID })
}

// missingWorkspaces returns the workspaces that must not get a title: the deleted ones, and
// the ones of another user. A workspace without any row passes, because the Hub can be older
// than the workspace. Archived-workspace title immutability is enforced by Hub-connected
// clients rather than here so account-store replication and post-rebuild historical title
// re-sends remain decoupled from mutable sidebar sections.
func (s *accountStore) missingWorkspaces(objects []*leapmuxv1.AccountChangeObject) ([]string, error) {
	var titled []string
	for _, object := range objects {
		if id, ok := strings.CutPrefix(object.GetObjectId(), seal.WorkspaceObjectPrefix); ok && !object.GetDeleted() {
			titled = append(titled, id)
		}
	}
	states, err := s.workspaceStates(titled)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, state := range states {
		if state.Deleted || state.OwnerUserID != s.userID.String() {
			missing = append(missing, state.WorkspaceID)
		}
	}
	return missing, nil
}

// conflicts returns the objects whose present revision is not one less than the new one. An
// object without a row has the revision 0.
func (s *accountStore) conflicts(objects []*leapmuxv1.AccountChangeObject) ([]string, error) {
	present, err := s.rows.ListRevisions(s.ctx, s.userID, MapSlice(objects, (*leapmuxv1.AccountChangeObject).GetObjectId))
	if err != nil {
		return nil, fmt.Errorf("read the revisions of the objects: %w", err)
	}
	revisions := make(map[string]uint64, len(present))
	for _, object := range present {
		revisions[object.ObjectID] = object.Revision
	}
	var conflicts []string
	for _, object := range objects {
		if object.GetRevision() != revisions[object.GetObjectId()]+1 {
			conflicts = append(conflicts, object.GetObjectId())
		}
	}
	return conflicts, nil
}

// PutAccountCopyPage stores one page of a full copy. The first page is a claim: it holds the
// changes after the copy, and it keeps every other source away.
func PutAccountCopyPage(ctx context.Context, tx Store, caller AccountStoreCaller, req *leapmuxv1.PutAccountCopyPageRequest) (resp *leapmuxv1.PutAccountCopyPageResponse, nudge []string, err error) {
	s, err := openAccountStoreFor(ctx, tx, caller)
	if err != nil {
		return nil, nil, err
	}
	stop := &leapmuxv1.PutAccountCopyPageResponse{Outcome: &leapmuxv1.PutAccountCopyPageResponse_Stop{Stop: &emptypb.Empty{}}}
	startAgain := &leapmuxv1.PutAccountCopyPageResponse{Outcome: &leapmuxv1.PutAccountCopyPageResponse_StartAgain{StartAgain: &emptypb.Empty{}}}
	forWorkerID := req.GetForWorkerId()
	if !s.isActive(forWorkerID) || !s.progress[forWorkerID].NeedsCopy {
		return stop, nil, nil
	}
	known, err := s.knownPosition(req.GetHeld())
	if err != nil {
		return nil, nil, err
	}
	stored, exists := s.copies[forWorkerID]
	if req.GetPage() == 1 {
		usable, err := s.usableCopy(forWorkerID)
		if err != nil {
			return nil, nil, err
		}
		if usable != nil && (usable.Complete || usable.SourceWorkerID != caller.WorkerID) {
			return stop, nil, nil
		}
		if !known {
			return startAgain, nil, nil
		}
		if err := s.deleteCopy(forWorkerID); err != nil {
			return nil, nil, err
		}
		hash, err := seal.ParseHistoryHash(req.GetHeld().GetHistoryHash())
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
		}
		stored = AccountStoreCopy{
			ForWorkerID: forWorkerID, SourceWorkerID: caller.WorkerID, CopyID: req.GetCopyId(), Pages: req.GetPages(),
			Position: req.GetHeld().GetPosition(), Hash: hash, StartedAt: s.now, WrappedKey: req.GetWrappedKey(),
		}
		if err := s.rows.CreateCopy(ctx, stored); err != nil {
			return nil, nil, fmt.Errorf("store the claim of a copy: %w", err)
		}
	} else {
		if !exists || stored.Complete || stored.CopyID != req.GetCopyId() || stored.SourceWorkerID != caller.WorkerID ||
			stored.Pages != req.GetPages() || stored.Position != req.GetHeld().GetPosition() {
			return stop, nil, nil
		}
		if !known {
			return startAgain, nil, s.deleteCopy(forWorkerID)
		}
	}
	if err := s.rows.PutCopyPage(ctx, forWorkerID, req.GetPage(), req.GetSealed()); err != nil {
		return nil, nil, fmt.Errorf("store a page of a copy: %w", err)
	}
	pages, err := s.rows.CountCopyPages(ctx, forWorkerID)
	if err != nil {
		return nil, nil, fmt.Errorf("count the pages of a copy: %w", err)
	}
	if pages == int64(stored.Pages) {
		if err := s.rows.CompleteCopy(ctx, forWorkerID); err != nil {
			return nil, nil, fmt.Errorf("complete a copy: %w", err)
		}
		nudge = []string{forWorkerID}
	}
	return &leapmuxv1.PutAccountCopyPageResponse{Outcome: &leapmuxv1.PutAccountCopyPageResponse_Stored{Stored: &emptypb.Empty{}}}, nudge, nil
}

// GetAccountCopyPage returns one page of the complete copy for the caller, or ErrNotFound.
func GetAccountCopyPage(ctx context.Context, tx Store, caller AccountStoreCaller, copyID string, page uint32) ([]byte, error) {
	s, err := openAccountStoreFor(ctx, tx, caller)
	if err != nil {
		return nil, err
	}
	c, ok := s.copies[caller.WorkerID]
	if !ok || !c.Complete || c.CopyID != copyID {
		return nil, ErrNotFound
	}
	return s.rows.GetCopyPage(ctx, caller.WorkerID, page)
}

// RebuildAccountStore starts the order again from the objects of the caller. It checks the
// reason again, because another Worker can have changed the state since SyncAccountStore
// gave this step.
func RebuildAccountStore(ctx context.Context, tx Store, caller AccountStoreCaller, req *leapmuxv1.RebuildAccountStoreRequest) (rebuilt bool, nudge []string, err error) {
	s, err := openAccountStoreFor(ctx, tx, caller)
	if err != nil {
		return false, nil, err
	}
	held, proposed := req.GetHeld().GetPosition(), req.GetProposed()
	hash, err := seal.ParseHistoryHash(proposed.GetHistoryHash())
	if err != nil {
		return false, nil, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	if req.GetSeenHeadPosition() != s.head.Position || proposed.GetPosition() != max(s.head.Position, held)+1 {
		return false, nil, nil
	}
	// The rule counts by the position that a Worker stated last, and this request states it again.
	stated := s.progress[caller.WorkerID]
	stated.StatedPosition = held
	s.progress[caller.WorkerID] = stated
	allowed, err := s.mayRebuild(caller.WorkerID)
	if err != nil || !allowed {
		return false, nil, err
	}
	if err := s.rows.DeleteChangesTo(ctx, s.userID, s.head.Position); err != nil {
		return false, nil, fmt.Errorf("delete the changes of the old order: %w", err)
	}
	for workerID := range s.copies {
		if err := s.rows.DeleteCopy(ctx, workerID); err != nil {
			return false, nil, fmt.Errorf("delete a copy of the old order: %w", err)
		}
	}
	if err := s.rows.DeleteRevisions(ctx, s.userID); err != nil {
		return false, nil, fmt.Errorf("delete the revisions of the old order: %w", err)
	}
	for _, object := range req.GetObjects() {
		if err := s.rows.PutRevision(ctx, s.userID, revisionOf(object)); err != nil {
			return false, nil, fmt.Errorf("store the revision of an object: %w", err)
		}
	}
	s.head = AccountStoreHead{Position: proposed.GetPosition(), Hash: hash, DroppedPosition: proposed.GetPosition(), DroppedHash: hash}
	if err := s.rows.PutHead(ctx, s.userID, s.head); err != nil {
		return false, nil, fmt.Errorf("store the new order: %w", err)
	}
	if err := s.putProgress(AccountStoreProgress{WorkerID: caller.WorkerID, ConfirmedPosition: s.head.Position, StatedPosition: s.head.Position}); err != nil {
		return false, nil, err
	}
	return true, s.others(caller.WorkerID), nil
}

// IsOnlyAccountCopy reports whether the removal of a Worker can lose the titles and the
// shared memory. Call it in the transaction of the removal, before the removal.
func IsOnlyAccountCopy(ctx context.Context, tx Store, userID userid.UserID, workerID string, now time.Time) (bool, error) {
	s, err := openAccountStore(ctx, tx, userID, now)
	if err != nil {
		return false, err
	}
	present, err := s.rows.HasPresentObject(ctx, userID)
	if err != nil {
		return false, fmt.Errorf("read the objects of the account store: %w", err)
	}
	if !present {
		return false, nil
	}
	complete, err := s.completeWorkers()
	if err != nil {
		return false, err
	}
	return s.isOnlyCopy(workerID, complete)
}

// ForgetAccountStoreWorker deletes what the Hub holds for a removed Worker. Its changes that
// wait for others stay, because a reader needs only its own keys. Call it in the
// transaction of the removal, after the removal.
func ForgetAccountStoreWorker(ctx context.Context, tx Store, userID userid.UserID, workerID string, now time.Time) error {
	s, err := openAccountStore(ctx, tx, userID, now)
	if err != nil {
		return err
	}
	if err := s.rows.DeleteProgress(ctx, workerID); err != nil {
		return fmt.Errorf("delete the position of the removed Worker: %w", err)
	}
	delete(s.progress, workerID)
	if err := s.rows.DeleteChangeKeysOfWorker(ctx, s.userID, workerID); err != nil {
		return fmt.Errorf("delete the keys of the removed Worker: %w", err)
	}
	if err := s.deleteCopy(workerID); err != nil {
		return err
	}
	if err := s.deleteUnfinishedCopies(workerID); err != nil {
		return err
	}
	// The removed Worker held changes back that nobody else needs.
	_, err = s.drop()
	return err
}

// DeleteAccountStore deletes the whole store of a user at the Hub. The Workers keep theirs.
func DeleteAccountStore(ctx context.Context, tx Store, userID userid.UserID) error {
	rows := tx.AccountStore()
	head, err := rows.GetHead(ctx, userID)
	if err != nil {
		return fmt.Errorf("read the head of the account store: %w", err)
	}
	copies, err := rows.ListCopies(ctx, userID)
	if err != nil {
		return fmt.Errorf("list the copies of the account store: %w", err)
	}
	for _, c := range copies {
		if err := rows.DeleteCopy(ctx, c.ForWorkerID); err != nil {
			return fmt.Errorf("delete a copy: %w", err)
		}
	}
	progress, err := rows.ListProgress(ctx, userID)
	if err != nil {
		return fmt.Errorf("list the positions of the Workers: %w", err)
	}
	for _, p := range progress {
		if err := rows.DeleteProgress(ctx, p.WorkerID); err != nil {
			return fmt.Errorf("delete the position of a Worker: %w", err)
		}
	}
	if err := rows.DeleteChangesTo(ctx, userID, head.Position); err != nil {
		return fmt.Errorf("delete the changes: %w", err)
	}
	if err := rows.DeleteRevisions(ctx, userID); err != nil {
		return fmt.Errorf("delete the revisions: %w", err)
	}
	if err := rows.DeleteHead(ctx, userID); err != nil {
		return fmt.Errorf("delete the head: %w", err)
	}
	return nil
}

// CleanAccountStores deletes the changes and the copies that wait too long, for a limited
// number of users. It returns how many users it changed.
func CleanAccountStores(ctx context.Context, st Store, now time.Time) (int64, error) {
	users, err := st.AccountStore().ListToClean(ctx, AccountStoreCleanupParams{
		ChangesBefore: now.Add(-AccountStoreRetention), CopiesBefore: now.Add(-AccountStoreRetention), ClaimsBefore: now.Add(-AccountCopyClaim), Limit: accountStoreCleanupBatch,
	})
	if err != nil {
		return 0, fmt.Errorf("list the account stores to clean: %w", err)
	}
	var cleaned int64
	for _, userID := range users {
		changed := false
		if err := st.RunInTransaction(ctx, func(tx Store) error {
			s, err := openAccountStore(ctx, tx, userID, now)
			if err != nil {
				return err
			}
			expired, err := s.expiredCopies()
			if err != nil {
				return err
			}
			changed = len(expired) > 0
			for _, forWorkerID := range expired {
				if err := s.deleteCopy(forWorkerID); err != nil {
					return err
				}
			}
			dropped, err := s.drop()
			changed = changed || dropped
			return err
		}); err != nil {
			return cleaned, fmt.Errorf("clean an account store: %w", err)
		}
		if changed {
			cleaned++
		}
	}
	return cleaned, nil
}
