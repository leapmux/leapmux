package muse

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The frames that Muse Code 1.5.0 (1.5.0-R11039.1) sent to a live probe under the local
// mock. The session ID reads "session", the ID of the test agent, and the workspace path
// reads "/probe".
const (
	// The reply of permissionProfile/list in host context.
	museProfileListReply = `{"profiles": [{"available": true, "description": "Reads files only.", "label": "Read only", "profileId": ":read-only", "reviewerAuthority": "human"}, {"available": true, "description": "Edits workspace and temporary files; requires approval for protected writes, new network targets, and other restricted actions.", "label": "Ask me", "profileId": ":ask-me", "reviewerAuthority": "human"}, {"available": true, "description": "Same access as Ask me; AI reviews eligible actions; trusted permission hooks may decide approval requests first.", "label": "Auto-review", "profileId": ":auto-review", "reviewerAuthority": "autoReview"}, {"available": true, "description": "No filesystem sandbox or approval prompts; local commands have direct network access; project trust is unchanged.", "label": "Unrestricted", "profileId": ":unrestricted", "reviewerAuthority": "none"}]}`
	// The review of a shell command by the model of :auto-review, which approves it, and
	// the request of another command that the model escalates to a person.
	museJudgeReviewingFrame       = `{"emittedAtMs":1797500423394,"jsonrpc":"2.0","method":"approval/reviewing","params":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","availableChoices":[{"choiceId":"allow_once","decision":"approved","label":"Allow once","scope":"once"},{"acceptsFeedback":true,"choiceId":"abort","decision":"abort","label":"Reject","scope":"once"}],"currentRequirementId":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","sourceIndex":0},"itemId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","judgeEscalated":false,"protectedWrite":false,"rawArgs":"{\"command\":\"echo hi > inside.txt && echo DONE-echo\",\"description\":\"Run the scripted command.\"}","sessionId":"session","sourceRange":{"first":{"id":"01a2835f-ccda-79d0-8b40-428d5e332e7a","sequence":48},"last":{"id":"01a2835f-ccda-79d0-8b40-428d5e332e7a","sequence":48},"stream":{"id":"session","kind":"session"}},"subject":{"command":"echo hi > inside.txt && echo DONE-echo","kind":"shell","stages":[{"argv":["echo","hi"],"argvComplete":false,"position":1,"requirementId":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","sourceIndex":0},"resolution":{"kind":"unresolved"},"totalStages":2},{"argv":["echo","DONE-echo"],"argvComplete":true,"position":2,"requirementId":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","sourceIndex":1},"resolution":{"kind":"knownSafe"},"suggestedPrefix":{"argvPrefix":["echo"],"label":"Always allow in this workspace: echo ..."},"totalStages":2}],"workspaceRoot":"/probe/repo"},"taskId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","toolCallId":"call-echo","toolName":"bash","turnId":"01a2835f-cb37-7394-9eba-d8f825c20d2a","viewCursor":"v14:session:10"}}`
	museJudgeReviewStartedFrame   = `{"emittedAtMs":1797500423459,"jsonrpc":"2.0","method":"approval/updated","params":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","availableChoices":[{"choiceId":"allow_once","decision":"approved","label":"Allow once","scope":"once"},{"acceptsFeedback":true,"choiceId":"abort","decision":"abort","label":"Reject","scope":"once"}],"change":{"kind":"reviewStarted"},"currentRequirementId":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","sourceIndex":0},"sessionId":"session","sourceRange":{"first":{"id":"01a2835f-cd1c-7ac0-aa7d-cf7fa17c8afc","sequence":50},"last":{"id":"01a2835f-cd1c-7ac0-aa7d-cf7fa17c8afc","sequence":50},"stream":{"id":"session","kind":"session"}},"subject":{"command":"echo hi > inside.txt && echo DONE-echo","kind":"shell","stages":[{"argv":["echo","hi"],"argvComplete":false,"position":1,"requirementId":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","sourceIndex":0},"resolution":{"kind":"unresolved"},"totalStages":2},{"argv":["echo","DONE-echo"],"argvComplete":true,"position":2,"requirementId":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","sourceIndex":1},"resolution":{"kind":"knownSafe"},"suggestedPrefix":{"argvPrefix":["echo"],"label":"Always allow in this workspace: echo ..."},"totalStages":2}],"workspaceRoot":"/probe/repo"},"viewCursor":"v14:session:11"}}`
	museJudgeReviewCompletedFrame = `{"emittedAtMs":1797500423511,"jsonrpc":"2.0","method":"approval/updated","params":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","availableChoices":[{"choiceId":"allow_once","decision":"approved","label":"Allow once","scope":"once"},{"acceptsFeedback":true,"choiceId":"abort","decision":"abort","label":"Reject","scope":"once"}],"change":{"kind":"reviewCompleted"},"currentRequirementId":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","sourceIndex":0},"sessionId":"session","sourceRange":{"first":{"id":"01a2835f-cd4f-7b82-aded-15fdab420363","sequence":51},"last":{"id":"01a2835f-cd4f-7b82-aded-15fdab420363","sequence":51},"stream":{"id":"session","kind":"session"}},"subject":{"command":"echo hi > inside.txt && echo DONE-echo","kind":"shell","stages":[{"argv":["echo","hi"],"argvComplete":false,"position":1,"requirementId":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","sourceIndex":0},"resolution":{"kind":"unresolved"},"totalStages":2},{"argv":["echo","DONE-echo"],"argvComplete":true,"position":2,"requirementId":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","sourceIndex":1},"resolution":{"kind":"knownSafe"},"suggestedPrefix":{"argvPrefix":["echo"],"label":"Always allow in this workspace: echo ..."},"totalStages":2}],"workspaceRoot":"/probe/repo"},"viewCursor":"v14:session:12"}}`
	museJudgeApprovedFrame        = `{"emittedAtMs":1797500423514,"jsonrpc":"2.0","method":"approval/resolved","params":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","decidedAt":"2026-12-17T09:40:23.510029Z","decision":"approved","itemId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","policyResult":"allow","resolvedBy":"llmJudge","sessionId":"session","sourceRange":{"first":{"id":"01a2835f-cd56-7b10-9d51-07df6833eb8c","sequence":52},"last":{"id":"01a2835f-cd56-7b10-9d51-07df6833eb8c","sequence":52},"stream":{"id":"session","kind":"session"}},"stageEvidence":[{"argv":["echo","hi"],"position":1,"requirementId":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","sourceIndex":0},"resolution":{"kind":"allowOnce"},"totalStages":2},{"argv":["echo","DONE-echo"],"position":2,"requirementId":{"approvalId":"01a2835f-ccac-7243-b7e0-619bdbbe1869","sourceIndex":1},"resolution":{"kind":"knownSafe"},"totalStages":2}],"turnId":"01a2835f-cb37-7394-9eba-d8f825c20d2a","viewCursor":"v14:session:13"}}`
	museJudgeEscalatedFrame       = `{"emittedAtMs":1797500507266,"jsonrpc":"2.0","method":"approval/requested","params":{"approvalId":"01a28361-13de-7af0-a1c0-479c9087311a","availableChoices":[{"choiceId":"allow_once","decision":"approved","label":"Allow once","scope":"once"},{"acceptsFeedback":true,"choiceId":"abort","decision":"abort","label":"Reject","scope":"once"}],"currentRequirementId":{"approvalId":"01a28361-13de-7af0-a1c0-479c9087311a","sourceIndex":0},"itemId":"01a28361-13de-7af0-a1c0-479c9087311a","judgeEscalated":true,"protectedWrite":false,"rawArgs":"{\"command\":\"echo hi > escalate.txt && echo DONE-escalate\",\"description\":\"Run the scripted command.\"}","reviewerReason":"The probe asks for a escalate verdict.","sessionId":"session","sourceRange":{"first":{"id":"01a28361-1470-7ec3-9e2e-193b2ad6e7c4","sequence":101},"last":{"id":"01a28361-1470-7ec3-9e2e-193b2ad6e7c4","sequence":101},"stream":{"id":"session","kind":"session"}},"subject":{"command":"echo hi > escalate.txt && echo DONE-escalate","kind":"shell","stages":[{"argv":["echo","hi"],"argvComplete":false,"position":1,"requirementId":{"approvalId":"01a28361-13de-7af0-a1c0-479c9087311a","sourceIndex":0},"resolution":{"kind":"unresolved"},"totalStages":2},{"argv":["echo","DONE-escalate"],"argvComplete":true,"position":2,"requirementId":{"approvalId":"01a28361-13de-7af0-a1c0-479c9087311a","sourceIndex":1},"resolution":{"kind":"knownSafe"},"suggestedPrefix":{"argvPrefix":["echo"],"label":"Always allow in this workspace: echo ..."},"totalStages":2}],"workspaceRoot":"/probe/repo"},"taskId":"01a28361-13de-7af0-a1c0-479c9087311a","toolCallId":"call-escalate","toolName":"bash","turnId":"01a28361-1319-76a8-a4fd-fbb6baf96b35","viewCursor":"v14:session:30"}}`
)

