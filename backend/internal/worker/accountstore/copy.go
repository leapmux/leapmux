package accountstore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	// maxCopyPages is the limit of the Hub.
	maxCopyPages = 128
	// maxCopyAttempts is how often a source starts again because the order moved on.
	maxCopyAttempts = 3
)

// sendCopies sends a full copy to each machine that waits for one. This machine stands at the
// head of the order. A machine whose keys differ from its pin gets nothing.
func (s *Store) sendCopies(ctx context.Context) error {
	var errs []error
	for _, m := range s.machines() {
		if !m.GetWantsCopy() || m.GetWorkerId() == s.opts.WorkerID {
			continue
		}
		keys, err := s.keysOf(m)
		if err == nil && keys == nil {
			continue
		}
		if err == nil {
			err = s.sendCopy(ctx, m.GetWorkerId(), keys)
		}
		if err != nil {
			// The other machines that wait must not wait for this one.
			errs = append(errs, fmt.Errorf("send a full copy to the machine %s: %w", m.GetWorkerId(), err))
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return errors.Join(errs...)
}

// sendCopy sends one full copy. Each attempt has its own ID and its own key.
func (s *Store) sendCopy(ctx context.Context, workerID string, keys *leapmuxv1.WorkerPublicKeys) error {
	for range maxCopyAttempts {
		again, err := s.tryCopy(ctx, workerID, keys)
		if err != nil || !again {
			return err
		}
	}
	return nil
}

// tryCopy sends the pages of the present state. again is true when the Hub does not know the
// position of the copy any more. The changes that arrive in the meantime stay at the Hub for
// the receiver.
func (s *Store) tryCopy(ctx context.Context, workerID string, keys *leapmuxv1.WorkerPublicKeys) (again bool, err error) {
	st, err := s.own(ctx)
	if err != nil {
		return false, err
	}
	pages, err := s.copyPages(ctx, st)
	if err != nil {
		return false, err
	}
	copyID := s.opts.newID()
	envelopes, key, err := s.opts.Sealer.SealCopy(st.owner.String(), copyID, pages)
	if err != nil {
		return false, fmt.Errorf("seal the pages: %w", err)
	}
	wrapped, err := s.opts.Sealer.Wrap(keys, workerID, seal.PurposeAccountCopy, copyID, key)
	if err != nil {
		return false, fmt.Errorf("seal the key: %w", err)
	}
	for i, envelope := range envelopes {
		req := &leapmuxv1.PutAccountCopyPageRequest{
			ForWorkerId: workerID, CopyId: copyID, Held: st.proto(), Page: uint32(i + 1), Pages: uint32(len(envelopes)), Sealed: envelope,
		}
		if i == 0 {
			req.WrappedKey = wrapped
		}
		resp, err := call(ctx, s, s.opts.Hub.PutAccountCopyPage, req)
		if err != nil {
			return false, err
		}
		if err := s.opts.fault("copy-page"); err != nil {
			return false, err
		}
		switch {
		case resp.GetStop() != nil:
			return false, nil
		case resp.GetStartAgain() != nil:
			return true, nil
		}
		if i < len(envelopes)-1 {
			// No caller waits for a copy.
			s.serveWaiting(ctx)
		}
	}
	return false, nil
}

// copyPages packs every object with its earlier versions, and every mark of a deletion. An
// empty store has one empty page.
func (s *Store) copyPages(ctx context.Context, st *state) ([][]byte, error) {
	owner, ok := userid.OwnerFilter(st.owner)
	if !ok {
		return nil, ErrNoOwner
	}
	rows, err := db.New(s.opts.DB).ListAllAccountObjectVersions(ctx, owner)
	if err != nil {
		return nil, fmt.Errorf("read the earlier versions: %w", err)
	}
	earlier := make(map[string][]Version, len(st.history))
	for _, row := range rows {
		v, err := versionFromRow(row)
		if err != nil {
			return nil, err
		}
		earlier[row.ObjectID] = append(earlier[row.ObjectID], v)
	}
	var pages [][]byte
	page, size := &leapmuxv1.AccountCopyPage{}, 0
	flush := func() error {
		data, err := proto.Marshal(page)
		if err != nil {
			return fmt.Errorf("encode a page: %w", err)
		}
		pages = append(pages, data)
		page, size = &leapmuxv1.AccountCopyPage{}, 0
		return nil
	}
	for _, objectID := range slices.Sorted(maps.Keys(st.objects)) {
		for _, v := range append([]Version{st.objects[objectID]}, earlier[objectID]...) {
			stored := storedVersion(v)
			// The tag and the length of the version take at most 6 bytes.
			bytes := proto.Size(stored) + 6
			if size > 0 && size+bytes > s.opts.copyPageBytes {
				if err := flush(); err != nil {
					return nil, err
				}
			}
			page.Versions = append(page.Versions, stored)
			size += bytes
		}
	}
	if len(page.Versions) > 0 || len(pages) == 0 {
		if err := flush(); err != nil {
			return nil, err
		}
	}
	if len(pages) > maxCopyPages {
		return nil, fmt.Errorf("the copy has %d pages, and the hub takes at most %d", len(pages), maxCopyPages)
	}
	return pages, nil
}

// receiveCopy reads a full copy and joins it. usable is false for a copy that does not open.
// The Hub then deletes it, so that a machine can send another one.
func (s *Store) receiveCopy(ctx context.Context, offer *leapmuxv1.AccountCopyOffer, hubTime time.Time) (usable bool, err error) {
	copied, err := s.readCopy(ctx, offer)
	var damaged *damagedCopyError
	switch {
	case errors.As(err, &damaged):
		slog.Warn("a full copy of the account store does not open, so this machine asks for another one", "copy_id", offer.GetCopyId(), "reason", damaged.reason)
		return false, nil
	case connect.CodeOf(err) == connect.CodeNotFound:
		// The copy is gone meanwhile. The next answer of the Hub says what to do.
		return true, nil
	case err != nil:
		return false, fmt.Errorf("read a full copy: %w", err)
	}
	if err := s.opts.fault("before-join"); err != nil {
		return false, err
	}
	return true, s.join(ctx, copied, hubTime)
}

// damagedCopyError says that no repetition can open the copy.
type damagedCopyError struct{ reason error }

func (e *damagedCopyError) Error() string { return e.reason.Error() }

func (s *Store) readCopy(ctx context.Context, offer *leapmuxv1.AccountCopyOffer) (fullCopy, error) {
	hash, err := seal.ParseHistoryHash(offer.GetHeld().GetHistoryHash())
	if err != nil {
		return fullCopy{}, &damagedCopyError{err}
	}
	if offer.GetPages() == 0 || offer.GetPages() > maxCopyPages {
		return fullCopy{}, &damagedCopyError{fmt.Errorf("it has %d pages", offer.GetPages())}
	}
	key, err := s.opts.Sealer.Unwrap(s.opts.WorkerID, seal.PurposeAccountCopy, offer.GetCopyId(), offer.GetWrappedKey())
	if err != nil {
		return fullCopy{}, &damagedCopyError{err}
	}
	c := fullCopy{held: historyPosition{position: offer.GetHeld().GetPosition(), hash: hash}, present: map[string]Version{}, versions: map[string][]Version{}}
	for page := uint32(1); page <= offer.GetPages(); page++ {
		resp, err := call(ctx, s, s.opts.Hub.GetAccountCopyPage, &leapmuxv1.GetAccountCopyPageRequest{CopyId: offer.GetCopyId(), Page: page})
		if err != nil {
			return fullCopy{}, err
		}
		message, err := s.opts.Sealer.Open(key, s.workingOwner.String(), seal.PurposeAccountCopy, offer.GetCopyId(), page, resp.GetSealed())
		if err != nil {
			return fullCopy{}, &damagedCopyError{fmt.Errorf("page %d: %w", page, err)}
		}
		content := &leapmuxv1.AccountCopyPage{}
		if err := proto.Unmarshal(message, content); err != nil {
			// The error text of the decoder can quote the content.
			return fullCopy{}, &damagedCopyError{fmt.Errorf("page %d has no versions", page)}
		}
		if err := c.add(content); err != nil {
			return fullCopy{}, &damagedCopyError{fmt.Errorf("page %d: %w", page, err)}
		}
		if page < offer.GetPages() {
			// A new entry can wait in the outbox while the pages arrive.
			s.serveWaiting(ctx)
		}
	}
	for objectID := range c.versions {
		if _, ok := c.present[objectID]; !ok {
			return fullCopy{}, &damagedCopyError{fmt.Errorf("the object %s has no present version", objectID)}
		}
	}
	return c, nil
}

func (c *fullCopy) add(page *leapmuxv1.AccountCopyPage) error {
	for _, stored := range page.GetVersions() {
		objectID := stored.GetObject().GetObjectId()
		if err := validateObject(stored.GetObject()); err != nil {
			return err
		}
		if stored.GetChangeId() == "" || stored.GetObject().GetRevision() == 0 || !stored.GetChangedAt().AsTime().After(time.Unix(0, 0)) {
			return fmt.Errorf("a version of the object %s is not complete", objectID)
		}
		v := Version{Object: stored.GetObject(), ChangeID: stored.GetChangeId(), ChangedAt: timestampOf(stored.GetChangedAt())}
		if stored.GetSupersededAt() != nil {
			v.SupersededAt = timestampOf(stored.GetSupersededAt())
			c.versions[objectID] = append(c.versions[objectID], v)
			continue
		}
		if _, ok := c.present[objectID]; ok {
			return fmt.Errorf("the object %s has two present versions", objectID)
		}
		c.present[objectID] = v
	}
	return nil
}
