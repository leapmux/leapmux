package service

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// automaticFixture is a Worker with the shared memory, and agents whose programs ask before they run
// a command. deliver decides the result of each answer.
type automaticFixture struct {
	*memoryFixture
	mu        sync.Mutex
	deliver   func() error
	answers   []agent.RawInput
	announced []string // the requests of the journal
	canceled  []string
	attention int
}

func newAutomaticFixture(t *testing.T) *automaticFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("LeapMux answers no prompt on Windows")
	}
	f := &automaticFixture{memoryFixture: newMemoryFixture(t)}
	f.enable()
	f.svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
		f.mu.Lock()
		f.answers = append(f.answers, answer)
		deliver := f.deliver
		f.mu.Unlock()
		if deliver == nil {
			return nil
		}
		return deliver()
	}
	afterEachControlRequest(f.svc, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.attention++
	})
	record := f.svc.Watchers.recordAgentFact
	f.svc.Watchers.recordAgentFact = func(id string, fact semanticevents.AgentFactInput) {
		f.mu.Lock()
		if fact.ControlRequest != nil {
			f.announced = append(f.announced, fact.ControlRequest.GetRequestId())
		}
		if fact.ControlCancel != nil {
			f.canceled = append(f.canceled, fact.ControlCancel.RequestID)
		}
		f.mu.Unlock()
		if record != nil {
			record(id, fact)
		}
	}
	return f
}

func (f *automaticFixture) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// open starts an agent of a provider in a turn.
func (f *automaticFixture) open(agentID string, provider leapmuxv1.AgentProvider) agent.ProviderServices {
	f.t.Helper()
	require.NoError(f.t, f.svc.Queries.CreateAgent(f.t.Context(), db.CreateAgentParams{ID: agentID, WorkingDir: f.repo, WorkspaceID: "ws1", AgentProvider: provider}))
	f.svc.Agents.PutAgentForTest(agentID, agenttest.NewRunningAgent(agentID))
	sink := newTestRootOutputSink(f.t, f.svc.Output, agentID, provider)
	sink.UpdateSessionID("session-" + agentID)
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	return sink
}

