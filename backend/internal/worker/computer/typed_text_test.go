package computer

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
)

func TestSplitTypedTextKeepsEachVisibleCharacterInOnePart(t *testing.T) {
	t.Parallel()
	const family, flag, accent = "👨‍👩‍👧‍👦", "🇰🇷", "e\u0301"
	fill := func(n int) string { return strings.Repeat("a", n) }
	for name, tc := range map[string]struct {
		text string
		want []string
	}{
		"an empty text":                             {"", []string{""}},
		"one part":                                  {fill(500), []string{fill(500)}},
		"one character more":                        {fill(501), []string{fill(500), "a"}},
		"three parts":                               {fill(1200), []string{fill(500), fill(500), fill(200)}},
		"characters of more than one byte":          {strings.Repeat("한", 501), []string{strings.Repeat("한", 500), "한"}},
		"characters outside the basic plane":        {strings.Repeat("😀", 501), []string{strings.Repeat("😀", 500), "😀"}},
		"an accent at the limit":                    {fill(499) + accent + "b", []string{fill(499), accent + "b"}},
		"an emoji of seven code points":             {fill(496) + family + "b", []string{fill(496), family + "b"}},
		"a flag after another flag":                 {fill(497) + flag + flag, []string{fill(497) + flag, flag}},
		"the end of a line at the limit":            {fill(499) + "\r\nb", []string{fill(499), "\r\nb"}},
		"a visible character that exceeds the part": {"a" + "e" + strings.Repeat("\u0301", 600) + "b", []string{"a", "e" + strings.Repeat("\u0301", 600), "b"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			parts := splitTypedText(tc.text)
			assert.Equal(t, tc.want, parts)
			for _, part := range parts {
				assert.True(t, utf8.ValidString(part))
			}
		})
	}
}

func typedParts(c *testCompanion) []string {
	var parts []string
	for _, request := range c.requestsWhere(isAction) {
		if verbOf(request) == "type" {
			parts = append(parts, request.GetExecuteAction().GetAction().GetInput().GetType())
		}
	}
	return parts
}

// longText needs three parts, and each part is different.
func longText() string {
	return strings.Repeat("a", 500) + strings.Repeat("b", 500) + strings.Repeat("c", 200)
}

func TestLongTextIsOneActionWithTheChecksOfEachPart(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	action := testType(longText())
	action.ExpectApp = "Editor"
	response, err := act(t, m, actorAgent, "agent", generation, action)
	require.NoError(t, err)
	assert.Len(t, response.GetEffects(), 1)
	assert.Equal(t, longText(), action.GetInput().GetType(), "the request of the caller stays as it was")
	assert.Equal(t, longText(), strings.Join(typedParts(c), ""))
	var verified []bool
	for _, request := range c.requestsWhere(isAction) {
		assert.Equal(t, "Editor", request.GetExecuteAction().GetAction().GetExpectApp())
		verified = append(verified, request.GetExecuteAction().GetVerifyEffect())
	}
	assert.Equal(t, []bool{false, false, true}, verified, "a comparison of the screen for each part is too slow")
	assert.Equal(t, []string{"agent: type [redacted]"}, actionEntries(t, m))
}

