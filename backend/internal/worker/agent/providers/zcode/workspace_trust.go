package zcode

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Workspace trust for hooks and project MCP servers.
//
// ZCode reports both through the same session.updated fields. Read the
// conversation snapshot to distinguish the two. The MCP grant must repeat
// the declaration digest that supplied the displayed command and path.
//
// ZCode runs a project's hooks (`hooks` in `.zcode/config.json`) only after the
// user trusts each one. When the first turn of a session starts, ZCode states
// the hooks that wait for trust in a `hookAdmission` update, and the turn runs
// without them. ZCode's desktop application asks through a hook review, which
// ZCode shows only to a client that subscribes to the session's conversation
// (`v4/conversation/subscribe`), so the stdio app-server asks LeapMux nothing.
// LeapMux asks through providerkit.WorkspaceTrust instead. Trust holds the
// conversation subscription open (conversation.go), asks ZCode for the review
// (`requestWorkspaceHookReview`), trusts every hook that waits for trust
// (`respondWorkspaceHookReview`), and lets the subscription close unless a
// workflow run still needs it. ZCode keeps the grant for each hook, and the
// running session runs the hooks from its next prompt. A Reject sends nothing,
// so the hooks stay blocked.
//
// The question waits for the end of the turn that stated the admission. The
// hooks run only from the next prompt anyway, and an interrupt of the turn
// withdraws every control request that the turn published, so a question
// published during the turn could vanish unanswered.
//
// ZCode grants each hook and each MCP server of one folder, and it states no
// grant of another folder. So a new linked worktree of a trusted folder waits for
// trust again, and a run of an Automation in a new folder works without them.

const hookConfiguration = "hooks"

// mcpConfiguration are the MCP servers of a project in the report of a run. The
// question states each server with its command instead.
const mcpConfiguration = "MCP servers"

// zcodeHookReviewKind is the kind of a pending hook review.
const zcodeHookReviewKind = "workspaceHookReview"

// zcodeHookTrustAction trusts the review items that the answer lists.
const zcodeHookTrustAction = "trust_selected"

// zcodeHookTrustPending lists the trust states of a hook that waits for trust.
// They are the states that ZCode counts in an admission's pendingCount.
var zcodeHookTrustPending = map[string]bool{"pending_trust": true, "revoked": true, "stale_digest": true}

// The public session.updated hint has the same shape for hooks and MCP.
// Only the conversation snapshot and its patches identify what needs trust.
type zcodeAdmission struct {
	Pending  int    `json:"pendingCount"`
	Digest   string `json:"bundleDigest"`
	Identity string `json:"workspaceIdentity"`
}

type zcodeAdmissions struct {
	Hooks *zcodeAdmission `json:"workspaceHookAdmission"`
	MCP   *zcodeAdmission `json:"workspaceMcpAdmission"`
}

func applyAdmissionPatch(previous *zcodeAdmission, raw json.RawMessage) *zcodeAdmission {
	if len(raw) == 0 {
		return previous
	}
	var admission *zcodeAdmission
	if json.Unmarshal(raw, &admission) != nil {
		return nil
	}
	return admission
}

func (c *zcodeConversation) observeAdmissions(frame zcodeConversationFrame) {
	if frame.Payload.Kind == zcodeConversationSnapshot {
		c.admissions = frame.Payload.Snapshot.zcodeAdmissions
		c.hasSnapshot = true
	}
	for _, delta := range frame.Payload.Deltas {
		if delta.Op != "state.updated" {
			continue
		}
		c.admissions.Hooks = applyAdmissionPatch(c.admissions.Hooks, delta.Patch.Hooks)
		c.admissions.MCP = applyAdmissionPatch(c.admissions.MCP, delta.Patch.MCP)
	}
}