// codexCommand is the prompt of Codex for a command.
func codexCommand(id int, command string) agent.ControlRequest {
	quoted, _ := json.Marshal("/bin/zsh -lc '" + command + "'")
	return agent.ControlRequest{
		RequestID: fmt.Sprintf("jsonrpc:%d", id), InstanceID: fmt.Sprintf("instance-%d", id),
		Payload: fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%d,"method":"item/commandExecution/requestApproval","params":{"command":%s}}`, id, quoted),
	}
}

// settle waits for each answer in the background.
func (f *automaticFixture) settle() {
	require.True(f.t, f.svc.Cleanup.Wait(inputQueueWait, "automatic answers"))
	f.svc.Output.WaitActivityRefreshes()
}

func (f *automaticFixture) visible(agentID string) []*leapmuxv1.AgentControlRequest {
	f.t.Helper()
	row, err := f.svc.Queries.GetAgentByID(f.t.Context(), agentID)
	require.NoError(f.t, err)
	listed, err := f.svc.listControlRequests(row)
	require.NoError(f.t, err)
	stored, err := f.svc.Output.controls.listByAgentIDs(f.t.Context(), f.svc.Queries, []string{agentID})
	require.NoError(f.t, err)
	assert.Len(f.t, stored[agentID], len(listed.GetRequests()))
	return listed.GetRequests()
}

// assertNothingShown checks that no list, no activity, no Needs Attention, and no journal shows a
// request of an agent.
func (f *automaticFixture) assertNothingShown(agentID string) {
	f.t.Helper()
	assert.Empty(f.t, f.visible(agentID))
	st := f.svc.Output.activityFor(agentID, agentID)
	st.mu.Lock()
	assert.Empty(f.t, st.pendingControl)
	st.mu.Unlock()
	f.svc.Output.controls.mu.RLock()
	assert.False(f.t, f.svc.Output.controls.hasBlockingForRestartLocked([]string{agentID}, nil), "a restart does not wait for it")
	f.svc.Output.controls.mu.RUnlock()
	snapshot := f.svc.Output.AgentActivitySnapshot(agentID, agentID)
	assert.NotEqual(f.t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER, snapshot.State)
	assert.Zero(f.t, snapshot.PendingControlRequests)
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Empty(f.t, f.announced)
	assert.Empty(f.t, f.canceled)
	assert.Zero(f.t, f.attention)
}

func (f *automaticFixture) countAnswers() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.answers)
}

// answerRows returns the metadata of each answer in the chat of an agent.
func (f *automaticFixture) answerRows(agentID string) []map[string]json.RawMessage {
	f.t.Helper()
	rows, err := f.svc.Queries.ListMessagesByAgentID(f.t.Context(), db.ListMessagesByAgentIDParams{AgentID: agentID, Limit: 50})
	require.NoError(f.t, err)
	var answers []map[string]json.RawMessage
	for _, row := range rows {
		content, err := decodeStoredRow(row, "test")
		require.NoError(f.t, err)
		var metadata map[string]json.RawMessage
		if json.Unmarshal(content.Metadata, &metadata) == nil && metadata[contracts.MessageMetadataFieldControlRequestID] != nil {
			answers = append(answers, metadata)
		}
	}
	return answers
}

func TestAutomaticAnswer_EveryProvider(t *testing.T) {
	t.Parallel()
	f := newAutomaticFixture(t)
	for i, c := range agenttest.ShellCommandCases() {
		name := fmt.Sprintf("%s: %s", c.Provider, c.Name)
		agentID := fmt.Sprintf("asks-%d", i)
		sink := f.open(agentID, c.Provider)
		request := agent.ControlRequest{Payload: []byte(c.Request), InstanceID: "instance-1", SpanID: agenttest.ShellCallID}
		plugin := f.svc.Agents.Registry().Plugin(c.Provider)
		var ok bool
		request.RequestID, ok = plugin.ControlRequestKey(request.Payload, "session-"+agentID)
		require.True(t, ok, name)
		if len(c.Row.Original) > 0 {
			require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, c.Row, agent.SpanInfo{SpanID: agenttest.ShellCallID, SpanType: "shell", Opening: true}), name)
			row, err := sink.ReadToolRequest(agenttest.ShellCallID)
			require.NoError(t, err, name)
			require.NotNil(t, row, name)
			request.SourceSeq = row.Seq
		}
		f.set(func() { f.answers, f.announced, f.canceled, f.attention = nil, nil, nil, 0 })
		require.NoError(t, sink.PublishControlRequest(request), name)
		f.settle()
		if c.Command == "" {
			assert.Zero(t, f.countAnswers(), name)
			assert.Len(t, f.visible(agentID), 1, name)
			assert.Equal(t, []string{request.RequestID}, f.announced, name)
			continue
		}
		f.assertNothingShown(agentID)
		require.Equal(t, 1, f.countAnswers(), name)
		assert.Equal(t, "instance-1", f.answers[0].ControlInstanceID, name)
		rows := f.answerRows(agentID)
		require.Len(t, rows, 1, name)
		assert.JSONEq(t, `"leapmux"`, string(rows[0][contracts.MessageMetadataFieldControlDecisionSource]), name)
		prompt := agent.ReadControlPrompt(plugin, c.Input())
		assert.JSONEq(t, fmt.Sprintf(`{"permission":{"optionId":%q}}`, soleAllowOnce(prompt.GetPermission().GetOptions())), string(rows[0][contracts.MessageMetadataFieldControlDecision]), name)
		_, found := f.svc.Output.controls.getBlocking(agentID, request.RequestID)
		assert.False(t, found, name)
	}
}

func TestAutomaticAnswer_OnlyAPlainCommandOfTheSharedMemory(t *testing.T) {
	t.Parallel()
	f := newAutomaticFixture(t)
	sink := f.open("asks", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	failed := codexCommand(4, "leapmux memory list")
	failed.AutomaticAnswerFailed = true
	for i, request := range []agent.ControlRequest{
		codexCommand(1, "leapmux memory list; rm -rf x"),
		codexCommand(2, "leapmux agent send x y"),
		codexCommand(3, "PATH=/x leapmux memory list"),
		failed,
	} {
		require.NoError(t, sink.PublishControlRequest(request))
		f.settle()
		assert.Len(t, f.visible("asks"), i+1)
	}
	assert.Zero(t, f.countAnswers())

	resp := &leapmuxv1.SetMemorySettingsResponse{}
	f.call(direct(), "/leapmux.v1.WorkerMemoryService/SetMemorySettings", &leapmuxv1.SetMemorySettingsRequest{Enabled: new(false), ChangeId: "off"}, resp)
	require.NoError(t, sink.PublishControlRequest(codexCommand(5, "leapmux memory list")))
	f.settle()
	assert.Zero(t, f.countAnswers(), "the shared memory is off")
	assert.Len(t, f.visible("asks"), 5)
}

func TestSoleAllowOnce(t *testing.T) {
	t.Parallel()
	once := func(id string) *leapmuxv1.PermissionOption {
		return &leapmuxv1.PermissionOption{OptionId: id, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE}
	}
	always := &leapmuxv1.PermissionOption{OptionId: "always", Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS}
	assert.Equal(t, "a", soleAllowOnce([]*leapmuxv1.PermissionOption{always, once("a")}))
	assert.Empty(t, soleAllowOnce([]*leapmuxv1.PermissionOption{once("a"), once("b")}), "nobody knows which one is right")
	assert.Empty(t, soleAllowOnce([]*leapmuxv1.PermissionOption{always}))
	assert.Empty(t, soleAllowOnce(nil))
}

// hold makes the next answer wait. It returns a function that waits for the answer to start, and one
// that ends it.
func (f *automaticFixture) hold(result error) (started func(), end func()) {
	begun, release := make(chan struct{}), make(chan struct{})
	f.set(func() {
		f.deliver = func() error {
			close(begun)
			<-release
			return result
		}
	})
	return func() { <-begun }, func() {
		f.set(func() { f.deliver = nil })
		close(release)
		f.settle()
	}
}

func TestAutomaticAnswer_AFailedAnswerShowsThePrompt(t *testing.T) {
	t.Parallel()
	f := newAutomaticFixture(t)
	sink := f.open("asks", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	started, end := f.hold(assert.AnError)
	request := codexCommand(1, "leapmux memory list")
	require.NoError(t, sink.PublishControlRequest(request))
	started()
	f.assertNothingShown("asks")
	// The program announces the same request again while the answer is on its way.
	require.NoError(t, sink.PublishControlRequest(request))
	f.assertNothingShown("asks")
	end()

	shown := f.visible("asks")
	require.Len(t, shown, 1)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, shown[0].GetResponseState())
	assert.Equal(t, []string{"jsonrpc:1"}, f.announced)
	assert.Equal(t, 1, f.attention)
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER, f.svc.Output.AgentActivitySnapshot("asks", "asks").State)

	row, err := f.svc.Queries.GetAgentByID(t.Context(), "asks")
	require.NoError(t, err)
	response, err := f.svc.answerControl(row, &leapmuxv1.AnswerControlRequest{RequestId: "jsonrpc:1", ClaimToken: shown[0].GetClaimToken(), Decision: permissionDecisionOf("accept", "")})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState())
	rows := f.answerRows("asks")
	require.Len(t, rows, 1)
	assert.NotContains(t, rows[0], contracts.MessageMetadataFieldControlDecisionSource, "the user decided")
	assert.Equal(t, []string{"jsonrpc:1"}, f.canceled)
}

func TestAutomaticAnswer_AnUncertainAnswerStaysHidden(t *testing.T) {
	t.Parallel()
	f := newAutomaticFixture(t)
	for _, provider := range []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
	} {
		agentID := "asks-" + provider.String()
		sink := f.open(agentID, provider)
		var request agent.ControlRequest
		for _, c := range agenttest.ShellCommandCases() {
			if c.Provider == provider && c.Command != "" {
				request.Payload = []byte(c.Request)
				if len(c.Row.Original) > 0 {
					require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, c.Row, agent.SpanInfo{SpanID: agenttest.ShellCallID, Opening: true}))
					request.SpanID = agenttest.ShellCallID
				}
			}
		}
		request.RequestID, _ = f.svc.Agents.Registry().Plugin(provider).ControlRequestKey(request.Payload, "session-"+agentID)
		f.set(func() {
			f.answers, f.announced, f.canceled, f.attention = nil, nil, nil, 0
			f.deliver = func() error { return agent.ErrDeliveryUncertain }
		})
		request.InstanceID = "instance-1"
		require.NoError(t, sink.PublishControlRequest(request))
		f.settle()
		assert.Equal(t, 1, f.countAnswers())
		f.assertNothingShown(agentID)

		// After a reconnection, the program publishes the request with a new instance: it still waits.
		request.InstanceID = "instance-2"
		require.NoError(t, sink.PublishControlRequest(request))
		f.settle()
		assert.Equal(t, 1, f.countAnswers(), "LeapMux does not answer a second time")
		shown := f.visible(agentID)
		require.Len(t, shown, 1, "%s", provider)
		assert.Equal(t, "instance-2", shown[0].GetClaimToken())
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, shown[0].GetResponseState())
		assert.Equal(t, []string{request.RequestID}, f.announced)
		assert.Empty(t, f.canceled, "nobody saw the first instance")
		assert.Equal(t, 1, f.attention)
	}
}

// The user never sees a hidden request, so it does not keep the attention of the tab after the last visible one.
func TestAutomaticAnswer_AHiddenRequestKeepsNoAttention(t *testing.T) {
	t.Parallel()
	const agentID = "asks"
	f := newAutomaticFixture(t)
	f.deliver = func() error { return agent.ErrDeliveryUncertain }
	sink := f.open(agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, sink.PublishControlRequest(codexCommand(1, "leapmux memory list")))
	f.settle()
	f.assertNothingShown(agentID)
	require.True(t, f.svc.Output.controls.hasBlocking(agentID), "the hidden request waits")

	attention := func() *leapmuxv1.TabAttentionState {
		items, err := f.svc.SnapshotTabAttention(t.Context(), []string{agentID}, nil)
		require.NoError(t, err)
		require.Len(t, items, 1)
		return items[0]
	}
	require.NoError(t, sink.PublishControlRequest(codexCommand(2, "npm test")))
	asked := attention()
	assert.Greater(t, asked.GetAttentionSeq(), asked.GetAckSeq())
	snoozed, changed, err := f.svc.snoozeTabAttention(t.Context(), tabCaller("terminal-of-user"), db.SnoozeTabAttentionParams{
		SnoozedUntil: sqltime.SQLiteNullTimeOf(time.Now().Add(time.Hour)), UpdatedAt: sqltime.NewSQLiteTime(time.Now()),
		TabID: agentID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, ThroughSeq: int64(asked.GetAttentionSeq()),
	})
	require.NoError(t, err)
	require.True(t, changed)
	require.NotZero(t, snoozed.GetSnoozedUntilMs())

	sink.CancelControlRequest("jsonrpc:2")
	over := attention()
	assert.Equal(t, over.GetAttentionSeq(), over.GetAckSeq())
	assert.Zero(t, over.GetSnoozedUntilMs(), "nothing is left to snooze")
}

// A program without an instance ID announces an uncertain request again. The user gets a new instance,
// because the answer of LeapMux holds the claim of the first one.
func TestAutomaticAnswer_TheSameRequestAfterAnUncertainAnswer(t *testing.T) {
	t.Parallel()
	f := newAutomaticFixture(t)
	sink := f.open("asks", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	f.deliver = func() error { return agent.ErrDeliveryUncertain }
	request := codexCommand(1, "leapmux memory list")
	request.InstanceID = ""
	require.NoError(t, sink.PublishControlRequest(request))
	f.settle()
	f.assertNothingShown("asks")
	require.NoError(t, sink.PublishControlRequest(request))
	f.settle()
	shown := f.visible("asks")
	require.Len(t, shown, 1)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, shown[0].GetResponseState())
	assert.Equal(t, 1, f.countAnswers())
}

// The same native request after a delivered answer: the program still waits, so the user answers.
func TestAutomaticAnswer_TheSameRequestAfterADeliveredAnswer(t *testing.T) {
	t.Parallel()
	f := newAutomaticFixture(t)
	sink := f.open("asks", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	request := codexCommand(1, "leapmux memory list")
	require.NoError(t, sink.PublishControlRequest(request))
	f.settle()
	f.assertNothingShown("asks")
	request.InstanceID = "again"
	require.NoError(t, sink.PublishControlRequest(request))
	f.settle()
	assert.Len(t, f.visible("asks"), 1)
	assert.Equal(t, 1, f.countAnswers())
}

// A hidden request ends as every other one does, and nobody hears of it.
func TestAutomaticAnswer_TheRequestEndsDuringTheAnswer(t *testing.T) {
	t.Parallel()
	for name, finish := range map[string]func(*automaticFixture, agent.ProviderServices){
		"a stop": func(f *automaticFixture, _ agent.ProviderServices) {
			stop := f.svc.Output.NoteAgentStopRequested("asks", "asks")
			target, err := f.svc.Agents.CaptureStopTarget("asks")
			require.NoError(f.t, err)
			stop.Delivered(target)
		},
		"an exit": func(f *automaticFixture, _ agent.ProviderServices) {
			f.svc.Output.ClearPendingControlRequests("asks")
		},
		"a cancellation of the instance": func(_ *automaticFixture, sink agent.ProviderServices) {
			sink.CancelControlRequestInstance("jsonrpc:1", "instance-1")
		},
		"a cancellation of the request": func(_ *automaticFixture, sink agent.ProviderServices) {
			sink.CancelControlRequest("jsonrpc:1")
		},
	} {
		for _, result := range []error{nil, assert.AnError, agent.ErrDeliveryUncertain} {
			t.Run(fmt.Sprintf("%s, then %v", name, result), func(t *testing.T) {
				t.Parallel()
				f := newAutomaticFixture(t)
				sink := f.open("asks", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
				started, end := f.hold(result)
				require.NoError(t, sink.PublishControlRequest(codexCommand(1, "leapmux memory list")))
				started()
				finish(f, sink)
				f.assertNothingShown("asks")
				end()
				f.assertNothingShown("asks")
				_, found := f.svc.Output.controls.getBlocking("asks", "jsonrpc:1")
				assert.False(t, found)
				st := f.svc.Output.activityFor("asks", "asks")
				st.mu.Lock()
				defer st.mu.Unlock()
				assert.Empty(t, st.hiddenControl)
			})
		}
	}
}

// The next process counts its requests from the start again.
func TestAutomaticAnswer_ANewProcessUsesTheSameID(t *testing.T) {
	t.Parallel()
	f := newAutomaticFixture(t)
	sink := f.open("asks", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	for i := range 2 {
		request := codexCommand(1, "leapmux memory list")
		request.InstanceID = fmt.Sprintf("process-%d", i)
		require.NoError(t, sink.PublishControlRequest(request))
		f.settle()
		f.assertNothingShown("asks")
		assert.Equal(t, i+1, f.countAnswers())
		f.svc.Output.ClearPendingControlRequests("asks")
	}
}

// Another request can replace a visible one under the same ID. Only a plain command of LeapMux hides
// the prompt of the user.
func TestAutomaticAnswer_AVisibleRequestStaysVisible(t *testing.T) {
	t.Parallel()
	f := newAutomaticFixture(t)
	sink := f.open("asks", leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI)
	const payload = `{"type":"extension_ui_request","id":"a1","method":"select","title":"Allow tool: bash\nCommand: leapmux memory list","options":["Approve","Deny"]}`
	request := agent.ControlRequest{RequestID: "a1", Payload: []byte(payload)}
	require.NoError(t, sink.PublishControlRequest(request))
	f.settle()
	require.Len(t, f.visible("asks"), 1, "the call has no row yet")
	claim := f.visible("asks")[0].GetClaimToken()

	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
		Original: []byte(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{"command":"leapmux memory list"}}`),
	}, agent.SpanInfo{SpanID: "c1", Opening: true}))
	row, err := sink.ReadToolRequest("c1")
	require.NoError(t, err)
	request.SourceSeq = row.Seq
	require.NoError(t, sink.PublishControlRequest(request))
	f.settle()
	assert.Zero(t, f.countAnswers(), "the user looks at the prompt already")
	shown := f.visible("asks")
	require.Len(t, shown, 1)
	assert.Equal(t, claim, shown[0].GetClaimToken())
}