// A person who takes the desktop back must not see the rest of a long text arrive.
func TestLongTextStopsWhenTheAgentLosesTheDesktop(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// lose starts the change while the companion types the second part.
		lose   func(t *testing.T, m *Manager, c *testCompanion, generation uint64)
		reason leapmuxv1.RpcErrorReason
	}{
		{"a viewer takes control", func(t *testing.T, m *Manager, _ *testCompanion, generation uint64) {
			go func() {
				_, _ = m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
					TabId: "tab", Controller: controllerViewer, ViewerId: "viewer", SessionGeneration: generation,
				})
			}()
			require.Eventually(t, func() bool { return m.SessionState("tab").GetController() != controllerAgent }, testWait, time.Millisecond)
		}, reasonLeaseHeld},
		{"the local user presses the stop shortcut", func(t *testing.T, m *Manager, c *testCompanion, generation uint64) {
			c.sendAuthority("tab", generation, false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
			require.Eventually(t, func() bool { return m.SessionState("tab").GetStatus() == statusAwaitingHandback }, testWait, time.Millisecond)
		}, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK},
		{"the lease ends", func(t *testing.T, m *Manager, _ *testCompanion, _ uint64) {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.sessions["tab"].leaseExpiresAt = m.clock.Now().Add(-time.Second)
		}, reasonLeaseHeld},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			openTestWatch(t, m, "tab", "viewer", nil)
			grantControl(t, m, "tab", controllerAgent, "")
			arrived, release := c.hold(t, func(request *computeripcv1.IpcEnvelope) bool {
				return strings.HasPrefix(request.GetExecuteAction().GetAction().GetInput().GetType(), "b")
			})
			acted := inBackground(func() error {
				_, err := m.Act(t.Context(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{
					TabId: "tab", SessionGeneration: generation,
					Actions: []*leapmuxv1.ComputerAction{testType(longText()), testPress("Enter")},
				})
				return err
			})
			await(t, arrived)
			tc.lose(t, m, c, generation)
			release()
			err := await(t, acted)
			requireReason(t, err, tc.reason)
			assert.ErrorContains(t, err, "The text stopped after 1000 of 1200 characters.")
			assert.Equal(t, longText()[:1000], strings.Join(typedParts(c), ""))
			assert.Len(t, c.requestsWhere(isAction), 2, "nothing follows the text")
			assert.Equal(t, []string{"agent: type [redacted] (interrupted)"}, actionEntries(t, m))
		})
	}
}

// The companion can refuse a later part, for example when another window got the focus. The
// next action of the batch would then act after an incomplete text.
func TestRefusedPartOfATextEndsTheBatchWithAnEffect(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if !strings.HasPrefix(request.GetExecuteAction().GetAction().GetInput().GetType(), "b") {
			return nil, false
		}
		return companionRefusal(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "another window has the focus"), true
	})
	request := &leapmuxv1.ActOnComputerRequest{
		TabId: "tab", SessionGeneration: generation,
		Actions: []*leapmuxv1.ComputerAction{testType(longText()), testPress("Enter")},
	}
	response, err := m.Act(t.Context(), actorAgent, "agent", request)
	require.NoError(t, err)
	require.Len(t, response.GetEffects(), 1)
	assert.Equal(t, leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_UNVERIFIED, response.GetEffects()[0].GetStatus())
	assert.Equal(t, "The text stopped after 500 of 1200 characters. another window has the focus", response.GetEffects()[0].GetErrorMessage())
	assert.Len(t, c.requestsWhere(isAction), 2)

	request.StopOnError = true
	_, err = m.Act(t.Context(), actorAgent, "agent", request)
	require.ErrorContains(t, err, "The text stopped after 500 of 1200 characters.")
	assert.Equal(t, []string{"agent: type [redacted] (interrupted)", "agent: type [redacted] (interrupted)"}, actionEntries(t, m))
}

// The companion cannot always prove that an application with an input method read the keys in
// order. Only the part with the doubt says so, and the effect of the last part must not hide it.
func TestADoubtAboutOnePartOfATextIsADoubtAboutTheText(t *testing.T) {
	t.Parallel()
	const doubt = "The order of the characters is not confirmed"
	for _, doubtful := range []string{"a", "b", "c"} {
		t.Run(doubtful, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			grantControl(t, m, "tab", controllerAgent, "")
			c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
				if !isAction(request) {
					return nil, false
				}
				effect := &leapmuxv1.ComputerActionEffect{Status: leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_CONFIRMED}
				if strings.HasPrefix(request.GetExecuteAction().GetAction().GetInput().GetType(), doubtful) {
					effect = &leapmuxv1.ComputerActionEffect{Status: leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_UNVERIFIED, ErrorMessage: doubt}
				}
				return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_ExecuteActionResp{ExecuteActionResp: &computeripcv1.ExecuteActionResponse{Effect: effect}}}, true
			})
			response, err := act(t, m, actorAgent, "agent", generation, testType(longText()))
			require.NoError(t, err)
			require.Len(t, response.GetEffects(), 1)
			assert.Equal(t, leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_UNVERIFIED, response.GetEffects()[0].GetStatus())
			assert.Equal(t, doubt, response.GetEffects()[0].GetErrorMessage())
			assert.Equal(t, longText(), strings.Join(typedParts(c), ""), "the text goes on")
		})
	}
}

