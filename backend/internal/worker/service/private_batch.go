package service

import (
	"context"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	privateBatchCount = 128
	privateBatchBytes = 48 << 10
)

type privateBatchSender struct {
	checkpoint   *privateCheckpoint
	ctx          context.Context
	send         func(context.Context, *leapmuxv1.WorkerPrivateEvent) error
	rev, ack     uint64
	budget       int
	catalogs     map[leapmuxv1.AgentProvider]bool
	batch        *leapmuxv1.WorkerStateBatch
	header, body int
}

func (s *privateBatchSender) begin(base string) {
	s.catalogs = make(map[leapmuxv1.AgentProvider]bool)
	s.batch = &leapmuxv1.WorkerStateBatch{BaseCheckpointId: &base}
	s.header = proto.Size(&leapmuxv1.WorkerPrivateEvent{Rev: s.rev, AckedClientSeq: s.ack})
	s.body = proto.Size(s.batch)
}

func (s *privateBatchSender) flush() error {
	if s.body == 0 {
		return nil
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	evt := &leapmuxv1.WorkerPrivateEvent{Rev: s.rev, AckedClientSeq: s.ack, Payload: &leapmuxv1.WorkerPrivateEvent_StateBatch{StateBatch: s.batch}}
	if s.budget > 0 && proto.Size(evt) > s.budget {
		return channel.ErrMessageRejected
	}
	if err := s.send(s.ctx, evt); err != nil {
		return err
	}
	s.batch = &leapmuxv1.WorkerStateBatch{}
	s.body = 0
	return nil
}

// Both repeated fields and the outer batch have one-byte tags. Include
// the outer length again for each candidate because its varint can grow.
func (s *privateBatchSender) reserve(message proto.Message) error {
	n := 1 + protowire.SizeBytes(proto.Size(message))
	total := s.header + 1 + protowire.SizeBytes(s.body+n)
	if len(s.batch.Updates) >= privateBatchCount || total > privateBatchBytes || (s.budget > 0 && total > s.budget) {
		if err := s.flush(); err != nil {
			return err
		}
	}
	s.body += n
	return nil
}

func (s *privateBatchSender) add(u *leapmuxv1.WorkerStateUpdate) error {
	if agent := u.GetAgentState(); agent != nil {
		if !s.catalogs[agent.Provider] {
			catalog := &leapmuxv1.ProviderPresets{Provider: agent.Provider, Presets: agent.PermissionPresets}
			if err := s.reserve(catalog); err != nil {
				return err
			}
			s.batch.Catalogs = append(s.batch.Catalogs, catalog)
			s.catalogs[agent.Provider] = true
		}
		// Copy only the level's fields. Presets stay shared by the authorized
		// snapshot, including when it becomes a reconnect baseline.
		level := &leapmuxv1.AgentStateLevel{}
		fields := agent.ProtoReflect()
		fields.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
			if field.Name() != "permission_presets" {
				level.ProtoReflect().Set(field, value)
			}
			return true
		})
		u = &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: level}}
	}
	// A complete controls level can span several application messages.
	// Split only between requests. The receiver replaces the list atomically.
	if controls := u.GetAgentControls(); controls != nil && s.budget > 0 {
		size := s.header + 1 + protowire.SizeBytes(1+protowire.SizeBytes(proto.Size(u)))
		if size > s.budget && len(controls.Requests) > 1 {
			mid := len(controls.Requests) / 2
			if err := s.add(controlPart(controls.AgentId, controls.Requests[:mid], true)); err != nil {
				return err
			}
			return s.add(controlPart(controls.AgentId, controls.Requests[mid:], controls.MoreRequests))
		}
	}
	if err := s.reserve(u); err != nil {
		return err
	}
	s.batch.Updates = append(s.batch.Updates, u)
	return nil
}

func controlPart(id string, requests []*leapmuxv1.AgentControlRequest, more bool) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentControls{
		AgentControls: &leapmuxv1.AgentControlsState{AgentId: id, Requests: requests, MoreRequests: more},
	}}
}

func (s *privateEventSubscriber) authorized(u *leapmuxv1.WorkerStateUpdate) bool {
	key, ok := classifyWorkerStateUpdate(u)
	return ok && s.matchesStateUpdate(key.domain, u)
}