// forEachCommandWithARow runs a test for each program whose request states only the ID of its command.
func forEachCommandWithARow(t *testing.T, run func(t *testing.T, a automaticCall)) {
	t.Helper()
	for _, c := range agenttest.ShellCommandCases() {
		if c.Command == "" || len(c.Row.Original) == 0 {
			continue
		}
		t.Run(c.Provider.String(), func(t *testing.T) {
			t.Parallel()
			run(t, newAutomaticCall(t, c))
		})
	}
}

// automaticCall is an agent with two commands that have one call ID: one of the shared memory, and another one.
type automaticCall struct {
	*automaticFixture
	sink          agent.ProviderServices
	request       agent.ControlRequest
	memory, other agent.MessageContent
}

func newAutomaticCall(t *testing.T, c agenttest.ShellCommandCase) automaticCall {
	t.Helper()
	f := newAutomaticFixture(t)
	a := automaticCall{automaticFixture: f, sink: f.open("asks", c.Provider), memory: c.Row, other: c.Row.Clone()}
	a.other.Original = []byte(strings.ReplaceAll(string(c.Row.Original), "leapmux memory create", "rm -rf"))
	require.NotEqual(t, string(a.memory.Original), string(a.other.Original))
	a.request = agent.ControlRequest{Payload: []byte(c.Request), InstanceID: "instance-1", SpanID: agenttest.ShellCallID}
	a.request.RequestID, _ = f.svc.Agents.Registry().Plugin(c.Provider).ControlRequestKey(a.request.Payload, "session-asks")
	return a
}

