package developertools

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"google.golang.org/protobuf/proto"
)

type journalStore struct {
	account   Account
	principal Principal
}

func (s journalStore) path(id string) string {
	return filepath.Join(s.account.stateRoot(), "operations", s.principal.namespace(s.account), id+".pb")
}

func (s journalStore) load(id string) (*leapmuxv1.SetupJournal, error) {
	if !canonicalUUID(id) {
		return nil, ErrResultUnavailable
	}
	j := new(leapmuxv1.SetupJournal)
	err := readPrivateRecord(s.path(id), j)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrResultUnavailable
	}
	if err != nil {
		return nil, err
	}
	if !s.principal.ownsJournal(s.account, j, id) {
		return nil, ErrResultUnavailable
	}
	expected := j.Receipt.JournalRevision
	if err := reviseJournal(j); err != nil {
		return nil, err
	}
	if expected == "" || expected != j.Receipt.JournalRevision {
		return nil, errors.New("the setup journal failed its revision check")
	}
	return j, nil
}

func (s journalStore) save(j *leapmuxv1.SetupJournal, newRecord bool) error {
	id := j.GetReceipt().GetOperationId()
	if !s.principal.ownsJournal(s.account, j, id) {
		return ErrResultUnavailable
	}
	if !newRecord {
		current, e := s.load(id)
		if e != nil {
			return e
		}
		if current.Receipt.JournalRevision != j.Receipt.JournalRevision {
			// Preserve the persisted registration evidence, including a
			// lifecycle callback's decision to clear it.
			for _, known := range current.Units {
				for _, u := range j.Units {
					if u.UnitId == known.UnitId {
						u.OrphanEvidence = proto.CloneOf(known.OrphanEvidence)
					}
				}
			}
		}
	}
	if err := reviseJournal(j); err != nil {
		return err
	}
	return savePrivateRecord(s.path(id), j, newRecord)
}

func (s journalStore) newJournal(id string, now int64) *leapmuxv1.SetupJournal {
	var binding *leapmuxv1.SetupPolicyBinding
	if p := s.principal; p.PolicyStoreID != "" {
		binding = &leapmuxv1.SetupPolicyBinding{AuthorityId: p.AuthorityID, WorkerId: p.WorkerID, OwnerId: p.PolicyOwnerID, StoreId: p.PolicyStoreID}
	}
	return &leapmuxv1.SetupJournal{PolicyBinding: binding, RegistrationEpoch: s.principal.registrationEpoch, AuthorityId: s.principal.journalAuthority(s.account), PrincipalId: s.principal.UserID, DesktopSessionBinding: s.principal.DesktopSession, Receipt: &leapmuxv1.SetupReceipt{DestinationId: s.account.destinationID(), OperationId: id, RecoveryScopeId: s.recoveryScope(), CreatedUnixMillis: now, State: leapmuxv1.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS}}
}

func (s journalStore) all(ctx context.Context) ([]*leapmuxv1.SetupJournal, error) {
	dir, err := privateParent(s.path("listing"), false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.parent.close()
	var journals []*leapmuxv1.SetupJournal
	names, err := dir.parent.dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id, ok := strings.CutSuffix(name, ".pb")
		if !ok {
			continue
		}
		j, err := s.load(id)
		if err != nil {
			return nil, err
		}
		journals = append(journals, j)
	}
	if err := dir.check(); err != nil {
		return nil, err
	}
	return journals, nil
}

func (h *Host) journalStore(ctx context.Context, destination string) (journalStore, error) {
	a, p, err := h.destination(ctx)
	if err != nil {
		return journalStore{}, err
	}
	if destination == "" || destination != a.destinationID() {
		return journalStore{}, ErrResultUnavailable
	}
	return journalStore{a, p}, nil
}

func receiptForDisplay(j *leapmuxv1.SetupJournal) *leapmuxv1.SetupReceipt {
	r := proto.CloneOf(j.Receipt)
	r.RequestedMode = j.GetRequest().GetIntent().GetMode()
	if j.GetStartupRefresh() != nil {
		r.RequestedMode = leapmuxv1.SetupMode_SETUP_MODE_CONFIGURE
	}
	startup := startupPolicyChoice(j.GetRequest().GetIntent())
	for _, item := range r.Items {
		if startup != nil && item.Action == leapmuxv1.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION && item.Key.GetStartupUpdates() != nil {
			item.StartupUpdates = proto.Bool(startup.Selected)
		}
		if item.Action == leapmuxv1.SetupAction_SETUP_ACTION_SUGGESTIONS {
			item.SetSuggestions = j.GetRequest().GetIntent().GetSetSuggestions()
		}
	}
	return r
}