// profileWithheldReply is museProfileListReply with :auto-review withheld, as a managed
// policy withholds it (PermissionProfileUnavailableReason managedExcluded).
func profileWithheldReply(t *testing.T, profile string) string {
	t.Helper()
	var reply map[string][]map[string]any
	require.NoError(t, json.Unmarshal([]byte(museProfileListReply), &reply))
	for _, row := range reply["profiles"] {
		if row["profileId"] == profile {
			row["available"] = false
			row["unavailableReasons"] = []string{"managedExcluded"}
		}
	}
	raw, err := json.Marshal(reply)
	require.NoError(t, err)
	return string(raw)
}

// profilePeer answers the permission commands of Muse and records them in order.
type profilePeer struct {
	mu      sync.Mutex
	list    string
	calls   []string
	starts  []map[string]any
	refused bool
}

func (p *profilePeer) answer(t *testing.T) func(string, json.RawMessage) agenttest.RPCReply {
	return func(method string, raw json.RawMessage) agenttest.RPCReply {
		var params map[string]any
		require.NoError(t, json.Unmarshal(raw, &params))
		p.mu.Lock()
		defer p.mu.Unlock()
		switch method {
		case methodProfileList:
			p.calls = append(p.calls, method)
			if p.refused {
				return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"method not found"}`)}
			}
			return agenttest.RPCReply{Result: json.RawMessage(p.list)}
		case methodSetProfile:
			p.calls = append(p.calls, method+" "+params["profileId"].(string))
			return agenttest.RPCReply{Result: museJSON(t, map[string]any{"commandId": params["commandId"], "status": "accepted", "applyOutcome": "completed", "permissionState": map[string]any{"profileId": params["profileId"]}})}
		case methodSetApprovalMode:
			p.calls = append(p.calls, method+" "+params["mode"].(string))
			return agenttest.RPCReply{Result: museJSON(t, map[string]any{"commandId": params["commandId"], "status": "accepted", "effectiveMode": map[string]any{"mode": params["mode"]}})}
		case methodSessionStart:
			p.calls = append(p.calls, method)
			p.starts = append(p.starts, params)
			profile, _ := params["permissionProfile"].(string)
			if profile == "" {
				profile = museProfileAutoReview
			}
			return agenttest.RPCReply{Result: museJSON(t, map[string]any{"session": map[string]any{"sessionId": "session", "approvalMode": map[string]any{"mode": params["approvalMode"]}, "permissionState": map[string]any{"profileId": profile}}, "viewCursor": "head"})}
		}
		t.Errorf("unexpected Muse request %s", method)
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"unexpected"}`)}
	}
}