func TestLongTextOfAViewerStopsWhenTheViewerLosesControl(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	openTestWatch(t, m, "tab", "viewer", nil)
	grantControl(t, m, "tab", controllerViewer, "viewer")
	arrived, release := c.hold(t, isAction)
	sent := inBackground(func() error {
		return sendInput(t, m, generation, computeraction.Type(longText()))
	})
	await(t, arrived)
	changed := inBackground(func() error {
		_, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{TabId: "tab", Controller: controllerLocal, SessionGeneration: generation})
		return err
	})
	require.Eventually(t, func() bool { return m.SessionState("tab").GetController() == controllerLocal }, testWait, time.Millisecond)
	release()
	require.NoError(t, await(t, changed))
	requireReason(t, await(t, sent), reasonLeaseHeld)
	assert.Equal(t, []string{longText()[:500]}, typedParts(c))
	assert.Equal(t, []string{"user-1: viewer input (1 event)"}, actionEntries(t, m), "a part of the text arrived")
}

// The user and a program can send two batches of one agent at the same time.
func TestAnotherActionDoesNotGetIntoALongText(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	arrived, release := c.hold(t, isAction)
	send := func(action *leapmuxv1.ComputerAction) <-chan error {
		return inBackground(func() error {
			_, err := m.Act(t.Context(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{TabId: "tab", SessionGeneration: generation, Actions: []*leapmuxv1.ComputerAction{action}})
			return err
		})
	}
	typed := send(testType(longText()))
	await(t, arrived)
	pressed := send(testPress("Enter"))
	time.Sleep(20 * time.Millisecond)
	release()
	require.NoError(t, await(t, typed))
	require.NoError(t, await(t, pressed))
	requests := c.requestsWhere(isAction)
	require.Len(t, requests, 4)
	assert.Equal(t, "press", verbOf(requests[3]))
}

// stopText refuses the text that begins with prefix after typed of its characters arrived.
func (c *testCompanion) stopText(prefix string, typed uint32) {
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		action := request.GetExecuteAction().GetAction()
		if !isAction(request) || !strings.HasPrefix(action.GetInput().GetType()+action.GetFill().GetText(), prefix) {
			return nil, false
		}
		refusal := companionRefusal(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "Someone pressed the stop shortcut on the computer.")
		refusal.GetErrorResp().TypedCharacters = typed
		return refusal, true
	})
}

func TestAStoppedTextHasOneCountOfItsCharacters(t *testing.T) {
	t.Parallel()
	const shortcut = "Someone pressed the stop shortcut on the computer."
	for _, tc := range []struct {
		name   string
		action *leapmuxv1.ComputerAction
		prefix string
		typed  uint32
		want   string
		log    string
	}{
		{"during a later part", testType(longText()), "b", 450, "The text stopped after 950 of 1200 characters. " + shortcut, "type [redacted] (interrupted)"},
		{"before a later part", testType(longText()), "b", 0, "The text stopped after 500 of 1200 characters. " + shortcut, "type [redacted] (interrupted)"},
		{"during a short text", testType("héllo"), "h", 2, "The text stopped after 2 of 5 characters. " + shortcut, "type [redacted] (interrupted)"},
		{"before a short text", testType("hello"), "h", 0, shortcut, "type [redacted] (refused)"},
		{"during a fill that the companion types", computeraction.Fill(computeraction.Ref("e2"), "hello"), "h", 3, "The text stopped after 3 of 5 characters. " + shortcut, "fill [redacted] (interrupted)"},
		{"before a fill", computeraction.Fill(computeraction.Ref("e2"), "hello"), "h", 0, shortcut, "fill [redacted] (refused)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, c, generation := setUpRecording(t, ManagerConfig{Queries: openTestQueries(t)})
			c.stopText(tc.prefix, tc.typed)
			done, err := act(t, m, actorAgent, "agent", generation, tc.action, testPress("Enter"))
			require.NoError(t, err)
			assert.Equal(t, tc.want, done.GetEffects()[0].GetErrorMessage())
			interrupted := strings.Contains(tc.log, "interrupted")
			assert.Equal(t, !interrupted, len(done.GetEffects()) == 2, "Enter must not send an incomplete text")
			assert.Equal(t, tc.log, strings.TrimPrefix(actionEntries(t, m)[0], "agent: "))
			assert.NotRegexp(t, `\d+ of \d+`, auditDetails(t, m), "the length of a text is for its sender only")
		})
	}
}