// An unanswered review keeps its original declarations. A later hint must
// never change what the reader grants by answering the existing question.
type zcodeWorkspaceReview struct {
	question  providerkit.WorkspaceTrust
	sessionID string
	agent     *Agent
	hooks     zcodeAdmission
	servers   []zcodeMCPGrant
}

type zcodeMCPGrant struct {
	Name   string
	Digest string
}

type zcodeMCPStatus struct {
	Status string `json:"status"`
	Trust  *struct {
		Digest  string   `json:"declarationDigest"`
		Display string   `json:"display"`
		Paths   []string `json:"sourcePaths"`
		Trusted bool     `json:"trusted"`
		Enabled bool     `json:"configuredEnabled"`
	} `json:"workspaceTrust"`
}

var errDeclarationChanged = errors.New("the ZCode project configuration changed. Review the new declaration")

var _ providerkit.WorkspaceTrustHost = (*zcodeWorkspaceReview)(nil)

// Capture the review before WorkspaceTrust validates the answer. Replacing
// the session while the answer waits must never redirect a grant.
func (a *Agent) currentReview() *zcodeWorkspaceReview {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.review
}

func (review *zcodeWorkspaceReview) currentLocked() bool {
	return review.agent.review == review && review.agent.sessionID == review.sessionID
}

func (review *zcodeWorkspaceReview) WorkspaceTrusted() (bool, error) {
	if review == nil {
		return true, nil
	}
	a := review.agent
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if !review.currentLocked() {
		return true, nil
	}
	return review.hooks.Pending == 0 && len(review.servers) == 0, nil
}

// ListsWorkspace returns false, because ZCode states no trust of another folder.
func (*zcodeWorkspaceReview) ListsWorkspace(string) (bool, error) { return false, nil }

// WorkspaceConfiguration lists the parts of the project that wait for trust.
func (review *zcodeWorkspaceReview) WorkspaceConfiguration() []string {
	review.agent.Mu.Lock()
	defer review.agent.Mu.Unlock()
	var configuration []string
	if review.hooks.Pending > 0 {
		configuration = append(configuration, hookConfiguration)
	}
	if len(review.servers) > 0 {
		configuration = append(configuration, mcpConfiguration)
	}
	return configuration
}

func (review *zcodeWorkspaceReview) TrustWorkspace() error {
	if review == nil {
		return nil
	}
	a := review.agent
	a.lockZCodeSessionLifecycle()
	defer a.unlockZCodeSessionLifecycle()
	a.Mu.Lock()
	current := review.currentLocked() && !a.StoppedLocked()
	a.Mu.Unlock()
	if !current {
		return providerkit.ErrWorkspaceTrustClosed
	}
	if review.hooks.Pending > 0 {
		if err := a.trustZCodeHooks(review.sessionID, review.hooks); err != nil {
			return err
		}
	}
	for _, grant := range review.servers {
		raw, err := a.sendZCodeRequest("workspace/mcp/trust", map[string]any{
			"workspace": a.workspace, "serverName": grant.Name,
			"declarationDigest": grant.Digest, "trusted": true,
		}, a.APITimeout())
		if err != nil {
			return err
		}
		var result struct {
			Accepted bool   `json:"accepted"`
			Reason   string `json:"reason"`
		}
		if json.Unmarshal(raw, &result) != nil || !result.Accepted {
			if result.Reason == "workspace_mcp_declaration_changed" {
				return errDeclarationChanged
			}
			return fmt.Errorf("ZCode refused the reviewed declaration of MCP server %q", grant.Name)
		}

		// Admission persists per declaration. A refusal of a later server
		// cannot undo an earlier grant or its required catalog refresh.
		a.Mu.Lock()
		if !review.currentLocked() {
			a.Mu.Unlock()
			return providerkit.ErrWorkspaceTrustClosed
		}
		review.servers = review.servers[1:]
		a.restartForMCP = review.sessionID
		a.Mu.Unlock()
	}
	return nil
}