func (p *profilePeer) recorded() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

func TestMusePermissionWireStatesEachMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ mode, approval, profile string }{
		{museModeAutoReview, contracts.MuseApprovalModeOnRequest, museProfileAutoReview},
		{contracts.MuseApprovalModeOnRequest, contracts.MuseApprovalModeOnRequest, museProfileAskMe},
		{contracts.MuseApprovalModePromptUnmatched, contracts.MuseApprovalModePromptUnmatched, museProfileAskMe},
		{contracts.MuseApprovalModeDenyUnmatched, contracts.MuseApprovalModeDenyUnmatched, museProfileAskMe},
		{contracts.MuseApprovalModeAllowAll, contracts.MuseApprovalModeAllowAll, museProfileAskMe},
	} {
		approval, profile := musePermissionWire(tc.mode)
		assert.Equal(t, tc.approval, approval, tc.mode)
		assert.Equal(t, tc.profile, profile, tc.mode)
		assert.Equal(t, tc.mode, musePermissionMode(approval, profile), tc.mode)
	}
	// Another client can commit :auto-review under another approval mode. The mode then
	// reads as that approval mode, and its next change selects :ask-me again.
	assert.Equal(t, contracts.MuseApprovalModePromptUnmatched, musePermissionMode(contracts.MuseApprovalModePromptUnmatched, museProfileAutoReview))
	assert.Equal(t, contracts.MuseApprovalModeOnRequest, musePermissionMode(contracts.MuseApprovalModeOnRequest, ""))
}