// start stores the opening row of a call. A request can get its new claim in the background (transcriptOwner.beginCall).
func (a automaticCall) start(row agent.MessageContent) {
	a.t.Helper()
	require.NoError(a.t, a.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, row, agent.SpanInfo{SpanID: agenttest.ShellCallID, SpanType: "shell", Opening: true}))
	a.svc.Output.WaitActivityRefreshes()
}

// assertAsksWithoutACommand checks that the user gets the request, and that its prompt states neither command.
func (a automaticCall) assertAsksWithoutACommand() {
	a.t.Helper()
	shown := a.visible("asks")
	require.Len(a.t, shown, 1)
	assert.Equal(a.t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, shown[0].GetResponseState())
	encoded, err := protojson.Marshal(shown[0].GetPrompt())
	require.NoError(a.t, err)
	assert.NotContains(a.t, string(encoded), "leapmux memory create")
	assert.NotContains(a.t, string(encoded), "rm -rf")
	assert.True(a.t, shown[0].GetPrompt().GetPermission().GetCall().GetIncomplete())
	assert.Equal(a.t, []string{a.request.RequestID}, a.announced)
	assert.Equal(a.t, 1, a.attention)
}

// A model can give a later call the ID of an earlier one, so nobody knows which command the program asks about.
func TestAutomaticAnswer_ARepeatedCallID(t *testing.T) {
	t.Parallel()
	for name, order := range map[string]func(a automaticCall) []agent.MessageContent{
		"the first call is a command of the shared memory":  func(a automaticCall) []agent.MessageContent { return []agent.MessageContent{a.memory, a.other} },
		"the second call is a command of the shared memory": func(a automaticCall) []agent.MessageContent { return []agent.MessageContent{a.other, a.memory} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			forEachCommandWithARow(t, func(t *testing.T, a automaticCall) {
				for _, row := range order(a) {
					a.start(row)
				}
				require.NoError(t, a.sink.PublishControlRequest(a.request))
				a.settle()
				assert.Zero(t, a.countAnswers())
				assert.Len(t, a.visible("asks"), 1)
			})
		})
	}
}

