package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/optionids"
	agentapi "github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type codexResolvedControlSink struct {
	*agenttest.ControlSink
	publishedInstance          string
	canceledInstance           string
	unconditionalCancellations int
}

func TestCodexUnknownFramesPersist(t *testing.T) {
	t.Parallel()
	cases := []agenttest.UnknownFrameCase{
		{Name: "main thread", Frame: []byte(`{"method":"leapmux/probe","params":{"threadId":"main-thread","future":true}}`)},
		{Name: "child thread", Frame: []byte(`{"method":"leapmux/probe","params":{"threadId":"child-1","future":true}}`)},
		{Name: "another thread", Frame: []byte(`{"method":"leapmux/probe","params":{"threadId":"other-thread","future":true}}`), OtherSession: true},
	}
	agenttest.AssertUnknownFramePersists(t, cases, func(t *testing.T, tc agenttest.UnknownFrameCase) *agenttest.Sink {
		sink := &agenttest.Sink{}
		a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
		if tc.Name == "child thread" {
			feedCodexLines(a, `{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/child"}}}`)
		}
		feedCodexLines(a, string(tc.Frame))
		if tc.Name == "child thread" {
			assert.Empty(t, sink.Messages(), "the child frame must not enter the parent transcript")
			return sink.Child("child-of-spawn-1")
		}
		return sink
	})
}

func (s *codexResolvedControlSink) PublishControlRequest(request agentapi.ControlRequest) error {
	s.publishedInstance = request.InstanceID
	return s.ControlSink.PublishControlRequest(request)
}

func (s *codexResolvedControlSink) CancelControlRequest(requestID string) {
	s.unconditionalCancellations++
	s.ControlSink.CancelControlRequest(requestID)
}

func (s *codexResolvedControlSink) CancelControlRequestInstance(requestID, instanceID string) {
	s.canceledInstance = instanceID
	s.ControlSink.CancelControlRequestInstance(requestID, instanceID)
}

func TestCodexResolvedNotificationKeepsReaderFinalizationOwnership(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"open", "answered", "unknown"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			a, controls, _ := newCodexControlAgent(t)
			sink := &codexResolvedControlSink{ControlSink: controls}
			a.sink = agentapi.NewProviderServices(sink)
			if state != "unknown" {
				handleCodexOutput(a, providerkit.ParseLine([]byte(codexCommandApprovalLine)))
			}
			if state == "answered" {
				require.NoError(t, a.SendRawInput(controls.Answer("jsonrpc:7", []byte(`{"jsonrpc":"2.0","id":7,"result":{"decision":"accept"}}`))))
				assert.False(t, a.OutstandingControlForTest("jsonrpc:7"))
			}
			a.handleServerRequestResolved(json.RawMessage(`{"threadId":"main-thread","requestId":7}`))
			assert.Zero(t, sink.unconditionalCancellations)
			assert.False(t, a.OutstandingControlForTest("jsonrpc:7"))
			if state == "open" {
				require.NotEmpty(t, sink.publishedInstance)
				assert.Equal(t, sink.publishedInstance, sink.canceledInstance)
				assert.Equal(t, []string{"jsonrpc:7"}, sink.CanceledControls())
			} else {
				assert.Empty(t, sink.canceledInstance)
				assert.Empty(t, sink.CanceledControls(), "the service owns finalization after a reader answer")
			}
		})
	}
}

func TestCodexControlPublicationFailureReturnsProtocolError(t *testing.T) {
	t.Parallel()
	output := &agenttest.Stdin{}
	sink := &agenttest.ControlSink{PublicationError: errors.New("storage unavailable")}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.SetStdinForTest(agenttest.NopStdin(output))
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","id":37,"method":"item/tool/requestUserInput","params":{"threadId":"main-thread","questions":[]}}`)))
	// handleCodexOutput drains Codex stdout, so queue the failure response and return before waiting for the stdin write.
	var answer string
	require.Eventually(t, func() bool {
		answer = output.String()
		return answer != ""
	}, 2*time.Second, 5*time.Millisecond, "the publication failure is answered")
	assert.JSONEq(t, `{"jsonrpc":"2.0","id":37,"error":{"code":-32603,"message":"LeapMux could not store this control request."}}`, answer)
	assert.Empty(t, sink.PublishedControls())
}

type notificationPersistGuardSink struct {
	agenttest.Sink
	t *testing.T
}

type transientCodexCloseFailureSink struct {
	*agenttest.Sink
	closeFailures int
	closeAttempts int
}

type transientCodexEnsureFailureSink struct {
	*agenttest.Sink
	ensureFailures int
}

type blockingCodexEnsureSink struct {
	*agenttest.Sink
	started chan struct{}
	release chan struct{}
}

type codexEnsureCall struct {
	spawnSpanID      string
	providerChildKey string
	title            string
}

type recordingCodexEnsureSink struct {
	*agenttest.Sink
	ensureCalls    []codexEnsureCall
	childSinkCalls int
}

func (s *recordingCodexEnsureSink) EnsureChildAgent(spec agentapi.ChildAgentSpec) (string, error) {
	spawnSpanID, providerChildKey, title := spec.SpawnSpanID, spec.ProviderChildKey, spec.Title
	s.ensureCalls = append(s.ensureCalls, codexEnsureCall{
		spawnSpanID:      spawnSpanID,
		providerChildKey: providerChildKey,
		title:            title,
	})
	return s.Sink.EnsureChildAgent(spec)
}

func (s *recordingCodexEnsureSink) ChildSink(childAgentID string) agentapi.ProviderServices {
	s.childSinkCalls++
	return s.Sink.ChildSink(childAgentID)
}

func (s *transientCodexCloseFailureSink) CloseBackgroundTask(rowKey string, status bgtask.Status) error {
	s.closeAttempts++
	if s.closeFailures > 0 {
		s.closeFailures--
		return fmt.Errorf("transient registry close failure")
	}
	return s.Sink.CloseBackgroundTask(rowKey, status)
}

func (s *transientCodexEnsureFailureSink) EnsureChildAgent(spec agentapi.ChildAgentSpec) (string, error) {
	if s.ensureFailures > 0 {
		s.ensureFailures--
		return "", fmt.Errorf("transient child creation failure")
	}
	return s.Sink.EnsureChildAgent(spec)
}

func (s *blockingCodexEnsureSink) EnsureChildAgent(spec agentapi.ChildAgentSpec) (string, error) {
	close(s.started)
	<-s.release
	return s.Sink.EnsureChildAgent(spec)
}

func (s *notificationPersistGuardSink) PersistMessage(source leapmuxv1.MessageSource, content agentapi.MessageContent, span agentapi.SpanInfo) error {
	s.t.Fatalf("notification must not be persisted as a regular message: source=%v content=%s", source, string(content.Original))
	return nil
}

// endedContext returns the context of an agent without a process. A request of
// that agent then fails at once, as it does after the process ended.
func endedContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func newCodexAgentWithSink(sink agentapi.ProviderServices) *Agent {
	a := &Agent{
		JSONRPCProcess: providerkit.JSONRPCProcess{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			AgentID: "test-agent",
			Ctx:     endedContext(),
		})},
		sink:               sink,
		threadID:           "main-thread",
		turnRetrySupported: true,
	}
	a.sink = agentapi.NewModelProgressResetSink(a.sink)
	return a
}

func TestHandleCodexOutput_TurnStartedOpensTheTurn(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-42"}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	statusActiveCount := sink.StatusActiveCount()
	sessionInfoCount := sink.SessionInfoCount()
	agent.Mu.Lock()
	turnID := agent.mainTurn.id
	agent.Mu.Unlock()
	assert.Equal(t, 0, statusActiveCount, "turn/started must NOT re-broadcast full status")
	assert.Equal(t, "turn-42", turnID, "interrupts and steering target this turn")
	assert.Equal(t, []bool{true}, sink.TurnActives(),
		"turn/started opens the Worker's activity state AND its input queue's turn")
	// The preceding browser activity heuristic also used a temporary session-info turn ID.
	// No current reader consumes that ID, so the provider sends no additional frame for it.
	assert.Equal(t, 0, sessionInfoCount, "turn/started broadcasts no session info")
}

func TestHandleCodexOutput_TurnStartedFallbackIsNoop(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	// turn/started without turn.id supplies no turn-specific state to broadcast.
	// The sink refreshes git status at turn end.
	input := `{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"t1"}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	statusActiveCount := sink.StatusActiveCount()
	sessionInfoCount := sink.SessionInfoCount()
	assert.Equal(t, 0, statusActiveCount, "turn/started fallback must NOT re-broadcast full status")
	assert.Equal(t, 0, sessionInfoCount, "turn/started fallback broadcasts no session info")
}

func TestHandleCodexOutput_RequestUserInput(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"jsonrpc":"2.0","id":42,"method":"item/tool/requestUserInput","params":{"threadId":"t1","turnId":"turn1","itemId":"item1","questions":[{"id":"q1","header":"Header","question":"Which option?","options":[{"label":"A"}]}]}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.PublishedControlCount())

	rec := sink.LastPublishedControl()
	assert.Equal(t, "jsonrpc:42", rec.RequestID)
	agenttest.AssertPublishedControlKeys(t, codexProvider{}, sink)

	// Verify that the payload preserves the original content.
	var parsed struct {
		Method string `json:"method"`
		ID     int    `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rec.Payload, &parsed))
	assert.Equal(t, "item/tool/requestUserInput", parsed.Method)
	assert.Equal(t, 42, parsed.ID)

	// The handler does not persist an ordinary message.
	assert.Equal(t, 0, sink.MessageCount())
}

func TestHandleCodexOutput_CommandExecutionApproval(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"jsonrpc":"2.0","id":7,"method":"item/commandExecution/requestApproval","params":{"command":"rm -rf /","reason":"cleanup"}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.PublishedControlCount())

	rec := sink.LastPublishedControl()
	assert.Equal(t, "jsonrpc:7", rec.RequestID)
}

func TestHandleCodexOutput_FileChangeApproval(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"jsonrpc":"2.0","id":8,"method":"item/fileChange/requestApproval","params":{"reason":"editing file"}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.PublishedControlCount())

	rec := sink.LastPublishedControl()
	assert.Equal(t, "jsonrpc:8", rec.RequestID)
}

func TestHandleCodexOutput_PermissionsApproval(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"jsonrpc":"2.0","id":9,"method":"item/permissions/requestApproval","params":{"reason":"needs access"}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.PublishedControlCount())

	rec := sink.LastPublishedControl()
	assert.Equal(t, "jsonrpc:9", rec.RequestID)
}

func TestHandleCodexOutput_ACompactionStartIsLiveStateOnly(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	feedCodexLines(a, `{"method":"item/started","params":{"item":{"type":"contextCompaction","id":"compact-1"},"threadId":"main-thread","turnId":"turn1"}}`)
	assert.Empty(t, sink.PersistedNotifications())
	assert.Empty(t, sink.Messages())
	assert.Contains(t, sink.SessionInfos(), map[string]interface{}{"compaction": map[string]interface{}{}})
}

func TestHandleCodexOutput_McpStartupNonFailuresDoNotReachTheTranscript(t *testing.T) {
	t.Parallel()

	for _, status := range []string{`"starting"`, `"ready"`, `"cancelled"`, `{"state":"ready"}`} {
		sink := &notificationPersistGuardSink{t: t}
		agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

		input := fmt.Sprintf(`{"method":"mcpServer/startupStatus/updated","params":{"name":"codex_apps","status":%s}}`, status)
		handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

		assert.Zero(t, sink.NotificationCount(), status)
		assert.Zero(t, sink.MessageCount(), status)
	}
}

func TestHandleCodexOutput_McpStartupFailuresPersistAsAgent(t *testing.T) {
	t.Parallel()

	for _, status := range []string{`"failed"`, `"futureFailure"`, `{"state":"failed","error":"nested failure"}`} {
		sink := &notificationPersistGuardSink{t: t}
		agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

		input := fmt.Sprintf(`{"method":"mcpServer/startupStatus/updated","params":{"name":"codex_apps","status":%s,"error":"startup failed"}}`, status)
		handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

		require.Equal(t, 1, sink.NotificationCount(), status)
		require.Zero(t, sink.MessageCount(), status)
		last := sink.LastNotification()
		assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, last.Source)
		assert.JSONEq(t, input, string(last.Content), "the raw failure envelope stays available")
	}
}

func TestHandleCodexOutput_McpProgressDoesNotReachTheTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/mcpToolCall/progress","params":{"threadId":"main-thread","turnId":"turn-1","itemId":"mcp-1","message":"Working"}}`)))

	assert.Zero(t, sink.NotificationCount())
	assert.Zero(t, sink.MessageCount())
}

func TestHandleCodexOutput_McpOauthSuccessDoesNotReachTheTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"mcpServer/oauthLogin/completed","params":{"name":"docs","threadId":"main-thread","success":true}}`)))

	assert.Zero(t, sink.NotificationCount())
	assert.Zero(t, sink.MessageCount())
}

func TestHandleCodexOutput_McpOauthFailurePersistsAsAgent(t *testing.T) {
	t.Parallel()

	sink := &notificationPersistGuardSink{t: t}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	input := `{"method":"mcpServer/oauthLogin/completed","params":{"name":"docs","threadId":"main-thread","success":false,"error":"authorization failed"}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.NotificationCount())
	require.Zero(t, sink.MessageCount())
	assert.JSONEq(t, input, string(sink.LastNotification().Content))
}

func TestHandleCodexOutput_SubagentFailuresRouteToTheChildTranscript(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		input string
	}{
		{
			name:  "MCP OAuth",
			input: `{"method":"mcpServer/oauthLogin/completed","params":{"name":"docs","threadId":"child-1","success":false,"error":"authorization failed"}}`,
		},
		{
			name:  "MCP startup",
			input: `{"method":"mcpServer/startupStatus/updated","params":{"threadId":"child-1","name":"docs","status":"failed","error":"startup failed"}}`,
		},
		{
			name:  "hook",
			input: `{"method":"hook/completed","params":{"threadId":"child-1","turnId":"child-turn","run":{"id":"hook-1","eventName":"preToolUse","handlerType":"command","sourcePath":"/hooks/check.sh","status":"failed","statusMessage":"hook failed","entries":[{"kind":"error","text":"permission denied"}]}}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &agenttest.Sink{}
			agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"collabAgentToolCall","id":"spawn-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"inspect","agentsStates":{}}}}`)))
			parentCount := sink.MessageCount()

			handleCodexOutput(agent, providerkit.ParseLine([]byte(tc.input)))

			assert.Equal(t, parentCount, sink.MessageCount(), "the parent transcript must not receive the child failure")
			assert.Zero(t, sink.NotificationCount(), "the parent notification thread must stay unchanged")
			child := sink.Child("child-of-spawn-1")
			require.Equal(t, 1, child.NotificationCount())
			assert.JSONEq(t, tc.input, string(child.LastNotification().Content))
		})
	}
}

func TestHandleCodexOutput_SubagentFailureWaitsForItsRoute(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	failure := `{"method":"hook/completed","params":{"threadId":"child-1","turnId":"child-turn","run":{"id":"hook-1","status":"blocked","statusMessage":"policy blocked the hook"}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(failure)))
	assert.Zero(t, sink.MessageCount())
	assert.Zero(t, sink.NotificationCount())

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/reviewer"}}}`)))

	child := sink.Child("child-of-spawn-1")
	require.Equal(t, 1, child.NotificationCount())
	assert.JSONEq(t, failure, string(child.LastNotification().Content))
}

// Each RENDER notice persists its raw frame so the frontend words it.
func TestHandleCodexOutput_RenderNoticesPersistRaw(t *testing.T) {
	t.Parallel()

	for _, input := range []string{
		`{"method":"warning","params":{"threadId":"main-thread","message":"careful"}}`,
		`{"method":"configWarning","params":{"summary":"Error parsing rules; custom rules not applied.","details":"unexpected token","path":"/home/u/.codex/rules/x.rules"}}`,
		`{"method":"deprecationNotice","params":{"summary":"The foo option is deprecated","details":"Use bar instead."}}`,
		`{"method":"model/verification","params":{"threadId":"main-thread","turnId":"u1","verifications":["trustedAccessForCyber"]}}`,
		`{"method":"modelProvider/authRecoveryStarted","params":{"threadId":"main-thread","turnId":"u1","provider":"amazon-bedrock","message":"AWS session has expired. Reauthenticating..."}}`,
		`{"method":"modelProvider/authRecoveryCompleted","params":{"threadId":"main-thread","turnId":"u1","provider":"amazon-bedrock","message":"Reauthenticated."}}`,
	} {
		sink := &agenttest.Sink{}
		agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

		handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

		require.Equal(t, 1, sink.NotificationCount(), input)
		assert.Zero(t, sink.MessageCount(), input)
		assert.JSONEq(t, input, string(sink.LastNotification().Content), input)
	}
}

// A notice that repeats with the same text tells the reader nothing new, so
// each of the three repeating notices keeps one row per Codex process.
func TestHandleCodexOutput_NoticesDedupePerProcess(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		input   string
		changed string
		// The verification notice is one fixed sentence, so it stays deduped
		// even when the turn that carries it changes.
		changedAdds bool
	}{
		{
			name:        "configWarning",
			input:       `{"method":"configWarning","params":{"summary":"Error parsing rules","details":"unexpected token","path":"/home/u/.codex/rules/x.rules"}}`,
			changed:     `{"method":"configWarning","params":{"summary":"Error parsing rules","details":"a different detail","path":"/home/u/.codex/rules/x.rules"}}`,
			changedAdds: true,
		},
		{
			name:        "deprecationNotice",
			input:       `{"method":"deprecationNotice","params":{"summary":"The foo option is deprecated","details":"Use bar instead."}}`,
			changed:     `{"method":"deprecationNotice","params":{"summary":"The baz option is deprecated","details":"Use bar instead."}}`,
			changedAdds: true,
		},
		{
			name:    "model/verification",
			input:   `{"method":"model/verification","params":{"threadId":"main-thread","turnId":"u1","verifications":["trustedAccessForCyber"]}}`,
			changed: `{"method":"model/verification","params":{"threadId":"main-thread","turnId":"u2","verifications":["trustedAccessForCyber"]}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sink := &agenttest.Sink{}
			agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

			handleCodexOutput(agent, providerkit.ParseLine([]byte(tc.input)))
			handleCodexOutput(agent, providerkit.ParseLine([]byte(tc.input)))
			require.Equal(t, 1, sink.NotificationCount(), "one row per distinct text per process")

			handleCodexOutput(agent, providerkit.ParseLine([]byte(tc.changed)))
			if tc.changedAdds {
				require.Equal(t, 2, sink.NotificationCount(), "a different text is a new row")
			} else {
				require.Equal(t, 1, sink.NotificationCount(), "one fixed notice per process")
			}
		})
	}
}

// The dedupe key includes the method. A config warning and a deprecation notice
// with the same fields are two different notices, and each keeps its row.
func TestHandleCodexOutput_NoticeDedupeKeepsEachMethodApart(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	configWarning := `{"method":"configWarning","params":{"summary":"The foo option is deprecated","details":"Use bar instead."}}`
	deprecationNotice := `{"method":"deprecationNotice","params":{"summary":"The foo option is deprecated","details":"Use bar instead."}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(configWarning)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(deprecationNotice)))

	notifications := sink.PersistedNotifications()
	require.Len(t, notifications, 2, "each method keeps its own row")
	assert.JSONEq(t, configWarning, string(notifications[0].Content))
	assert.JSONEq(t, deprecationNotice, string(notifications[1].Content))
}

// The verification notice draws text only for the trustedAccessForCyber flag.
// A verification frame without that flag must not use up the one row that the
// flagged frame needs.
func TestHandleCodexOutput_VerificationDedupeKeepsEachFlagSetApart(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	unflagged := `{"method":"model/verification","params":{"threadId":"main-thread","turnId":"u1","verifications":[]}}`
	flagged := `{"method":"model/verification","params":{"threadId":"main-thread","turnId":"u2","verifications":["trustedAccessForCyber"]}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(unflagged)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(flagged)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(flagged)))

	notifications := sink.PersistedNotifications()
	require.Len(t, notifications, 2, "one row per distinct flag set per process")
	assert.JSONEq(t, flagged, string(notifications[1].Content))
}

// thread/compacted and thread/name/updated route by threadId, as every other
// stored frame does. A child's frame waits for its route and then reaches the
// child transcript, never the parent.
func TestHandleCodexOutput_UnknownMetadataRoutesByThreadID(t *testing.T) {
	t.Parallel()

	for _, method := range []string{contracts.CodexMethodThreadCompacted, contracts.CodexMethodThreadNameUpdated} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()

			sink := &agenttest.Sink{}
			agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			main := fmt.Sprintf(`{"method":%q,"params":{"threadId":"main-thread","turnId":"root-turn"}}`, method)
			child := fmt.Sprintf(`{"method":%q,"params":{"threadId":"child-1","turnId":"child-turn"}}`, method)

			handleCodexOutput(agent, providerkit.ParseLine([]byte(main)))
			handleCodexOutput(agent, providerkit.ParseLine([]byte(child)))
			require.Equal(t, 1, sink.MessageCount(), "only the main frame reaches the parent")
			assert.JSONEq(t, main, string(sink.Messages()[0].Content))

			handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/child"}}}`)))

			assert.Equal(t, 1, sink.MessageCount(), "the parent transcript stays unchanged")
			childSink := sink.Child("child-of-spawn-1")
			require.Equal(t, 1, childSink.MessageCount(), "the queued child frame reaches the child")
			assert.JSONEq(t, child, string(childSink.Messages()[0].Content))
		})
	}
}

// The guardian notice for an approved call repeats an outcome the tool card
// already shows.
func TestHandleCodexOutput_GuardianApprovedNoticeIsDropped(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"guardianWarning","params":{"threadId":"main-thread","message":"Automatic approval review approved (rm -rf build)"}}`)))

	assert.Zero(t, sink.NotificationCount())
	assert.Zero(t, sink.MessageCount())
}

// thread/closed has no transcript content. A main thread closing under the
// running worker stays in the log.
func TestHandleCodexOutput_ThreadClosedPersistsNothing(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"thread/closed","params":{"threadId":"main-thread"}}`)))

	assert.Zero(t, sink.NotificationCount())
	assert.Zero(t, sink.MessageCount())
	assert.Zero(t, sink.SessionInfoCount())
}

// The automatic review holds one call before it runs. The hold is live state:
// the tool card's badge shows it, and no transcript row appears.
func TestHandleCodexOutput_AutoApprovalReviewStartedBroadcastsTheHold(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.sink.UpdateSessionID("main-session")

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/autoApprovalReview/started","params":{"threadId":"main-thread","turnId":"u1","startedAtMs":1792000000000,"reviewId":"r1","targetItemId":"call_1","review":{"status":"inProgress","riskLevel":null,"userAuthorization":null,"rationale":null},"action":{"type":"command","source":"shell","command":"rm -rf build","cwd":"/w"}}}`)))

	assert.Zero(t, sink.NotificationCount(), "the hold writes no row")
	assert.Zero(t, sink.MessageCount())
	require.Equal(t, 1, sink.SessionInfoCount())
	tool, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyRunningTool)
	require.True(t, ok)
	assert.Equal(t, map[string]interface{}{
		contracts.RunningToolFieldSpanId:          "call_1",
		contracts.RunningToolFieldAgentSessionId:  "main-session",
		contracts.RunningToolFieldPermissionCheck: true,
	}, tool, "the hold states the call, the session of its rows and the check")
}

