package computer

import (
	"context"
	"fmt"

	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
)

// The requests that read the desktop. Nobody reads it during Private Entry or a pause.

// Inspect reads the desktop or the list of its displays, windows or applications.
// Refuses when policy == OFF, PrivateEntry is active, or session is AWAITING_HANDBACK.
//
// byAgent is the tab of the agent that gets the reply. It is empty for a user, and for a
// reply that no agent sees.
func (m *Manager) Inspect(ctx context.Context, req *leapmuxv1.InspectComputerRequest, byAgent string) (*leapmuxv1.InspectComputerResponse, error) {
	if req == nil || !tabcreation.ValidTabID(req.GetTabId()) {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "invalid tab_id")
	}
	if req.GetQuery() == nil {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "the query is missing")
	}
	// A handback during the request can be newer than the screen of the reply.
	turn := m.controlTurnOf(req.GetTabId())
	resp, _, err := m.callInspectable(ctx, inspection(req.GetTabId(), req.GetExpectedSessionGeneration()), func(generation uint64) *computeripcv1.IpcEnvelope {
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_Inspect{
			Inspect: &computeripcv1.InspectRequest{TabId: req.GetTabId(), SessionGeneration: generation, Req: req},
		}}
	}, func(s *computerSession, reply *computeripcv1.IpcEnvelope) {
		if byAgent != "" && readsTheScreen(req) && answers(req, reply.GetInspectResp().GetResp()) {
			s.keepReadLocked(byAgent, turn)
		}
	})
	if err != nil {
		return nil, err
	}
	out := resp.GetInspectResp().GetResp()
	if !answers(req, out) {
		return nil, newDomainError(codes.Internal, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE, "the Computer companion gave a reply that this Worker cannot read")
	}
	return out, nil
}

// answers reports whether resp holds the result of the query of req. They have the same
// name. A companion of another version can give another result, or none, and that must not
// look like an empty desktop.
func answers(req *leapmuxv1.InspectComputerRequest, resp *leapmuxv1.InspectComputerResponse) bool {
	query := req.ProtoReflect().WhichOneof(req.ProtoReflect().Descriptor().Oneofs().ByName("query"))
	result := resp.ProtoReflect().WhichOneof(resp.ProtoReflect().Descriptor().Oneofs().ByName("result"))
	return query != nil && result != nil && query.Name() == result.Name()
}

// HitTest finds the element at a point for Point & Ask.
func (m *Manager) HitTest(ctx context.Context, req *leapmuxv1.HitTestComputerElementRequest) (*leapmuxv1.HitTestComputerElementResponse, error) {
	if req == nil || !tabcreation.ValidTabID(req.GetTabId()) {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "invalid tab_id")
	}
	var pick *leapmuxv1.ComputerPick
	_, _, err := m.callInspectable(ctx, inspection(req.GetTabId(), req.GetExpectedSessionGeneration()), func(generation uint64) *computeripcv1.IpcEnvelope {
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_HitTest{
			HitTest: &computeripcv1.HitTestRequest{TabId: req.GetTabId(), SessionGeneration: generation, Req: req},
		}}
	}, func(s *computerSession, reply *computeripcv1.IpcEnvelope) {
		if pick = reply.GetHitTestResp().GetPick(); pick != nil {
			m.completePickLocked(s, pick)
		}
	})
	if err != nil {
		return nil, err
	}
	if pick == nil {
		return nil, newDomainError(codes.NotFound, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "no element found at target coordinates")
	}
	return &leapmuxv1.HitTestComputerElementResponse{Pick: pick}, nil
}

// completePickLocked adds to a pick of the companion what only the Worker knows.
func (m *Manager) completePickLocked(s *computerSession, pick *leapmuxv1.ComputerPick) {
	m.nextPickID++
	pick.PickId = fmt.Sprintf("pick-%d-%d", s.generation, m.nextPickID)
	pick.SessionGeneration = s.generation
	pick.CapturedAtUnixMs = m.clock.Now().UnixMilli()
	pick.Block = FormatPickBlock(s.tabID, pick)
}

// SetPicker starts Point & Ask on a Computer tab, or stops the activation of the
// request. A stop for another activation has no effect, because another client can have
// started that one.
func (m *Manager) SetPicker(ctx context.Context, req *leapmuxv1.SetComputerPickerRequest) (*leapmuxv1.ComputerState, error) {
	if req == nil || !tabcreation.ValidTabID(req.GetTabId()) {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "invalid tab_id")
	}
	// Each state permits the end of a pick.
	needs := admission{tabID: req.GetTabId(), allowPaused: true, allowPrivateEntry: true}
	if req.GetActive() {
		needs = admission{tabID: req.GetTabId(), policy: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE}
	}
	m.mu.Lock()
	s, err := m.admitLocked(needs)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if req.GetActive() {
		s.pickerActivationID = req.GetActivationId()
		if s.pickerActivationID == "" {
			s.pickerActivationID = fmt.Sprintf("pick-act-%d", m.clock.Now().UnixMilli())
		}
	} else {
		if s.pickerActivationID == "" || s.pickerActivationID != req.GetActivationId() {
			defer m.mu.Unlock()
			return m.stateSnapshotLocked(s, "", false), nil
		}
		s.pickerActivationID = ""
	}
	m.broadcastStateLocked(s)
	out := m.stateSnapshotLocked(s, "", false)
	m.mu.Unlock()
	return out, nil
}

// inspection is what a request that reads the desktop needs.
func inspection(tabID string, expectedGeneration uint64) admission {
	return admission{tabID: tabID, policy: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE, generation: expectedGeneration}
}

func (m *Manager) requireInspectable(needs admission) (*companionConn, uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.admitLocked(needs)
	if err != nil {
		return nil, 0, err
	}
	if m.companion == nil {
		return nil, 0, companionUnavailable("computer companion is not connected")
	}
	return m.companion, s.generation, nil
}

// callInspectable sends a request that reads the desktop, and returns the reply only
// when the session still permits it. A disable, Private Entry or a pause
// can end the permission while the companion works, and the reply
// then holds content that nobody may read. keep, when it is not nil, runs under m.mu
// in the same section as that check. Each reply with content of the desktop goes
// through this function.
func (m *Manager) callInspectable(ctx context.Context, needs admission, request func(generation uint64) *computeripcv1.IpcEnvelope, keep func(*computerSession, *computeripcv1.IpcEnvelope)) (*computeripcv1.IpcEnvelope, uint64, error) {
	comp, generation, err := m.requireInspectable(needs)
	if err != nil {
		return nil, 0, err
	}
	needs.generation, needs.companion = generation, comp
	reply, err := comp.callAdmitted(ctx, request(generation), func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		_, err := m.admitLocked(needs)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.admitLocked(needs)
	if err != nil {
		return nil, 0, err
	}
	if keep != nil {
		keep(s, reply)
	}
	return reply, generation, nil
}