// Another call takes the ID before LeapMux answers. The user decides then, without the text of the first call.
func TestAutomaticAnswer_AnotherCallTakesTheIDBeforeTheAnswer(t *testing.T) {
	t.Parallel()
	forEachCommandWithARow(t, func(t *testing.T, a automaticCall) {
		waits := a.holdAnswers()
		a.start(a.memory)
		require.NoError(t, a.sink.PublishControlRequest(a.request))
		a.start(a.other)
		a.assertAsksWithoutACommand()
		require.Len(t, *waits, 1)
		a.svc.deliverAutomaticAnswer((*waits)[0])
		assert.Zero(t, a.countAnswers())
		a.assertAsksWithoutACommand()
	})
}

// Another call takes the ID, or its form changes, while the Worker publishes the request that LeapMux wants to answer.
func TestAutomaticAnswer_TheCallChangesDuringThePublication(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, a automaticCall, change func()) {
		t.Helper()
		a.start(a.memory)
		st, _, release := a.svc.Output.lockControlMutation("asks", "asks")
		published := make(chan error, 1)
		go func() { published <- a.sink.PublishControlRequest(a.request) }()
		require.Eventually(t, func() bool {
			st.mu.Lock()
			defer st.mu.Unlock()
			return st.controlMutations == 2
		}, inputQueueWait, time.Millisecond, "the publication waits for its turn")
		change()
		release()
		require.NoError(t, <-published)
		a.settle()
		assert.Zero(t, a.countAnswers())
		a.assertAsksWithoutACommand()
	}
	t.Run("another call", func(t *testing.T) {
		t.Parallel()
		forEachCommandWithARow(t, func(t *testing.T, a automaticCall) { check(t, a, func() { a.start(a.other) }) })
	})
	t.Run("another form of the call", func(t *testing.T) {
		t.Parallel()
		a := newDevinCall(t)
		check(t, a, func() { a.announce(a.other) })
	})
}

