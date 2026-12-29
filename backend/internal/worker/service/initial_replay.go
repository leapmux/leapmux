package service

import (
	"encoding/json"
	"maps"
	"slices"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const (
	replayReadFailed = leapmuxv1.ReplayFailureReason_REPLAY_FAILURE_REASON_READ_FAILED
	replayRejected   = leapmuxv1.ReplayFailureReason_REPLAY_FAILURE_REASON_DELIVERY_REJECTED
)

// One failure per owner and part keeps the final refusal independent of
// the number of running tools. Other owners can still finish their replay.
func (s *replaySink) failPart(owner string, part leapmuxv1.ReplayFailure_Part, reason leapmuxv1.ReplayFailureReason) {
	for _, failure := range s.failedParts {
		if failure.OwnerId == owner && failure.Part == part {
			return
		}
	}
	s.failedParts = append(s.failedParts, &leapmuxv1.ReplayFailure{OwnerId: owner, Part: part, Reason: reason})
}

func (s *replaySink) sendInitialFrame(resp *leapmuxv1.WatchEventsResponse) error {
	if !s.alive() {
		return channel.ErrTransportGone
	}
	if !fitInitialPage(resp, s.sender.MaxPayloadBudget()) {
		return channel.ErrMessageRejected
	}
	err := broadcastWatchEvent(s.sender, resp)
	if transportDead(err) {
		s.retire(err)
	}
	return err
}

func (s *replaySink) sendInitial(resp *leapmuxv1.WatchEventsResponse) {
	agent := resp.GetAgentEvent()
	tail := agent.GetCatchUpComplete()
	if tail == nil || len(s.failedParts) == 0 {
		if err := s.sendInitialFrame(resp); err == nil || !s.alive() {
			return
		}
		if tail == nil {
			s.recoverInitialPart(resp)
			return
		}
		s.failPart(agent.AgentId, leapmuxv1.ReplayFailure_PART_TAIL, replayRejected)
	}
	tail.FailedParts = s.failedParts
	agent.Event = &leapmuxv1.AgentEvent_InitialReplayFailed{InitialReplayFailed: tail}
	if err := s.sendInitialFrame(resp); err != nil {
		s.retire(err)
	}
}

// Recover only the refused projection, before the browser retires its
// receipt. Pages, options and the queue have dedicated browser reads.
func (s *replaySink) recoverInitialPart(resp *leapmuxv1.WatchEventsResponse) {
	a := resp.GetAgentEvent()
	a.Replay.RecoveryReason = replayRejected
	var part leapmuxv1.ReplayFailure_Part
	switch event := a.Event.(type) {
	case *leapmuxv1.AgentEvent_TodosChanged:
		part = leapmuxv1.ReplayFailure_PART_TODOS
		fragment := &leapmuxv1.AgentEvent_TodosPart{}
		a.Event = fragment
		if s.sendReplayList(resp, event.TodosChanged, contracts.MaxConfigurableMessageSize, func(data []byte) {
			fragment.TodosPart = data
		}) {
			return
		}
	case *leapmuxv1.AgentEvent_BackgroundTasksChanged:
		part = leapmuxv1.ReplayFailure_PART_BACKGROUND_TASKS
		fragment := &leapmuxv1.AgentEvent_BackgroundTasksPart{}
		a.Event = fragment
		if s.sendReplayList(resp, event.BackgroundTasksChanged, contracts.MaxConfigurableMessageSize, func(data []byte) {
			fragment.BackgroundTasksPart = data
		}) {
			return
		}
	case *leapmuxv1.AgentEvent_AgentMessage:
		part = leapmuxv1.ReplayFailure_PART_SESSION_INFO
		if s.recoverSessionInfo(resp, event.AgentMessage) {
			return
		}
	case *leapmuxv1.AgentEvent_InitialPage:
		part = leapmuxv1.ReplayFailure_PART_PAGE
	case *leapmuxv1.AgentEvent_OptionGroupsChanged:
		part = leapmuxv1.ReplayFailure_PART_OPTIONS
	case *leapmuxv1.AgentEvent_InputQueueChanged:
		part = leapmuxv1.ReplayFailure_PART_INPUT_QUEUE
	default:
		part = leapmuxv1.ReplayFailure_PART_TAIL
	}
	s.failPart(a.AgentId, part, replayRejected)
}

// The two snapshots contain repeated message fields. Encode the list
// once, then split it only between rows. The receiver counts the very
// same bytes before merging a part. Only the per-frame budget includes
// the repeated watch envelopes.
func (s *replaySink) sendReplayList(resp *leapmuxv1.WatchEventsResponse, snapshot proto.Message, limit int, set func([]byte)) bool {
	if proto.Size(snapshot) > limit {
		return false
	}
	data, err := proto.Marshal(snapshot)
	if err != nil {
		return false
	}
	origin := resp.GetAgentEvent().Replay
	budget := s.sender.MaxPayloadBudget()
	start := 0
	for offset := 0; offset < len(data); {
		_, _, n := protowire.ConsumeField(data[offset:])
		if n < 0 {
			return false
		}
		end := offset + n
		set(data[start:end])
		origin.ListContinues = end < len(data)
		if budget > 0 && proto.Size(resp) > budget {
			if start == offset {
				return false
			}
			set(data[start:offset])
			origin.ListContinues = true
			if s.sendInitialFrame(resp) != nil {
				return false
			}
			start = offset
			continue
		}
		offset = end
	}
	set(data[start:])
	origin.ListContinues = false
	return s.sendInitialFrame(resp) == nil
}

// Session events already isolate each running tool, tail and permission
// check. A rejected aggregate can still deliver its independent fields.
func (s *replaySink) recoverSessionInfo(resp *leapmuxv1.WatchEventsResponse, message *leapmuxv1.AgentChatMessage) bool {
	if budget := s.sender.MaxPayloadBudget(); budget <= 0 || proto.Size(resp) <= budget {
		return s.sendInitialFrame(resp) == nil
	}
	data, err := msgcodec.Decompress(message.Content, message.ContentCompression)
	var payload struct {
		Info map[string]json.RawMessage `json:"info"`
	}
	if err != nil || json.Unmarshal(data, &payload) != nil || len(payload.Info) == 0 {
		return false
	}
	a := resp.GetAgentEvent()
	complete := true
	for _, key := range slices.Sorted(maps.Keys(payload.Info)) {
		if !s.alive() {
			return false
		}
		raw := payload.Info[key]
		field := sessionInfoEvent(a.AgentId, map[string]any{key: raw})
		if field == nil {
			complete = false
			continue
		}
		a.Event = field.Event
		if key == contracts.SessionInfoKeyRunningTool && proto.Size(resp) > s.sender.MaxPayloadBudget() {
			s.fitToolTail(resp, raw)
		}
		if s.sendInitialFrame(resp) != nil {
			complete = false
		}
	}
	return complete
}

// A tail already represents a suffix. Preserve its span and mark a
// shorter suffix as truncated. Never cut a UTF-8 character in half.
func (s *replaySink) fitToolTail(resp *leapmuxv1.WatchEventsResponse, raw json.RawMessage) {
	var tool map[string]json.RawMessage
	var text string
	if json.Unmarshal(raw, &tool) != nil || json.Unmarshal(tool[contracts.RunningToolFieldOutputTail], &text) != nil {
		return
	}
	a := resp.GetAgentEvent()
	tool[contracts.RunningToolFieldOutputTruncated] = json.RawMessage("true")
	for len(text) > 0 && proto.Size(resp) > s.sender.MaxPayloadBudget() {
		text = text[(len(text)+1)/2:]
		for len(text) > 0 && !utf8.RuneStart(text[0]) {
			text = text[1:]
		}
		tool[contracts.RunningToolFieldOutputTail], _ = json.Marshal(text)
		a.Event = sessionInfoEvent(a.AgentId, map[string]any{contracts.SessionInfoKeyRunningTool: tool}).Event
	}
}
