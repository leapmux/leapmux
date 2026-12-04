package developertools

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/util/useronly"
	"google.golang.org/protobuf/proto"
)

func (s journalStore) operationLock(id string) (*os.File, bool, error) {
	path := s.path(id) + ".lock"
	parent, err := privateParent(path, true)
	if err != nil {
		return nil, false, err
	}
	defer parent.parent.close()
	lock, err := setupfs.OpenEntry(parent.parent.dir, filepath.Base(path), false)
	if errors.Is(err, os.ErrNotExist) {
		err = parent.write(func(dir *os.File, name string) error {
			f, e := createRegularEntry(dir, name, 0o600)
			if errors.Is(e, os.ErrExist) {
				return nil
			}
			if e != nil {
				return e
			}
			return errors.Join(f.Sync(), f.Close(), syncDirectoryHandle(dir))
		})
		if err == nil {
			lock, err = setupfs.OpenEntry(parent.parent.dir, filepath.Base(path), false)
		}
	}
	if err != nil {
		return nil, false, err
	}
	if err = useronly.VerifyOpen(lock); err != nil {
		_ = lock.Close()
		return nil, false, err
	}
	held, err := filelock.TryLock(lock)
	if err != nil || !held {
		_ = lock.Close()
		return nil, false, err
	}
	return lock, true, nil
}

func releaseOperation(f *os.File) {
	if f != nil {
		_ = filelock.Unlock(f)
		_ = f.Close()
	}
}

func allAccountJournals(ctx context.Context, a Account) ([]*pb.SetupJournal, error) {
	root := filepath.Join(a.stateRoot(), "operations")
	dir, err := privateParent(filepath.Join(root, "listing"), false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.parent.close()
	spaces, err := dir.parent.dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	var result []*pb.SetupJournal
	for _, space := range spaces {
		if len(space) != 64 {
			continue
		}
		if _, err := hex.DecodeString(space); err != nil {
			continue
		}
		p, err := privateParent(filepath.Join(root, space, "listing"), false)
		if err != nil {
			return nil, err
		}
		names, err := p.parent.dir.Readdirnames(-1)
		p.parent.close()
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
			if !canonicalUUID(id) {
				return nil, errors.New("the account has an unreadable setup reservation")
			}
			j := new(pb.SetupJournal)
			if err := readPrivateRecord(filepath.Join(root, space, name), j); err != nil {
				return nil, errors.New("the account has an unreadable setup reservation")
			}
			verified, err := journalNamespace(a, j)
			if err != nil || verified != space || j.GetReceipt().GetOperationId() != id {
				return nil, errors.New("the account has an unverified setup reservation")
			}
			rev := j.Receipt.JournalRevision
			if err := reviseJournal(j); err != nil || rev != j.Receipt.JournalRevision {
				return nil, errors.New("the account has a damaged setup reservation")
			}
			result = append(result, j)
		}
	}
	return result, dir.check()
}

