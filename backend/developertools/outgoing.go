package developertools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

type OutgoingDestination struct {
	DestinationID   string `json:"destinationId"`
	RecoveryScopeID string `json:"recoveryScopeId,omitempty"`
	WorkerID        string `json:"workerId,omitempty"`
	OperationID     string `json:"operationId"`
	Route           string `json:"route"`
	Admission       string `json:"admission"`
}

type OutgoingBatch struct {
	BatchID      string                `json:"batchId"`
	AuthorityID  string                `json:"authorityId"`
	Destinations []OutgoingDestination `json:"destinations"`
}

func validateOutgoing(b OutgoingBatch) error {
	if !canonicalUUID(b.BatchID) || strings.TrimSpace(b.AuthorityID) == "" || len(b.Destinations) == 0 {
		return errors.New("incomplete outgoing setup batch")
	}
	ops := map[string]bool{}
	locations := map[string]bool{}
	for _, d := range b.Destinations {
		if d.DestinationID == "" || !canonicalUUID(d.OperationID) || ops[d.OperationID] {
			return errors.New("missing or duplicate outgoing setup operation")
		}
		ops[d.OperationID] = true
		if d.Route != "local" {
			u, err := url.Parse(d.Route)
			if err != nil || d.WorkerID == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
				return errors.New("invalid outgoing Worker route")
			}
			switch u.Scheme {
			case "http", "https":
				if u.Host == "" {
					return errors.New("missing outgoing Hub host")
				}
			case "unix", "npipe":
			default:
				return errors.New("unknown outgoing Hub route")
			}
		} else if d.WorkerID != "" {
			return errors.New("a local outgoing setup cannot specify a Worker")
		}
		k := digestParts(d.Route, d.WorkerID, d.DestinationID)
		if locations[k] {
			return errors.New("duplicate outgoing destination")
		}
		locations[k] = true
		switch d.Admission {
		case "unknown", "admitted", "retired", "rejected":
		default:
			return errors.New("invalid setup admission state")
		}
	}
	return nil
}

func (h *Host) outgoingAccount(ctx context.Context, authority string) (Account, error) {
	a, p, err := h.destination(ctx)
	if err != nil {
		return a, err
	}
	if p.Kind != "local" || strings.TrimSpace(authority) == "" {
		return a, errors.New("outgoing setup history requires a local CLI authority")
	}
	return a, nil
}
func outgoingPath(a Account, id string) string {
	return filepath.Join(outgoingDirectory(a), id+".json")
}

func outgoingDirectory(a Account) string {
	return filepath.Join(a.stateRoot(), "outgoing")
}