func TestMuseProfileCatalogOffersOnlyTheAvailableBuiltIns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		reply   string
		refused bool
		want    museProfileCatalog
	}{
		{name: "the catalog of 1.5.0", reply: museProfileListReply, want: museProfileCatalog{museProfileAskMe: true, museProfileAutoReview: true}},
		{name: "a withheld auto-review", reply: profileWithheldReply(t, museProfileAutoReview), want: museProfileCatalog{museProfileAskMe: true}},
		{name: "a withheld ask-me", reply: profileWithheldReply(t, museProfileAskMe), want: museProfileCatalog{museProfileAutoReview: true}},
		{name: "a host without the catalog", refused: true, want: museProfileCatalog{}},
		{name: "an unreadable reply", reply: `{"profiles":"none"}`, want: museProfileCatalog{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _ := testAgent(t)
			a.SetStdinForTest(&museTestPeer{agent: a, reply: (&profilePeer{list: tc.reply, refused: tc.refused}).answer(t)})
			assert.Equal(t, tc.want, a.readProfileCatalog(a.APITimeout()))
		})
	}
}

// A new session starts on the profile of its mode, and only on a profile that the
// catalog offers. Auto-review without its profile starts on the default mode.
func TestMuseNewSessionStartsOnTheProfileOfItsMode(t *testing.T) {
	t.Parallel()
	full := museProfileCatalog{museProfileAskMe: true, museProfileAutoReview: true}
	for _, tc := range []struct {
		name     string
		catalog  museProfileCatalog
		mode     string
		approval string
		profile  any
	}{
		{name: "ask", catalog: full, mode: contracts.MuseApprovalModePromptUnmatched, approval: contracts.MuseApprovalModePromptUnmatched, profile: museProfileAskMe},
		{name: "auto-review", catalog: full, mode: museModeAutoReview, approval: contracts.MuseApprovalModeOnRequest, profile: museProfileAutoReview},
		{name: "auto-review withheld", catalog: museProfileCatalog{museProfileAskMe: true}, mode: museModeAutoReview, approval: contracts.MuseApprovalModeOnRequest, profile: museProfileAskMe},
		{name: "ask-me withheld", catalog: museProfileCatalog{museProfileAutoReview: true}, mode: contracts.MuseApprovalModeAllowAll, approval: contracts.MuseApprovalModeAllowAll, profile: nil},
		{name: "no catalog", catalog: museProfileCatalog{}, mode: contracts.MuseApprovalModeAllowAll, approval: contracts.MuseApprovalModeAllowAll, profile: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _ := testAgent(t)
			peer := &profilePeer{}
			a.SetStdinForTest(&museTestPeer{agent: a, reply: peer.answer(t)})
			a.stateMu.Lock()
			a.profiles = tc.catalog
			start := a.sessionStartFor("", settledPermissionMode(tc.mode, tc.catalog))
			a.stateMu.Unlock()
			require.NoError(t, a.openSession(agent.FreshSession(), start, a.APITimeout()))
			require.Len(t, peer.starts, 1)
			assert.Equal(t, tc.approval, peer.starts[0]["approvalMode"])
			assert.Equal(t, tc.profile, peer.starts[0]["permissionProfile"])
		})
	}
}