// A review that identifies no call broadcasts nothing.
func TestHandleCodexOutput_AutoApprovalReviewWithoutATargetBroadcastsNothing(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/autoApprovalReview/started","params":{"threadId":"main-thread","turnId":"u1","reviewId":"r1","targetItemId":null,"review":{"status":"inProgress"}}}`)))

	assert.Zero(t, sink.SessionInfoCount())
}

// A denied review that identifies no call still states its verdict. It has no
// tool card to release, so it broadcasts nothing.
func TestHandleCodexOutput_AutoApprovalReviewCompletedWithoutATargetPersistsTheVerdict(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	input := `{"method":"item/autoApprovalReview/completed","params":{"threadId":"main-thread","turnId":"u1","reviewId":"r1","targetItemId":null,"decisionSource":"agent","review":{"status":"denied","rationale":"touches secrets"},"action":{"type":"command","source":"shell","command":"rm -rf build","cwd":"/w"}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.NotificationCount())
	assert.JSONEq(t, input, string(sink.LastNotification().Content))
	assert.Zero(t, sink.SessionInfoCount(), "no call holds, so nothing ends")
}

// A child's review holds a call in the child transcript. The hold broadcasts
// on the child sink and carries the child's session, which the child's rows
// carry, so the child's tool card matches it.
func TestHandleCodexOutput_ChildAutoApprovalReviewBroadcastsOnTheChildSink(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.sink.UpdateSessionID("main-session")
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/child"}}}`)))
	child := sink.Child("child-of-spawn-1")
	child.UpdateSessionID("child-session")
	parentInfos := sink.SessionInfoCount()

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/autoApprovalReview/started","params":{"threadId":"child-1","turnId":"child-turn","reviewId":"r1","targetItemId":"call_1","review":{"status":"inProgress"}}}`)))

	tool, ok := child.LastSessionInfoValue(contracts.SessionInfoKeyRunningTool)
	require.True(t, ok, "the child sink receives the hold")
	assert.Equal(t, map[string]interface{}{
		contracts.RunningToolFieldSpanId:          "call_1",
		contracts.RunningToolFieldAgentSessionId:  "child-session",
		contracts.RunningToolFieldPermissionCheck: true,
	}, tool)
	assert.Equal(t, parentInfos, sink.SessionInfoCount(), "the parent sink receives nothing")

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/autoApprovalReview/completed","params":{"threadId":"child-1","turnId":"child-turn","reviewId":"r1","targetItemId":"call_1","review":{"status":"approved"},"action":{"type":"command","command":"ls"}}}`)))

	tool, ok = child.LastSessionInfoValue(contracts.SessionInfoKeyRunningTool)
	require.True(t, ok)
	assert.Equal(t, map[string]interface{}{
		contracts.RunningToolFieldSpanId:          "call_1",
		contracts.RunningToolFieldAgentSessionId:  "child-session",
		contracts.RunningToolFieldPermissionCheck: nil,
	}, tool, "the completed review ends the child's hold")
	assert.Equal(t, parentInfos, sink.SessionInfoCount(), "the parent sink receives nothing")
}

// A child whose route does not exist has no tool card to hold. The review
// broadcasts nothing, and above all nothing on the parent sink.
func TestHandleCodexOutput_UnroutedChildAutoApprovalReviewBroadcastsNothing(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/autoApprovalReview/started","params":{"threadId":"child-unknown","turnId":"child-turn","reviewId":"r1","targetItemId":"call_1","review":{"status":"inProgress"}}}`)))

	assert.Zero(t, sink.SessionInfoCount())
	assert.Zero(t, sink.NotificationCount())
}

// A review hold can be the first child frame that resolves a recovered route.
// It must replay the child frames that waited for that route first, as every
// other route site does, so the queued rows keep their order.
func TestHandleCodexOutput_ChildAutoApprovalReviewReplaysTheQueuedChildFrames(t *testing.T) {
	t.Parallel()

	sink := &transientCodexEnsureFailureSink{Sink: &agenttest.Sink{}, ensureFailures: 2}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	// The first creation attempt fails, so the route does not exist yet.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/child"}}}`)))
	// The second attempt fails too, so the warning waits in the child queue.
	warning := `{"method":"warning","params":{"threadId":"child-1","message":"careful"}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(warning)))
	require.Zero(t, sink.NotificationCount())

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/autoApprovalReview/started","params":{"threadId":"child-1","turnId":"child-turn","reviewId":"r1","targetItemId":"call_1","review":{"status":"inProgress"}}}`)))

	child := sink.Child("child-of-spawn-1")
	require.Equal(t, 1, child.NotificationCount(), "the queued warning replays when the hold resolves the route")
	assert.JSONEq(t, warning, string(child.LastNotification().Content))
	assert.Zero(t, sink.NotificationCount(), "the parent transcript stays unchanged")
}

// Every review outcome ends the hold, a status from a later Codex release
// included. The auto-review tests own which reviews reach the transcript.
func TestHandleCodexOutput_AutoApprovalReviewCompletedEndsTheHold(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		status string
	}{
		{status: "denied"},
		{status: "timedOut"},
		{status: "approved"},
		{status: "aborted"},
		{status: "inProgress"},
		{status: "aStatusFromALaterRelease"},
		{status: ""},
	} {
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()

			sink := &agenttest.Sink{}
			agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			input := fmt.Sprintf(`{"method":"item/autoApprovalReview/completed","params":{"threadId":"main-thread","turnId":"u1","startedAtMs":1792000000000,"completedAtMs":1792000004000,"reviewId":"r1","targetItemId":"call_1","decisionSource":"agent","review":{"status":%q,"riskLevel":"high","userAuthorization":null,"rationale":"touches secrets"},"action":{"type":"command","source":"shell","command":"rm -rf build","cwd":"/w"}}}`, tc.status)

			handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

			require.Equal(t, 1, sink.SessionInfoCount(), "every outcome ends the hold")
			tool, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyRunningTool)
			require.True(t, ok)
			fields := tool.(map[string]interface{})
			assert.Equal(t, "call_1", fields[contracts.RunningToolFieldSpanId])
			assert.Nil(t, fields[contracts.RunningToolFieldPermissionCheck], "the hold ends")
		})
	}
}

// The buffering notice persists raw and, while the answer can still be
// replayed, offers a retry on the faster model. Repeats of one turn fold into
// one row through the Classify key (see TestCodexClassifyFoldsRetryAndBufferingNotices).
func TestHandleCodexOutput_SafetyBufferingOffersAFasterRetry(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.model = "gpt-5.4"
	a.mainTurn.id = "turn-1"
	a.mainTurn.input = []map[string]interface{}{{"type": "text", "text": "Hello."}}
	input := `{"method":"model/safetyBuffering/updated","params":{"threadId":"main-thread","turnId":"turn-1","model":"gpt-5.4","useCases":["cyber"],"reasons":["probes"],"showBufferingUi":true,"fasterModel":"gpt-5.5"}}`

	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.NotificationCount())
	assert.JSONEq(t, input, string(sink.LastNotification().Content))
	offer, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyTurnRetryOffer)
	require.True(t, ok)
	assert.Equal(t, map[string]interface{}{
		contracts.TurnRetryOfferFieldTurnId:       "turn-1",
		contracts.TurnRetryOfferFieldModel:        "gpt-5.5",
		contracts.TurnRetryOfferFieldLearnMoreUrl: codexTurnRetryLearnMoreURL,
	}, offer, "the offer carries exactly the contract fields")
}

// The Codex TUI offers the retry only while the answer can still be replayed.
// A condition that does not hold suppresses the offer and keeps the notice.
func TestHandleCodexOutput_SafetyBufferingOfferConditions(t *testing.T) {
	t.Parallel()

	const frame = `{"method":"model/safetyBuffering/updated","params":{"threadId":"main-thread","turnId":"turn-1","model":"gpt-5.4","showBufferingUi":true,"fasterModel":"%s"}}`

	for _, tc := range []struct {
		name    string
		frame   string
		prepare func(a *Agent)
	}{
		{
			name:  "no faster model",
			frame: `{"method":"model/safetyBuffering/updated","params":{"threadId":"main-thread","turnId":"turn-1","model":"gpt-5.4","showBufferingUi":true,"fasterModel":""}}`,
		},
		{
			name:  "the current model is the fastest",
			frame: `{"method":"model/safetyBuffering/updated","params":{"threadId":"main-thread","turnId":"turn-1","model":"gpt-5.4","showBufferingUi":true,"fasterModel":"gpt-5.4"}}`,
		},
		{
			name:  "a different turn",
			frame: `{"method":"model/safetyBuffering/updated","params":{"threadId":"main-thread","turnId":"turn-9","model":"gpt-5.4","showBufferingUi":true,"fasterModel":"gpt-5.5"}}`,
		},
		{
			name:  "no retained input",
			frame: fmt.Sprintf(frame, "gpt-5.5"),
			prepare: func(a *Agent) {
				a.mainTurn.input = nil
			},
		},
		{
			name:  "the answer already started",
			frame: fmt.Sprintf(frame, "gpt-5.5"),
			prepare: func(a *Agent) {
				a.mainTurn.agentMessageStarted = true
			},
		},
		{
			name:  "a retry is in flight",
			frame: fmt.Sprintf(frame, "gpt-5.5"),
			prepare: func(a *Agent) {
				a.retry = &codexTurnRetry{a: a}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sink := &agenttest.Sink{}
			a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			a.model = "gpt-5.4"
			a.mainTurn.id = "turn-1"
			a.mainTurn.input = []map[string]interface{}{{"type": "text", "text": "Hello."}}
			if tc.prepare != nil {
				tc.prepare(a)
			}

			handleCodexOutput(a, providerkit.ParseLine([]byte(tc.frame)))

			require.Equal(t, 1, sink.NotificationCount(), "the notice persists")
			assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyTurnRetryOffer),
				"no offer is made")
		})
	}
}

// The offer ends when the answer can no longer be replayed or the turn ends.
// Each trigger broadcasts the withdrawal.
func TestHandleCodexOutput_SafetyBufferingClearTriggers(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		trigger func(a *Agent)
	}{
		{
			name: "the buffering stops",
			trigger: func(a *Agent) {
				handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"model/safetyBuffering/updated","params":{"threadId":"main-thread","turnId":"turn-1","showBufferingUi":false}}`)))
			},
		},
		{
			name: "the first agent delta",
			trigger: func(a *Agent) {
				handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"threadId":"main-thread","itemId":"m1","delta":"Hi"}}`)))
			},
		},
		{
			name: "the first agent item",
			trigger: func(a *Agent) {
				handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"agentMessage","id":"m1","text":""}}}`)))
			},
		},
		{
			name: "the turn ends",
			trigger: func(a *Agent) {
				handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"completed"}}}`)))
			},
		},
		{
			name: "the user stops",
			trigger: func(a *Agent) {
				// A stop with no running turn still withdraws the offer.
				a.Mu.Lock()
				a.mainTurn.id = ""
				a.Mu.Unlock()
				_ = a.Interrupt(agentapi.StopContext{})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sink := &agenttest.Sink{}
			a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			armRetryableTurn(t, a, sink)
			require.Len(t, sink.SessionInfoValues(contracts.SessionInfoKeyTurnRetryOffer), 1)

			tc.trigger(a)

			values := sink.SessionInfoValues(contracts.SessionInfoKeyTurnRetryOffer)
			require.Len(t, values, 2, "the withdrawal broadcasts")
			assert.Nil(t, values[1])
			a.Mu.Lock()
			offer := a.retryOffer
			a.Mu.Unlock()
			assert.Nil(t, offer)
		})
	}
}

// A child thread persists its own buffering notice and holds no offer: the
// offer belongs to the running main turn.
func TestHandleCodexOutput_SafetyBufferingOnAChildMakesNoOffer(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.model = "gpt-5.4"
	a.mainTurn.id = "turn-1"
	a.mainTurn.input = []map[string]interface{}{{"type": "text", "text": "Hello."}}
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/child"}}}`)))
	input := `{"method":"model/safetyBuffering/updated","params":{"threadId":"child-1","turnId":"child-turn","model":"gpt-5.4","showBufferingUi":true,"fasterModel":"gpt-5.5"}}`

	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

	child := sink.Child("child-of-spawn-1")
	require.Equal(t, 1, child.NotificationCount())
	assert.JSONEq(t, input, string(child.LastNotification().Content))
	assert.Zero(t, sink.NotificationCount(), "the parent transcript stays unchanged")
	assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyTurnRetryOffer))
}

// A child's answer starts the child's own turn. The parent's offer identifies the
// parent turn and stays live: only the parent's own text ends it.
func TestHandleCodexOutput_ChildAgentTextKeepsTheParentRetryOffer(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	armRetryableTurn(t, a, sink)
	// Spawn child-1 so its frames route to its own transcript.
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/child"}}}`)))

	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"threadId":"child-1","itemId":"m1","delta":"Child text"}}`)))
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"child-1","turnId":"child-turn","item":{"type":"agentMessage","id":"m2","text":""}}}`)))

	assert.Len(t, sink.SessionInfoValues(contracts.SessionInfoKeyTurnRetryOffer), 1,
		"the child text broadcasts no withdrawal")
	a.Mu.Lock()
	offer := a.retryOffer
	a.Mu.Unlock()
	require.NotNil(t, offer)
	assert.Equal(t, "turn-1", offer.turnID)
}

// The `error` frame carries its text in `params.error.message`. The old reader
// decoded `params.message`, which is always empty, so no error ever reached the
// transcript.
func TestHandleCodexOutput_ErrorWillRetryPersistsTheRawFrame(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	input := `{"jsonrpc":"2.0","method":"error","params":{"error":{"message":"Reconnecting... 2/5","codexErrorInfo":null,"additionalDetails":null},"willRetry":true,"threadId":"main-thread","turnId":"u1"}}`

	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.NotificationCount(), "the reader must see that Codex keeps trying")
	assert.Zero(t, sink.MessageCount())
	assert.JSONEq(t, input, string(sink.LastNotification().Content))
}

func TestHandleCodexOutput_ErrorRoutesByThreadId(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	input := `{"jsonrpc":"2.0","method":"error","params":{"error":{"message":"Reconnecting... 1/5","codexErrorInfo":null,"additionalDetails":null},"willRetry":true,"threadId":"child-1","turnId":"u1"}}`

	// The frame arrives before the route exists and waits in the child queue.
	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))
	assert.Zero(t, sink.MessageCount())
	assert.Zero(t, sink.NotificationCount(), "the parent transcript must not receive the child error")

	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/child"}}}`)))

	child := sink.Child("child-of-spawn-1")
	require.Equal(t, 1, child.NotificationCount())
	assert.JSONEq(t, input, string(child.LastNotification().Content))
}

// A final error duplicates the failed turn's `turn/completed`, whose TurnError
// codexResultDivider already draws with its details.
func TestHandleCodexOutput_ErrorWithoutRetryPersistsNothing(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","method":"error","params":{"error":{"message":"This request has been flagged for potentially high-risk cyber activity.","codexErrorInfo":"cyberPolicy"},"willRetry":false,"threadId":"main-thread","turnId":"u1"}}`)))

	assert.Zero(t, sink.NotificationCount())
	assert.Zero(t, sink.MessageCount())
	assert.Empty(t, sink.LeapMuxNotifications())
}

// The default path stores each unclaimed frame as its own message row. Two
// plan updates in one notification-thread row freeze the plan card on the first
// plan: the row's classifier reads the wrapper's first message.
func TestHandleCodexOutput_DefaultPathFramesAreStandaloneMessageRows(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	first := `{"method":"turn/plan/updated","params":{"threadId":"main-thread","plan":[{"step":"Inspect","status":"inProgress"}]}}`
	second := `{"method":"turn/plan/updated","params":{"threadId":"main-thread","plan":[{"step":"Inspect","status":"completed"},{"step":"Write","status":"inProgress"}]}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(first)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(second)))

	require.Equal(t, 2, sink.MessageCount(), "each frame is its own message row")
	assert.Zero(t, sink.NotificationCount(), "the default path joins no notification thread")
	messages := sink.Messages()
	assert.JSONEq(t, first, string(messages[0].Content))
	assert.JSONEq(t, second, string(messages[1].Content))
}

func TestHandleCodexOutput_AnOrphanReplyStoresNoRow(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	feedCodexLines(a, `{"id":7,"result":{}}`)
	assert.Empty(t, sink.Messages())
	assert.Empty(t, sink.PersistedNotifications())
}

func TestHandleCodexOutput_ACompletedUserMessageStoresNoRow(t *testing.T) {
	t.Parallel()
	for _, threadID := range []string{"main-thread", "child-1"} {
		t.Run(threadID, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			feedCodexLines(a, `{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/child"}}}`)
			feedCodexLines(a, fmt.Sprintf(`{"method":"item/completed","params":{"threadId":%q,"item":{"type":"userMessage","id":"input-1","content":[{"type":"text","text":"Hello"}]}}}`, threadID))
			assert.Empty(t, sink.Messages())
			assert.Empty(t, sink.PersistedNotifications())
			child := sink.Child("child-of-spawn-1")
			require.NotNil(t, child)
			assert.Empty(t, child.Messages())
			assert.Empty(t, child.PersistedNotifications())
		})
	}
}

func TestHandleCodexOutput_AUserMessageCompletionCannotResolveAModelRetry(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	feedCodexLines(a,
		`{"method":"error","params":{"threadId":"main-thread","willRetry":true,"error":{"message":"retry"}}}`,
		`{"method":"item/completed","params":{"threadId":"main-thread","item":{"type":"userMessage","id":"input-1","content":[]}}}`,
	)
	assert.Empty(t, sink.LeapMuxNotifications(), "a user input is not model output")
}

// The child transcript stores a child's default-path frames with the same
// primitive as the main thread's: one message row per frame, whether the frame
// waited for its route or arrived after the route existed.
func TestHandleCodexOutput_ChildDefaultPathFramesAreStandaloneMessageRows(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	first := `{"method":"turn/plan/updated","params":{"threadId":"child-1","plan":[{"step":"Inspect","status":"inProgress"}]}}`
	second := `{"method":"turn/plan/updated","params":{"threadId":"child-1","plan":[{"step":"Inspect","status":"completed"},{"step":"Write","status":"inProgress"}]}}`

	// The first frame waits in the child queue; the second arrives after the
	// route exists.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(first)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/child"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(second)))

	assert.Zero(t, sink.MessageCount(), "the parent transcript stays unchanged")
	assert.Zero(t, sink.NotificationCount(), "the parent notification thread stays unchanged")
	child := sink.Child("child-of-spawn-1")
	require.Equal(t, 2, child.MessageCount(), "each child frame is its own message row")
	assert.Zero(t, child.NotificationCount())
	messages := child.Messages()
	assert.JSONEq(t, first, string(messages[0].Content))
	assert.JSONEq(t, second, string(messages[1].Content))
}

// A frame that identifies a child thread belongs to the child's transcript,
// whether the default path stores it (the plan) or a claimed case stores it
// (the warning). The parent's to-do list reads only the parent's own rows, so a
// child plan in the parent replaced the parent's list.
func TestHandleCodexOutput_QueuedChildFramesRouteToTheChildTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	plan := `{"method":"turn/plan/updated","params":{"threadId":"child-1","plan":[{"step":"child step","status":"inProgress"}]}}`
	warning := `{"method":"warning","params":{"threadId":"child-1","message":"careful"}}`

	// Both frames arrive before the route exists and wait in the child queue.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(plan)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(warning)))
	assert.Zero(t, sink.MessageCount(), "the parent transcript must not receive a queued child frame")
	assert.Zero(t, sink.NotificationCount(), "the parent notification thread must stay unchanged")

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/child"}}}`)))

	assert.Zero(t, sink.MessageCount(), "the parent transcript must not receive the child frame")
	assert.Zero(t, sink.NotificationCount(), "the parent notification thread must stay unchanged")
	child := sink.Child("child-of-spawn-1")
	stored := append(append([]agenttest.Message{}, child.Messages()...), child.PersistedNotifications()...)
	require.Len(t, stored, 2, "the child transcript owns both frames")
	assert.JSONEq(t, plan, string(stored[0].Content))
	assert.JSONEq(t, warning, string(stored[1].Content))
}

func TestHandleCodexOutput_MultiAgentV2PersistsPromptAndMirrorsFinalReport(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"rawResponseItem/completed","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"function_call","name":"spawn_agent","namespace":"collaboration","arguments":"{\"message\":\"Inspect the parser.\",\"task_name\":\"parser-review\"}","call_id":"spawn-1"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/parser-review"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"child-1","turnId":"child-turn","item":{"type":"agentMessage","id":"report-1","text":"**Parser report**\n\n- Finding","phase":null}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"child-1","turn":{"id":"child-turn","status":"completed","items":[],"error":null}}}`)))

	child := sink.Child("child-of-spawn-1")
	childMessages := child.Messages()
	require.Len(t, childMessages, 3, "the prompt must precede the native final report and turn end")
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, childMessages[0].Source)
	assert.JSONEq(t, `{"content":"Inspect the parser."}`, string(childMessages[0].Content))
	assert.Contains(t, string(childMessages[1].Content), "Parser report")

	reports := sink.LeapMuxNotifications()
	require.Len(t, reports, 1, "the direct parent receives one report copy")
	assert.Equal(t, "subagent_report", reports[0]["type"])
	assert.Equal(t, "**Parser report**\n\n- Finding", reports[0]["text"])
	assert.Equal(t, "parser-review", reports[0]["label"])
}

func TestHandleCodexOutput_RawResponseMirrorsAddNoTranscriptRows(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	for _, raw := range []string{
		`{"method":"rawResponseItem/completed","params":{"threadId":"main-thread","item":{"type":"function_call","name":"exec_command","arguments":"{}","call_id":"call-1"}}}`,
		`{"method":"rawResponseItem/completed","params":{"threadId":"main-thread","item":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}}}`,
	} {
		handleCodexOutput(a, providerkit.ParseLine([]byte(raw)))
	}

	assert.Zero(t, sink.MessageCount())
	assert.Zero(t, sink.NotificationCount())
}

func TestHandleCodexOutput_V1ChildMirrorsFinalReportWithoutAnAgentPath(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"collabAgentToolCall","id":"spawn-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"Inspect the parser.","agentsStates":{}}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"child-1","turnId":"child-turn","item":{"type":"agentMessage","id":"report-1","text":"Parser report","phase":"final_answer"}}}`)))

	reports := sink.LeapMuxNotifications()
	require.Len(t, reports, 1)
	assert.Equal(t, "Parser report", reports[0]["text"])
	assert.Equal(t, "Inspect the parser.", reports[0]["label"])
}