// The answer of LeapMux fails after another call took the ID. The user must not decide on the text of the first call.
func TestAutomaticAnswer_AnotherCallTakesTheIDBeforeTheAnswerFails(t *testing.T) {
	t.Parallel()
	forEachCommandWithARow(t, func(t *testing.T, a automaticCall) {
		started, end := a.hold(assert.AnError)
		a.start(a.memory)
		require.NoError(t, a.sink.PublishControlRequest(a.request))
		started()
		a.start(a.other)
		a.assertNothingShown("asks")
		end()
		a.assertAsksWithoutACommand()
		assert.Empty(t, a.canceled, "nobody saw the first instance")
	})
}

// holdAnswers collects the answers that LeapMux wants to give, and sends none.
func (a automaticCall) holdAnswers() *[]automaticAnswer {
	var waits []automaticAnswer
	a.svc.Output.SetAutomaticAnswerFuncs(func() bool { return true }, func(answer automaticAnswer) { waits = append(waits, answer) })
	return &waits
}

// announce gives the row of the call the arguments of another form, as the adapter of Devin does for a second
// announcement.
func (a automaticCall) announce(form agent.MessageContent) {
	a.t.Helper()
	row, err := a.sink.ReadToolRequest(agenttest.ShellCallID)
	require.NoError(a.t, err)
	var original, other map[string]json.RawMessage
	require.NoError(a.t, json.Unmarshal(row.Content.Original, &original))
	require.NoError(a.t, json.Unmarshal(form.Original, &other))
	supplement := acp.NewToolSupplement(original)
	supplement[contracts.ACPSupplementRequestRawInput] = other[contracts.ACPSupplementRequestRawInput]
	encoded, err := json.Marshal(supplement)
	require.NoError(a.t, err)
	changed, err := a.sink.EnrichMessage(agent.MessageEnrichment{SpanID: agenttest.ShellCallID, OriginalContent: row.Content.Original, PreviousRevision: row.Revision, SupplementalContent: encoded})
	require.NoError(a.t, err)
	require.True(a.t, changed)
}

// newDevinCall returns the command of Devin, whose adapter changes the row of a call that runs.
func newDevinCall(t *testing.T) automaticCall {
	t.Helper()
	for _, c := range agenttest.ShellCommandCases() {
		if c.Provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN && c.Command != "" {
			return newAutomaticCall(t, c)
		}
	}
	t.Fatal("no command of Devin")
	return automaticCall{}
}

