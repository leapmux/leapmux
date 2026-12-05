package developertools

import (
	"errors"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// A reservation identifies an admitted unit within its principal's namespace.
// Distinct principals may use the same operation UUID.
type unitIdentity struct {
	authority string
	principal string
	operation string
	unit      string
}

type reservations struct {
	held       map[string]unitIdentity
	successors map[unitIdentity]unitIdentity
}

// recoverReservations uses only transfers that a destination accepted before
// publishing the journal. A stale unit in the original intent cannot fence its
// predecessor when another unit in the same operation succeeds.
func recoverReservations(journals []*leapmuxv1.SetupJournal) (*reservations, error) {
	index := &reservations{held: make(map[string]unitIdentity), successors: make(map[unitIdentity]unitIdentity)}
	units := make(map[unitIdentity]*leapmuxv1.SetupJournalUnit)
	localIDs := map[string]unitIdentity{}
	for _, j := range journals {
		for _, u := range j.GetUnits() {
			k := unitIdentity{j.AuthorityId, j.PrincipalId, j.GetReceipt().GetOperationId(), u.GetUnitId()}
			localIDs[reservationID(k)] = k
		}
	}
	for _, j := range journals {
		if j.GetAuthorityId() == "" || j.GetPrincipalId() == "" || !canonicalUUID(j.GetReceipt().GetOperationId()) {
			return nil, errors.New("cannot identify the owner of a setup journal")
		}
		for _, u := range j.Units {
			id := unitIdentity{j.AuthorityId, j.PrincipalId, j.Receipt.OperationId, u.GetUnitId()}
			if u.GetUnitId() == "" || units[id] != nil {
				return nil, errors.New("invalid or duplicate journal unit")
			}
			units[id] = u
			switch u.ReservationState {
			case leapmuxv1.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED:
				if len(u.PhysicalReservationKeys) > 0 || u.AcceptedPredecessor != nil {
					return nil, errors.New("a rejected journal unit contains an accepted transfer")
				}
			case leapmuxv1.SetupReservationState_SETUP_RESERVATION_STATE_HELD, leapmuxv1.SetupReservationState_SETUP_RESERVATION_STATE_RECONCILED:
				if pred := u.AcceptedPredecessor; pred != nil {
					old := unitIdentity{id.authority, id.principal, pred.OperationId, pred.UnitId}
					if local := j.GetLocalReconciliation(); local != nil {
						source, ok := localIDs[local.ReservationId]
						if !ok || source.operation != pred.OperationId || source.unit != pred.UnitId || u.GetOrphanEvidence() == nil {
							return nil, errors.New("local reconciliation has no verified predecessor")
						}
						old = source
					}
					if _, ok := index.successors[old]; ok {
						return nil, errors.New("two journal units claim the same predecessor")
					}
					index.successors[old] = id
				}
			default:
				return nil, errors.New("unknown journal reservation state")
			}
		}
	}
	for old, next := range index.successors {
		prior := units[old]
		if prior == nil || prior.ReservationState == leapmuxv1.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED {
			return nil, errors.New("the predecessor never held a reservation")
		}
		keys := make(map[string]bool, len(units[next].PhysicalReservationKeys))
		for _, key := range units[next].PhysicalReservationKeys {
			keys[key] = true
		}
		for _, key := range prior.PhysicalReservationKeys {
			if !keys[key] {
				return nil, errors.New("the successor did not retain a predecessor reservation")
			}
		}
	}
	// Visit each transfer once. A cycle is corrupt and cannot release a key.
	finished := make(map[unitIdentity]bool)
	for start := range index.successors {
		if finished[start] {
			continue
		}
		var chain []unitIdentity
		visiting := make(map[unitIdentity]bool)
		for id := start; !finished[id]; {
			if units[id] == nil || visiting[id] {
				return nil, errors.New("incomplete or cyclic setup transfer")
			}
			visiting[id] = true
			chain = append(chain, id)
			next, ok := index.successors[id]
			if !ok {
				break
			}
			id = next
		}
		for _, id := range chain {
			finished[id] = true
		}
	}
	for id, unit := range units {
		if _, transferred := index.successors[id]; transferred || unit.ReservationState != leapmuxv1.SetupReservationState_SETUP_RESERVATION_STATE_HELD {
			continue
		}
		for _, key := range unit.PhysicalReservationKeys {
			if _, ok := index.held[key]; ok || key == "" {
				return nil, fmt.Errorf("invalid or competing physical reservation in unit %s", id.unit)
			}
			index.held[key] = id
		}
	}
	return index, nil
}