func TestHandleCodexOutput_PublishedChildReportDropsRetainedText(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/reviewer"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"child-1","turnId":"child-turn","item":{"type":"agentMessage","id":"report-1","text":"A long report","phase":"final_answer"}}}`)))

	agent.Mu.Lock()
	state := agent.collabChildren["child-1"]
	require.NotNil(t, state)
	assert.Empty(t, state.reportCandidateText)
	assert.Empty(t, state.reportCandidateItemID)
	agent.Mu.Unlock()
}

func TestHandleCodexOutput_ThreadNameUpdatedPersistsRawAsAgent(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"thread/name/updated","params":{"threadId":"main-thread","name":"Refactoring auth"}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.MessageCount(), "an unclaimed method retains its raw frame")
	assert.Zero(t, sink.NotificationCount(), "an unclaimed method joins no notification thread")
	last := sink.Messages()[0]
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, last.Source,
		"Codex-emitted lifecycle metadata must persist as AGENT")
	assert.JSONEq(t, input, string(last.Content),
		"raw envelope must be preserved so future renderers can read every field")
}

func TestHandleCodexOutput_RateLimitExceededSchedulesResume(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":{"usedPercent":100,"windowDurationMins":300,"resetsAt":1893456000},"secondary":{"usedPercent":20,"windowDurationMins":10080,"resetsAt":1894000000}}}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.AutoScheduleCount())
	schedule := sink.LastAutoSchedule()
	require.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, schedule.Kind)
	require.True(t, schedule.ResetAt.Equal(time.Unix(1893456000, 0).UTC()))

	assert.Zero(t, sink.NotificationCount(), "account state must not become transcript history")
}

// Codex reports account rate limits after every model call.
// One turn with a tool call formerly persisted the same rate-limit sentence twice.
// A repeated unchanged snapshot supplies no new state and therefore needs no transcript row.
func TestHandleCodexOutput_RateLimitsStayOutOfTheTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":{"usedPercent":92,"windowDurationMins":10080,"resetsAt":1893456000}}},"emittedAtMs":1}`
	repeat := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":{"usedPercent":92,"windowDurationMins":10080,"resetsAt":1893456000}}},"emittedAtMs":2}`
	changed := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":{"usedPercent":93,"windowDurationMins":10080,"resetsAt":1893456000}}},"emittedAtMs":3}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(repeat)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(changed)))

	require.Zero(t, sink.NotificationCount())
	// The live surfaces still see every report: a late subscriber reads the
	// broadcast, and the resume decision runs on each one.
	assert.Equal(t, 3, sink.SessionInfoCount(), "every report refreshes the popover")
}

// TestHandleCodexOutput_RateLimitBroadcastsSnakeCaseWire verifies the snake_case rate_limits shape in Codex session information.
// Codex and Claude broadcast the same tier fields, so the frontend reads one format.
func TestHandleCodexOutput_RateLimitBroadcastsSnakeCaseWire(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":{"usedPercent":85,"windowDurationMins":300,"resetsAt":1893456000},"secondary":{"usedPercent":10,"windowDurationMins":10080,"resetsAt":1894000000}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.SessionInfoCount())
	info := sink.LastSessionInfo()
	rateLimits, ok := info["rate_limits"].(map[string]interface{})
	require.True(t, ok, "broadcast must carry rate_limits in snake_case, got %#v", info)
	assert.Equal(t, "replace", rateLimits["mode"])
	rateLimits, ok = rateLimits["values"].(map[string]interface{})
	require.True(t, ok, "rate_limits must carry a values map")

	primary, ok := rateLimits["five_hour"].(map[string]interface{})
	require.True(t, ok, "primary tier should be keyed by rate_limit_type=five_hour")
	assert.Equal(t, "five_hour", primary["rate_limit_type"])
	assert.Equal(t, "allowed_warning", primary["status"])
	assert.Equal(t, 0.85, primary["utilization"])
	assert.Equal(t, int64(1893456000), primary["resets_at"])

	secondary, ok := rateLimits["seven_day"].(map[string]interface{})
	require.True(t, ok, "secondary tier should be keyed by rate_limit_type=seven_day")
	assert.Equal(t, "seven_day", secondary["rate_limit_type"])
}

func TestHandleCodexOutput_RateLimitsByLimitIDPreservesPrimaryAndSecondaryBuckets(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"account/rateLimits/updated","params":{"rateLimitsByLimitId":{"primary":{"limitId":"primary","primary":{"usedPercent":40,"windowDurationMins":300,"resetsAt":1893456000},"secondary":{"usedPercent":15,"windowDurationMins":10080,"resetsAt":1894000000}},"codex_spark":{"limitId":"codex_spark","primary":{"usedPercent":70,"windowDurationMins":300,"resetsAt":1893457000}}}}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.SessionInfoCount())
	values := sink.LastSessionInfo()["rate_limits"].(map[string]interface{})["values"].(map[string]interface{})

	fiveHour, ok := values["five_hour"].(map[string]interface{})
	require.True(t, ok, "primary five_hour must stay unprefixed for chat UI compatibility")
	assert.InDelta(t, 0.40, fiveHour["utilization"], 1e-9)

	sevenDay, ok := values["seven_day"].(map[string]interface{})
	require.True(t, ok, "primary seven_day must stay unprefixed for chat UI compatibility")
	assert.InDelta(t, 0.15, sevenDay["utilization"], 1e-9)

	spark, ok := values["codex_spark:five_hour"].(map[string]interface{})
	require.True(t, ok, "non-primary limitId must be prefixed with <limitId>:")
	assert.InDelta(t, 0.70, spark["utilization"], 1e-9)
}

func TestHandleCodexOutput_RateLimitClearCancelsResume(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":{"usedPercent":75,"windowDurationMins":300,"resetsAt":1893456000},"secondary":{"usedPercent":10,"windowDurationMins":10080,"resetsAt":1894000000}}}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.AutoCancelCount())
	require.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, sink.LastAutoCancel())
}

func TestCodexUsageRecoveryMatchesLimit(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":0}}}}`)))
	assert.True(t, sink.UsageCancellationMatches([]byte(`{"params":{"rateLimits":{"limitId":"codex"}}}`), time.Time{}))
	assert.False(t, sink.UsageCancellationMatches([]byte(`{"params":{"rateLimits":{"limitId":"other"}}}`), time.Time{}))
	assert.False(t, sink.UsageCancellationMatches(nil, time.Time{}))
}

// TestHandleCodexOutput_ReachedTypeRateLimitReachedSchedules covers a native rateLimitReachedType that confirms a timed rate-limit window.
// Schedule a resume when that window blocks the request.
func TestHandleCodexOutput_ReachedTypeRateLimitReachedSchedules(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"rateLimitReachedType":"rate_limit_reached","primary":{"usedPercent":100,"windowDurationMins":300,"resetsAt":1893456000},"secondary":{"usedPercent":20,"windowDurationMins":10080,"resetsAt":1894000000}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.AutoScheduleCount())
	assert.True(t, sink.LastAutoSchedule().ResetAt.Equal(time.Unix(1893456000, 0).UTC()))
}

// TestHandleCodexOutput_OverageCreditsAbsorbExceededWindow verifies that an exceeded rolling window
// does not schedule an automatic retry when Codex reports active overage credit headroom and no
// explicit rateLimitReachedType block.
func TestHandleCodexOutput_OverageCreditsAbsorbExceededWindow(t *testing.T) {
	t.Parallel()

	t.Run("positive balance suppresses inferred retry and marks overage", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

		input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":{"usedPercent":40,"windowDurationMins":300,"resetsAt":1893456000},"secondary":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":1894000000},"credits":{"hasCredits":true,"unlimited":false,"balance":"18.50"}}}}`
		handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

		assert.Equal(t, 0, sink.AutoScheduleCount(), "overage credits absorb an exceeded weekly window when rateLimitReachedType is unset")
		assert.Equal(t, 1, sink.AutoCancelCount(), "active overage headroom should cancel stale retries for the slot")

		require.Equal(t, 1, sink.SessionInfoCount())
		rateLimits, ok := sink.LastSessionInfo()["rate_limits"].(map[string]interface{})
		require.True(t, ok)
		values, ok := rateLimits["values"].(map[string]interface{})
		require.True(t, ok)
		weekly, ok := values["seven_day"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, true, weekly["is_using_overage"])

		quotas := sink.UsageQuotas()
		require.Len(t, quotas, 1)
		var sawWeeklyOverage, sawCreditOverage bool
		for _, obs := range quotas[0].Observations {
			if obs.BucketKey == "primary:seven_day" {
				sawWeeklyOverage = obs.IsUsingOverage
			}
			if obs.BucketKey == "primary:credits" {
				sawCreditOverage = obs.IsUsingOverage
			}
		}
		assert.True(t, sawWeeklyOverage, "exceeded rolling window must set IsUsingOverage when credits absorb it")
		assert.True(t, sawCreditOverage, "credits balance must set IsUsingOverage when a rolling window is at 100%")
	})

	t.Run("unlimited credits suppress inferred retry even with zero balance", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

		input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"secondary":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":1894000000},"credits":{"hasCredits":true,"unlimited":true,"balance":"0"}}}}`
		handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

		assert.Equal(t, 0, sink.AutoScheduleCount())
		assert.Equal(t, 1, sink.AutoCancelCount())
	})

	t.Run("zero non-unlimited credits still schedule retry", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

		input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"secondary":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":1894000000},"credits":{"hasCredits":true,"unlimited":false,"balance":"0"}}}}`
		handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

		require.Equal(t, 1, sink.AutoScheduleCount())
		assert.True(t, sink.LastAutoSchedule().ResetAt.Equal(time.Unix(1894000000, 0).UTC()))
	})

	t.Run("explicit rate_limit_reached still schedules retry despite credits", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

		input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"rateLimitReachedType":"rate_limit_reached","secondary":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":1894000000},"credits":{"hasCredits":true,"unlimited":false,"balance":"18.50"}}}}`
		handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

		require.Equal(t, 1, sink.AutoScheduleCount())
		assert.True(t, sink.LastAutoSchedule().ResetAt.Equal(time.Unix(1894000000, 0).UTC()))
	})

	t.Run("unlimited credits with null balance emit IsUnlimited and tag live turns as overage", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.Sink{}
		a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
		a.threadID = "thr-ov-1"

		input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"secondary":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":1894000000},"credits":{"hasCredits":true,"unlimited":true,"balance":null}}}}`
		handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

		quotas := sink.UsageQuotas()
		require.Len(t, quotas, 1)
		var creditsObs *agentapi.UsageQuotaObservation
		for i := range quotas[0].Observations {
			if quotas[0].Observations[i].BucketKey == "primary:credits" {
				creditsObs = &quotas[0].Observations[i]
			}
		}
		require.NotNil(t, creditsObs)
		assert.True(t, creditsObs.IsUnlimited)
		assert.True(t, creditsObs.IsUsingOverage)
		assert.Nil(t, creditsObs.AmountRemainingMicros)

		// Turn recorded while weekly window is absorbed by overage credits sets IsOverage=true.
		handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"rawResponse/completed","params":{"threadId":"thr-ov-1","turnId":"turn-1","responseId":"resp-ov-1","model":"gpt-5.4","usage":{"input_tokens":1200,"input_tokens_details":{"cached_tokens":200},"output_tokens":300,"output_tokens_details":{"reasoning_tokens":50}}}}`)))
		records := sink.UsageRecords()
		require.Len(t, records, 1)
		assert.True(t, records[0].IsOverage)

		// Once weekly window drops below 100%, subsequent turns clear IsOverage.
		handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"secondary":{"usedPercent":40,"windowDurationMins":10080,"resetsAt":1894000000},"credits":{"hasCredits":true,"unlimited":true,"balance":null}}}}`)))
		handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"rawResponse/completed","params":{"threadId":"thr-ov-1","turnId":"turn-2","responseId":"resp-ov-2","model":"gpt-5.4","usage":{"input_tokens":500,"input_tokens_details":{"cached_tokens":100},"output_tokens":100}}}`)))
		records = sink.UsageRecords()
		require.Len(t, records, 2)
		assert.False(t, records[1].IsOverage)
	})
}

// TestHandleCodexOutput_ReachedTypeCreditsDepletedCancels verifies that credit depletion has no rolling-window reset.
// Cancel automatic resume even at 100% usage because another timed attempt cannot restore those credits.
func TestHandleCodexOutput_ReachedTypeCreditsDepletedCancels(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"rateLimitReachedType":"workspace_owner_credits_depleted","primary":{"usedPercent":100,"windowDurationMins":300,"resetsAt":1893456000}}}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

	assert.True(t, sink.UsageCancellationMatches([]byte(`{"params":{"rateLimits":{"limitId":"codex"}}}`), time.Time{}))
	assert.Equal(t, 0, sink.AutoScheduleCount(), "credit depletion must not schedule an automatic retry")
	require.Equal(t, 1, sink.AutoCancelCount())
	assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, sink.LastAutoCancel())
	require.Equal(t, 1, sink.SessionInfoCount())
	rateLimits, ok := sink.LastSessionInfo()["rate_limits"].(map[string]interface{})
	require.True(t, ok)
	rateLimits, ok = rateLimits["values"].(map[string]interface{})
	require.True(t, ok)
	accountBlock, ok := rateLimits["account_block"].(map[string]interface{})
	require.True(t, ok, "the live account block must remain visible outside the hidden transcript")
	assert.Equal(t, "workspace_owner_credits_depleted", accountBlock["rate_limit_type"])
	assert.Equal(t, "exceeded", accountBlock["status"])
}

// TestHandleCodexOutput_ReachedTypeUsageLimitReachedCancels verifies an administrator's usage cap without a timed reset.
// As with credit depletion, schedule no resume.
func TestHandleCodexOutput_ReachedTypeUsageLimitReachedCancels(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"rateLimitReachedType":"workspace_member_usage_limit_reached","primary":{"usedPercent":100,"windowDurationMins":300,"resetsAt":1893456000}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	assert.Equal(t, 0, sink.AutoScheduleCount())
	require.Equal(t, 1, sink.AutoCancelCount())
}

// TestHandleCodexOutput_ReachedTypeRoundingElevatesAndSchedules covers a confirmed native rate limit while rounded usedPercent remains below 100.
// Use the window with highest usage to determine resume time and mark that window exceeded in the popover broadcast.
func TestHandleCodexOutput_ReachedTypeRoundingElevatesAndSchedules(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"rateLimitReachedType":"rate_limit_reached","primary":{"usedPercent":99,"windowDurationMins":300,"resetsAt":1893456000},"secondary":{"usedPercent":20,"windowDurationMins":10080,"resetsAt":1894000000}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.AutoScheduleCount())
	assert.True(t, sink.LastAutoSchedule().ResetAt.Equal(time.Unix(1893456000, 0).UTC()),
		"resume should bind to the most-utilized window's reset")

	require.Equal(t, 1, sink.SessionInfoCount())
	rateLimits, ok := sink.LastSessionInfo()["rate_limits"].(map[string]interface{})
	require.True(t, ok)
	rateLimits, ok = rateLimits["values"].(map[string]interface{})
	require.True(t, ok)
	primary, ok := rateLimits["five_hour"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "exceeded", primary["status"], "binding window must show as exceeded despite 99%%")
}

// TestHandleCodexOutput_ReachedTypeBindingWindowMissingResetFallsBack covers a timed block whose highest-usage window omits resetsAt while another window supplies it.
// Use the other window's reset instead of cancelling resume for a limit that still resets on its timer.
func TestHandleCodexOutput_ReachedTypeBindingWindowMissingResetFallsBack(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	// primary, the five_hour window, has highest usage but no resetsAt.
	// secondary, the seven_day window, supplies a reset.
	// The preceding implementation cancelled resume when the selected window's reset was absent.
	input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"rateLimitReachedType":"rate_limit_reached","primary":{"usedPercent":99,"windowDurationMins":300},"secondary":{"usedPercent":20,"windowDurationMins":10080,"resetsAt":1894000000}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.AutoScheduleCount(), "a resumable time-window block must not be cancelled when the binding window lacks a reset")
	assert.Equal(t, 0, sink.AutoCancelCount())
	assert.True(t, sink.LastAutoSchedule().ResetAt.Equal(time.Unix(1894000000, 0).UTC()),
		"resume falls back to the latest available window reset")
}

// TestSummarizeCodexRateLimits_ResumeFallsBackToLatestReset directly exercises status elevation and resume selection without an agent.
// It covers the missing selected-window reset that the handler test exercises through output handling.
func TestSummarizeCodexRateLimits_ResumeFallsBackToLatestReset(t *testing.T) {
	t.Parallel()

	resetSecondary := int64(1894000000)
	tiers := []*codexRateLimitTier{
		{UsedPercent: new(99.0), WindowDurationMins: 300},                              // binding, no reset
		{UsedPercent: new(20.0), WindowDurationMins: 10080, ResetsAt: &resetSecondary}, // sibling, has reset
	}
	s := summarizeCodexRateLimits(tiers, codexRateLimitReachedTimeWindow, nil)

	require.Nil(t, s.bindingReset, "the most-utilized window carries no reset")
	require.NotNil(t, s.latestReset)
	assert.True(t, s.latestReset.Equal(time.Unix(resetSecondary, 0).UTC()))

	resume := codexRateLimitResumeReset(codexRateLimitReachedTimeWindow, s)
	require.NotNil(t, resume, "must resume via the sibling reset, not cancel")
	assert.True(t, resume.Equal(time.Unix(resetSecondary, 0).UTC()))

	// The rounded-limit correction still marks the highest-usage window exceeded.
	five, ok := s.rateLimits["five_hour"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "exceeded", five["status"])
}

// TestSummarizeCodexRateLimits_ExceededWindowPreventsElevation verifies that any window at or above 100% suppresses additional elevation.
// The frontend replay applies the same rule, keeping its popover consistent with live broadcasts.
// Preserve the already-exceeded window's status and never raise a lower-usage sibling's status.
func TestSummarizeCodexRateLimits_ExceededWindowGatesElevate(t *testing.T) {
	t.Parallel()

	tiers := []*codexRateLimitTier{
		{UsedPercent: new(100.0), WindowDurationMins: 300},  // exceeded by status, no reset
		{UsedPercent: new(20.0), WindowDurationMins: 10080}, // low sibling
	}
	s := summarizeCodexRateLimits(tiers, codexRateLimitReachedTimeWindow, nil)

	five, ok := s.rateLimits["five_hour"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "exceeded", five["status"])
	seven, ok := s.rateLimits["seven_day"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "allowed", seven["status"], "a low sibling must not be elevated when another window is already exceeded")
}

func TestHandleCodexOutput_TurnFailedServerOverloadedSchedulesResume(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	ag := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"019d8b39-6599-7081-8901-53f80c6c56b7","items":[],"status":"failed","error":{"message":"Selected model is at capacity. Please try a different model.","codexErrorInfo":"serverOverloaded","additionalDetails":null}}}}`
	handleCodexOutput(ag, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.AutoScheduleCount())
	schedule := sink.LastAutoSchedule()
	require.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR, schedule.Kind)
	require.True(t, schedule.ResetAt.IsZero(), "the queue derives a server-error deadline; the provider supplies no instant")
	require.NotEmpty(t, schedule.SourcePayload)
}

func TestHandleCodexOutput_TurnFailedNonOverloadedCancelsAPIErrorResume(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","items":[],"status":"failed","error":{"message":"Something else failed","codexErrorInfo":"invalidRequest","additionalDetails":null}}}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.AutoCancelCount())
	require.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR, sink.LastAutoCancel())
}

func TestHandleCodexOutput_TurnCompletedFailedRetryableSchedulesAPIError(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.threadID = "main-thread"

	input := `{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"failed","items":[],"error":{"message":"stream disconnected before completion: An error occurred while processing your request.","codexErrorInfo":"other","additionalDetails":null}}}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 1, sink.MessageCount())
	require.Equal(t, 1, sink.AutoScheduleCount())
	schedule := sink.LastAutoSchedule()
	require.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR, schedule.Kind)
	require.Equal(t, string(sink.Messages()[0].Content), string(schedule.SourcePayload))
	require.Equal(t, 0, sink.AutoCancelCount())
}

func TestIsRetryableCodexTurnFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		message string
		want    bool
	}{
		{"exact phrase", "stream disconnected before completion", true},
		{"colon suffix", "stream disconnected before completion: An error occurred while processing your request.", true},
		{"dash suffix", "stream disconnected before completion - upstream connection closed", true},
		{"double punctuation", "stream disconnected before completion:: retry later", true},
		{"alphanumeric suffix not matched", "stream disconnected before completionX", false},
		{"different message", "Request was aborted by the user.", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isRetryableCodexTurnFailure(tt.message)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestHandleCodexOutput_TurnCompletedFailedNonRetryableCancelsAPIError(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.threadID = "main-thread"

	input := `{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"failed","items":[],"error":{"message":"Request was aborted by the user.","codexErrorInfo":"other","additionalDetails":null}}}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 0, sink.AutoScheduleCount())
	require.Equal(t, 1, sink.AutoCancelCount())
	require.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR, sink.LastAutoCancel())
}

func TestHandleCodexOutput_TurnCompletedSuccessCancelsAPIError(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.threadID = "main-thread"

	input := `{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"completed","items":[],"error":null}}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 0, sink.AutoScheduleCount())
	require.Equal(t, 2, sink.AutoCancelCount())
	require.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR, sink.LastAutoCancel())
}

// Current Codex models use Multi-Agent V2 without a spawnAgent collaboration item.
// The parent first receives subAgentActivity, followed by the child's lifecycle and a completed activity pair.
// Replay that order and require these results:
//   - Create one readable child transcript.
//   - Keep child output outside the parent transcript.
//   - Close the child registry row.
func TestHandleCodexOutput_MultiAgentV2LifecycleOwnsTheChildTranscript(t *testing.T) {
	t.Parallel()

	sink := &recordingCodexEnsureSink{Sink: &agenttest.Sink{}}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	activityStarted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"call-spawn","kind":"started","agentThreadId":"child-thread","agentPath":"/root/probe_child"}}}`
	activityStartedCompleted := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"call-spawn","kind":"started","agentThreadId":"child-thread","agentPath":"/root/probe_child"}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(activityStarted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(activityStartedCompleted)))

	rows := sink.BackgroundTasks()
	require.Len(t, rows, 1, "one activity pair creates one registry row")
	assert.Equal(t, "child-thread", rows[0].RowKey)
	assert.Equal(t, "probe_child", rows[0].Title, "the task path supplies the readable title")
	assert.Equal(t, "child-of-call-spawn", rows[0].ChildAgentID, "the row links to a transcript")
	assert.Equal(t, "test-agent", rows[0].ParentAgentID)
	assert.Equal(t, bgtask.StatusRunning, rows[0].Status)
	require.Len(t, sink.ensureCalls, 1)
	assert.Equal(t, codexEnsureCall{
		spawnSpanID:      "call-spawn",
		providerChildKey: "child-thread",
		title:            "probe_child",
	}, sink.ensureCalls[0], "child creation receives the same readable title")
	agent.Mu.Lock()
	childState := agent.collabChildren["child-thread"]
	agent.Mu.Unlock()
	assert.Equal(t, "call-spawn", childState.spawnCorrelationID)
	assert.Equal(t, "main-thread", childState.parentThreadID)
	assert.Equal(t, "/root/probe_child", childState.agentPath)

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-thread","turn":{"id":"child-turn"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"child-thread","turnId":"child-turn","item":{"type":"agentMessage","id":"child-message","text":"","phase":"final_answer"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"child-thread","turnId":"child-turn","item":{"type":"agentMessage","id":"child-message","text":"CHILD_DONE","phase":"final_answer"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"child-thread","turn":{"id":"child-turn","status":"completed","items":[],"error":null}}}`)))

	activityCompleted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"subagent-completed-child-turn","kind":"completed","agentThreadId":"child-thread","agentPath":"/root/probe_child"}}}`
	activityCompletedCompleted := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"subagent-completed-child-turn","kind":"completed","agentThreadId":"child-thread","agentPath":"/root/probe_child"}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(activityCompleted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(activityCompletedCompleted)))

	assert.Empty(t, sink.Messages(), "the parent transcript receives no child output")
	child := sink.Child("child-of-call-spawn")
	childMessages := child.Messages()
	require.Len(t, childMessages, 2, "the child receives its answer and turn end")
	assert.Contains(t, string(childMessages[0].Content), "CHILD_DONE")
	assert.True(t, childMessages[1].TurnEnd)

	rows = sink.BackgroundTasks()
	require.Len(t, rows, 1)
	assert.Equal(t, bgtask.StatusSucceeded, rows[0].Status)
}

func TestCodexChildRouteReusesTheResolvedSink(t *testing.T) {
	t.Parallel()

	sink := &recordingCodexEnsureSink{Sink: &agenttest.Sink{}}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"call-spawn","kind":"started","agentThreadId":"child-thread","agentPath":"/root/probe_child"}}}`)))
	sink.childSinkCalls = 0

	_, first := agent.lookupCodexChildRoute("child-thread")
	_, second := agent.lookupCodexChildRoute("child-thread")

	require.True(t, first)
	require.True(t, second)
	assert.Zero(t, sink.childSinkCalls, "a resolved active route must not rebuild its sink path per output event")

	agent.finishCollabChildRun("child-thread")
	sink.childSinkCalls = 0
	_, rebuilt := agent.lookupCodexChildRoute("child-thread")
	require.True(t, rebuilt)
	assert.Equal(t, 1, sink.childSinkCalls, "run completion must invalidate the sink that cleanup retires")
}