// Auto-review selects its profile, then its approval mode, and the view reports it. Every
// other mode returns to :ask-me first.
func TestMuseAutoReviewChangesTheProfileAndTheApprovalMode(t *testing.T) {
	t.Parallel()
	a, _ := testAgent(t)
	peer := &profilePeer{}
	a.SetStdinForTest(&museTestPeer{agent: a, reply: peer.answer(t)})
	a.profiles = museProfileCatalog{museProfileAskMe: true, museProfileAutoReview: true}
	a.profileID = museProfileAskMe
	a.settings[agent.OptionIDPermissionMode] = contracts.MuseApprovalModePromptUnmatched
	require.NoError(t, a.applyOption(agent.OptionIDPermissionMode, museModeAutoReview, a.APITimeout()))
	assert.Equal(t, museModeAutoReview, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode])
	require.NoError(t, a.applyOption(agent.OptionIDPermissionMode, contracts.MuseApprovalModeAllowAll, a.APITimeout()))
	assert.Equal(t, contracts.MuseApprovalModeAllowAll, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode])
	assert.Equal(t, []string{
		methodSetProfile + " " + museProfileAutoReview, methodSetApprovalMode + " " + contracts.MuseApprovalModeOnRequest,
		methodSetProfile + " " + museProfileAskMe, methodSetApprovalMode + " " + contracts.MuseApprovalModeAllowAll,
	}, peer.recorded())
}

// A withheld profile never reaches Muse: Auto-review is refused before any command, and
// a withheld :ask-me leaves the profile of the Muse settings.
func TestMuseAppliesNoWithheldProfile(t *testing.T) {
	t.Parallel()
	t.Run("auto-review", func(t *testing.T) {
		t.Parallel()
		a, _ := testAgent(t)
		peer := &profilePeer{}
		a.SetStdinForTest(&museTestPeer{agent: a, reply: peer.answer(t)})
		a.profiles = museProfileCatalog{museProfileAskMe: true}
		a.profileID = museProfileAskMe
		a.settings[agent.OptionIDPermissionMode] = contracts.MuseApprovalModeOnRequest
		require.ErrorContains(t, a.applyOption(agent.OptionIDPermissionMode, museModeAutoReview, a.APITimeout()), "offers no :auto-review profile")
		assert.Empty(t, peer.recorded())
	})
	t.Run("ask-me", func(t *testing.T) {
		t.Parallel()
		a, _ := testAgent(t)
		peer := &profilePeer{}
		a.SetStdinForTest(&museTestPeer{agent: a, reply: peer.answer(t)})
		a.profiles = museProfileCatalog{museProfileAutoReview: true}
		a.profileID = museProfileAutoReview
		a.settings[agent.OptionIDPermissionMode] = contracts.MuseApprovalModeOnRequest
		require.NoError(t, a.applyOption(agent.OptionIDPermissionMode, contracts.MuseApprovalModePromptUnmatched, a.APITimeout()))
		assert.Equal(t, []string{methodSetApprovalMode + " " + contracts.MuseApprovalModePromptUnmatched}, peer.recorded())
	})
}

// The live group lists Auto-review only beside its profile, so the shared Smart preset
// is unavailable without it. The static group always lists it, as the preset requires.
func TestMuseOffersTheSmartPresetOnlyWithTheAutoReviewProfile(t *testing.T) {
	t.Parallel()
	smart := &leapmuxv1.PermissionPreset{Kind: agent.PermissionPresetSmart, Options: Registration().PermissionPresets[agent.PermissionPresetSmart]}
	for _, tc := range []struct {
		name      string
		catalog   museProfileCatalog
		current   string
		available bool
	}{
		{name: "offered", catalog: museProfileCatalog{museProfileAskMe: true, museProfileAutoReview: true}, current: contracts.MuseApprovalModeOnRequest, available: true},
		{name: "withheld", catalog: museProfileCatalog{museProfileAskMe: true}, current: contracts.MuseApprovalModeOnRequest},
		{name: "withheld but running", catalog: museProfileCatalog{museProfileAskMe: true}, current: museModeAutoReview, available: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			group := livePermissionGroup(tc.catalog, tc.current)
			err := agent.ValidatePermissionPresetSelection(smart, []*leapmuxv1.AvailableOptionGroup{group})
			if tc.available {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, agent.ErrPermissionPresetUnavailable)
			}
		})
	}
	assert.Equal(t, museModeAutoReview, smart.GetOptions()[agent.OptionIDPermissionMode])
}