func reserveUnits(ctx context.Context, s journalStore, j *pb.SetupJournal) error {
	all, err := allAccountJournals(ctx, s.account)
	if err != nil {
		return err
	}
	idx, err := recoverReservations(all)
	if err != nil {
		return err
	}
	keys := map[string][]string{}
	for _, step := range j.Steps {
		keys[step.UnitId] = append(keys[step.UnitId], step.PhysicalKeys...)
		if step.Path != "" {
			keys[step.UnitId] = append(keys[step.UnitId], digestParts("entry", step.Path), digestParts("physical-entry", step.ParentIdentity, filepath.Join(append(slices.Clone(step.MissingParentComponents), filepath.Base(step.Path))...)))
		}
	}
	predecessors, err := s.reviewedPredecessors(j, keys)
	if err != nil {
		return err
	}
	rejected := make(map[string]string)
	claimants := make(map[string]string)
	for _, u := range j.Units {
		pred := predecessors[u.UnitId]
		if u.ReservationState == pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED {
			continue
		}
		valid := true
		var old unitIdentity
		if pred != nil {
			prior, e := s.load(pred.OperationId)
			if e != nil || prior.GetReceipt().GetJournalRevision() != pred.JournalRevision {
				valid = false
			} else {
				if prior.Receipt.State == pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS {
					view, e := s.publicReceipt(prior)
					if e != nil {
						return e
					}
					if view.State == pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS {
						valid = false
					}
				}
				i := slices.IndexFunc(prior.Units, func(v *pb.SetupJournalUnit) bool {
					return v.UnitId == pred.UnitId && v.ReservationState == pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD
				})
				if i < 0 {
					valid = false
				} else {
					keys[u.UnitId] = append(keys[u.UnitId], prior.Units[i].PhysicalReservationKeys...)
				}
			}
			old = unitIdentity{j.AuthorityId, j.PrincipalId, pred.OperationId, pred.UnitId}
			if _, exists := idx.successors[old]; exists {
				valid = false
			}
		}
		for _, k := range keys[u.UnitId] {
			if claimant, held := idx.held[k]; held && (pred == nil || claimant != old) {
				valid = false
			}
		}
		if !valid {
			rejected[u.UnitId] = "An earlier setup operation holds this resource, or its reviewed revision changed."
			continue
		}
		slices.Sort(keys[u.UnitId])
		u.PhysicalReservationKeys = slices.Compact(keys[u.UnitId])
		u.AcceptedPredecessor = proto.CloneOf(pred)
		for _, key := range u.PhysicalReservationKeys {
			if other, claimed := claimants[key]; claimed {
				const reason = "Two selected changes need the same file. Review these changes separately."
				rejected[other] = reason
				rejected[u.UnitId] = reason
			} else {
				claimants[key] = u.UnitId
			}
		}
	}
	for _, unit := range j.Units {
		if _, conflict := rejected[unit.UnitId]; conflict {
			unit.ReservationState = pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED
			unit.PhysicalReservationKeys = nil
			unit.AcceptedPredecessor = nil
		}
	}
	for _, item := range j.Receipt.Items {
		if reason, conflict := rejected[item.UnitId]; conflict {
			staleItem(item)
			item.Detail = reason
		}
	}
	return nil
}

// Interactive setup groups the selected skills with their policy. Startup
// refresh groups each copy on its own. For a startup predecessor, the signed
// successor must include a step for the same physically reserved copy.
func (s journalStore) reviewedPredecessors(j *pb.SetupJournal, keys map[string][]string) (map[string]*pb.SetupPredecessor, error) {
	bySuccessor := make(map[string]*pb.SetupPredecessor)
	for _, predecessor := range j.GetRequest().GetIntent().GetPredecessors() {
		successorID := predecessor.UnitId
		if !slices.ContainsFunc(j.Units, func(unit *pb.SetupJournalUnit) bool { return unit.UnitId == successorID }) {
			prior, err := s.load(predecessor.OperationId)
			if err != nil {
				return nil, err
			}
			if prior.GetStartupRefresh() == nil {
				return nil, errors.New("the predecessor has no reviewed successor unit")
			}
			i := slices.IndexFunc(prior.Units, func(unit *pb.SetupJournalUnit) bool { return unit.UnitId == predecessor.UnitId })
			if i < 0 {
				return nil, ErrReviewChanged
			}
			successorID = ""
			for _, unit := range j.Units {
				if !slices.ContainsFunc(keys[unit.UnitId], func(key string) bool {
					return slices.Contains(prior.Units[i].PhysicalReservationKeys, key)
				}) {
					continue
				}
				if successorID != "" {
					return nil, errors.New("the startup reservation matches multiple reviewed successor units")
				}
				successorID = unit.UnitId
			}
			if successorID == "" {
				return nil, errors.New("the startup reservation has no reviewed successor unit")
			}
		}
		if bySuccessor[successorID] != nil {
			return nil, errors.New("review one predecessor for each successor unit")
		}
		bySuccessor[successorID] = predecessor
	}
	return bySuccessor, nil
}

func journalNamespace(a Account, j *pb.SetupJournal) (string, error) {
	p, err := journalPrincipal(a, j)
	if err != nil {
		return "", err
	}
	return p.namespace(a), nil
}

func journalPrincipal(a Account, j *pb.SetupJournal) (Principal, error) {
	var parts []string
	if err := json.Unmarshal([]byte(j.AuthorityId), &parts); err != nil || len(parts) != 7 {
		return Principal{}, ErrResultUnavailable
	}
	p := Principal{Kind: parts[0], AuthorityID: parts[1], WorkerID: parts[2], PolicyOwnerID: parts[3], PolicyStoreID: parts[4], UserID: j.PrincipalId}
	if !p.ownsJournal(a, j, j.GetReceipt().GetOperationId()) {
		return Principal{}, ErrResultUnavailable
	}
	return p, nil
}