func TestHandleCodexOutput_MultiAgentV2DoesNotRegisterTheRootPath(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"root-call","kind":"started","agentThreadId":"main-thread","agentPath":"/root"}}}`)))

	assert.Empty(t, sink.BackgroundTasks(), "the canonical root path is the primary agent, not a subagent")
	assert.Empty(t, agent.collabChildren)
}

func TestHandleCodexOutput_MultiAgentV2FailedTurnClosesWithoutAnActivity(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"call-spawn","kind":"started","agentThreadId":"child-thread","agentPath":"/root/failing_child"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-thread","turn":{"id":"child-turn"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"child-thread","turn":{"id":"child-turn","status":"failed","items":[],"error":{"message":"child failed"}}}}`)))

	rows := sink.BackgroundTasks()
	require.Len(t, rows, 1)
	assert.Equal(t, bgtask.StatusFailed, rows[0].Status,
		"V2 sends no failed activity, so the child turn closes the row")
	child := sink.Child("child-of-call-spawn")
	require.Len(t, child.Messages(), 1)
	assert.True(t, child.Messages()[0].TurnEnd)
}

func TestHandleCodexOutput_MultiAgentV2CompletedActivityClosesWithoutATurnEnd(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"call-spawn","kind":"started","agentThreadId":"child-thread","agentPath":"/root/completing_child"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-thread","turn":{"id":"child-turn"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"subagent-completed-child-turn","kind":"completed","agentThreadId":"child-thread","agentPath":"/root/completing_child"}}}`)))

	rows := sink.BackgroundTasks()
	require.Len(t, rows, 1)
	assert.Equal(t, bgtask.StatusSucceeded, rows[0].Status)
	assert.Empty(t, agent.childTurnID("child-thread"), "the final activity clears steering state")
	child := sink.Child("child-of-call-spawn")
	assert.Equal(t, []bool{true, false}, child.TurnActives())
}

func TestHandleCodexOutput_MultiAgentV2DuplicateCompletionRetriesARegistryFailure(t *testing.T) {
	t.Parallel()

	sink := &transientCodexCloseFailureSink{
		Sink:          &agenttest.Sink{},
		closeFailures: 1,
	}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"call-spawn","kind":"started","agentThreadId":"child-thread","agentPath":"/root/retry_child"}}}`
	completed := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"child-completed","kind":"completed","agentThreadId":"child-thread","agentPath":"/root/retry_child"}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))
	_, status, found, err := sink.LookupBackgroundTask("child-thread")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, bgtask.StatusRunning, status, "the failed close leaves the row active")

	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))
	_, status, found, err = sink.LookupBackgroundTask("child-thread")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, bgtask.StatusSucceeded, status, "the duplicate completion retries the close")
	assert.Equal(t, 2, sink.closeAttempts)
}

func TestHandleCodexOutput_MultiAgentV2CompletionRetryKeepsTheFailedOutcome(t *testing.T) {
	t.Parallel()

	sink := &transientCodexCloseFailureSink{
		Sink:          &agenttest.Sink{},
		closeFailures: 1,
	}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"call-spawn","kind":"started","agentThreadId":"child-thread","agentPath":"/root/failing_child"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-thread","turn":{"id":"child-turn"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"child-thread","turn":{"id":"child-turn","status":"failed","items":[],"error":{"message":"child failed"}}}}`)))

	_, status, found, err := sink.LookupBackgroundTask("child-thread")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, bgtask.StatusRunning, status, "the failed first close leaves the row open")
	require.Equal(t, 1, sink.closeAttempts)
	child := sink.Child("child-of-call-spawn")
	beforeRetry := child.Messages()
	require.Len(t, beforeRetry, 1)
	require.True(t, beforeRetry[0].TurnEnd)

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"child-completed","kind":"completed","agentThreadId":"child-thread","agentPath":"/root/failing_child"}}}`)))

	_, status, found, err = sink.LookupBackgroundTask("child-thread")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, bgtask.StatusFailed, status, "the completed activity must preserve the failed child outcome")
	assert.Equal(t, 2, sink.closeAttempts)
	assert.Equal(t, beforeRetry, child.Messages(), "the registry retry must not repeat transcript finalization")
	assert.Equal(t, []bool{true, false}, child.TurnActives())
	assert.Len(t, sink.BackgroundTasks(), 1)
}

func TestHandleCodexOutput_MultiAgentV2LateDuplicateStartDoesNotReviveCompletedRun(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	started := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-call","kind":"started","agentThreadId":"child-thread","agentPath":"/root/idempotent_child"}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"child-thread","turn":{"id":"child-turn","status":"completed","items":[],"error":null}}}`)))

	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))

	_, status, found, err := sink.LookupBackgroundTask("child-thread")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, bgtask.StatusSucceeded, status)
	assert.Empty(t, sink.RevivedTasks(), "a duplicate spawn activity cannot start a second run")
}

func TestHandleCodexOutput_MultiAgentV2ReplaysChildItemsAfterRouteRecovery(t *testing.T) {
	t.Parallel()

	sink := &transientCodexEnsureFailureSink{
		Sink:           &agenttest.Sink{},
		ensureFailures: 2,
	}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"call-spawn","kind":"started","agentThreadId":"child-thread","agentPath":"/root/recovered_child"}}}`
	childAnswer := `{"method":"item/completed","params":{"threadId":"child-thread","turnId":"child-turn","item":{"type":"agentMessage","id":"child-message","text":"RECOVERED_CHILD_DONE","phase":"final_answer"}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(childAnswer)))
	assert.Empty(t, sink.Messages(), "a child item must never fall through to the root after a route error")

	// The duplicate activity retries child creation. The retained child item
	// must then replay into the child transcript in provider order.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	child := sink.Child("child-of-call-spawn")
	require.Len(t, child.Messages(), 1)
	assert.Contains(t, string(child.Messages()[0].Content), "RECOVERED_CHILD_DONE")
}

func TestHandleCodexOutput_MultiAgentV2CompletionBeforeStartStillClosesTheRun(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	completed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"completion-call","kind":"completed","agentThreadId":"child-thread","agentPath":"/root/reordered_child"}}}`
	started := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-call","kind":"started","agentThreadId":"child-thread","agentPath":"/root/reordered_child"}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))

	rows := sink.BackgroundTasks()
	require.Len(t, rows, 1)
	assert.Equal(t, bgtask.StatusSucceeded, rows[0].Status,
		"the authoritative start must apply a completion that arrived first")
	assert.Equal(t, "child-of-spawn-call", rows[0].ChildAgentID)
}

func TestHandleCodexOutput_MultiAgentV2StartOwnsIdentityAfterEarlierInteraction(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	interacted := `{"method":"item/completed","params":{"threadId":"unrelated-thread","turnId":"other-turn","item":{"type":"subAgentActivity","id":"interaction-call","kind":"interacted","agentThreadId":"child-thread","agentPath":"/root/identity_child"}}}`
	started := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-call","kind":"started","agentThreadId":"child-thread","agentPath":"/root/identity_child"}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(interacted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))

	agent.Mu.Lock()
	state := agent.collabChildren["child-thread"]
	agent.Mu.Unlock()
	assert.Equal(t, "spawn-call", state.spawnCorrelationID)
	assert.Equal(t, "main-thread", state.parentThreadID)
	rows := sink.BackgroundTasks()
	require.Len(t, rows, 1)
	assert.Equal(t, "child-of-spawn-call", rows[0].ChildAgentID)
	assert.Equal(t, "test-agent", rows[0].ParentAgentID)
}

func TestHandleCodexOutput_MultiAgentV2CompletionClearsTurnWhenRouteRecoveryFails(t *testing.T) {
	t.Parallel()

	sink := &transientCodexEnsureFailureSink{
		Sink:           &agenttest.Sink{},
		ensureFailures: 3,
	}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	started := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-call","kind":"started","agentThreadId":"child-thread","agentPath":"/root/failing_route"}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-thread","turn":{"id":"child-turn"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"completion-call","kind":"completed","agentThreadId":"child-thread","agentPath":"/root/failing_route"}}}`)))

	assert.Empty(t, agent.childTurnID("child-thread"),
		"a final activity must release child input even when child creation still fails")
}

func TestHandleCodexOutput_NestedV2CollaborationToolUsesTheChildTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-parent","kind":"started","agentThreadId":"parent-thread","agentPath":"/root/parent"}}}`)))
	waitStarted := `{"method":"item/started","params":{"threadId":"parent-thread","turnId":"parent-turn","item":{"type":"collabAgentToolCall","id":"wait-call","tool":"wait","status":"inProgress","senderThreadId":"parent-thread","receiverThreadIds":[],"prompt":null,"agentsStates":{}}}}`
	waitCompleted := `{"method":"item/completed","params":{"threadId":"parent-thread","turnId":"parent-turn","item":{"type":"collabAgentToolCall","id":"wait-call","tool":"wait","status":"completed","senderThreadId":"parent-thread","receiverThreadIds":[],"prompt":null,"agentsStates":{}}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(waitStarted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(waitCompleted)))

	assert.Empty(t, sink.Messages())
	parent := sink.Child("child-of-spawn-parent")
	require.Len(t, parent.Messages(), 2, "the child transcript retains both collaboration tool boundaries")
	assert.Equal(t, []string{"wait-call"}, parent.ClosedSpans())
}

func TestHandleCodexOutput_UnresolvedChildGenerationHasAMemoryCap(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	chunk := strings.Repeat("x", 768<<10)
	for range 2 {
		raw, err := json.Marshal(map[string]any{
			"method": "item/agentMessage/delta",
			"params": map[string]any{
				"threadId": "unknown-child",
				"itemId":   "message-1",
				"delta":    chunk,
			},
		})
		require.NoError(t, err)
		handleCodexOutput(agent, providerkit.ParseLine(raw))
	}

	buffer := agent.codexChildGenerationBuffer("unknown-child")
	retained := buffer.RetainedTextLenForTest("message-1")
	assert.LessOrEqual(t, retained, 1<<20,
		"an unresolved child cannot retain model output without a fixed limit")
}

func TestCodex_ReplayReportsAFullPendingQueueWithNoRetainedEvent(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-call","kind":"started","agentThreadId":"child-thread","agentPath":"/root/limited_child"}}}`)))
	route, routed := agent.lookupCodexChildRoute("child-thread")
	require.True(t, routed)
	agent.Mu.Lock()
	agent.collabChildren["child-thread"].pendingOutputDropped = true
	agent.Mu.Unlock()

	agent.replayPendingCodexChildEvents("child-thread", route)

	agent.Mu.Lock()
	dropped := agent.collabChildren["child-thread"].pendingOutputDropped
	agent.Mu.Unlock()
	assert.False(t, dropped, "the route recovery must consume the overflow signal")
}

func TestHandleCodexOutput_MultiAgentV2ReusesTheChildTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"call-spawn","kind":"started","agentThreadId":"child-thread","agentPath":"/root/reuse_child"}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-thread","turn":{"id":"child-turn-1"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"child-thread","turnId":"child-turn-1","item":{"type":"agentMessage","id":"child-message-1","text":"FIRST_DONE","phase":"final_answer"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"child-thread","turn":{"id":"child-turn-1","status":"completed","items":[],"error":null}}}`)))

	interacted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"child-input","kind":"interacted","agentThreadId":"child-thread","agentPath":"/root/reuse_child"}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(interacted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-thread","turn":{"id":"child-turn-2"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"child-thread","turnId":"child-turn-2","item":{"type":"agentMessage","id":"child-message-2","text":"SECOND_DONE","phase":"final_answer"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"child-thread","turn":{"id":"child-turn-2","status":"completed","items":[],"error":null}}}`)))

	assert.Empty(t, sink.Messages())
	child := sink.Child("child-of-call-spawn")
	messages := child.Messages()
	require.Len(t, messages, 4, "both turns use one child transcript")
	assert.Contains(t, string(messages[0].Content), "FIRST_DONE")
	assert.True(t, messages[1].TurnEnd)
	assert.Contains(t, string(messages[2].Content), "SECOND_DONE")
	assert.True(t, messages[3].TurnEnd)
	rows := sink.BackgroundTasks()
	require.Len(t, rows, 1)
	assert.Equal(t, "child-of-call-spawn", rows[0].ChildAgentID)
	assert.Equal(t, bgtask.StatusSucceeded, rows[0].Status)
}

func TestHandleCodexOutput_MultiAgentV2NestedChildUsesItsDirectParent(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"call-parent","kind":"started","agentThreadId":"parent-thread","agentPath":"/root/parent_child"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"parent-thread","turnId":"parent-turn","item":{"type":"subAgentActivity","id":"call-grandchild","kind":"started","agentThreadId":"grandchild-thread","agentPath":"/root/parent_child/grandchild"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"grandchild-thread","turnId":"grandchild-turn","item":{"type":"agentMessage","id":"grandchild-message","text":"NESTED_DONE","phase":"final_answer"}}}`)))

	rows := sink.BackgroundTasks()
	require.Len(t, rows, 2)
	var grandchildRow bgtask.Item
	foundGrandchild := false
	for _, row := range rows {
		if row.RowKey == "grandchild-thread" {
			grandchildRow = row
			foundGrandchild = true
		}
	}
	require.True(t, foundGrandchild)
	assert.Equal(t, "grandchild", grandchildRow.Title)
	assert.Equal(t, "child-of-call-parent", grandchildRow.ParentAgentID)
	assert.NotEmpty(t, grandchildRow.ChildAgentID)
	assert.NotEqual(t, grandchildRow.ParentAgentID, grandchildRow.ChildAgentID)
	assert.Empty(t, sink.Messages(), "nested output does not reach the root")

	parent := sink.Child("child-of-call-parent")
	assert.Empty(t, parent.Messages(), "nested output does not reach the direct parent transcript")
	grandchild := parent.Child(grandchildRow.ChildAgentID)
	require.Len(t, grandchild.Messages(), 1)
	assert.Contains(t, string(grandchild.Messages()[0].Content), "NESTED_DONE")
}

// A spawnAgent call owns no span because child output belongs to its separate transcript.
// Keeping its rail through the run would move concurrent tools one additional column right.
// The row still retains its span ID for frontend pairing and its span type for item/completed.
func TestHandleCodexOutput_SpawnAgentStartedOpensNoSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	assert.Empty(t, sink.OpenSpans(), "a spawn opens no span")
	assert.Equal(t, 0, sink.ClosedSpanCount())
	assert.Equal(t, "collabAgentToolCall", sink.GetSpanType("call-1"), "the span type is still recorded")

	messages := sink.Messages()
	require.Len(t, messages, 1)
	assert.Equal(t, "call-1", messages[0].SpanID, "the row still carries the span id")
	assert.Empty(t, messages[0].SpansOpenAtPersist, "nothing else was open, so the row draws no rail")
}

// The spawn's completed row closes nothing and still draws no rail.
func TestHandleCodexOutput_SpawnAgentCompletedLeavesNoSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	completed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{"child-1":{"status":"completed","message":"done"}}}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))

	assert.Empty(t, sink.OpenSpans(), "neither row opens a span")

	messages := sink.Messages()
	require.Len(t, messages, 2)
	assert.True(t, messages[1].Closing, "the completed row is still a closer")
	assert.Empty(t, messages[1].SpansOpenAtPersist, "and it draws no rail")
}

// A collaboration child can start another run after its row becomes final.
// An upsert deliberately preserves that final state because a replayed snapshot proves no restart.
// Explicit revival is therefore required to show the second run as active in the sidebar and tab chip.
func TestHandleCodexOutput_ARerunCollabChildReopensItsRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	completed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{"child-1":{"status":"completed","message":"done"}}}}}`
	// The root resumes the ended child through item/started, which registers the receiver again and supplies proof absent from a replayed snapshot.
	// The child's turn/started then reports active work.
	resumed := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn2","item":{"type":"collabAgentToolCall","id":"call-2","tool":"resumeAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"more work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	childTurn := `{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"turn-c2"}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))
	_, status, ok, _ := sink.LookupBackgroundTask("child-1")
	require.True(t, ok)
	require.True(t, status.IsFinished(), "the first run closed the row")

	handleCodexOutput(agent, providerkit.ParseLine([]byte(resumed)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(childTurn)))

	assert.Equal(t, []string{"child-1"}, sink.RevivedTasks(), "the re-registered child reopens its row")
	_, status, ok, _ = sink.LookupBackgroundTask("child-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, status)
}

// A replayed snapshot that still calls an old child running must not reopen it.
// A later child turn is live evidence and must reopen the same transcript.
func TestHandleCodexOutput_AReplayedRunningStateWaitsForALiveChildTurn(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	completed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{"child-1":{"status":"completed","message":"done"}}}}}`
	// A LATER collab call for a DIFFERENT child, whose snapshot still carries the
	// old child as running.
	stale := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn2","item":{"type":"collabAgentToolCall","id":"call-2","tool":"spawnAgent","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-2"],"prompt":"other","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{"child-1":{"status":"running"},"child-2":{"status":"completed"}}}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(stale)))

	assert.Empty(t, sink.RevivedTasks(), "a snapshot alone cannot prove a restart")
	_, status, ok, _ := sink.LookupBackgroundTask("child-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, status, "the row keeps its final status")

	liveTurn := `{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"turn-c9"}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(liveTurn)))
	assert.Equal(t, []string{"child-1"}, sink.RevivedTasks(), "a live child turn reopens the row")
	_, status, ok, _ = sink.LookupBackgroundTask("child-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, status)
}

// A spawn during another active command draws only that command's rail, with one column rather than two.
func TestHandleCodexOutput_SpawnInsideOpenCommandDrawsOneColumn(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	cmdStarted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"commandExecution","id":"cmd-1","status":"inProgress","command":"ls","cwd":"/tmp","processId":"123","commandActions":[]}}}`
	spawnStarted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(cmdStarted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(spawnStarted)))

	open := sink.OpenSpans()
	require.Len(t, open, 1)
	assert.Equal(t, "cmd-1", open[0].SpanID, "only the command owns a span")

	messages := sink.Messages()
	require.Len(t, messages, 2)
	require.Len(t, messages[1].SpansOpenAtPersist, 1, "the spawn row draws exactly the command's rail")
	assert.Equal(t, "cmd-1", messages[1].SpansOpenAtPersist[0].SpanID)
}

func TestHandleCodexOutput_WaitIsAFlatToolSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	spawnStarted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	waitStarted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-2","tool":"wait","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":null,"model":null,"reasoningEffort":null,"agentsStates":{}}}}`
	waitCompleted := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-2","tool":"wait","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":null,"model":null,"reasoningEffort":null,"agentsStates":{"child-1":{"status":"completed","message":"done"}}}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(spawnStarted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(waitStarted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(waitCompleted)))

	messages := sink.Messages()
	require.Len(t, messages, 3)
	// wait is a flat tool span: no parent nesting, no connector.
	require.Equal(t, "", messages[1].ParentSpanID, "wait started is flat")
	require.Equal(t, "", messages[2].ParentSpanID, "wait completed is flat")

	// Only the spawn releases its span.
	// wait blocks for the child but retains an ordinary tool span until its own completion.
	open := sink.OpenSpans()
	require.Len(t, open, 1, "the spawn opens nothing; wait opens one span")
	assert.Equal(t, "call-2", open[0].SpanID)
	assert.Equal(t, []string{"call-2"}, sink.ClosedSpans())
	// The closing row persists while its own span is still open, so it can draw
	// the connector_end on that column. The spawn contributes no second column.
	require.Len(t, messages[2].SpansOpenAtPersist, 1)
	assert.Equal(t, "call-2", messages[2].SpansOpenAtPersist[0].SpanID)
}