// A resumed session keeps the profile that it committed last, so the start selects the
// profile of the mode again. A matching profile needs no command.
func TestMuseReconcilesTheProfileOfAResumedSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		mode    string
		current string
		want    []string
	}{
		{name: "an earlier auto-review", mode: contracts.MuseApprovalModeOnRequest, current: museProfileAutoReview, want: []string{methodSetProfile + " " + museProfileAskMe}},
		{name: "a stored auto-review", mode: museModeAutoReview, current: museProfileAskMe, want: []string{methodSetProfile + " " + museProfileAutoReview}},
		{name: "a matching profile", mode: contracts.MuseApprovalModeAllowAll, current: museProfileAskMe},
		{name: "a launch override", mode: contracts.MuseApprovalModeAllowAll, current: "", want: []string{methodSetProfile + " " + museProfileAskMe}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _ := testAgent(t)
			peer := &profilePeer{}
			a.SetStdinForTest(&museTestPeer{agent: a, reply: peer.answer(t)})
			a.profiles = museProfileCatalog{museProfileAskMe: true, museProfileAutoReview: true}
			a.profileID = tc.current
			require.NoError(t, a.reconcilePermissionProfile(tc.mode, a.APITimeout()))
			assert.Equal(t, tc.want, peer.recorded())
		})
	}
}

// A profile that Muse commits for the root session shows in its mode at once.
func TestMuseFollowsTheCommittedProfileOfTheRootSession(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	a.settings[agent.OptionIDPermissionMode] = contracts.MuseApprovalModeOnRequest
	a.profileID = museProfileAskMe
	feed(t, a, methodSessionPermissionProfileChanged, map[string]any{"sessionId": "session", "profileId": museProfileAutoReview, "source": "livePicker"})
	assert.Equal(t, museModeAutoReview, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode])
	require.Positive(t, sink.SettingsRefreshCount())
	assert.Equal(t, museModeAutoReview, sink.LastSettingsRefresh().PermissionMode)
	feed(t, a, methodSessionPermissionProfileChanged, map[string]any{"sessionId": "another", "profileId": museProfileAskMe})
	assert.Equal(t, museProfileAutoReview, a.profileID, "another session commits no profile of the root")
}

// While the model of :auto-review reviews an approval, no person can answer it, so no
// banner shows. A verdict of the model settles it without a control.
func TestMuseShowsNoApprovalThatTheModelReviews(t *testing.T) {
	t.Parallel()
	a, sink := museControlPublicationAgent(t)
	for _, frame := range []string{museJudgeReviewingFrame, museJudgeReviewStartedFrame, museJudgeReviewCompletedFrame, museJudgeApprovedFrame} {
		a.HandleOutput([]byte(frame))
	}
	assert.Empty(t, sink.requests)
	assert.Empty(t, a.sessions["session"].judgeReviews, "the verdict ends the review")
	assert.Empty(t, a.sessions["session"].controls)
}

// An approval that the model escalates reaches a person, with the reason of the model.
func TestMuseShowsTheApprovalThatTheModelEscalates(t *testing.T) {
	t.Parallel()
	a, sink := museControlPublicationAgent(t)
	reviewing := rewriteJudgeFrame(t, museJudgeReviewingFrame, "01a28361-13de-7af0-a1c0-479c9087311a")
	started := rewriteJudgeFrame(t, museJudgeReviewStartedFrame, "01a28361-13de-7af0-a1c0-479c9087311a")
	a.HandleOutput(reviewing)
	a.HandleOutput(started)
	assert.Empty(t, sink.requests)
	a.HandleOutput([]byte(museJudgeEscalatedFrame))
	require.Len(t, sink.requests, 1)
	prompt := (museProvider{}).ReadControlRequest(agent.ControlRequestInput{Payload: sink.requests[0].Payload})
	require.NotNil(t, prompt.GetPermission())
	assert.Equal(t, "The probe asks for a escalate verdict.", prompt.GetPermission().GetReason())
	assert.Equal(t, "echo hi > escalate.txt && echo DONE-escalate", prompt.GetPermission().GetCommand())
}

// rewriteJudgeFrame gives a review frame of the approved probe the approval ID id.
func rewriteJudgeFrame(t *testing.T, frame, id string) []byte {
	t.Helper()
	var decoded map[string]any
	require.NoError(t, json.Unmarshal([]byte(frame), &decoded))
	params := decoded["params"].(map[string]any)
	original := params["approvalId"].(string)
	raw, err := json.Marshal(decoded)
	require.NoError(t, err)
	return []byte(strings.ReplaceAll(string(raw), original, id))
}