func (a *Agent) listProjectMCP() (map[string]zcodeMCPStatus, error) {
	raw, err := a.sendZCodeRequest("mcp/list", map[string]any{"workspace": a.workspace, "mode": "status"}, a.APITimeout())
	if err != nil {
		return nil, err
	}
	var result struct {
		Statuses map[string]zcodeMCPStatus `json:"statuses"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return result.Statuses, nil
}

func (a *Agent) observeZCodeAdmission(sessionID string, payload zcodeSessionUpdatedPayload) {
	var pending *int
	if json.Unmarshal(payload.PendingCount, &pending) != nil || pending == nil || *pending < 0 {
		return
	}
	a.Mu.Lock()
	if sessionID == "" {
		sessionID = a.sessionID
	}
	if sessionID == "" || a.sessionID != "" && sessionID != a.sessionID {
		a.Mu.Unlock()
		return
	}
	// Hooks and MCP have the same public hint. Only a matching digest
	// can withdraw an open question. Never change a grant in flight.
	if *pending == 0 {
		review := a.review
		digest, _ := providerkit.RawString(payload.BundleDigest)
		if review == nil || review.sessionID != sessionID || digest == "" || digest != review.hooks.Digest || a.hookReview != nil {
			a.Mu.Unlock()
			return
		}
		a.review = nil
		if len(review.servers) > 0 {
			a.trustHint = sessionID
		}
		a.Mu.Unlock()
		review.question.Retire(a.sink)
	} else {
		a.trustHint = sessionID
		a.Mu.Unlock()
	}
	a.askZCodeTrustWhenIdle()
}

func (a *Agent) askZCodeTrustWhenIdle() {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if a.review != nil || a.trustHint == "" || a.trustHint != a.sessionID || a.turnActive || a.compactionSessionID != "" || a.trustRead != nil || a.StoppedLocked() {
		return
	}
	identity := a.captureZCodeObservationIdentityLocked()
	if !identity.usable {
		return
	}
	ready := make(chan struct{}, 1)
	a.trustRead = ready
	a.trustHint = ""
	go a.readZCodeTrust(identity, ready)
}

func (a *Agent) readZCodeTrust(identity zcodeSessionObservationIdentity, ready chan struct{}) {
	defer func() {
		a.Mu.Lock()
		if a.trustRead == ready {
			a.trustRead = nil
		}
		a.Mu.Unlock()
		if err := a.reconcileZCodeConversation(); err != nil {
			slog.Warn("End the ZCode workspace review", "error", err)
		}
		a.askZCodeTrustWhenIdle()
		a.publishPendingMCPRestart()
	}()
	if err := a.reconcileZCodeConversation(); err != nil {
		slog.Warn("Read the ZCode workspace review", "error", err)
		return
	}
	a.Mu.Lock()
	hasSnapshot := a.conversation.hasSnapshot
	a.Mu.Unlock()
	if !hasSnapshot {
		timer := a.Clock().NewTimer(a.APITimeout(), "zcode-workspace-review")
		defer timer.Stop()
		select {
		case <-ready:
		case <-a.Context().Done():
			return
		case <-a.ProcessDone():
			return
		case <-timer.C:
			slog.Warn("ZCode sent no workspace review snapshot")
			return
		}
	}
	a.Mu.Lock()
	admissions := a.conversation.admissions
	declinedMCP := maps.Clone(a.declinedMCP)
	declinedHooks := maps.Clone(a.declinedHooks)
	current := a.zcodeSessionLifetimeCurrentLocked(identity) && a.trustRead == ready
	a.Mu.Unlock()
	if !current {
		return
	}
	var statuses map[string]zcodeMCPStatus
	if mcp := admissions.MCP; mcp != nil && mcp.Pending > 0 {
		var err error
		statuses, err = a.listProjectMCP()
		if err != nil {
			slog.Warn("Read the ZCode project MCP declarations", "error", err)
		}
	}
	review, configuration := buildWorkspaceReview(admissions, statuses, declinedMCP, declinedHooks)
	review.agent, review.sessionID = a, identity.sessionID
	review.question.Run = a.runTrust

	a.Mu.Lock()
	if !a.zcodeSessionLifetimeCurrentLocked(identity) || a.trustRead != ready || len(configuration) == 0 {
		a.Mu.Unlock()
		return
	}
	if a.turnActive || a.compactionSessionID != "" {
		a.trustHint = a.sessionID
		a.Mu.Unlock()
		return
	}
	a.review = review
	a.Mu.Unlock()
	if !review.question.Ask(a.sink, review, review.sessionID, a.workingDir, configuration) {
		a.Mu.Lock()
		if review.currentLocked() {
			a.review = nil
		}
		a.Mu.Unlock()
	}
}

func buildWorkspaceReview(admissions zcodeAdmissions, statuses map[string]zcodeMCPStatus, declinedMCP map[zcodeMCPGrant]bool, declinedHooks map[string]bool) (*zcodeWorkspaceReview, []string) {
	review := &zcodeWorkspaceReview{}
	var configuration []string
	if hooks := admissions.Hooks; hooks != nil && hooks.Pending > 0 && hooks.Digest != "" && !declinedHooks[hooks.Digest] {
		review.hooks = *hooks
		configuration = append(configuration, hookConfiguration)
	}
	for _, name := range slices.Sorted(maps.Keys(statuses)) {
		status := statuses[name]
		trust := status.Trust
		if status.Status != "untrusted" || trust == nil || trust.Trusted || !trust.Enabled || trust.Digest == "" || trust.Display == "" || name == "" || len(trust.Paths) == 0 {
			continue
		}
		grant := zcodeMCPGrant{Name: name, Digest: trust.Digest}
		if declinedMCP[grant] {
			continue
		}
		review.servers = append(review.servers, grant)
		configuration = append(configuration, fmt.Sprintf("MCP server %q from %s (%s)", name, strings.Join(trust.Paths, ", "), trust.Display))
	}
	return review, configuration
}

// zcodeHookReviewRequest is the payload of requestWorkspaceHookReview.
type zcodeHookReviewRequest struct {
	SessionID         string `json:"sessionId"`
	WorkspaceIdentity string `json:"workspaceIdentity"`
	BundleDigest      string `json:"bundleDigest"`
}

type zcodeHookReviewIdentity struct {
	SessionID         string `json:"sessionId"`
	TaskID            string `json:"taskId"`
	RunID             string `json:"runId"`
	RemoteSessionID   string `json:"remoteSessionId,omitempty"`
	WorkspaceIdentity string `json:"workspaceIdentity"`
	BundleDigest      string `json:"bundleDigest"`
	ReviewFlowID      string `json:"reviewFlowId"`
	Generation        int64  `json:"generation"`
	InteractionID     string `json:"interactionId"`
}

// zcodeHookReview is the part of a pending hook review that its answer repeats,
// and its items.
type zcodeHookReview struct {
	Kind string `json:"kind"`
	zcodeHookReviewIdentity
	Items []struct {
		ReviewItemID string `json:"reviewItemId"`
		TrustState   string `json:"trustState"`
	} `json:"items"`
}

// pendingItemIDs lists the review items that wait for trust.
func (r zcodeHookReview) pendingItemIDs() []string {
	var ids []string
	for _, item := range r.Items {
		if item.ReviewItemID != "" && zcodeHookTrustPending[item.TrustState] {
			ids = append(ids, item.ReviewItemID)
		}
	}
	return ids
}

// zcodeHookReviewAnswer is the payload of respondWorkspaceHookReview. ZCode
// refuses a field that it does not know, so it carries the review's own
// identity fields and the decision, and nothing more.
type zcodeHookReviewAnswer struct {
	zcodeHookReviewIdentity
	Decision zcodeHookReviewDecision `json:"decision"`
}

// zcodeHookReviewDecision trusts the listed review items.
type zcodeHookReviewDecision struct {
	Action        string   `json:"action"`
	ReviewItemIDs []string `json:"reviewItemIds"`
}

// zcodeHookReviewWait waits for the review of one trust. The frames of the
// conversation subscription feed it on the read loop.
type zcodeHookReviewWait struct {
	bundleDigest string
	found        chan zcodeHookReview
}

// zcodeHookReviewTimerTag tags the wait for a hook review.
const zcodeHookReviewTimerTag = "zcode-hook-review"

// trustZCodeHooks trusts every hook of the current session that waits for
// trust. It runs on the goroutine of the reader's answer, never on the read
// loop, which delivers the frames it waits for.
func (a *Agent) trustZCodeHooks(sessionID string, admission zcodeAdmission) error {
	a.Mu.Lock()
	if a.sessionID != sessionID || a.review == nil || a.review.hooks != admission {
		a.Mu.Unlock()
		return providerkit.ErrWorkspaceTrustClosed
	}
	if a.hookReview != nil {
		a.Mu.Unlock()
		return errors.New("another trust of the ZCode hooks is in progress")
	}
	wait := &zcodeHookReviewWait{bundleDigest: admission.Digest, found: make(chan zcodeHookReview, 1)}
	a.hookReview = wait
	a.Mu.Unlock()
	defer func() {
		a.Mu.Lock()
		if a.hookReview == wait {
			a.hookReview = nil
		}
		a.Mu.Unlock()
		if err := a.reconcileZCodeConversation(); err != nil {
			slog.Warn("zcode conversation subscription", "agent_id", a.AgentID(), "error", err)
		}
	}()

	if err := a.reconcileZCodeConversation(); err != nil {
		return err
	}
	ack, err := a.sendZCodeCommand(zcodeCommandEnvelope{
		CommandID: "hook-review-" + id.Short(),
		SessionID: sessionID,
		Type:      zcodeCommandRequestWorkspaceHookReview,
		Payload:   zcodeHookReviewRequest{SessionID: sessionID, WorkspaceIdentity: admission.Identity, BundleDigest: admission.Digest},
	})
	if err != nil {
		return fmt.Errorf("ask ZCode for the hook review: %w", err)
	}
	if ack.Status != zcodeCommandAccepted {
		failure := fmt.Errorf("ZCode did not start the hook review: %s", zcodeCommandRefusal(ack))
		if ack.Status == "stale" {
			return errors.Join(failure, errDeclarationChanged)
		}
		return failure
	}
	review, err := a.awaitZCodeHookReview(wait)
	if err != nil {
		return err
	}
	if review.SessionID != sessionID || admission.Identity != "" && review.WorkspaceIdentity != admission.Identity {
		return errors.New("ZCode returned a hook review for another folder or session")
	}
	if ids := review.pendingItemIDs(); len(ids) > 0 {
		ack, err = a.sendZCodeCommand(zcodeCommandEnvelope{
			CommandID: "hook-trust-" + id.Short(),
			SessionID: sessionID,
			Type:      zcodeCommandRespondWorkspaceHookReview,
			Payload: zcodeHookReviewAnswer{
				zcodeHookReviewIdentity: review.zcodeHookReviewIdentity,
				Decision:                zcodeHookReviewDecision{Action: zcodeHookTrustAction, ReviewItemIDs: ids},
			},
		})
		if err != nil {
			return fmt.Errorf("trust the ZCode hooks: %w", err)
		}
		if ack.Status != zcodeCommandAccepted {
			failure := fmt.Errorf("ZCode did not trust the hooks: %s", zcodeCommandRefusal(ack))
			if ack.Status == "stale" {
				return errors.Join(failure, errDeclarationChanged)
			}
			return failure
		}
	}
	a.Mu.Lock()
	if a.review != nil && a.review.sessionID == sessionID && a.review.hooks == admission {
		a.review.hooks.Pending = 0
	}
	a.Mu.Unlock()
	return nil
}

// awaitZCodeHookReview waits for the review that the subscription delivers. A
// review that was already pending reaches no new frame, because ZCode raises no
// second review for it, so the newest pending interactions are read first.
func (a *Agent) awaitZCodeHookReview(wait *zcodeHookReviewWait) (zcodeHookReview, error) {
	a.Mu.Lock()
	review, pending := zcodeHookReviewInList(a.conversation.pendingInteractions, wait.bundleDigest)
	a.Mu.Unlock()
	if pending {
		return review, nil
	}
	timer := a.Clock().NewTimer(a.APITimeout(), zcodeHookReviewTimerTag)
	defer timer.Stop()
	select {
	case review := <-wait.found:
		return review, nil
	case <-timer.C:
		return zcodeHookReview{}, errors.New("ZCode raised no hook review in time")
	case <-a.ProcessDone():
		return zcodeHookReview{}, a.ProcessExitError()
	case <-a.Context().Done():
		return zcodeHookReview{}, a.Context().Err()
	}
}

// zcodeHookReviewInList finds the hook review of the bundle in one list of
// pending interactions.
func zcodeHookReviewInList(list json.RawMessage, bundleDigest string) (zcodeHookReview, bool) {
	var interactions []struct {
		Kind    string          `json:"kind"`
		Payload zcodeHookReview `json:"payload"`
	}
	if len(list) == 0 || json.Unmarshal(list, &interactions) != nil {
		return zcodeHookReview{}, false
	}
	for _, interaction := range interactions {
		review := interaction.Payload
		if interaction.Kind == zcodeHookReviewKind && review.Kind == zcodeHookReviewKind && review.BundleDigest == bundleDigest {
			return review, true
		}
	}
	return zcodeHookReview{}, false
}

func (a *Agent) NativeTurnRestartRequired() bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.restartForMCP != "" && a.restartForMCP == a.sessionID && !a.StoppedLocked() &&
		!a.turnActive && a.compactionSessionID == "" && !a.workflows.active() &&
		len(a.openShellTasks) == 0 && !a.children.hasActiveSpawns() && (a.review == nil || len(a.review.servers) == 0) && len(a.inputAdmissions) == 0 && a.trustRead == nil
}

func (a *Agent) publishPendingMCPRestart() {
	if a.NativeTurnRestartRequired() {
		a.PublishTurnActive()
	}
}

// A question owns its control instance and immutable declaration list.
// ZCode may change declarations without changing the native session ID.
func (a *Agent) answerWorkspaceReview(input agent.RawInput) (bool, error) {
	review := a.currentReview()
	if review == nil {
		var closed providerkit.WorkspaceTrust
		return closed.Answer(a.sink, review, input)
	}
	handled, err := review.question.Answer(a.sink, review, input)
	changed := errors.Is(err, errDeclarationChanged)
	if !handled || err != nil && !changed {
		return handled, err
	}
	if changed {
		review.question.Retire(a.sink)
	}
	a.Mu.Lock()
	if review.currentLocked() {
		a.review = nil
		if changed {
			a.trustHint = review.sessionID
		} else {
			// TrustWorkspace consumes every accepted item. A successful answer
			// with remaining items is an explicit refusal of those declarations.
			if review.hooks.Pending > 0 {
				if a.declinedHooks == nil {
					a.declinedHooks = make(map[string]bool)
				}
				a.declinedHooks[review.hooks.Digest] = true
			}
			for _, grant := range review.servers {
				if a.declinedMCP == nil {
					a.declinedMCP = make(map[zcodeMCPGrant]bool)
				}
				a.declinedMCP[grant] = true
			}
		}
	}
	a.Mu.Unlock()
	a.askZCodeTrustWhenIdle()
	a.publishPendingMCPRestart()
	return handled, err
}