func outgoingBatches(ctx context.Context, a Account, authority string) ([]OutgoingBatch, error) {
	dir, err := privateParent(outgoingPath(a, "listing"), false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.parent.close()
	names, err := dir.parent.dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	var out []OutgoingBatch
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id, ok := strings.CutSuffix(name, ".json")
		if !ok {
			continue
		}
		if !canonicalUUID(id) {
			return nil, errors.New("outgoing setup history contains an invalid record name")
		}
		raw, err := readPrivateBytes(outgoingPath(a, id))
		if err != nil {
			return nil, err
		}
		var b OutgoingBatch
		if err = json.Unmarshal(raw, &b); err != nil || b.BatchID != id {
			return nil, errors.New("outgoing setup history contains a damaged record")
		}
		if authority != "" && b.AuthorityID != authority {
			continue
		}
		if err := validateOutgoing(b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, dir.check()
}

func (h *Host) ListOutgoing(ctx context.Context, authorityID string) ([]OutgoingBatch, error) {
	a, err := h.outgoingAccount(ctx, authorityID)
	if err != nil {
		return nil, err
	}
	if authorityID != "local" {
		return outgoingBatches(ctx, a, authorityID)
	}
	batches, err := outgoingBatches(ctx, a, "")
	if err != nil {
		return nil, err
	}
	for i := range batches {
		batches[i].Destinations = slices.DeleteFunc(batches[i].Destinations, func(d OutgoingDestination) bool {
			return !localOutgoingMember(a, d)
		})
	}
	return slices.DeleteFunc(batches, func(b OutgoingBatch) bool { return len(b.Destinations) == 0 }), nil
}

func localOutgoingMember(a Account, d OutgoingDestination) bool {
	return d.Route == "local" && d.DestinationID == a.destinationID()
}

// UncertainOutgoing returns pending dispatches that affect this CLI authority.
// A local dispatch belongs to the OS account, including when its batch used a
// Hub authority. Worker dispatches remain scoped to the initiating authority.
func (h *Host) UncertainOutgoing(ctx context.Context, authorityID string) ([]OutgoingDestination, error) {
	a, err := h.outgoingAccount(ctx, authorityID)
	if err != nil {
		return nil, err
	}
	batches, err := outgoingBatches(ctx, a, "")
	if err != nil {
		return nil, err
	}
	return uncertainOutgoing(batches, authorityID), nil
}

func uncertainOutgoing(batches []OutgoingBatch, authorityID string) []OutgoingDestination {
	var pending []OutgoingDestination
	for _, batch := range batches {
		for _, destination := range batch.Destinations {
			if destination.Admission == "unknown" && (destination.Route == "local" || batch.AuthorityID == authorityID) {
				pending = append(pending, destination)
			}
		}
	}
	return pending
}

func (h *Host) SaveOutgoing(ctx context.Context, batch OutgoingBatch) error {
	if err := validateNewOutgoing(batch); err != nil {
		return err
	}
	a, err := h.outgoingAccount(ctx, batch.AuthorityID)
	if err != nil {
		return err
	}
	return saveOutgoing(ctx, a, batch, nil)
}

// SaveOutgoingForLocalApply saves the batch before any dispatch. Its returned
// function applies the exact local review with the recorded parent identities,
// or reports the observation error for a local operation rejected before dispatch.
func (h *Host) SaveOutgoingForLocalApply(ctx context.Context, batch OutgoingBatch, raw *pb.ApplySetupRequest) (func(context.Context) (*pb.ApplySetupResponse, error), error) {
	if err := validateNewOutgoing(batch); err != nil {
		return nil, err
	}
	s, req, err := h.prepareApplyRequest(ctx, raw)
	if err != nil {
		return nil, err
	}
	if s.principal.Kind != "local" {
		return nil, errors.New("outgoing setup history requires a local CLI authority")
	}
	localIndex := slices.IndexFunc(batch.Destinations, func(d OutgoingDestination) bool {
		return localOutgoingMember(s.account, d) && d.OperationID == req.OperationId && d.RecoveryScopeID == req.RecoveryScopeId
	})
	if localIndex < 0 {
		return nil, errors.New("the outgoing batch does not contain the reviewed local operation")
	}
	prior, observationErr := h.planBeforeCreatingSetupDirectory(ctx, s, req.Intent, outgoingDirectory(s.account))
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if observationErr != nil {
		batch.Destinations = slices.Clone(batch.Destinations)
		batch.Destinations[localIndex].Admission = "rejected"
	}
	directories := applyDirectoryEvidence{prior: prior}
	if err := saveOutgoing(ctx, s.account, batch, directories.recordCreatedDirectory); err != nil {
		return nil, err
	}
	return func(ctx context.Context) (*pb.ApplySetupResponse, error) {
		if observationErr != nil {
			return nil, observationErr
		}
		current, err := h.journalStore(ctx, req.Intent.DestinationId)
		if err != nil {
			return nil, err
		}
		if current != s {
			return nil, ErrReviewChanged
		}
		return h.applyPrepared(ctx, current, req, directories)
	}, nil
}

func validateNewOutgoing(batch OutgoingBatch) error {
	if err := validateOutgoing(batch); err != nil {
		return err
	}
	for _, d := range batch.Destinations {
		if d.Admission != "unknown" {
			return errors.New("a new setup batch requires unconfirmed admissions")
		}
	}
	return nil
}

func saveOutgoing(ctx context.Context, a Account, batch OutgoingBatch, record func(*pb.SetupCreatedDirectory)) error {
	return withTrackedAccountLock(ctx, a, record, func() error {
		current, e := outgoingBatches(ctx, a, "")
		if e != nil {
			return e
		}
		prior := map[string]bool{}
		unknown := map[string]string{}
		for _, d := range uncertainOutgoing(current, batch.AuthorityID) {
			unknown[digestParts(d.DestinationID, d.WorkerID, d.Route)] = d.OperationID
		}
		for _, b := range current {
			if b.AuthorityID != batch.AuthorityID {
				continue
			}
			for _, d := range b.Destinations {
				prior[d.OperationID] = true
			}
		}
		for _, d := range batch.Destinations {
			if op := unknown[digestParts(d.DestinationID, d.WorkerID, d.Route)]; op != "" {
				return fmt.Errorf("confirm or retire pending operation %s before dispatching another setup request", op)
			}
			if prior[d.OperationID] {
				return ErrOperationConflict
			}
		}
		data, e := json.Marshal(batch)
		if e != nil {
			return e
		}
		return savePrivateBytesTrackingParents(outgoingPath(a, batch.BatchID), data, true, record)
	})
}
func (h *Host) ConfirmOutgoing(ctx context.Context, authorityID, batchID, operationID, admission string) error {
	if !canonicalUUID(batchID) || !canonicalUUID(operationID) || admission != "admitted" && admission != "retired" && admission != "rejected" {
		return errors.New("invalid setup admission confirmation")
	}
	a, err := h.outgoingAccount(ctx, authorityID)
	if err != nil {
		return err
	}
	return withAccountLock(ctx, a, func() error {
		batchAuthority := authorityID
		if authorityID == "local" {
			batchAuthority = ""
		}
		list, e := outgoingBatches(ctx, a, batchAuthority)
		if e != nil {
			return e
		}
		for _, b := range list {
			if b.BatchID != batchID {
				continue
			}
			for i, d := range b.Destinations {
				if d.OperationID != operationID || authorityID == "local" && !localOutgoingMember(a, d) {
					continue
				}
				if d.Admission == admission {
					return nil
				}
				if d.Admission != "unknown" {
					return ErrOperationConflict
				}
				b.Destinations[i].Admission = admission
				data, e := json.Marshal(b)
				if e != nil {
					return e
				}
				return savePrivateBytes(outgoingPath(a, b.BatchID), data, false)
			}
		}
		return ErrResultUnavailable
	})
}
