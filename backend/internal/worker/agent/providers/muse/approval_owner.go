package muse

import (
	"encoding/json"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// approvalFrame holds the fields of an approval frame that the Worker reads to route the
// approval and to follow its review.
type approvalFrame struct {
	ApprovalID     string          `json:"approvalId"`
	SessionID      string          `json:"sessionId"`
	Subject        json.RawMessage `json:"subject"`
	JudgeEscalated bool            `json:"judgeEscalated"`
	ResolvedBy     string          `json:"resolvedBy"`
	Change         struct {
		Kind string `json:"kind"`
	} `json:"change"`
	SubagentOrigin struct {
		ChildSessionID string `json:"childSessionId"`
	} `json:"subagentOrigin"`
}

// readApprovalFrame reads the fields of an approval frame. A field of another type reads
// as absent, and so does a subject that is no object.
func readApprovalFrame(params json.RawMessage) approvalFrame {
	var frame approvalFrame
	_ = json.Unmarshal(params, &frame)
	if _, ok := providerkit.RawObject(frame.Subject); !ok {
		frame.Subject = nil
	}
	return frame
}

// approvalOwnerLocked returns the session that owns an approval which the session
// sessionID raised: the session whose tab shows the approval, whose state follows it,
// and whose transcript records its verdicts and its answer.
//
// Muse 1.5.0 raises the approval of a child session on the approval plane of its parent:
// the frame states the session of the parent, and subagentOrigin states the child. The
// child owns that approval, as it owns an approval that it raises in its own session, so
// its tab shows the approval beside the tool call that waits for it. The answer still
// decides the approval on the plane of the parent, because nativeControlReply addresses
// the session that the frame states.
//
// The first frame of an approval chooses its owner, and each later frame keeps that
// owner until the approval resolves. The banner, its next stage, the answer of a person,
// and the settlement then reach one tab. An answer states no subagentOrigin, so only
// the chosen owner routes it. A child that the Worker does not know yet at the first
// frame leaves the approval with the parent, which showed every such approval before
// this routing. An owner that retired hands a later frame back to the parent, where a
// person can still answer it. The caller holds stateMu.
func (a *Agent) approvalOwnerLocked(sessionID string, state *sessionState, frame approvalFrame) (string, *sessionState) {
	if frame.ApprovalID == "" {
		return sessionID, state
	}
	ownerID, chosen := state.childApprovals[frame.ApprovalID]
	if !chosen {
		childID := frame.SubagentOrigin.ChildSessionID
		if childID == "" || childID == sessionID {
			return sessionID, state
		}
		ownerID = sessionID
		if a.currentSessionState(childID, a.sessions[childID]) {
			ownerID = childID
		}
		if state.childApprovals == nil {
			state.childApprovals = make(map[string]string)
		}
		state.childApprovals[frame.ApprovalID] = ownerID
	}
	if owner := a.sessions[ownerID]; ownerID != sessionID && a.currentSessionState(ownerID, owner) {
		return ownerID, owner
	}
	return sessionID, state
}

// resolveApproval ends an approval that an approval/resolved frame resolves: the review
// of the model, the control that a person saw, and the owner that the approval kept.
func (a *Agent) resolveApproval(line *providerkit.ParsedLine, state *sessionState) {
	frame := readApprovalFrame(line.Params)
	a.stateMu.Lock()
	sessionID, owner := a.approvalOwnerLocked(frame.SessionID, state, frame)
	delete(state.childApprovals, frame.ApprovalID)
	a.stateMu.Unlock()
	a.endJudgeReview(line.Raw, frame, sessionID, owner)
	a.settleControl(line, sessionID, owner)
}