// Two parallel calls of Devin can have one ID, and then one row holds both. LeapMux answers only when the row never had
// another command.
func TestAutomaticAnswer_TheRowOfTheCallChangesBeforeTheRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		forms   func(a automaticCall) []agent.MessageContent
		answers bool
	}{
		{"another command, and then one of the shared memory", func(a automaticCall) []agent.MessageContent { return []agent.MessageContent{a.other, a.memory} }, false},
		{"a command of the shared memory, and then another one", func(a automaticCall) []agent.MessageContent { return []agent.MessageContent{a.memory, a.other} }, false},
		{"another command between two of the shared memory", func(a automaticCall) []agent.MessageContent {
			return []agent.MessageContent{a.memory, a.other, a.memory}
		}, false},
		{"another command after a preview without one", func(a automaticCall) []agent.MessageContent {
			return []agent.MessageContent{a.preview(), a.other, a.memory}
		}, false},
		{"a preview without a command", func(a automaticCall) []agent.MessageContent { return []agent.MessageContent{a.preview(), a.memory} }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newDevinCall(t)
			forms := tc.forms(a)
			a.start(forms[0])
			for _, form := range forms[1:] {
				a.announce(form)
			}
			require.NoError(t, a.sink.PublishControlRequest(a.request))
			a.settle()
			if tc.answers {
				assert.Equal(t, 1, a.countAnswers())
				a.assertNothingShown("asks")
				return
			}
			assert.Zero(t, a.countAnswers())
			a.assertAsksWithoutACommand()
		})
	}
}

// preview returns the row of the command of the shared memory before the model wrote the command.
func (a automaticCall) preview() agent.MessageContent {
	a.t.Helper()
	var row map[string]json.RawMessage
	require.NoError(a.t, json.Unmarshal(a.memory.Original, &row))
	delete(row, contracts.ACPSupplementRequestRawInput)
	encoded, err := json.Marshal(row)
	require.NoError(a.t, err)
	return agent.MessageContent{Original: encoded}
}

// Grok Build states the command in its request, so the prompt states it also when the row had another command. LeapMux
// does not answer it.
func TestAutomaticAnswer_TheRowOfTheCallChangesForARequestThatStatesItsCommand(t *testing.T) {
	t.Parallel()
	for _, c := range agenttest.ShellCommandCases() {
		if c.Provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD || c.Command == "" {
			continue
		}
		c.Row.Original = []byte(`{"sessionUpdate":"tool_call","toolCallId":"c1","rawInput":{"command":"leapmux memory create"}}`)
		a := newAutomaticCall(t, c)
		a.start(a.other)
		a.announce(a.memory)
		require.NoError(t, a.sink.PublishControlRequest(a.request))
		a.settle()
		assert.Zero(t, a.countAnswers())
		shown := a.visible("asks")
		require.Len(t, shown, 1)
		assert.Equal(t, c.Command, shown[0].GetPrompt().GetPermission().GetCommand())
		assert.False(t, shown[0].GetPrompt().GetPermission().GetCall().GetIncomplete())
	}
}

// OpenCode states the command in the event of the call. The adapter keeps the first event as the row, and it adds the
// second one.
func TestAutomaticAnswer_TheRowOfAnOpenCodeCallChanges(t *testing.T) {
	t.Parallel()
	for _, c := range agenttest.ShellCommandCases() {
		if c.Provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE || c.Command == "" {
			continue
		}
		for name, second := range map[string]func(a automaticCall) []byte{
			"another command":  func(a automaticCall) []byte { return a.other.Original },
			"the same command": func(a automaticCall) []byte { return a.memory.Original },
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				a := newAutomaticCall(t, c)
				a.start(a.memory)
				var events []json.RawMessage
				require.NoError(t, json.Unmarshal(a.memory.Supplemental, &events))
				supplement, err := json.Marshal(append(events, second(a)))
				require.NoError(t, err)
				changed, err := a.sink.EnrichMessage(agent.MessageEnrichment{SpanID: agenttest.ShellCallID, OriginalContent: a.memory.Original, SupplementalContent: supplement})
				require.NoError(t, err)
				require.True(t, changed)
				require.NoError(t, a.sink.PublishControlRequest(a.request))
				a.settle()
				if name == "the same command" {
					assert.Equal(t, 1, a.countAnswers())
					a.assertNothingShown("asks")
					return
				}
				assert.Zero(t, a.countAnswers())
				a.assertAsksWithoutACommand()
			})
		}
	}
}

func TestAutomaticAnswer_TheRowOfTheCallChangesBeforeTheAnswer(t *testing.T) {
	t.Parallel()
	a := newDevinCall(t)
	waits := a.holdAnswers()
	a.start(a.memory)
	require.NoError(t, a.sink.PublishControlRequest(a.request))
	a.assertNothingShown("asks")
	a.announce(a.other)
	a.assertAsksWithoutACommand()
	assert.NotEqual(t, "instance-1", a.visible("asks")[0].GetClaimToken())
	assert.Empty(t, a.canceled, "nobody saw the first instance")

	require.Len(t, *waits, 1)
	a.svc.deliverAutomaticAnswer((*waits)[0])
	assert.Zero(t, a.countAnswers(), "LeapMux does not allow a command that it did not read")
	a.assertAsksWithoutACommand()
}