func privateRemoval(u *leapmuxv1.WorkerStateUpdate) *leapmuxv1.WorkerStateUpdate {
	switch x := u.GetUpdate().(type) {
	case *leapmuxv1.WorkerStateUpdate_AgentRemoved, *leapmuxv1.WorkerStateUpdate_TerminalRemoved, *leapmuxv1.WorkerStateUpdate_TabPayloadRevoked:
		return u
	case *leapmuxv1.WorkerStateUpdate_AgentState:
		return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AgentRemoved{AgentRemoved: &leapmuxv1.AgentStateRemoved{AgentId: x.AgentState.AgentId}}}
	case *leapmuxv1.WorkerStateUpdate_TerminalState:
		return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TerminalRemoved{TerminalRemoved: &leapmuxv1.TerminalStateRemoved{TerminalId: x.TerminalState.TerminalId, IsQuake: x.TerminalState.IsQuake}}}
	case *leapmuxv1.WorkerStateUpdate_TabPayloadRegistered:
		kind, err := tabPayloadType(x.TabPayloadRegistered.Payload)
		if err != nil {
			return nil
		}
		return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRevoked{TabPayloadRevoked: &leapmuxv1.TabPayloadRevoked{TabId: x.TabPayloadRegistered.TabId, TabType: kind}}}
	case *leapmuxv1.WorkerStateUpdate_TabStatusChanged:
		return tabStatusChangedUpdate(x.TabStatusChanged.TabType, x.TabStatusChanged.TabId, nil)
	default:
		return nil
	}
}

func (s *privateEventSubscriber) sendPrivateSnapshot(sender *privateBatchSender, opts PrivateSubscribeOptions, read func() (PrivateSnapshotResult, error), base *privateCheckpoint) (PrivateSnapshotResult, error) {
	var early *leapmuxv1.WorkerStateUpdate
	var earlyKey privateStateKey
	if base == nil {
		sender.begin("")
	}
	if opts.PriorityTabID != "" && opts.ReadPriority != nil && base == nil {
		if u := opts.ReadPriority(sender.ctx); s.authorized(u) {
			early = u
			earlyKey, _ = classifyWorkerStateUpdate(u)
			if err := sender.add(u); err != nil {
				return PrivateSnapshotResult{}, err
			}
			if err := sender.flush(); err != nil {
				return PrivateSnapshotResult{}, err
			}
		}
	}
	if err := sender.ctx.Err(); err != nil {
		return PrivateSnapshotResult{}, err
	}
	snap, err := read()
	if err != nil {
		return snap, err
	}
	updates, next, baseID := s.snapshotChanges(opts, snap, base)
	sender.checkpoint = next
	if base != nil {
		sender.begin(baseID)
	}
	var primary, related, rest []*leapmuxv1.WorkerStateUpdate
	for _, u := range updates {
		key, _ := classifyWorkerStateUpdate(u)
		if early != nil && key == earlyKey {
			equal := proto.Equal(early, u)
			early = nil
			if equal {
				continue
			}
		}
		id := opts.PriorityTabID
		switch {
		case u.GetWorkerIdentity() != nil || id != "" && (u.GetAgentState().GetAgentId() == id || u.GetTerminalState().GetTerminalId() == id || u.GetTabPayloadRegistered().GetTabId() == id):
			primary = append(primary, u)
		case id != "" && (u.GetAgentControls().GetAgentId() == id || u.GetTabAttention().GetTab().GetTabId() == id):
			related = append(related, u)
		default:
			rest = append(rest, u)
		}
	}
	if early != nil && (early.GetTabPayloadRegistered() == nil || !snap.priorityPayloadPresent) {
		removed := privateRemoval(early)
		if !s.authorized(removed) {
			return snap, fmt.Errorf("cannot reconcile the priority tab")
		}
		primary = append(primary, removed)
	}
	for _, group := range [][]*leapmuxv1.WorkerStateUpdate{primary, related, rest} {
		for _, u := range group {
			if err := sender.add(u); err != nil {
				return snap, err
			}
		}
	}
	return snap, sender.flush()
}
