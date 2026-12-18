package muse

import (
	"encoding/json"
	"log/slog"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The model of the :auto-review profile reviews an approval before any person sees it.
// Muse 1.5.0 reports the review in these frames:
//
//   - approval/reviewing starts the review and states the subject of the approval.
//   - approval/updated reports the progress, with change.kind reviewStarted and then
//     reviewCompleted.
//   - A verdict ends the review. An approval/resolved frame by llmJudge approves or
//     refuses the action. An approval/request and an approval/requested frame, both
//     with judgeEscalated, ask a person.
//
// The Worker records each verdict as one transcript row. The approval/resolved frame
// omits the subject, so the row carries the subject from the review frames.

// The verdicts that a transcript row records. Each one is a part of the idempotency
// key of its row.
const (
	judgeVerdictEscalated = "escalated"
	judgeVerdictResolved  = "resolved"
)

// judgeReview is one approval that the model of the :auto-review profile reviews.
type judgeReview struct {
	// subject is the subject that the review frames stated. It is nil when the Worker
	// saw no such frame, as after a restart.
	subject json.RawMessage
	// escalated states that a person answers the approval now, so publishControl
	// publishes its frames.
	escalated bool
}

// reportsReviewProgress reports whether an approval/updated frame states the progress
// of the review model.
func (frame approvalFrame) reportsReviewProgress() bool {
	return frame.Change.Kind == approvalChangeReviewStarted || frame.Change.Kind == approvalChangeReviewCompleted
}

// startJudgeReviewLocked returns the review of an approval, and starts one when none
// runs. The caller holds stateMu.
func (state *sessionState) startJudgeReviewLocked(approvalID string, subject json.RawMessage) *judgeReview {
	if review := state.judgeReviews[approvalID]; review != nil {
		return review
	}
	if state.judgeReviews == nil {
		state.judgeReviews = make(map[string]*judgeReview)
	}
	review := &judgeReview{subject: subject}
	state.judgeReviews[approvalID] = review
	return review
}

// beginJudgeReview starts the review of the approval that an approval/reviewing frame
// states, in the session that owns the approval (approvalOwnerLocked).
func (a *Agent) beginJudgeReview(line *providerkit.ParsedLine, state *sessionState) {
	frame := readApprovalFrame(line.Params)
	if frame.ApprovalID == "" {
		return
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	_, owner := a.approvalOwnerLocked(frame.SessionID, state, frame)
	owner.startJudgeReviewLocked(frame.ApprovalID, frame.Subject)
}

// applyJudgeControlLocked applies a frame that publishControl received to the review of
// its approval. It reports progress when the frame only states the progress of the
// review, which no person answers. It returns the review whose escalation the frame
// states for the first time, so the caller records that verdict.
//
// A frame that reports review progress starts a review that the Worker missed, so no
// banner shows while the model reviews. A request of an approval under review hands the
// approval to a person even when it states no escalation, and then the frames of that
// approval reach that person. The caller holds stateMu.
func (state *sessionState) applyJudgeControlLocked(method string, frame approvalFrame) (progress bool, escalation *judgeReview) {
	if frame.ApprovalID == "" {
		return false, nil
	}
	review := state.judgeReviews[frame.ApprovalID]
	if method == contracts.MuseMethodApprovalUpdated {
		if review == nil && frame.reportsReviewProgress() {
			state.startJudgeReviewLocked(frame.ApprovalID, frame.Subject)
			return true, nil
		}
		return review != nil && !review.escalated, nil
	}
	if review != nil && review.escalated {
		return false, nil
	}
	if !frame.JudgeEscalated {
		if review != nil {
			review.escalated = true
		}
		return false, nil
	}
	// The escalation frame states its own subject, so a review that starts here
	// carries none.
	review = state.startJudgeReviewLocked(frame.ApprovalID, nil)
	review.escalated = true
	return false, review
}

// endJudgeReview ends the review of the approval that an approval/resolved frame
// settles, in the session that owns the approval, and records the verdict when the
// review model decided the approval. A verdict whose review the Worker missed still gets
// its row, without a subject.
func (a *Agent) endJudgeReview(raw []byte, frame approvalFrame, sessionID string, state *sessionState) {
	if frame.ApprovalID == "" {
		return
	}
	a.stateMu.Lock()
	review := state.judgeReviews[frame.ApprovalID]
	delete(state.judgeReviews, frame.ApprovalID)
	a.stateMu.Unlock()
	if frame.ResolvedBy != approvalResolvedByJudge {
		return
	}
	var subject json.RawMessage
	if review != nil {
		subject = review.subject
	}
	a.persistJudgeVerdict(raw, frame.ApprovalID, sessionID, state, judgeVerdictResolved, subject)
}

// persistJudgeVerdict records one verdict of the review model as a transcript row of the
// session that owns the approval (approvalOwnerLocked): the native frame, marked with the
// review that the verdict ends. The mark tells the browser that the row is a verdict,
// and it carries the subject when the Worker knows it.
//
// The row is a message of its own, not a member of a notification thread. A thread
// merges the supplements of its members by top-level field, so a second verdict would
// replace the subject of the first.
func (a *Agent) persistJudgeVerdict(raw []byte, approvalID, sessionID string, state *sessionState, verdict string, subject json.RawMessage) {
	review := make(map[string]json.RawMessage)
	if len(subject) > 0 {
		review["subject"] = subject
	}
	supplement, err := json.Marshal(map[string]any{contracts.MuseSupplementFieldReview: review})
	if err != nil {
		slog.Error("encode the review of a Muse verdict", "error", err)
		return
	}
	a.stateMu.Lock()
	current := a.currentSessionState(sessionID, state)
	a.stateMu.Unlock()
	if !current {
		return
	}
	content := agent.MessageContent{Original: slices.Clone(raw), Supplemental: supplement, AgentSessionID: sessionID, IdempotencyKey: "muse:review:" + verdict + ":" + approvalID}
	if err := state.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{}); agent.OutputFailed(err) {
		slog.Warn("persist a verdict of the Muse review model", "verdict", verdict, "error", err)
	}
}