func TestHandleCodexOutput_SubagentCommandRoutesToChildTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	spawnStarted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	cmdStarted := `{"method":"item/started","params":{"threadId":"child-1","turnId":"turn2","item":{"type":"commandExecution","id":"cmd-1","status":"inProgress","command":"ls","cwd":"/tmp","processId":"123","commandActions":[]}}}`
	cmdCompleted := `{"method":"item/completed","params":{"threadId":"child-1","turnId":"turn2","item":{"type":"commandExecution","id":"cmd-1","status":"completed","command":"ls","cwd":"/tmp","processId":"123","commandActions":[],"aggregatedOutput":"ok","exitCode":0,"durationMs":1}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(spawnStarted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(cmdStarted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(cmdCompleted)))

	// The parent transcript keeps only the spawn row; the child's command
	// routed to the child transcript.
	parentMessages := sink.Messages()
	require.Len(t, parentMessages, 1, "parent keeps only the spawn row")

	child := sink.Child("child-of-call-1")
	childMessages := child.Messages()
	require.Len(t, childMessages, 2, "child got started + completed")
}

func TestHandleCodexOutput_SpawnAgentCompletedClosesSpawnSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	// Start the spawn span first.
	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))

	completed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{"child-1":{"status":"running","message":null}}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))

	// The spawn span closes when the spawn call completes.
	// Child output belongs to its separate transcript and does not nest under that span.
	require.Contains(t, sink.ClosedSpans(), "call-1")
}

func TestHandleCodexOutput_SpawnAgentCompletedRegistersLateReceiverThreads(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":[],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	completed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{"child-1":{"status":"running","message":null}}}}}`
	cmdStarted := `{"method":"item/started","params":{"threadId":"child-1","turnId":"turn2","item":{"type":"commandExecution","id":"cmd-1","status":"inProgress","command":"ls","cwd":"/tmp","processId":"123","commandActions":[]}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(cmdStarted)))

	// The child's command routed to the child transcript (late receiver
	// registration at spawn completion made the child route resolve).
	parentMessages := sink.Messages()
	require.Len(t, parentMessages, 2, "parent keeps spawn started + completed")
	child := sink.Child("child-of-call-1")
	childMessages := child.Messages()
	require.Len(t, childMessages, 2, "child transcript opens on the spawn prompt, then the command")
	// The child transcript opens on its instruction so the reader sees the assigned task before the child's reply.
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, childMessages[0].Source)
	assert.JSONEq(t, `{"content":"do work"}`, string(childMessages[0].Content))
	assert.Equal(t, "cmd-1", childMessages[1].SpanID, "then the child's own command")
}

func TestHandleCodexOutput_WaitCompletedClosesFinalSubagentSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-2","tool":"wait","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":null,"model":null,"reasoningEffort":null,"agentsStates":{}}}}`
	completed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-2","tool":"wait","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":null,"model":null,"reasoningEffort":null,"agentsStates":{"child-1":{"status":"completed","message":"done"}}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))

	// wait closes its ordinary tool span at completion, as every collaboration tool does.
	// The preceding code closed only spawnAgent and left these spans open until turn reset:
	//   - wait.
	//   - sendInput.
	//   - resumeAgent.
	//   - closeAgent.
	require.Contains(t, sink.ClosedSpans(), "call-2", "wait span closes at completion")
}

func TestHandleCodexOutput_WaitCompletedDoesNotAffectSpawnSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	// A wait result closes its own tool span even when the reported child state remains non-final.
	// It must close no spawn span.
	// This fixture opens no spawn span, so ClosedSpans contains only wait.
	input := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-2","tool":"wait","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1","child-2"],"prompt":null,"model":null,"reasoningEffort":null,"agentsStates":{"child-1":{"status":"running","message":null}}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	// The wait span closes at completion (its own lifecycle).
	require.Contains(t, sink.ClosedSpans(), "call-2")
	// No spawn span exists, so nothing else is closed.
	require.NotContains(t, sink.ClosedSpans(), "call-1")
}

func TestHandleCodexOutput_CloseAgentCompletedClosesSubagentSpan(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-3","tool":"closeAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":null,"model":null,"reasoningEffort":null,"agentsStates":{}}}}`
	completed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-3","tool":"closeAgent","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":null,"model":null,"reasoningEffort":null,"agentsStates":{"child-1":{"status":"shutdown","message":null}}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))

	require.Contains(t, sink.ClosedSpans(), "call-3", "closeAgent span closes at completion")
}

func TestHandleCodexOutput_WaitCompletedClosesOnlyFinalReceivers(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-4","tool":"wait","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1","child-2","child-3"],"prompt":null,"model":null,"reasoningEffort":null,"agentsStates":{}}}}`
	completed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-4","tool":"wait","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1","child-2","child-3"],"prompt":null,"model":null,"reasoningEffort":null,"agentsStates":{"child-1":{"status":"completed","message":"done"},"child-2":{"status":"running","message":null},"child-3":{"status":"notFound","message":null}}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))

	// Close the collaboration tool span when that call completes, regardless of receiver state.
	// Its lifecycle belongs to the tool call independently of the children.
	require.Contains(t, sink.ClosedSpans(), "call-4", "wait span closes at completion")
}

func TestHandleCodexOutput_WaitIsFlatNoDrain(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	spawnStarted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1","child-2"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	waitCompletedFirst := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-2","tool":"wait","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":null,"model":null,"reasoningEffort":null,"agentsStates":{"child-1":{"status":"completed","message":"done"}}}}}`
	waitCompletedSecond := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-3","tool":"wait","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-2"],"prompt":null,"model":null,"reasoningEffort":null,"agentsStates":{"child-2":{"status":"completed","message":"done"}}}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(spawnStarted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(waitCompletedFirst)))

	// No drain: the spawn span is unaffected by wait completion.
	require.NotContains(t, sink.ClosedSpans(), "call-1")

	handleCodexOutput(agent, providerkit.ParseLine([]byte(waitCompletedSecond)))

	// Still no drain -- wait is a flat tool span, not a spawn-span closer.
	require.NotContains(t, sink.ClosedSpans(), "call-1")
}

func TestHandleCodexOutput_CommandExecutionOutputDelta(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"item/commandExecution/outputDelta","params":{"itemId":"cmd-1","delta":"hello\n","threadId":"t1","turnId":"turn1"}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(input)))

	updates := sink.ProgressUpdates()
	require.Len(t, updates, 1)
	require.Equal(t, agentapi.ProgressOutputDelta, updates[0].Operation)
	require.Equal(t, "cmd-1", updates[0].ScopeID)
	require.Equal(t, int64(6), updates[0].Value)
	require.Equal(t, 0, sink.MessageCount())
}

func TestHandleCodexOutput_ReasoningPersistFailureKeepsLiveStream(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{PersistErr: fmt.Errorf("database unavailable")}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	key := codexReasoningKey("main-thread", "reason-1")
	agent.reasoningStreamKind = map[string]string{key: codexReasoningKindSummary}

	completedParams := `{"threadId":"main-thread","turnId":"turn1","item":{"type":"reasoning","id":"reason-1","summary":["durable summary"],"content":[]}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":`+completedParams+`}`)))

	agent.Mu.Lock()
	_, stillLocked := agent.reasoningStreamKind[key]
	agent.Mu.Unlock()
	assert.False(t, stillLocked, "a completed reasoning item must release bookkeeping after a persist error")
}

func TestHandleCodexOutput_EmptyReasoningItemsDoNotPersist(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		input string
	}{
		{
			name:  "started item",
			input: `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"reasoning","id":"reason-1","summary":[],"content":[]}}}`,
		},
		{
			name:  "completed item with no text fields",
			input: `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"reasoning","id":"reason-1"}}}`,
		},
		{
			name:  "completed item with empty arrays",
			input: `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"reasoning","id":"reason-1","summary":[],"content":[]}}}`,
		},
		{
			name:  "completed item with blank entries",
			input: `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"reasoning","id":"reason-1","summary":[" ","\n"],"content":["\t"],"text":"  "}}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sink := &agenttest.Sink{}
			agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			agent.threadID = "main-thread"

			handleCodexOutput(agent, providerkit.ParseLine([]byte(tc.input)))

			assert.Zero(t, sink.MessageCount())
			assert.Zero(t, sink.NotificationCount())
		})
	}
}

func TestHandleCodexOutput_ReasoningItemsWithVisibleTextPersist(t *testing.T) {
	t.Parallel()

	for _, item := range []string{
		`{"type":"reasoning","id":"reason-1","summary":["summary"],"content":[]}`,
		`{"type":"reasoning","id":"reason-1","summary":[" "],"content":["content"]}`,
		`{"type":"reasoning","id":"reason-1","summary":[],"content":[],"text":"legacy text"}`,
	} {
		sink := &agenttest.Sink{}
		agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
		agent.threadID = "main-thread"

		handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn-1","item":`+item+`}}`)))

		assert.Equal(t, 1, sink.MessageCount(), item)
	}
}

func TestHandleCodexOutput_FileChangeOutputDelta(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	ag := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"item/fileChange/outputDelta","params":{"itemId":"fc-1","delta":"diff --git a.txt b.txt\n","threadId":"t1","turnId":"turn1"}}`
	handleCodexOutput(ag, providerkit.ParseLine([]byte(input)))

	updates := sink.ProgressUpdates()
	require.Len(t, updates, 1)
	require.Equal(t, agentapi.OutputDeltaProgress("fc-1", 23), updates[0])
	require.Equal(t, 0, sink.MessageCount())
}

// Both image item types use the ordinary tool path.
// The preceding handleItemCompleted default persisted their results without opening or closing the corresponding span.
// The transcript then displayed a rail that remained open through the turn.
func TestHandleCodexOutput_ImageItemsOpenAndCloseASpan(t *testing.T) {
	t.Parallel()

	cases := []struct {
		itemType  string
		id        string
		started   string
		completed string
	}{
		{
			itemType:  "imageGeneration",
			id:        "img-1",
			started:   `{"method":"item/started","params":{"threadId":"main-thread","item":{"type":"imageGeneration","id":"img-1","status":"inProgress","prompt":"a cat"}}}`,
			completed: `{"method":"item/completed","params":{"threadId":"main-thread","item":{"type":"imageGeneration","id":"img-1","status":"completed","result":"aVZ","revisedPrompt":"a cat, photoreal"}}}`,
		},
		{
			itemType:  "imageView",
			id:        "view-1",
			started:   `{"method":"item/started","params":{"threadId":"main-thread","item":{"type":"imageView","id":"view-1","status":"inProgress","path":"/tmp/a.png"}}}`,
			completed: `{"method":"item/completed","params":{"threadId":"main-thread","item":{"type":"imageView","id":"view-1","status":"completed","path":"/tmp/a.png"}}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.itemType, func(t *testing.T) {
			t.Parallel()

			sink := &agenttest.Sink{}
			agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

			handleCodexOutput(agent, providerkit.ParseLine([]byte(tc.started)))
			handleCodexOutput(agent, providerkit.ParseLine([]byte(tc.completed)))

			open := sink.OpenSpans()
			require.Len(t, open, 1, "the started row opens one span")
			assert.Equal(t, tc.id, open[0].SpanID)
			assert.Equal(t, tc.itemType, sink.GetSpanType(tc.id))
			assert.Equal(t, []string{tc.id}, sink.ClosedSpans(), "and the completed row closes it")

			messages := sink.Messages()
			require.Len(t, messages, 2)
			assert.False(t, messages[0].Closing)
			assert.True(t, messages[1].Closing)
			// Persist tool_use before opening its span and persist the result while that span remains open.
			// That order produces the correct connector.
			assert.Empty(t, messages[0].SpansOpenAtPersist)
			require.Len(t, messages[1].SpansOpenAtPersist, 1)
			assert.Equal(t, tc.id, messages[1].SpansOpenAtPersist[0].SpanID)
			// Neither item streams deltas keyed by its item id, so a stream-end
			// would end a stream that never started.
		})
	}
}

func TestHandleCodexOutput_ApprovalWithoutID(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	// Ignore a missing id and log the warning.
	input := `{"method":"item/tool/requestUserInput","params":{"questions":[]}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	assert.Equal(t, 0, sink.PublishedControlCount())
}

func TestHandleCodexOutput_TokenUsageUpdatedBroadcastsContextUsageWithoutPersisting(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	input := `{"method":"thread/tokenUsage/updated","params":{"threadId":"thread-1","turnId":"turn-1","tokenUsage":{"total":{"totalTokens":200,"inputTokens":100,"cachedInputTokens":25,"outputTokens":50,"reasoningOutputTokens":9},"last":{"totalTokens":23,"inputTokens":10,"cachedInputTokens":5,"outputTokens":7,"reasoningOutputTokens":1},"modelContextWindow":4096}}}`
	agent.threadID = "thread-1"
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Zero(t, sink.NotificationCount())
	require.Zero(t, sink.MessageCount())
	require.Equal(t, 1, sink.SessionInfoCount())

	info := sink.LastSessionInfo()
	usage, ok := info["context_usage"].(map[string]interface{})
	require.True(t, ok, "expected context_usage map, got %#v", info["context_usage"])
	require.Equal(t, int64(5), usage["input_tokens"])
	require.Equal(t, int64(0), usage["cache_creation_input_tokens"])
	require.Equal(t, int64(5), usage["cache_read_input_tokens"])
	require.Equal(t, int64(4096), usage["context_window"])
	// Codex's own total for the live request. The browser prefers it to the sum of
	// the counts, so the gauge states what Codex measured.
	require.Equal(t, int64(23), usage["context_tokens"])
}

// A successful hook run has no outcome worth a row. `initialize` opts `hook/started`
// out, so only the completion can arrive empty.
func TestHandleCodexOutput_SuccessfulHookCompletionDoesNotReachTheTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "thread-1"

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"hook/completed","params":{"threadId":"thread-1","turnId":"turn-1","run":{"id":"hook-1","status":"completed"}}}`)))

	assert.Zero(t, sink.MessageCount())
	assert.Zero(t, sink.NotificationCount())
}

func TestHandleCodexOutput_UnsuccessfulHookCompletionPersists(t *testing.T) {
	t.Parallel()

	for _, status := range []string{"failed", "blocked", "stopped"} {
		sink := &agenttest.Sink{}
		agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
		agent.threadID = "thread-1"
		input := fmt.Sprintf(`{"method":"hook/completed","params":{"threadId":"thread-1","turnId":"turn-1","run":{"id":"hook-1","status":%q,"statusMessage":"hook did not complete"}}}`, status)

		handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

		require.Equal(t, 1, sink.NotificationCount(), status)
		assert.Zero(t, sink.MessageCount(), status)
		assert.JSONEq(t, input, string(sink.LastNotification().Content))
	}
}

// Codex reports cache writes as well as reads.
// The preceding mapping omitted writes, so every Codex turn displayed zero cache-write usage while other providers supplied a value.
func TestHandleCodexOutput_TokenUsageCarriesTheCacheWrite(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "thread-1"
	input := `{"method":"thread/tokenUsage/updated","params":{"threadId":"thread-1","tokenUsage":{"last":{"totalTokens":140,"inputTokens":100,"cachedInputTokens":20,"cacheWriteInputTokens":30,"outputTokens":40,"reasoningOutputTokens":12},"modelContextWindow":4096}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	usage := sink.LastSessionInfo()["context_usage"].(map[string]interface{})
	assert.Equal(t, int64(30), usage["cache_creation_input_tokens"], "the cache write Codex reported")
	assert.Equal(t, int64(80), usage["input_tokens"], "the cached part alone comes off the input")
	assert.Equal(t, int64(20), usage["cache_read_input_tokens"])
	assert.Equal(t, int64(40), usage["output_tokens"], "reasoning is INSIDE the output, never a count beside it")
	assert.Equal(t, int64(140), usage["context_tokens"])
}

// Cumulative session usage can exceed the context window and does not measure live occupancy.
// The context gauge must never use that cumulative value.
func TestHandleCodexOutput_TokenUsageIgnoresTheCumulativeTotal(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "thread-1"
	input := `{"method":"thread/tokenUsage/updated","params":{"threadId":"thread-1","tokenUsage":{"total":{"totalTokens":999999,"inputTokens":900000,"outputTokens":99999},"last":{"totalTokens":23,"inputTokens":10,"cachedInputTokens":5,"outputTokens":7},"modelContextWindow":4096}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	usage := sink.LastSessionInfo()["context_usage"].(map[string]interface{})
	assert.Equal(t, int64(23), usage["context_tokens"], "the LIVE request, not the session total")
	assert.Equal(t, int64(5), usage["input_tokens"])
}

// A frame with no total at all states no `context_tokens`, so the browser falls back
// to summing the counts rather than reading a zero as an empty context.
func TestHandleCodexOutput_TokenUsageOmitsAnAbsentTotal(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "thread-1"
	input := `{"method":"thread/tokenUsage/updated","params":{"threadId":"thread-1","tokenUsage":{"last":{"inputTokens":10,"cachedInputTokens":5,"outputTokens":7},"modelContextWindow":4096}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	usage := sink.LastSessionInfo()["context_usage"].(map[string]interface{})
	_, stated := usage["context_tokens"]
	assert.False(t, stated, "no total reported, so none is broadcast")
}

func TestHandleCodexOutput_TokenUsageUpdatedFallsBackToModelContextWindow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.model = "gpt-5.4"
	agent.availableModels = codexDefaultModels
	agent.threadID = "thread-1"

	input := `{"method":"thread/tokenUsage/updated","params":{"threadId":"thread-1","turnId":"turn-1","tokenUsage":{"total":{"totalTokens":200,"inputTokens":100,"cachedInputTokens":25,"outputTokens":50,"reasoningOutputTokens":9},"last":{"totalTokens":23,"inputTokens":10,"cachedInputTokens":5,"outputTokens":7,"reasoningOutputTokens":1},"modelContextWindow":null}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	info := sink.LastSessionInfo()
	usage, ok := info["context_usage"].(map[string]interface{})
	require.True(t, ok, "expected context_usage map, got %#v", info["context_usage"])
	require.Equal(t, int64(1_050_000), usage["context_window"])
}

func TestHandleCodexOutput_TokenUsageUpdatedIgnoresSubagentThreads(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"

	input := `{"method":"thread/tokenUsage/updated","params":{"threadId":"child-thread","turnId":"turn-1","tokenUsage":{"total":{"totalTokens":200,"inputTokens":100,"cachedInputTokens":25,"outputTokens":50,"reasoningOutputTokens":9},"last":{"totalTokens":23,"inputTokens":10,"cachedInputTokens":5,"outputTokens":7,"reasoningOutputTokens":1},"modelContextWindow":4096}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 0, sink.NotificationCount())
	require.Equal(t, 0, sink.SessionInfoCount())
}

func TestHandleCodexOutput_TurnCompletedIgnoresSubagentThreads(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"

	input := `{"method":"turn/completed","params":{"threadId":"child-thread","turn":{"id":"turn-1","status":"completed","items":[],"error":null}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(input)))

	require.Equal(t, 0, sink.MessageCount())
	require.Equal(t, 0, sink.ResetSpanCount())
	require.Equal(t, 0, sink.SessionInfoCount())
}

// TestHandleCodexOutput_TurnCompletedChildPersistsChildTurnEnd verifies a registered child thread's turn/completed boundary.
// Persist the turn-end divider in its child transcript through the same PersistTurnEnd behavior as the main thread.
// First register the child through spawnAgent item/started so its route can resolve the child agent ID.
func TestHandleCodexOutput_TurnCompletedChildPersistsChildTurnEnd(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"

	// Register child-1 -> call-1 in the child route (spawnAgent item/started).
	spawnStarted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(spawnStarted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"turn-1"}}}`)))

	childTurnCompleted := `{"method":"turn/completed","params":{"threadId":"child-1","turn":{"id":"turn-1","status":"completed","items":[],"error":null}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(childTurnCompleted)))

	// The CHILD transcript stores the turn-end divider, not the parent's.
	child := sink.Child("child-of-call-1")
	turnEnds := 0
	for _, m := range child.Messages() {
		if m.TurnEnd {
			turnEnds++
		}
	}
	assert.Equal(t, 1, turnEnds,
		"child turn/completed must persist a turn-end divider into the child transcript")
	// publishTurnActive handles only the main thread.
	// Publish the collaboration child's turn through its own sink, which supplies the child tab's input queue.
	assert.Equal(t, []bool{true, false}, child.TurnActives(),
		"the child's own turn opens and releases the child input queue")
	assert.Equal(t, []leapmuxv1.AgentInputKind{
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_UNSPECIFIED,
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_UNSPECIFIED,
	}, child.TurnKinds(), "a Multi-Agent V2 child reports activity without direct-input steering")
}

func TestHandleCodexOutput_InterruptedChildTurnPersistsBufferedText(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.threadID = "main-thread"

	spawnStarted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","agentsStates":{}}}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(spawnStarted)))
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"turn-1"}}}`)))
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"threadId":"child-1","itemId":"message-1","delta":"partial child answer"}}`)))
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"child-1","turn":{"id":"turn-1","status":"interrupted","items":[]}}}`)))

	child := sink.Child("child-of-call-1")
	require.NotEmpty(t, child.Messages())
	var bufferedMessage []byte
	for _, message := range child.Messages() {
		if strings.Contains(string(message.Content), "partial child answer") {
			bufferedMessage = message.Content
			break
		}
	}
	require.NotEmpty(t, bufferedMessage)
	assert.JSONEq(t, `{
		"type":"assembled_message",
		"kind":"text",
		"text":"partial child answer",
		"completion":"interrupted"
	}`, string(bufferedMessage))
	assert.Equal(t, agentapi.ProgressSnapshot{}, child.ProgressSnapshot(),
		"the completed child turn must not replay an active token count")
}

func TestFlushCodexGenerationHonorsDiscardOutput(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.generationBuffer.Append("message-1", agentapi.AssembledMessageKindText, "restart noise", providerkit.JoinVerbatim)
	a.DiscardOutput()
	a.flushCodexGeneration(agentapi.MessageCompletionInterrupted)

	assert.Empty(t, sink.Messages())
}

func TestCodexWaitMarksAnIntentionalStopAsInterrupted(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.SimulateExitForTest()
	a.SetStoppedForTest(true)
	a.generationBuffer.Append("message-1", agentapi.AssembledMessageKindText, "partial answer", providerkit.JoinVerbatim)

	require.NoError(t, a.Wait())
	require.Len(t, sink.Messages(), 1)
	assert.Contains(t, string(sink.Messages()[0].Content), `"completion":"interrupted"`)
}

func TestHandleCodexOutput_InterruptedTurnPersistsIncompleteCommandOutput(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	ag := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	ag.threadID = "main-thread"
	handleCodexOutput(ag, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"commandExecution","id":"command-1","status":"inProgress","command":"printf partial"}}}`)))
	handleCodexOutput(ag, providerkit.ParseLine([]byte(`{"method":"item/commandExecution/outputDelta","params":{"itemId":"command-1","delta":"partial output"}}`)))
	handleCodexOutput(ag, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"interrupted","items":[]}}}`)))

	require.GreaterOrEqual(t, sink.MessageCount(), 3)
	result := sink.Messages()[1]
	assert.True(t, result.Closing)
	// The row preserves the exact item/started frame.
	// LeapMux assembles output deltas into recovered provider text and stores that text in the supplement.
	assert.JSONEq(t, `{
		"threadId":"main-thread",
		"turnId":"turn-1",
		"item":{"type":"commandExecution","id":"command-1","status":"inProgress","command":"printf partial"}
	}`, string(result.Content))
	assert.JSONEq(t, `{
		"itemId":"command-1",
		"itemType":"commandExecution",
		"aggregatedOutput":"partial output"
	}`, string(result.SupplementalContent))
	assert.Equal(t, agentapi.MessageCompletionInterrupted, result.Completion)

	// Both halves read back as one item, so every extractor sees the output.
	assert.JSONEq(t, `{
		"threadId":"main-thread",
		"turnId":"turn-1",
		"item":{"type":"commandExecution","id":"command-1","status":"inProgress","command":"printf partial","aggregatedOutput":"partial output"}
	}`, string(Registration().Plugin.ResolveProviderData(agentapi.MessageContent{
		Original: result.Content, Supplemental: result.SupplementalContent,
	})))
}

// A supplement that identifies another item cannot reach this row's output.
func TestCodexResolveProviderData_RefusesASupplementForAnotherItem(t *testing.T) {
	t.Parallel()

	original := []byte(`{"item":{"type":"commandExecution","id":"command-1","command":"ls"}}`)
	for _, supplement := range []string{
		`{"itemId":"command-2","itemType":"commandExecution","aggregatedOutput":"other"}`,
		`{"itemId":"command-1","itemType":"fileChange","aggregatedOutput":"other"}`,
		`{"itemId":"command-1","itemType":"commandExecution"}`,
	} {
		assert.JSONEq(t, string(original),
			string(Registration().Plugin.ResolveProviderData(agentapi.MessageContent{
				Original: original, Supplemental: []byte(supplement),
			})), supplement)
	}
}

func TestHandleCodexOutput_InterruptedReasoningPreservesSummaryParts(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"
	for _, raw := range []string{
		`{"method":"item/reasoning/summaryTextDelta","params":{"threadId":"main-thread","itemId":"reason-1","summaryIndex":0,"delta":"**Verifying terminal release synchronization"}}`,
		`{"method":"item/reasoning/summaryPartAdded","params":{"threadId":"main-thread","itemId":"reason-1","summaryIndex":1}}`,
		`{"method":"item/reasoning/summaryTextDelta","params":{"threadId":"main-thread","itemId":"reason-1","summaryIndex":1,"delta":"Analyzing lock acquisition order and concurrency**"}}`,
		`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"interrupted","items":[]}}}`,
	} {
		handleCodexOutput(agent, providerkit.ParseLine([]byte(raw)))
	}

	require.NotEmpty(t, sink.Messages())
	assert.Contains(t, string(sink.Messages()[0].Content),
		`"text":"**Verifying terminal release synchronization\n\nAnalyzing lock acquisition order and concurrency**"`)
}

func TestHandleCodexOutput_DuplicateSummaryPartDoesNotAddAParagraph(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"
	for _, raw := range []string{
		`{"method":"item/reasoning/summaryTextDelta","params":{"threadId":"main-thread","itemId":"reason-1","summaryIndex":0,"delta":"one"}}`,
		`{"method":"item/reasoning/summaryPartAdded","params":{"threadId":"main-thread","itemId":"reason-1","summaryIndex":0}}`,
		`{"method":"item/reasoning/summaryTextDelta","params":{"threadId":"main-thread","itemId":"reason-1","summaryIndex":0,"delta":"two"}}`,
		`{"method":"item/reasoning/summaryPartAdded","params":{"threadId":"main-thread","itemId":"reason-1","summaryIndex":1}}`,
		`{"method":"item/reasoning/summaryTextDelta","params":{"threadId":"main-thread","itemId":"reason-1","summaryIndex":1,"delta":"three"}}`,
		`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"interrupted","items":[]}}}`,
	} {
		handleCodexOutput(agent, providerkit.ParseLine([]byte(raw)))
	}

	require.NotEmpty(t, sink.Messages())
	assert.Contains(t, string(sink.Messages()[0].Content), `"text":"onetwo\n\nthree"`)
}

func TestHandleCodexOutput_KeepsReasoningTextDeltasVerbatim(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"
	for _, raw := range []string{
		`{"method":"item/reasoning/textDelta","params":{"threadId":"main-thread","itemId":"reason-1","delta":"**Verifying terminal release synchronization"}}`,
		`{"method":"item/reasoning/textDelta","params":{"threadId":"main-thread","itemId":"reason-1","delta":"Analyzing lock acquisition order and concurrency**"}}`,
		`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"interrupted","items":[]}}}`,
	} {
		handleCodexOutput(agent, providerkit.ParseLine([]byte(raw)))
	}

	require.NotEmpty(t, sink.Messages())
	assert.Contains(t, string(sink.Messages()[0].Content),
		`"text":"**Verifying terminal release synchronizationAnalyzing lock acquisition order and concurrency**"`)
}

func TestHandleCodexOutput_InterruptedReasoningPrefersLateSummary(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/reasoning/textDelta","params":{"threadId":"main-thread","itemId":"reason-1","delta":"raw detail"}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/reasoning/summaryTextDelta","params":{"threadId":"main-thread","itemId":"reason-1","summaryIndex":0,"delta":"summary"}}`)))
	assert.Len(t, sink.ProgressUpdates(), 1, "the summary does not report the same reasoning twice")
	assert.Equal(t, int64(2), sink.LastThinkingTokens(), "the summary must not count the same reasoning twice")
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"interrupted","items":[]}}}`)))

	require.NotEmpty(t, sink.Messages())
	assert.Contains(t, string(sink.Messages()[0].Content), `"text":"summary"`)
	assert.NotContains(t, string(sink.Messages()[0].Content), "raw detail")
}

func TestHandleCodexOutput_InterruptedMCPItemGetsAClosingRowAndToolCount(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.threadID = "main-thread"
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","item":{"type":"mcpToolCall","id":"mcp-1","status":"inProgress","server":"docs","tool":"search"}}}`)))
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"interrupted","items":[]}}}`)))

	require.GreaterOrEqual(t, sink.MessageCount(), 3)
	assert.True(t, sink.Messages()[1].Closing)
	assert.Equal(t, agentapi.MessageCompletionInterrupted, sink.Messages()[1].Completion)
	assert.Contains(t, string(sink.Messages()[2].Metadata), `"num_tool_uses":1`)
}

func TestCodexTurnCounterPreservesOriginalBytes(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.threadID = "main-thread"
	a.TurnToolUses = 2
	raw := json.RawMessage(`{"threadId":"main-thread", "turn":{"id":"turn-1","status":"completed","items":[]}, "future":9007199254740993}`)
	a.handleTurnCompleted(raw)
	messages := sink.Messages()
	require.NotEmpty(t, messages)
	last := messages[len(messages)-1]
	assert.Equal(t, []byte(raw), last.Content)
	assert.Contains(t, string(last.Metadata), `"num_tool_uses":2`)
}

func TestHandleCodexOutput_LateChildRegistrationMovesBufferedText(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"threadId":"child-1","itemId":"message-1","delta":"early child text"}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"main-thread","item":{"type":"collabAgentToolCall","id":"spawn-1","tool":"spawnAgent","status":"completed","receiverThreadIds":["child-1"],"prompt":"work","agentsStates":{"child-1":{"status":"running"}}}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"child-1","turn":{"id":"child-turn","status":"interrupted","items":[]}}}`)))

	for _, message := range sink.Messages() {
		assert.NotContains(t, string(message.Content), "early child text")
	}
	child := sink.Child("child-of-spawn-1")
	combined := ""
	for _, message := range child.Messages() {
		combined += string(message.Content)
	}
	assert.Contains(t, combined, "early child text")
}