// publicReceipt checks operation ownership while the account lock is held.
func (s journalStore) publicReceipt(j *leapmuxv1.SetupJournal) (*leapmuxv1.SetupReceipt, error) {
	r := receiptForDisplay(j)
	if r.State != leapmuxv1.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS {
		return r, nil
	}
	path := s.path(r.OperationId) + ".lock"
	lock, err := openLockForRead(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Close() }()
	free, err := filelock.TryLock(lock)
	if err != nil {
		return nil, err
	}
	if free {
		defer func() { _ = filelock.Unlock(lock) }()
		r.State = leapmuxv1.SetupRunState_SETUP_RUN_STATE_INTERRUPTED
		for _, item := range r.Items {
			if item.Outcome == leapmuxv1.SetupOutcome_SETUP_OUTCOME_NOT_STARTED {
				switch {
				case j.GetVerification() != nil:
					item.NextAction = leapmuxv1.SetupRecovery_SETUP_RECOVERY_VERIFY
				case j.GetStartupRefresh() != nil || j.DesktopSessionBinding != s.principal.DesktopSession || j.BundleIdentity != bundleIdentity():
					item.NextAction = leapmuxv1.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
				default:
					item.NextAction = leapmuxv1.SetupRecovery_SETUP_RECOVERY_RESUME
				}
			}
		}
	}
	return r, nil
}

func openLockForRead(path string) (*os.File, error) {
	p, err := privateParent(path, false)
	if err != nil {
		return nil, err
	}
	defer p.parent.close()
	return setupfs.OpenEntry(p.parent.dir, filepath.Base(path), false)
}

func (h *Host) Result(ctx context.Context, req *leapmuxv1.GetSetupResultRequest) (*leapmuxv1.GetSetupResultResponse, error) {
	s, err := h.receiptStore(ctx, req.GetDestinationId(), req.GetRecoveryScopeId(), req.GetOperationId())
	if err != nil {
		return nil, err
	}
	j, err := s.load(req.GetOperationId())
	if err != nil {
		return nil, err
	}
	r, err := s.linkedReceipt(ctx, j)
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.GetSetupResultResponse{Receipt: r}, nil
}

func (h *Host) ListResults(ctx context.Context, req *leapmuxv1.ListSetupResultsRequest) (*leapmuxv1.ListSetupResultsResponse, error) {
	s, err := h.receiptStore(ctx, req.GetDestinationId(), req.GetRecoveryScopeId(), "")
	if err != nil {
		return nil, err
	}
	const maxPage = 200
	limit := req.GetLimit()
	if limit == 0 {
		limit = 50
	}
	if limit > maxPage {
		return nil, errors.New("a history page may contain at most 200 operations")
	}
	namespace := s.principal.namespace(s.account)
	cursor, err := cursorOperation(namespace, req.GetCursor())
	if err != nil {
		return nil, err
	}
	result := new(leapmuxv1.ListSetupResultsResponse)
	list := func(snapshot receiptSnapshot) error {
		journals := snapshot.owned
		slices.SortFunc(journals, func(a, b *leapmuxv1.SetupJournal) int {
			if c := cmp.Compare(b.Receipt.CreatedUnixMillis, a.Receipt.CreatedUnixMillis); c != 0 {
				return c
			}
			return strings.Compare(a.Receipt.OperationId, b.Receipt.OperationId)
		})
		for _, j := range journals {
			if cursor != "" {
				if j.Receipt.OperationId == cursor {
					cursor = ""
				}
				continue
			}
			if uint32(len(result.Results)) == limit {
				result.NextCursor = resultCursor(namespace, result.Results[len(result.Results)-1].OperationId)
				break
			}
			r := receiptForDisplay(j)
			if snapshot.index != nil {
				var err error
				r, err = s.projectReceipt(ctx, j, journals, snapshot.index)
				if err != nil {
					return err
				}
			}
			result.Results = append(result.Results, receiptSummary(r))
		}
		if cursor != "" {
			return errors.New("the history cursor no longer identifies an operation")
		}
		return nil
	}
	err = s.withReceiptSnapshot(ctx, list)
	if errors.Is(err, errAccountLockBusy) {
		var owned []*leapmuxv1.SetupJournal
		owned, err = s.all(ctx)
		if err == nil {
			err = list(receiptSnapshot{owned: owned})
		}
	}
	if errors.Is(err, errAccountStateMissing) {
		if cursor != "" {
			return nil, errors.New("the history cursor no longer identifies an operation")
		}
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (h *Host) Retire(ctx context.Context, req *leapmuxv1.RetireSetupRequest) (*leapmuxv1.RetireSetupResponse, error) {
	s, err := h.journalStore(ctx, req.GetDestinationId())
	if err != nil {
		return nil, err
	}
	if !canonicalUUID(req.OperationId) {
		return nil, ErrResultUnavailable
	}
	if err := s.requireRecoveryScope(req.GetRecoveryScopeId()); err != nil {
		return nil, err
	}
	var j *leapmuxv1.SetupJournal
	err = h.withAdmission(ctx, s.principal, func() error {
		return withAccountLock(ctx, s.account, func() error {
			var err error
			j, err = s.load(req.OperationId)
			if !errors.Is(err, ErrResultUnavailable) {
				return err
			}
			j = s.newJournal(req.OperationId, h.config.Now().UnixMilli())
			j.Input = &leapmuxv1.SetupJournal_Retirement{Retirement: proto.CloneOf(req)}
			j.Receipt.State = leapmuxv1.SetupRunState_SETUP_RUN_STATE_RETIRED
			return s.save(j, true)
		})
	})
	if err != nil {
		return nil, err
	}
	r, err := s.linkedReceipt(ctx, j)
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.RetireSetupResponse{Receipt: r}, nil
}