func TestAutomaticAnswer_TheRowOfTheCallChangesDuringTheAnswer(t *testing.T) {
	t.Parallel()
	for _, result := range []error{nil, assert.AnError} {
		t.Run(fmt.Sprintf("the result is %v", result), func(t *testing.T) {
			t.Parallel()
			a := newDevinCall(t)
			started, end := a.hold(result)
			a.start(a.memory)
			require.NoError(t, a.sink.PublishControlRequest(a.request))
			started()
			a.announce(a.other)
			a.assertNothingShown("asks")
			end()
			assert.Equal(t, 1, a.countAnswers())
			if result == nil {
				a.assertNothingShown("asks")
				assert.False(t, a.svc.Output.controls.hasBlocking("asks"))
				return
			}
			a.assertAsksWithoutACommand()
		})
	}
}

// The program has the answer, but the Worker cannot write its row. No client sees the request, so the
// Worker itself must finish.
func TestAutomaticAnswer_ADeliveredAnswerGetsItsRowLater(t *testing.T) {
	t.Parallel()
	f := newAutomaticFixture(t)
	clock := quartz.NewMock(t)
	f.svc.Clock = clock
	trap := clock.Trap().NewTimer(automaticRecordRetryTag)
	defer trap.Close()
	sink := f.open("asks", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	fail := func(on bool) {
		statement := `DROP TRIGGER no_row`
		if on {
			statement = `CREATE TRIGGER no_row BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'disk full'); END`
		}
		_, err := f.svc.DB.ExecContext(t.Context(), statement)
		require.NoError(t, err)
	}
	fail(true)
	require.NoError(t, sink.PublishControlRequest(codexCommand(1, "leapmux memory list")))
	first := trap.MustWait(t.Context())
	first.MustRelease(t.Context())
	assert.Equal(t, automaticRecordFirstRetry, first.Duration)
	f.assertNothingShown("asks")
	assert.Empty(t, f.answerRows("asks"))

	clock.Advance(first.Duration).MustWait(t.Context())
	second := trap.MustWait(t.Context())
	second.MustRelease(t.Context())
	assert.Equal(t, 2*automaticRecordFirstRetry, second.Duration)
	fail(false)
	clock.Advance(second.Duration).MustWait(t.Context())
	f.settle()
	rows := f.answerRows("asks")
	require.Len(t, rows, 1)
	assert.JSONEq(t, `"leapmux"`, string(rows[0][contracts.MessageMetadataFieldControlDecisionSource]))
	_, found := f.svc.Output.controls.getBlocking("asks", "jsonrpc:1")
	assert.False(t, found)
	assert.Equal(t, 1, f.countAnswers(), "the program gets the answer once")
	f.assertNothingShown("asks")
}

func TestAutomaticAnswer_ADeliveredAnswerGetsItsRowAfterARestart(t *testing.T) {
	t.Parallel()
	f := newAutomaticFixture(t)
	f.svc.Clock = quartz.NewMock(t)
	sink := f.open("asks", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	_, err := f.svc.DB.ExecContext(t.Context(), `CREATE TRIGGER no_row BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	require.NoError(t, err)
	require.NoError(t, sink.PublishControlRequest(codexCommand(1, "leapmux memory list")))
	require.Eventually(t, func() bool {
		answers, err := f.svc.Queries.ListAutomaticAnswersAwaitingRecording(t.Context(), storedStateDelivered)
		return err == nil && len(answers) == 1
	}, inputQueueWait, time.Millisecond)
	_, err = f.svc.DB.ExecContext(t.Context(), `DROP TRIGGER no_row`)
	require.NoError(t, err)
	f.svc.Output.ClearPendingControlRequests("asks")
	f.svc.recordAutomaticAnswersAfterRestart(t.Context())
	require.Len(t, f.answerRows("asks"), 1)
	left, err := f.svc.Queries.ListAutomaticAnswersAwaitingRecording(t.Context(), storedStateDelivered)
	require.NoError(t, err)
	assert.Empty(t, left)
}

// The timeline of the chat reads each answer with a landmark as an action of the user.
func TestAutomaticAnswer_IsNoLandmark(t *testing.T) {
	t.Parallel()
	f := newAutomaticFixture(t)
	sink := f.open("asks", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, sink.PublishControlRequest(codexCommand(1, "leapmux memory list")))
	f.settle()
	require.Len(t, f.answerRows("asks"), 1)
	landmarks, err := f.svc.Queries.ListLandmarksByAgentID(t.Context(), "asks")
	require.NoError(t, err)
	assert.Empty(t, landmarks)
}