func TestHandleCodexOutput_CompletedItemDiscardsTheIdlessDeltaFallback(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"threadId":"main-thread","delta":"complete answer"}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"main-thread","item":{"type":"agentMessage","id":"message-1","text":"complete answer"}}}`)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"completed","items":[]}}}`)))

	assembledRows := 0
	for _, message := range sink.Messages() {
		var value struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(message.Content, &value) == nil && value.Type == contracts.AssembledMessageType {
			assembledRows++
		}
	}
	assert.Zero(t, assembledRows, "the completed provider item must remain the only assistant row")
}

func TestHandleCodexOutput_TurnCompletedPlanModePersistsRealPlanAndPrompts(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"
	agent.collaborationMode = CollaborationPlan

	planStarted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"plan","id":"plan-1"}}}`
	planCompleted := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"plan","id":"plan-1","text":"# Design Doc: Rendering fixes\n\n- first\n"}}}`
	turnCompleted := `{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"completed","items":[],"error":null}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(planStarted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(planCompleted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(turnCompleted)))

	require.Equal(t, 1, sink.PlanUpdateCount())
	plan := sink.LastPlanUpdate()
	decoded, err := msgcodec.Decompress(plan.Content, plan.Compression)
	require.NoError(t, err)
	require.Equal(t, "# Design Doc: Rendering fixes\n\n- first\n", string(decoded))
	require.Equal(t, "Rendering fixes", plan.Title)
	require.Equal(t, 1, sink.PublishedControlCount())
	require.Equal(t, string(decoded), agenttest.RequestedPlanOf(codexProvider{}, sink.LastPublishedControl()), "the request states its own plan")
}

// UpdatePlan replaces one stored plan across multiple plan turns.
// Keying approval cards by turn formerly left two cards open, while the composer displayed only the oldest.
// Approving that visible card could then execute the newer plan without showing it.
func TestHandleCodexOutput_ASecondPlanPromptRetiresTheFirst(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"
	agent.collaborationMode = CollaborationPlan

	for _, turn := range []string{"turn-1", "turn-2"} {
		handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"`+turn+`","item":{"type":"plan","id":"plan-`+turn+`"}}}`)))
		handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"main-thread","turnId":"`+turn+`","item":{"type":"plan","id":"plan-`+turn+`","text":"# Plan `+turn+`\n\n- step\n"}}}`)))
		handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"`+turn+`","status":"completed","items":[],"error":null}}}`)))
	}

	require.Equal(t, 2, sink.PublishedControlCount())
	agenttest.AssertPublishedControlKeys(t, codexProvider{}, sink)
	assert.Equal(t, []string{"codex-plan-prompt-turn-1"}, sink.CanceledControls(),
		"the superseded card would have approved the second turn's plan")
}

func TestHandleCodexOutput_TurnCompletedPlanModeIgnoresAssistantTextWithoutPlanItem(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"
	agent.collaborationMode = CollaborationPlan

	assistantCompleted := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"agentMessage","id":"msg-1","text":"Revised plan:\n- not a real plan item"}}}`
	turnCompleted := `{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"completed","items":[],"error":null}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(assistantCompleted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(turnCompleted)))

	require.Equal(t, 0, sink.PlanUpdateCount())
	require.Equal(t, 0, sink.PublishedControlCount())
}

func TestHandleCodexOutput_TurnCompletedPlanModeWithoutRealPlanDoesNotPrompt(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"
	agent.collaborationMode = CollaborationPlan

	turnCompleted := `{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"completed","items":[],"error":null}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(turnCompleted)))

	require.Equal(t, 0, sink.PlanUpdateCount())
	require.Equal(t, 0, sink.PublishedControlCount())
}

func TestHandleCodexOutput_TurnCompletedPlanModeWithEmptyPlanTextDoesNotPersist(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"
	agent.collaborationMode = CollaborationPlan

	planCompleted := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"plan","id":"plan-1"}}}`
	turnCompleted := `{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"completed","items":[],"error":null}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(planCompleted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(turnCompleted)))

	require.Equal(t, 0, sink.PlanUpdateCount())
	require.Equal(t, 0, sink.PublishedControlCount())
}

func TestHandleCodexOutput_AgentMessageDeltaAccumulatesThinkingTokens(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	// An eight-character delta estimates two tokens through 8/4.
	// A second delta increases the same phase's cumulative estimate to four tokens through 16/4.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"delta":"abcdefgh"}}`)))
	assert.Equal(t, int64(2), sink.LastThinkingTokens())
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"delta":"ijklmnop"}}`)))
	assert.Equal(t, int64(4), sink.LastThinkingTokens())

	// A live estimate is broadcast, never persisted to the timeline.
	assert.Equal(t, 0, sink.MessageCount(), "thinking_tokens deltas must not persist")
	assert.Equal(t, 0, sink.NotificationCount())
}

func TestHandleCodexOutput_ReasoningAndPlanDeltasAccumulateThinkingTokens(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		input string
	}{
		{"reasoning text", `{"method":"item/reasoning/textDelta","params":{"itemId":"r1","delta":"%s"}}`},
		{"reasoning summary", `{"method":"item/reasoning/summaryTextDelta","params":{"itemId":"r1","delta":"%s"}}`},
		{"plan", `{"method":"item/plan/delta","params":{"delta":"%s"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &agenttest.Sink{}
			agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			agent.threadID = "main-thread"

			handleCodexOutput(agent, providerkit.ParseLine([]byte(fmt.Sprintf(tc.input, "abcdefgh"))))
			assert.Equal(t, int64(2), sink.LastThinkingTokens())
			handleCodexOutput(agent, providerkit.ParseLine([]byte(fmt.Sprintf(tc.input, "ijklmnop"))))
			assert.Equal(t, int64(4), sink.LastThinkingTokens())
		})
	}
}

func TestHandleCodexOutput_ReasoningSummaryAndRawCountOncePerItem(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"

	// Codex can report summary text and raw reasoning for the same item and generation.
	// The first summary selects the summary source for r1.
	// Its eight characters estimate two tokens.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/reasoning/summaryTextDelta","params":{"itemId":"r1","delta":"abcdefgh","threadId":"main-thread"}}`)))
	require.Equal(t, int64(2), sink.LastThinkingTokens())

	// Raw reasoning for the SAME item must NOT be counted -- it would double the
	// estimate for the same underlying generation.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/reasoning/textDelta","params":{"itemId":"r1","delta":"ZZZZZZZZZZZZZZZZ","threadId":"main-thread"}}`)))
	assert.Equal(t, int64(2), sink.LastThinkingTokens(), "raw reasoning for the locked item is not double-counted")

	// More summary deltas for the locked item still climb (16 chars -> 4 tokens).
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/reasoning/summaryTextDelta","params":{"itemId":"r1","delta":"ijklmnop","threadId":"main-thread"}}`)))
	assert.Equal(t, int64(4), sink.LastThinkingTokens())

	// A different reasoning item locks independently: raw arrives first for r2.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/reasoning/textDelta","params":{"itemId":"r2","delta":"qrstuvwx","threadId":"main-thread"}}`)))
	assert.Equal(t, int64(6), sink.LastThinkingTokens(), "a separate item counts its own first-seen kind (24 chars -> 6)")
}

func TestHandleCodexOutput_ReasoningCountsWhicheverStreamArrivesFirst(t *testing.T) {
	t.Parallel()

	// A model that streams only one reasoning kind must still move the counter, so
	// the estimator locks onto whichever arrives first rather than preferring one.
	for _, tc := range []struct {
		name   string
		method string
	}{
		{"raw only", "item/reasoning/textDelta"},
		{"summary only", "item/reasoning/summaryTextDelta"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &agenttest.Sink{}
			agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			agent.threadID = "main-thread"

			handleCodexOutput(agent, providerkit.ParseLine([]byte(fmt.Sprintf(
				`{"method":%q,"params":{"itemId":"r1","delta":"abcdefgh","threadId":"main-thread"}}`, tc.method))))
			assert.Equal(t, int64(2), sink.LastThinkingTokens(), "a single reasoning stream still counts")
		})
	}
}

func TestHandleCodexOutput_ReasoningItemCompletedReleasesStreamLock(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"

	// Item r1 locks onto "summary".
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/reasoning/summaryTextDelta","params":{"itemId":"r1","delta":"abcdefgh","threadId":"main-thread"}}`)))
	require.Equal(t, int64(2), sink.LastThinkingTokens())

	// Completing the reasoning item resets the estimate (a main-scope AGENT commit)
	// AND releases r1's stream-kind lock so the map does not grow.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"main-thread","item":{"type":"reasoning","id":"r1","summary":[{"text":"done"}]}}}`)))
	agent.Mu.Lock()
	_, stillLocked := agent.reasoningStreamKind[codexReasoningKey("main-thread", "r1")]
	agent.Mu.Unlock()
	assert.False(t, stillLocked, "the completed item's stream-kind lock is released")
}

func TestHandleCodexOutput_ItemCompletedResetsThinkingTokens(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"delta":"abcdefghijklmnop"}}`)))
	require.Equal(t, int64(4), sink.LastThinkingTokens())

	// Committing the message is a phase boundary the frontend clears on; the
	// backend estimate must reset so the next phase restarts from zero.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"main-thread","item":{"type":"agentMessage","id":"m1","text":"hi"}}}`)))

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"delta":"abcdefgh"}}`)))
	assert.Equal(t, int64(2), sink.LastThinkingTokens(), "next phase restarts at 8/4, not the cumulative total")
}

func TestHandleCodexOutput_ItemStartedAndApprovalResetThinkingTokens(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		reset string
	}{
		// A started tool item commits an AGENT message the frontend clears on.
		{"item started", `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"commandExecution","id":"cmd-1","status":"inProgress","command":"ls","cwd":"/tmp","processId":"123","commandActions":[]}}}`},
		// An approval request is a live control request the frontend clears on.
		{"approval request", `{"jsonrpc":"2.0","id":7,"method":"item/commandExecution/requestApproval","params":{"command":"ls","reason":"x"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &agenttest.ControlSink{}
			agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			agent.threadID = "main-thread"

			handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"delta":"abcdefghijklmnop"}}`)))
			require.Equal(t, int64(4), sink.LastThinkingTokens())

			handleCodexOutput(agent, providerkit.ParseLine([]byte(tc.reset)))

			handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"delta":"abcdefgh"}}`)))
			assert.Equal(t, int64(2), sink.LastThinkingTokens(), "the boundary restarts the estimate")
		})
	}
}

func TestHandleCodexOutput_ChildThreadTurnStartedDoesNotResetThinkingTokens(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink)) // threadID = "main-thread"

	// Accumulate a main-thread estimate (16 chars -> 4 tokens).
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"delta":"abcdefghijklmnop","threadId":"main-thread"}}`)))
	require.Equal(t, int64(4), sink.LastThinkingTokens())

	// A collab subagent's turn/started carries its own child threadId. It must NOT
	// reset the primary agent's estimate -- the frontend has no counter clear for
	// turn/started, so an ungated reset would spin the odometer backward mid-phase.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"child-turn"}}}`)))

	// The next main-thread delta keeps climbing from the cumulative total (24/4=6),
	// proving the child-thread turn/started did not reset the estimate.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"delta":"qrstuvwx","threadId":"main-thread"}}`)))
	assert.Equal(t, int64(6), sink.LastThinkingTokens(), "a child-thread turn/started must not reset the primary estimate")
}

func TestHandleCodexOutput_ChildThreadTurnStartedDoesNotReplaceInterruptTurn(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"main-turn"}}}`)))
	require.Equal(t, []bool{true}, sink.TurnActives())

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"child-turn"}}}`)))

	agent.Mu.Lock()
	turnID := agent.mainTurn.id
	agent.Mu.Unlock()
	assert.Equal(t, "main-turn", turnID, "interrupts and steering must keep targeting the active main-thread turn")
	// A collab child's run is its background-task registry row, which the Worker
	// reads for the child tab. It never touches the root's turn, so the root
	// publishes nothing here.
	assert.Equal(t, []bool{true}, sink.TurnActives(), "a child turn must not republish the root's turn state")
}

func TestHandleCodexOutput_TurnStartedClearsReasoningStreamLocksOnMainThreadOnly(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		turnStarted string
		wantCleared bool
	}{
		{"main thread clears", `{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-2"}}}`, true},
		{"child thread keeps", `{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"child-turn"}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &agenttest.Sink{}
			agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			agent.threadID = "main-thread"

			// Lock reasoning item r1 onto its first-seen sub-stream kind.
			handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/reasoning/summaryTextDelta","params":{"itemId":"r1","delta":"abcdefgh","threadId":"main-thread"}}`)))
			agent.Mu.Lock()
			key := codexReasoningKey("main-thread", "r1")
			_, locked := agent.reasoningStreamKind[key]
			agent.Mu.Unlock()
			require.True(t, locked, "the reasoning item is locked before the turn boundary")

			// A new turn on the main thread drops stale per-item locks so itemIds can't
			// leak across turns (e.g. a reasoning item left open by an abort); a
			// child-thread turn/started belongs to a collab subagent and must leave the
			// primary agent's locks intact, mirroring the main-thread gate on the reset.
			handleCodexOutput(agent, providerkit.ParseLine([]byte(tc.turnStarted)))

			agent.Mu.Lock()
			_, stillLocked := agent.reasoningStreamKind[key]
			agent.Mu.Unlock()
			assert.Equal(t, !tc.wantCleared, stillLocked)
		})
	}
}

func TestHandleCodexOutput_ReasoningItemCompletedResetsThinkingTokens(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"

	// Reasoning streams and climbs (16 chars -> 4 tokens).
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/reasoning/textDelta","params":{"itemId":"r1","delta":"abcdefghijklmnop","threadId":"main-thread"}}`)))
	require.Equal(t, int64(4), sink.LastThinkingTokens())

	// Codex has no explicit reasoning->answer hand-off (unlike ACP); it relies on
	// the reasoning item/completed persisting an AGENT message the frontend clears
	// on, which the decorator mirrors with a reset. Without it, the reasoning chars
	// would stack onto the following answer's count.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/completed","params":{"threadId":"main-thread","item":{"type":"reasoning","id":"r1","summary":[{"text":"done"}]}}}`)))

	// The answer phase restarts from zero (8/4 = 2), not the reasoning total.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"delta":"abcdefgh","threadId":"main-thread"}}`)))
	assert.Equal(t, int64(2), sink.LastThinkingTokens(), "reasoning item/completed resets so the answer restarts from zero")
}

func TestHandleCodexOutput_TurnBoundariesResetThinkingTokens(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		reset string
	}{
		{"turn started", `{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-2"}}}`},
		{"turn completed", `{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"completed","items":[],"error":null}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &agenttest.Sink{}
			agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			agent.threadID = "main-thread"

			handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"delta":"abcdefghijklmnop"}}`)))
			require.Equal(t, int64(4), sink.LastThinkingTokens())

			handleCodexOutput(agent, providerkit.ParseLine([]byte(tc.reset)))

			handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/agentMessage/delta","params":{"delta":"abcdefgh"}}`)))
			assert.Equal(t, int64(2), sink.LastThinkingTokens(), "the new turn restarts the estimate")
		})
	}
}

// TestCodexCollabStatusToRegistry_ResumableInterrupted verifies that a Codex
// collab "interrupted" status maps to a NON-final registry state. An
// interrupted child is resumable (resumeAgent restarts it), so it must not
// collapse to the final StatusInterrupted -- the registry's monotonic-final
// guard would then absorb the later "running" upsert on resume and leave the row
// stuck at Interrupted forever. StatusInterrupted is reserved for the boot sweep
// that marks tasks left active by a crashed worker.
func TestCodexCollabStatusToRegistry_ResumableInterrupted(t *testing.T) {
	t.Parallel()

	cases := []struct {
		status       string
		wantStatus   bgtask.Status
		wantFinal    bool
		wantNonBlank bool
	}{
		{"running", bgtask.StatusRunning, false, false},
		{"pendingInit", bgtask.StatusRunning, false, false},
		{"completed", bgtask.StatusSucceeded, true, false},
		{"errored", bgtask.StatusFailed, true, false},
		{"notFound", bgtask.StatusFailed, true, false},
		{"shutdown", bgtask.StatusStopped, true, false},
		{"interrupted", bgtask.StatusPaused, false, true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()
			transition := codexCollabTransition(tc.status)
			assert.Equal(t, tc.wantStatus, transition.status)
			assert.Equal(t, tc.wantFinal, transition.finished())
			if tc.wantNonBlank {
				assert.NotEmpty(t, transition.activity, "resumable interrupted carries a paused activity line")
			}
			// The mapped status must NOT be final for a resumable interrupt.
			if !tc.wantFinal {
				assert.False(t, transition.status.IsFinished(), "%s must not map to a final status", tc.status)
			}
		})
	}
}

func TestCodexChildTurnRegistryStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		providerStatus string
		wantStatus     bgtask.Status
		wantFinished   bool
		wantActivity   string
	}{
		{providerStatus: "completed", wantStatus: bgtask.StatusSucceeded, wantFinished: true},
		{providerStatus: "failed", wantStatus: bgtask.StatusFailed, wantFinished: true},
		{providerStatus: "cancelled", wantStatus: bgtask.StatusPaused, wantActivity: "paused"},
		{providerStatus: "canceled", wantStatus: bgtask.StatusPaused, wantActivity: "paused"},
		{providerStatus: "interrupted", wantStatus: bgtask.StatusPaused, wantActivity: "paused"},
		{providerStatus: "aborted", wantStatus: bgtask.StatusPaused, wantActivity: "paused"},
		{providerStatus: "futureStatus", wantStatus: bgtask.StatusEndedWithUnknownOutcome, wantFinished: true},
	}
	for _, test := range tests {
		test := test
		t.Run(test.providerStatus, func(t *testing.T) {
			t.Parallel()
			params := json.RawMessage(`{"turn":{"status":"` + test.providerStatus + `"}}`)
			transition := codexChildTurnTransition(params)
			assert.Equal(t, test.wantStatus, transition.status)
			assert.Equal(t, test.wantFinished, transition.finished())
			assert.Equal(t, test.wantActivity, transition.activity)
		})
	}

	transition := codexChildTurnTransition(json.RawMessage(`{"turn":`))
	assert.Equal(t, bgtask.StatusEndedWithUnknownOutcome, transition.status)
	assert.True(t, transition.finished())
	assert.Empty(t, transition.activity)
}

// An interrupted activity pauses the row. Interacted does not revive a paused
// child; the child's own turn/started resumes it.
func TestCodexSubAgentActivity_InterruptedPausesTheRun(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	started := json.RawMessage(`{"type":"subAgentActivity","id":"spawn-1","agentThreadId":"thr-1","agentPath":"/root/reviewer","kind":"started"}`)
	assert.True(t, a.handleCodexSubAgentActivity(started, "main-thread"))
	item := json.RawMessage(`{"type":"subAgentActivity","id":"interrupt-1","agentThreadId":"thr-1","agentPath":"/root/reviewer","kind":"interrupted"}`)
	assert.True(t, a.handleCodexSubAgentActivity(item, "main-thread"), "consumed the activity item")
	rows := sink.BackgroundTasks()
	require.Len(t, rows, 1)
	assert.Equal(t, bgtask.StatusPaused, rows[0].Status)
	assert.False(t, rows[0].Status.IsFinished(), "the interrupted run stays open")
	assert.False(t, rows[0].Status.IsWorking(), "the interrupted run is idle")

	interacted := json.RawMessage(`{"type":"subAgentActivity","id":"interact-1","agentThreadId":"thr-1","agentPath":"/root/reviewer","kind":"interacted"}`)
	assert.True(t, a.handleCodexSubAgentActivity(interacted, "main-thread"))
	rows = sink.BackgroundTasks()
	require.Len(t, rows, 1)
	assert.Equal(t, bgtask.StatusPaused, rows[0].Status, "interacted alone does not revive a paused child")

	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"thr-1","turn":{"id":"turn-2"}}}`)))
	rows = sink.BackgroundTasks()
	require.Len(t, rows, 1)
	assert.Equal(t, bgtask.StatusRunning, rows[0].Status)
	assert.True(t, rows[0].Status.IsWorking())
}

// A finished child reopens when a genuine resume/turn starts, while an
// interacted activity updates ActiveForm only once the child is running.
func TestHandleCodexOutput_ASubAgentActivityReopensAFinishedChild(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	completed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{"child-1":{"status":"completed","message":"done"}}}}}`
	resumed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn2","item":{"type":"collabAgentToolCall","id":"call-2","tool":"resumeAgent","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"more work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{"child-1":{"status":"running"}}}}}`
	interacted := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn2","item":{"type":"subAgentActivity","agentThreadId":"child-1","kind":"interacted"}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))
	_, status, ok, _ := sink.LookupBackgroundTask("child-1")
	require.True(t, ok)
	require.True(t, status.IsFinished(), "the first run closed the row")

	handleCodexOutput(agent, providerkit.ParseLine([]byte(resumed)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(interacted)))

	assert.Equal(t, []string{"child-1"}, sink.RevivedTasks(), "resumeAgent reopens the finished child")
	row, ok := sink.BackgroundTask("child-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.Equal(t, "received input", row.ActiveForm)
}

// A V2 child's own turn/started reopens the durable child route without a
// legacy collab item, whereas an interacted activity alone does not revive it.
func TestHandleCodexOutput_ASubAgentActivityReopensWithoutALegacyCollabItem(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	completed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"completed","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{"child-1":{"status":"completed","message":"done"}}}}}`
	interacted := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn2","item":{"type":"subAgentActivity","agentThreadId":"child-1","kind":"interacted"}}}`
	childTurn := `{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"turn-child-2"}}}`

	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(completed)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(interacted)))
	assert.Empty(t, sink.RevivedTasks(), "interacted alone must not revive a finished child")

	handleCodexOutput(agent, providerkit.ParseLine([]byte(childTurn)))
	assert.Equal(t, []string{"child-1"}, sink.RevivedTasks(), "child turn/started reopens the child")
	_, status, ok, _ := sink.LookupBackgroundTask("child-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, status)
}

func TestHandleCodexOutput_ChildTurnEndSurvivesALostSpanIndex(t *testing.T) {
	t.Parallel()

	// The child's turn end is the only event that clears its input queue. The
	// durable child ID must still route that event when the spawn correlation is
	// missing. Otherwise, the child holds all later input behind a stale turn.
	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"

	spawnStarted := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn1","item":{"type":"collabAgentToolCall","id":"call-1","tool":"spawnAgent","status":"inProgress","senderThreadId":"main-thread","receiverThreadIds":["child-1"],"prompt":"do work","model":"gpt-5.4","reasoningEffort":"medium","agentsStates":{}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(spawnStarted)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"turn-1"}}}`)))
	child := sink.Child("child-of-call-1")
	require.Equal(t, []bool{true}, child.TurnActives(), "the child's turn opened")

	// Lose only the spawn correlation. The durable child ID still routes the
	// turn end, which is the split state this regression covers.
	agent.Mu.Lock()
	state := agent.collabChildren["child-1"]
	state.spawnCorrelationID = ""
	agent.Mu.Unlock()

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"child-1","turn":{"id":"turn-1","status":"completed","items":[],"error":null}}}`)))

	assert.Equal(t, []bool{true, false}, child.TurnActives(),
		"the child's turn still ends, so its input queue is released")
}

func TestCodexResolveProviderData_PreservesUnknownFieldsAndLargeNumbers(t *testing.T) {
	t.Parallel()
	resolved := Registration().Plugin.ResolveProviderData(agentapi.MessageContent{
		Original:     []byte(`{"item":{"id":"call","type":"commandExecution","counter":9007199254740993,"_leapmux":"provider"}}`),
		Supplemental: []byte(`{"itemId":"call","itemType":"commandExecution","aggregatedOutput":"partial"}`),
	})
	assert.Contains(t, string(resolved), `"counter":9007199254740993`)
	assert.Contains(t, string(resolved), `"_leapmux":"provider"`)
	assert.Contains(t, string(resolved), `"aggregatedOutput":"partial"`)
}

func TestCodexResolveProviderData_KeepsAFrameItCannotRead(t *testing.T) {
	t.Parallel()
	for _, original := range []string{`null`, `{}`, `{"item":null}`, `{"item":[]}`, `not json`} {
		assert.Equal(t, original,
			string(Registration().Plugin.ResolveProviderData(agentapi.MessageContent{
				Original:     []byte(original),
				Supplemental: []byte(`{"itemId":"call","itemType":"commandExecution","aggregatedOutput":"partial"}`),
			})), original)
	}
}

// A call that produced nothing still closes its span, and its row is the frame
// alone. An earlier build dropped the row when it could not build one, which left
// the tool card open for good.
func TestHandleCodexOutput_InterruptedToolWithNoOutputStoresTheFrameAlone(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.threadID = "main-thread"
	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"commandExecution","id":"command-1","status":"inProgress","command":"printf partial"}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"interrupted","items":[]}}}`)))

	require.GreaterOrEqual(t, sink.MessageCount(), 2)
	result := sink.Messages()[1]
	assert.True(t, result.Closing)
	assert.Equal(t, "command-1", result.SpanID)
	assert.Empty(t, result.SupplementalContent, "no output means no recovered data")
	assert.JSONEq(t, `{
		"threadId":"main-thread",
		"turnId":"turn-1",
		"item":{"type":"commandExecution","id":"command-1","status":"inProgress","command":"printf partial"}
	}`, string(result.Content))
}

// An inbound REQUEST the dispatcher does not recognize needs an answer. Codex
// sends its approval requests as JSON-RPC requests with an "id", so one whose
// method is unknown arrives here carrying a runtime that WAITS -- and a transcript
// row alone left it waiting for its own timeout.
//
// Codex was the fourth JSON-RPC dispatcher, and the only one that answered nothing
// at all until the refusal moved onto JSONRPCProcess.
func TestHandleCodexOutput_AnswersAnUnsupportedRequest(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	stdin := &agenttest.Stdin{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.SetStdinForTest(agenttest.NopStdin(stdin))

	raw := []byte(`{"jsonrpc":"2.0","id":9007199254740993,"method":"item/somethingNew","params":{}}`)
	handleCodexOutput(agent, providerkit.ParseLine(raw))

	// The answer is written on its OWN goroutine, so that a reply to a runtime that
	// is not draining its stdin cannot stall the loop that must keep draining its
	// stdout.
	var answer string
	require.Eventually(t, func() bool {
		answer = stdin.String()
		return strings.Contains(answer, `"code":-32601`)
	}, 2*time.Second, 5*time.Millisecond, "an unsupported Codex request must be answered")
	assert.Contains(t, answer, "Method not supported: item/somethingNew")
	assert.Contains(t, answer, `"id":9007199254740993`,
		"the identifier returns exactly as it arrived, above the range a float keeps")
	require.Len(t, sink.Messages(), 1, "the frame still reaches the transcript")
}

// A NOTIFICATION carries no id and needs no answer. Writing one would put a
// response with a null identifier on the wire, which the runtime cannot route.
func TestHandleCodexOutput_AnswersNoUnsupportedNotification(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	stdin := &agenttest.Stdin{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.SetStdinForTest(agenttest.NopStdin(stdin))

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","method":"item/somethingNew","params":{}}`)))

	require.Len(t, sink.Messages(), 1)
	assert.Empty(t, stdin.String(), "a notification needs no answer")
}

// An interrupt that FAILS must leave the reader a control that can still answer.
//
// Codex's four approval methods register a nil cancel answer, because Codex retires
// its own approval requests. Withdrawing one therefore sends the CLI nothing and only
// deletes the reader's card -- so retiring them BEFORE turn/interrupt left a refused
// or timed-out interrupt with the CLI still blocked on an approval and the card
// already gone. Nothing could answer it and the thinking indicator never stopped.
func TestCodexInterruptKeepsAnApprovalCardWhenTheInterruptFails(t *testing.T) {
	sink := &agenttest.ControlSink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	// A closed pipe: the turn/interrupt request cannot be written, so Interrupt fails
	// exactly as it does when the app-server refuses it or the request times out.
	a.SetContextForTest(context.Background())
	a.SetStdinForTest(agenttest.NopStdin(refusingWriter{}))
	a.Mu.Lock()
	a.threadID, a.mainTurn.id = "thread", "turn"
	a.Mu.Unlock()

	a.HandleOutput([]byte(`{"jsonrpc":"2.0","id":7,"method":"item/commandExecution/requestApproval","params":{}}`))
	request := sink.LastPublishedControl()
	require.NotEmpty(t, request.RequestID, "the approval card is published")

	require.Error(t, a.Interrupt(agentapi.StopContext{}), "the interrupt cannot be written")

	assert.NotContains(t, sink.CanceledControls(), request.RequestID,
		"an interrupt that failed must not delete the only control that can answer")
	assert.True(t, a.OutstandingControlForTest(request.RequestID),
		"and the record stays, so a later answer still routes")
}

// The elicitation is the opposite case, and it must be released FIRST.
//
// It registers a real cancel answer, because Codex defines no outcome for an
// elicitation the client withdraws. Nothing else delivers that answer, so the
// elicitation stays blocked inside the CLI for the rest of the session.
func TestCodexInterruptAnswersAnElicitationBeforeItInterrupts(t *testing.T) {
	sink := &agenttest.ControlSink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.SetContextForTest(context.Background())
	a.SetStdinForTest(agenttest.NopStdin(refusingWriter{}))
	a.Mu.Lock()
	a.threadID, a.mainTurn.id = "thread", "turn"
	a.Mu.Unlock()

	a.HandleOutput([]byte(`{"jsonrpc":"2.0","id":7,"method":"` + contracts.MCPElicitationMethodCodex + `","params":{}}`))
	request := sink.LastPublishedControl()
	require.NotEmpty(t, request.RequestID)

	require.Error(t, a.Interrupt(agentapi.StopContext{}))

	assert.Contains(t, sink.CanceledControls(), request.RequestID,
		"an elicitation is released even when the interrupt then fails")
	assert.False(t, a.OutstandingControlForTest(request.RequestID))
}

// refusingWriter is a stdin that refuses every write, which is what a closed pipe
// gives a request the runtime can no longer receive.
type refusingWriter struct{}

func (refusingWriter) Write([]byte) (int, error) { return 0, errors.New("stdin is closed") }

// A running command's own output reaches the card while it runs. Codex sends
// DELTAS, so the tail carries everything the call printed so far -- only this
// agent knows where the earlier deltas ended.
func TestHandleCodexOutput_OutputDeltaReportsTheAccumulatedTail(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	start := `{"method":"item/started","params":{"item":{"id":"cmd-1","type":"commandExecution","command":"ls","status":"inProgress"},"threadId":"main-thread","turnId":"turn1"}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(start)))
	for _, delta := range []string{"first\n", "second\n"} {
		line := fmt.Sprintf(`{"method":"item/commandExecution/outputDelta","params":{"itemId":"cmd-1","delta":%q,"threadId":"main-thread","turnId":"turn1"}}`, delta)
		handleCodexOutput(a, providerkit.ParseLine([]byte(line)))
	}

	var tails []agentapi.ProgressUpdate
	for _, update := range sink.ProgressUpdates() {
		if update.Operation == agentapi.ProgressOutputTail {
			tails = append(tails, update)
		}
	}
	require.Len(t, tails, 2)
	assert.Equal(t, agentapi.OutputTailProgress("cmd-1", "first\n", false), tails[0])
	assert.Equal(t, agentapi.OutputTailProgress("cmd-1", "first\nsecond\n", false), tails[1])
}

// Codex moves a thread's own settings for reasons LeapMux never asked for: a
// `/model` typed into the composer, a preset's collaboration mode, an effort the
// model clamps. The picker used to go on showing what LeapMux last requested.
func TestHandleCodexOutput_ThreadSettingsUpdatedRefreshesTheSettings(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.model, agent.effort, agent.collaborationMode = "gpt-5", "medium", contracts.CodexOptionDefaultCollaborationMode

	line := `{"method":"thread/settings/updated","params":{"threadId":"main-thread","threadSettings":{"model":"gpt-5.4","effort":"high","collaborationMode":{"mode":"plan","settings":{"model":"gpt-5.4","reasoning_effort":"high","developer_instructions":null}}}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(line)))

	require.Equal(t, 1, sink.SettingsRefreshCount())
	refresh := sink.LastSettingsRefresh()
	assert.Equal(t, "gpt-5.4", refresh.Model)
	assert.Equal(t, "high", refresh.Effort)
	assert.Equal(t, "plan", refresh.Options[contracts.CodexOptionCollaborationMode])
	// The frame is a settings fact, never a transcript row.
	assert.Equal(t, 0, sink.MessageCount())
}

// While nobody chose an effort, an echoed level is the level that runs: the configured
// level, or Codex's clamp of it for the model. It is observed and never becomes the
// selection, so the refresh carries no effort. An echo of a chosen level confirms it,
// and an echo that differs from a chosen level is Codex's clamp of the choice, which
// the selection follows.
func TestHandleCodexOutput_ThreadSettingsUpdatedObservesTheLevelOfAnUnsetEffort(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name          string
		selection     string
		wantSelection string
		wantObserved  string
	}{
		{name: "an unset effort observes the echo", wantObserved: "high"},
		{name: "a chosen level that the echo confirms", selection: "high", wantSelection: "high"},
		{name: "a chosen level that Codex clamped", selection: "max", wantSelection: "high"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			a.model, a.effort = "gpt-5.4", test.selection
			a.availableModels = codexDefaultModels

			handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"thread/settings/updated","params":{"threadId":"main-thread","threadSettings":{"model":"gpt-5.4","effort":"high"}}}`)))

			assert.Equal(t, test.wantSelection, a.effort)
			assert.Equal(t, test.wantSelection, sink.LastSettingsRefresh().Effort)
			assert.Equal(t, test.wantObserved, optionids.GroupByID(a.OptionGroups(), agentapi.OptionIDEffort).GetObservedValue())
		})
	}
}

// An axis the frame omits keeps the value the reader chose. Writing "" for it
// would clear a setting the app server said nothing about.
func TestHandleCodexOutput_ThreadSettingsUpdatedKeepsAnAxisItOmits(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	agent.model, agent.effort, agent.collaborationMode = "gpt-5", "medium", "plan"

	line := `{"method":"thread/settings/updated","params":{"threadId":"main-thread","threadSettings":{"model":"gpt-5.4"}}}`
	handleCodexOutput(agent, providerkit.ParseLine([]byte(line)))

	refresh := sink.LastSettingsRefresh()
	assert.Equal(t, "gpt-5.4", refresh.Model)
	assert.Equal(t, "medium", refresh.Effort)
	assert.Equal(t, "plan", refresh.Options[contracts.CodexOptionCollaborationMode])
}

// The live tail keeps advancing after the retention cap stops recording the output.
//
// The cap restricts what the FINISHED row keeps. The tail is what a reader watches
// while the call runs, and the byte counter beside it keeps climbing on every delta,
// so a tail that froze at the cap showed text from megabytes ago under a number that
// still moved.
func TestAppendCodexToolEventAdvancesTheTailPastTheRetentionCap(t *testing.T) {
	t.Parallel()

	a := newCodexAgentWithSink(agentapi.NewProviderServices(&agenttest.Sink{}))
	a.Mu.Lock()
	a.incompleteTools = map[string]*codexIncompleteTool{"cmd-1": {}}
	a.appendCodexToolEventLocked("cmd-1", strings.Repeat("x", codexIncompleteOutputLimit), false)
	a.Mu.Unlock()
	capped, _ := a.codexToolOutputSoFar("cmd-1")

	a.Mu.Lock()
	a.appendCodexToolEventLocked("cmd-1", "the newest line\n", false)
	a.Mu.Unlock()

	tail, truncated := a.codexToolOutputSoFar("cmd-1")
	assert.NotEqual(t, capped, tail, "the tail moved with the output the cap refused")
	assert.True(t, strings.HasSuffix(tail, "the newest line\n"),
		"the tail carries the last bytes the call printed, whatever the cap decided")
	assert.LessOrEqual(t, len(tail), codexLiveTailLimit)
	assert.True(t, truncated, "output was lost, and the card states it")
}

// The retention cap cuts at a BYTE index into a UTF-8 stream, so it steps back to
// the start of the rune that contains the cut. A partial rune renders as a replacement
// character in the row that Codex's own output writes.
func TestAppendCodexToolEventCutsTheCapAtARuneBoundary(t *testing.T) {
	t.Parallel()

	a := newCodexAgentWithSink(agentapi.NewProviderServices(&agenttest.Sink{}))
	a.Mu.Lock()
	// Four bytes of budget remain, and each Hangul syllable is three bytes, so the
	// cap falls inside the second one.
	a.incompleteTools = map[string]*codexIncompleteTool{
		"cmd-1": {outputBytes: codexIncompleteOutputLimit - 4},
	}
	a.appendCodexToolEventLocked("cmd-1", "가나", false)
	events := a.incompleteTools["cmd-1"].outputEvents
	truncated := a.incompleteTools["cmd-1"].outputTruncated
	a.Mu.Unlock()

	require.Len(t, events, 1)
	assert.Equal(t, "가", events[0].text)
	assert.True(t, utf8.ValidString(events[0].text), "the stored text holds no partial rune")
	assert.True(t, truncated)

	tail, _ := a.codexToolOutputSoFar("cmd-1")
	assert.Equal(t, "가나", tail, "the tail precedes the cap, so it keeps both runes")
	assert.True(t, utf8.ValidString(tail))
}

// A budget too small for even one rune records NO event, rather than an empty one.
func TestAppendCodexToolEventRecordsNothingWhenNoRuneFits(t *testing.T) {
	t.Parallel()

	a := newCodexAgentWithSink(agentapi.NewProviderServices(&agenttest.Sink{}))
	a.Mu.Lock()
	a.incompleteTools = map[string]*codexIncompleteTool{
		"cmd-1": {outputBytes: codexIncompleteOutputLimit - 2},
	}
	a.appendCodexToolEventLocked("cmd-1", "가", false)
	tool := a.incompleteTools["cmd-1"]
	events, bytes, truncated := tool.outputEvents, tool.outputBytes, tool.outputTruncated
	a.Mu.Unlock()

	assert.Empty(t, events)
	assert.Equal(t, codexIncompleteOutputLimit-2, bytes, "nothing was stored, so nothing was counted")
	assert.True(t, truncated)
}

func TestCodexThreadSettingsReadsCapturedCollaborationObject(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.model, a.effort, a.collaborationMode = "old", "low", "default"
	a.permissionMode, a.permissionProfile = ModeApproveForMe, ProfileWorkspace
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"thread/settings/updated","params":{"threadId":"main-thread","threadSettings":{"disabledPluginIds":[],"cwd":"/Users/trustin/Workspaces/leapmux/.tmp/codex159-raw-exec-probe/workspace","approvalPolicy":"never","approvalsReviewer":"user","sandboxPolicy":{"type":"dangerFullAccess"},"activePermissionProfile":{"id":":danger-full-access","extends":null},"model":"gpt-5.6-luna","modelProvider":"private-probe","serviceTier":null,"effort":"medium","summary":null,"collaborationMode":{"mode":"plan","settings":{"model":"gpt-5.6-luna","reasoning_effort":"medium","developer_instructions":null}},"multiAgentMode":"explicitRequestOnly","personality":null}},"emittedAtMs":1790872800652}`)))
	require.Equal(t, 1, sink.SettingsRefreshCount())
	refresh := sink.LastSettingsRefresh()
	assert.Equal(t, "gpt-5.6-luna", refresh.Model)
	assert.Equal(t, "medium", refresh.Effort)
	assert.Equal(t, "plan", refresh.Options[contracts.CodexOptionCollaborationMode])
	assert.Empty(t, sink.Messages())
	// The echo of a turn/start that carried an older snapshot can race a settings
	// change, so the frame never moves the permission axes. LeapMux sends them on
	// every request.
	assert.Equal(t, ModeApproveForMe, a.permissionMode)
	assert.Equal(t, ProfileWorkspace, a.permissionProfile)
}

func TestCodexThreadSettingsIgnoresForeignThread(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.model = "main-model"
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"thread/settings/updated","params":{"threadId":"foreign-thread","threadSettings":{"model":"foreign-model"}}}`)))
	assert.Equal(t, "main-model", a.model)
	assert.Zero(t, sink.SettingsRefreshCount())
}

func TestCodexThreadSettingsKeepsAxesWhenNativeObjectIsPartial(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.model, a.effort, a.collaborationMode = "model", "high", "plan"
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"thread/settings/updated","params":{"threadId":"main-thread","threadSettings":{"collaborationMode":{"mode":"default","settings":{"model":"ignored-inner-model"}}}}}`)))
	require.Equal(t, 1, sink.SettingsRefreshCount())
	assert.Equal(t, "model", a.model)
	assert.Equal(t, "high", a.effort)
	assert.Equal(t, "default", a.collaborationMode)
}

func TestCodexThreadSettingsRejectsMalformedNativeMode(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{`"obsolete-string"`, `{"mode":4}`, `[]`} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			a.model, a.effort, a.collaborationMode = "model", "high", "plan"
			raw := []byte(`{"method":"thread/settings/updated","params":{"threadId":"main-thread","threadSettings":{"model":"new-model","collaborationMode":` + mode + `}}}`)
			handleCodexOutput(a, providerkit.ParseLine(raw))
			assert.Equal(t, "model", a.model)
			assert.Equal(t, "plan", a.collaborationMode)
			assert.Zero(t, sink.SettingsRefreshCount())
		})
	}
}

// The Worker stores a native file item as Codex sent it. The item's own status
// is its completion, so neither row states a Worker completion, and the stored
// completion reads UNSPECIFIED. The E2E proof of an applied file change
// (frontend/tests/e2e/codex/appliedFileChange.ts) reads exactly this shape.
func TestHandleCodexOutput_FileChangeRowsStoreNoWorkerCompletion(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	started := `{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"fileChange","id":"patch-1","status":"inProgress","changes":[]}}}`
	completed := `{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"fileChange","id":"patch-1","status":"completed","changes":[{"path":"/work/a.txt","kind":{"type":"add"},"diff":"a\n"}]}}}`
	handleCodexOutput(a, providerkit.ParseLine([]byte(started)))
	handleCodexOutput(a, providerkit.ParseLine([]byte(completed)))

	var rows []agenttest.Message
	for _, message := range sink.Messages() {
		if message.SpanID == "patch-1" {
			rows = append(rows, message)
		}
	}
	require.Len(t, rows, 2, "one started row and one completed row")
	assert.False(t, rows[0].Closing)
	assert.True(t, rows[1].Closing)
	for _, row := range rows {
		assert.Equal(t, contracts.CodexItemTypeFileChange, row.SpanType)
		assert.Empty(t, row.Completion, "the native item states its own completion")
		_, stored := agentapi.MessageMetadata(agentapi.MessageContent{Original: row.Content, Completion: row.Completion})
		assert.Equal(t, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_UNSPECIFIED, stored)
	}
}

const (
	codexReviewStartedLine   = `{"method":"item/autoApprovalReview/started","params":{"threadId":"main-thread","turnId":"turn-1","reviewId":"review-1","targetItemId":"item-1","startedAtMs":1000,"review":{"status":"inProgress","riskLevel":null,"userAuthorization":null,"rationale":null},"action":{"type":"command","source":"shell","command":"make clean","cwd":"/work"}}}`
	codexReviewCompletedLine = `{"method":"item/autoApprovalReview/completed","params":{"threadId":"main-thread","turnId":"turn-1","reviewId":"review-1","targetItemId":"item-1","startedAtMs":1000,"completedAtMs":2000,"decisionSource":"agent","review":{"status":"denied","riskLevel":"high","userAuthorization":"low","rationale":"Untrusted host."},"action":{"type":"command","source":"shell","command":"make clean","cwd":"/work"}}}`
	codexPerReviewWarning    = `{"method":"guardianWarning","params":{"threadId":"main-thread","message":"Automatic approval review denied (risk: high, authorization: low): Untrusted host."}}`
	codexDenialLimitWarning  = `{"method":"guardianWarning","params":{"threadId":"main-thread","message":"Automatic approval review rejected too many approval requests for this turn (3 consecutive, 3 in the last 50 reviews); interrupting the turn."}}`
	codexStrictReviewNotice  = `{"method":"autoApprovalReview/strictReviewRequired","params":{"threadId":"main-thread","turnId":"turn-1","startedAtMs":1000}}`
)

// TestHandleCodexOutput_AutoReviewFramesKeptInTheTranscript pins which auto-review
// frames the transcript keeps: the completed review, the denial-limit warning and the
// strict-review notice. The started frame and the warning that repeats each finished
// review add nothing that the completed review does not state.
func TestHandleCodexOutput_AutoReviewFramesKeptInTheTranscript(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		line string
		kept bool
	}{
		{name: "the started review", line: codexReviewStartedLine, kept: false},
		{name: "the completed review", line: codexReviewCompletedLine, kept: true},
		{name: "the warning that repeats one review", line: codexPerReviewWarning, kept: false},
		{name: "the denial-limit warning", line: codexDenialLimitWarning, kept: true},
		{name: "the strict-review notice", line: codexStrictReviewNotice, kept: true},
		{name: "a warning with no message", line: `{"method":"guardianWarning","params":{"threadId":"main-thread"}}`, kept: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

			handleCodexOutput(agent, providerkit.ParseLine([]byte(tc.line)))

			require.Zero(t, sink.MessageCount())
			if !tc.kept {
				assert.Zero(t, sink.NotificationCount())
				return
			}
			require.Equal(t, 1, sink.NotificationCount())
			assert.JSONEq(t, tc.line, string(sink.LastNotification().Content))
		})
	}
}

func TestHandleCodexOutput_SubagentAutoReviewRoutesToTheChildTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	agent := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	review := strings.ReplaceAll(codexReviewCompletedLine, `"threadId":"main-thread"`, `"threadId":"child-1"`)

	// The route is not ready yet, so the review waits for it.
	handleCodexOutput(agent, providerkit.ParseLine([]byte(review)))
	assert.Zero(t, sink.NotificationCount())

	handleCodexOutput(agent, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/reviewer"}}}`)))

	assert.Zero(t, sink.NotificationCount(), "the parent transcript must not receive the child's review")
	child := sink.Child("child-of-spawn-1")
	require.Equal(t, 1, child.NotificationCount())
	assert.JSONEq(t, review, string(child.LastNotification().Content))
}

// TestCodexCompletedAuthenticationFailuresMarkRecovery feeds the completed-turn
// failure shapes through the real handler and asserts the process is marked,
// and that ordinary failures and transient retry notices leave it unmarked.
func TestCodexCompletedAuthenticationFailuresMarkRecovery(t *testing.T) {
	t.Parallel()
	failure := func(info, message string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-9","status":"failed","error":{"message":%q,"codexErrorInfo":%s}}}}`,
			message, info)
	}
	markCases := []struct {
		name  string
		frame string
	}{
		{"native unauthorized", failure(`"unauthorized"`,
			"Your access token could not be refreshed because you have since logged out or signed in to another account. Please sign in again.")},
		{"refresh expired", failure(`null`,
			"Your access token could not be refreshed because your refresh token has expired. Please log out and sign in again.")},
		{"structured 401", failure(`{"httpConnectionFailed":{"httpStatusCode":401}}`, "unexpected status 401 Unauthorized")},
		{"structured 403 refresh revoked", failure(`{"httpConnectionFailed":{"httpStatusCode":403}}`,
			`unexpected status 403 Forbidden: {"error": {"code": "refresh_token_invalidated"}}, url: https://api.openai.com/v1/responses`)},
	}
	for _, test := range markCases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})
			a.threadID = "main-thread"
			feedCodexLines(a, test.frame)
			assert.True(t, recoveryRequired(a), "a completed authentication failure marks the process")
		})
	}

	skipCases := []struct {
		name   string
		frames []string
		// wantTurnEnded: the handler runs its ordinary turn-end handling.
		wantTurnEnded bool
		// wantNotified: the frame persists as a notification.
		wantNotified bool
	}{
		{"ordinary 403", []string{failure(`{"httpConnectionFailed":{"httpStatusCode":403}}`, "The request is not allowed")}, true, false},
		{"rate limit 429", []string{failure(`{"httpConnectionFailed":{"httpStatusCode":429}}`, "rate limited")}, true, false},
		{"server error", []string{failure(`"serverOverloaded"`, "server overloaded")}, true, false},
		{"completed turn", []string{`{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-9","status":"completed","error":null}}}`}, true, false},
		{
			"transient retry notification",
			[]string{
				`{"jsonrpc":"2.0","method":"error","params":{"threadId":"main-thread","turnId":"turn-9","willRetry":true,"error":{"message":"Your access token could not be refreshed because your refresh token has expired. Please log out and sign in again.","codexErrorInfo":"unauthorized"}}}`,
			},
			false, true,
		},
	}
	for _, test := range skipCases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})
			a.threadID = "main-thread"
			a.retiredCodexThreads = map[string]struct{}{"old-thread": {}}
			for _, frame := range test.frames {
				feedCodexLines(a, frame)
			}
			assert.False(t, recoveryRequired(a), "this failure must keep its existing handling")
			assert.Equal(t, test.wantTurnEnded, slices.Contains(sink.TurnActives(), false),
				"the handler's ordinary turn-end handling is unchanged")
			if test.wantNotified {
				assert.NotEmpty(t, sink.PersistedNotifications(), "the notification still reaches the transcript")
			} else if !test.wantTurnEnded {
				assert.Empty(t, sink.PersistedNotifications(), "a retired thread's frames reach no transcript")
			}
		})
	}
}

// TestCodexChildAuthenticationFailureMarksSharedProcess covers a child thread's
// failure marking the shared process while the main turn keeps running.
func TestCodexChildAuthenticationFailureMarksSharedProcess(t *testing.T) {
	t.Parallel()
	a, sink, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "main-thread"
	feedCodexLines(a,
		`{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"main-turn"}}}`,
		`{"method":"item/started","params":{"threadId":"main-thread","turnId":"main-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-thread","agentPath":"/root/child"}}}`,
		`{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"child-thread","turn":{"id":"child-turn","status":"failed","error":{"message":"signed in to another account","codexErrorInfo":"unauthorized"}}}}`,
	)
	assert.True(t, recoveryRequired(a), "a child authentication failure belongs to the shared process")
	// The main turn keeps its own lifecycle: it stays active.
	a.Mu.Lock()
	mainActive := a.mainTurn.id == "main-turn"
	a.Mu.Unlock()
	assert.True(t, mainActive, "a child failure must not end the still-running main turn")
	assert.NotNil(t, sink.Child("child-of-spawn-1"), "the child transcript still exists")
}

// TestCodexDuplicateCompletedFailuresMarkOnce feeds the same failed
// turn/completed twice; the flag is a boolean, so a duplicate changes nothing.
func TestCodexDuplicateCompletedFailuresMarkOnce(t *testing.T) {
	t.Parallel()
	a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "main-thread"
	frame := `{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-9","status":"failed","error":{"message":"signed in to another account","codexErrorInfo":"unauthorized"}}}}`
	feedCodexLines(a, frame, frame)
	assert.True(t, recoveryRequired(a))
}

func TestCodexBackgroundCommandOutlivesNormalAndFailedTurn(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"completed", "failed"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

			feedCodexLines(a,
				`{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-1"}}}`,
				`{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"commandExecution","id":"cmd-1","command":"sleep 10","status":"inProgress"}}}`,
				`{"method":"item/commandExecution/outputDelta","params":{"threadId":"main-thread","turnId":"turn-1","itemId":"cmd-1","delta":"working...\n"}}`,
				fmt.Sprintf(`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":%q}}}`, status),
			)

			// Span and live output progress remain open across the normal/failed turn divider.
			assert.NotContains(t, sink.ClosedSpans(), "cmd-1")
			assert.NotContains(t, sink.TurnLifecycle(), "reset_spans")
			a.Mu.Lock()
			_, stillOpen := a.incompleteTools["cmd-1"]
			a.Mu.Unlock()
			assert.True(t, stillOpen)

			// Native completion later closes the span cleanly once.
			feedCodexLines(a,
				`{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"commandExecution","id":"cmd-1","command":"sleep 10","status":"completed","aggregatedOutput":"working...\ndone\n","exitCode":0}}}`,
			)
			assert.Contains(t, sink.ClosedSpans(), "cmd-1")
			rows := codexSpanRows(sink.Messages(), "cmd-1")
			require.Len(t, rows, 2)
			assert.True(t, rows[1].Closing)
			assert.Empty(t, rows[1].Completion)
		})
	}
}

func TestCodexOverlappingTurnStartKeepsPriorOpenCommandAndRawExec(t *testing.T) {
	t.Parallel()

	t.Run("root sequential turn start", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

		feedCodexLines(a,
			`{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-1"}}}`,
			`{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"commandExecution","id":"cmd-1","command":"sleep 10","status":"inProgress"}}}`,
		)
		feedYieldedCodexCell(t, a, "main-thread", "turn-1", "cell-1")
		feedCodexLines(a,
			`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"completed"}}}`,
			`{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-2"}}}`,
		)

		assert.NotContains(t, sink.ClosedSpans(), "cmd-1")
		a.Mu.Lock()
		_, cmdOpen := a.incompleteTools["cmd-1"]
		a.Mu.Unlock()
		assert.True(t, cmdOpen)
		assert.NotEmpty(t, a.rawExecutionCalls)
	})

	t.Run("root overlapping turn start without prior turn completed", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

		feedCodexLines(a,
			`{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-1"}}}`,
			`{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"commandExecution","id":"cmd-overlap","command":"sleep 10","status":"inProgress"}}}`,
		)
		feedYieldedCodexCell(t, a, "main-thread", "turn-1", "cell-overlap")
		// Start turn-2 while turn-1 is still active (previousTurnID == "turn-1").
		feedCodexLines(a,
			`{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-2"}}}`,
		)

		assert.NotContains(t, sink.ClosedSpans(), "cmd-overlap")
		assert.Empty(t, codexSpanRows(sink.Messages(), "cell-overlap"))
		a.Mu.Lock()
		_, cmdOpen := a.incompleteTools["cmd-overlap"]
		a.Mu.Unlock()
		assert.True(t, cmdOpen)
		assert.NotEmpty(t, a.rawExecutionCalls)
	})

	t.Run("child turn 2 start keeps open command and yielded raw execution", func(t *testing.T) {
		t.Parallel()
		for _, withCompleted := range []bool{false, true} {
			name := "overlapping"
			if withCompleted {
				name = "after completed"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				sink := &agenttest.Sink{}
				a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

				feedCodexLines(a,
					`{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"main-turn"}}}`,
					`{"method":"item/started","params":{"threadId":"main-thread","turnId":"main-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/child"}}}`,
					`{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"child-turn-1"}}}`,
					`{"method":"item/started","params":{"threadId":"child-1","turnId":"child-turn-1","item":{"type":"commandExecution","id":"child-cmd-1","command":"sleep 10","status":"inProgress"}}}`,
				)
				feedYieldedCodexCell(t, a, "child-1", "child-turn-1", "child-cell-1")
				if withCompleted {
					feedCodexLines(a,
						`{"method":"turn/completed","params":{"threadId":"child-1","turn":{"id":"child-turn-1","status":"completed"}}}`,
					)
				}
				feedCodexLines(a,
					`{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"child-turn-2"}}}`,
				)

				child := sink.Child("child-of-spawn-1")
				require.NotNil(t, child)
				assert.NotContains(t, child.ClosedSpans(), "child-cmd-1")
				assert.Empty(t, codexSpanRows(child.Messages(), "child-cell-1"))
				a.Mu.Lock()
				_, cmdOpen := a.incompleteTools["child-cmd-1"]
				a.Mu.Unlock()
				assert.True(t, cmdOpen)
				assert.NotEmpty(t, a.rawExecutionCalls)

				// Child Turn 2 wait attaches to the preserved yielded cell and finishes it cleanly.
				for _, frame := range [][]byte{
					codexWaitCallFrame(t, "wait-child-turn-2", "205", "child-1", "child-turn-2"),
					codexCellOutputFrame(t, "function_call_output", "wait-child-turn-2", codexTestCellCompleted, "child-1", "child-turn-2", "child turn 2 final"),
				} {
					handleCodexOutput(a, providerkit.ParseLine(frame))
				}
				rows := codexSpanRows(child.Messages(), "child-cell-1")
				require.Len(t, rows, 2)
				assert.Contains(t, string(rows[1].SupplementalContent), "child turn 2 final")
				assert.True(t, rows[1].Closing)
			})
		}
	})
}

func TestCodexChildTurnCompletedPreservesOpenToolOnNormalAndClosesOnInterrupted(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	feedCodexLines(a,
		`{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"main-turn"}}}`,
		`{"method":"item/started","params":{"threadId":"main-thread","turnId":"main-turn","item":{"type":"subAgentActivity","id":"spawn-1","kind":"started","agentThreadId":"child-1","agentPath":"/root/child"}}}`,
		`{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"child-turn-1"}}}`,
		`{"method":"item/started","params":{"threadId":"child-1","turnId":"child-turn-1","item":{"type":"commandExecution","id":"child-cmd","command":"sleep 10","status":"inProgress"}}}`,
		`{"method":"turn/completed","params":{"threadId":"child-1","turn":{"id":"child-turn-1","status":"completed"}}}`,
	)
	child := sink.Child("child-of-spawn-1")
	require.NotNil(t, child)
	assert.NotContains(t, child.ClosedSpans(), "child-cmd")

	// Interrupting a subsequent child turn closes the still-open child tool and resets child spans.
	feedCodexLines(a,
		`{"method":"turn/started","params":{"threadId":"child-1","turn":{"id":"child-turn-2"}}}`,
		`{"method":"turn/completed","params":{"threadId":"child-1","turn":{"id":"child-turn-2","status":"interrupted"}}}`,
	)
	assert.Contains(t, child.ClosedSpans(), "child-cmd")
	assert.Contains(t, child.TurnLifecycle(), "reset_spans")
	rows := codexSpanRows(child.Messages(), "child-cmd")
	require.Len(t, rows, 2)
	assert.True(t, rows[1].Closing)
	assert.Equal(t, agentapi.MessageCompletionInterrupted, rows[1].Completion)
}

func TestCodexLateOutputDeltaAndItemCompletedAfterInterruptAreDropped(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))

	feedCodexLines(a,
		`{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-1"}}}`,
		`{"method":"item/started","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"commandExecution","id":"cmd-1","command":"sleep 10","status":"inProgress"}}}`,
		`{"method":"item/commandExecution/outputDelta","params":{"threadId":"main-thread","turnId":"turn-1","itemId":"cmd-1","delta":"before interrupt\n"}}`,
		`{"method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"interrupted"}}}`,
	)
	rowsAfterInterrupt := len(codexSpanRows(sink.Messages(), "cmd-1"))
	require.Equal(t, 2, rowsAfterInterrupt)
	assert.Equal(t, agentapi.ProgressSnapshot{}, sink.ProgressSnapshot())

	// Late outputDelta and item/completed must be dropped without reviving progress or duplicating rows.
	feedCodexLines(a,
		`{"method":"item/commandExecution/outputDelta","params":{"threadId":"main-thread","turnId":"turn-1","itemId":"cmd-1","delta":"late output\n"}}`,
		`{"method":"item/completed","params":{"threadId":"main-thread","turnId":"turn-1","item":{"type":"commandExecution","id":"cmd-1","command":"sleep 10","status":"completed","aggregatedOutput":"late\n","exitCode":0}}}`,
	)
	assert.Equal(t, agentapi.ProgressSnapshot{}, sink.ProgressSnapshot())
	assert.Len(t, codexSpanRows(sink.Messages(), "cmd-1"), rowsAfterInterrupt)
	assert.Zero(t, a.TurnToolUses)
}

func TestCodexUsageRecoveryRequiresAReading(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, tiers string
		cancel      bool
	}{
		{"missing", `"primary":{"windowDurationMins":300}`, false},
		{"null", `"primary":{"usedPercent":null,"windowDurationMins":300}`, false},
		{"incomplete sibling", `"primary":{"usedPercent":0},"secondary":{"windowDurationMins":10080}`, false},
		{"negative", `"primary":{"usedPercent":-1}`, false},
		{"exhausted sibling without reset", `"primary":{"usedPercent":0},"secondary":{"usedPercent":100}`, false},
		{"explicit zero", `"primary":{"usedPercent":0,"windowDurationMins":300}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
			input := `{"method":"account/rateLimits/updated","params":{"rateLimits":{` + tc.tiers + `}}}`
			handleCodexOutput(a, providerkit.ParseLine([]byte(input)))
			require.Zero(t, sink.AutoScheduleCount())
			if tc.cancel {
				require.Equal(t, 1, sink.AutoCancelCount())
				assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, sink.LastAutoCancel())
			} else {
				assert.Zero(t, sink.AutoCancelCount())
			}
		})
	}
}

func TestCodexTimedBlockWithoutUsageKeepsOnlyValidReset(t *testing.T) {
	t.Parallel()
	for _, reset := range []int64{-1, 0, 1893456000} {
		sink := &agenttest.Sink{}
		a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
		input := fmt.Sprintf(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"rateLimitReachedType":"rate_limit_reached","primary":{"resetsAt":%d,"windowDurationMins":300}}}}`, reset)
		handleCodexOutput(a, providerkit.ParseLine([]byte(input)))
		require.Zero(t, sink.AutoCancelCount())
		if reset > 0 {
			require.Equal(t, 1, sink.AutoScheduleCount())
			assert.Equal(t, reset, sink.LastAutoSchedule().ResetAt.Unix())
			limits := sink.LastSessionInfo()["rate_limits"].(map[string]any)["values"].(map[string]any)
			assert.Equal(t, map[string]any{"rate_limit_type": "five_hour", "status": "exceeded", "resets_at": reset}, limits["five_hour"])
		} else {
			assert.Zero(t, sink.AutoScheduleCount())
		}
	}
}

func TestCodexPendingChildProgressCountsEachFragmentOnce(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newCodexAgentWithSink(agentapi.NewProviderServices(sink))
	a.bufferCodexModelText("msg", "child-thread", "", "Reading ", agentapi.AssembledMessageKindText, providerkit.JoinVerbatim, true)
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"call-spawn","kind":"started","agentThreadId":"child-thread","agentPath":"/root/reuse_child"}}}`)))
	route, ok := a.lookupCodexChildRoute("child-thread")
	require.True(t, ok)
	a.bufferCodexModelText("msg", "child-thread", "", "files", agentapi.AssembledMessageKindText, providerkit.JoinVerbatim, true)
	var characters int64
	for _, update := range sink.Child(route.agentID).ProgressUpdates() {
		if update.Operation == agentapi.ProgressModelText {
			characters += update.Value
		}
	}
	assert.Equal(t, int64(len("Reading files")), characters)
}
