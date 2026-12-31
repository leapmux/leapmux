package antigravity

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rpcTestAgent returns a test agent that talks to a fake language server, its
// sink, and the requests that the agent sent to that server.
func rpcTestAgent(t *testing.T) (*Agent, *agenttest.Sink, func(string) []map[string]any) {
	t.Helper()
	rpc, requests := fakeAntigravityRPC(t)
	a, sink := testAgent(t)
	a.rpc = rpc
	return a, sink, requests
}

func fakeAntigravityRPC(t *testing.T) (antigravityRPC, func(string) []map[string]any) {
	t.Helper()
	var bodies []map[string]any
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		decoded["method"] = r.URL.Path
		mu.Lock()
		bodies = append(bodies, decoded)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)
	endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
	require.NoError(t, err)
	t.Cleanup(endpoint.Close)
	return antigravityRPC{endpoint: endpoint, timeout: time.Second}, func(method string) []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		var matches []map[string]any
		for _, body := range bodies {
			if body["method"] == languageServerService+method {
				matches = append(matches, body)
			}
		}
		return matches
	}
}

func TestAntigravitySendInputBuildsStrictRequest(t *testing.T) {
	a, _, requests := rpcTestAgent(t)
	require.NoError(t, agenttest.SendInput(a, "hello", nil))
	require.Len(t, requests("SendUserCascadeMessage"), 1)
	body := requests("SendUserCascadeMessage")[0]
	assert.Equal(t, "cascade", body["cascadeId"])
	assert.Equal(t, "/exa.language_server_pb.LanguageServerService/SendUserCascadeMessage", body["method"])
	items := body["items"].([]any)
	assert.Equal(t, "hello", items[0].(map[string]any)["text"])
	assert.Contains(t, body["cascadeConfig"], "plannerConfig")
	a.Mu.Lock()
	assert.True(t, a.root.sendInFlight)
	a.Mu.Unlock()
	assert.ErrorIs(t, agenttest.SendInput(a, "busy", nil), agent.ErrAgentBusy)
}

// Info objects in the shape that GetSlashCommands returns on agy 1.5.14. A
// skill command states its skill only in modelFacingText and definitionPath.
var testSwarmPath = filepath.Join(os.TempDir(), "builtin", "skills", "native_swarm", "SKILL.md")
var swarmCommandInfo = strings.ReplaceAll(`{"name":"swarm","modelFacingText":"<SKILL>The user requested you read and use the \"swarm\" skill. The path to the skill file is:\n/home/.gemini/antigravity-cli/builtin/skills/native_swarm/SKILL.md</SKILL>","type":"SLASH_COMMAND_TYPE_SKILL","icon":"hub","definitionPath":"/home/.gemini/antigravity-cli/builtin/skills/native_swarm/SKILL.md"}`, "/home/.gemini/antigravity-cli/builtin/skills/native_swarm/SKILL.md", strings.ReplaceAll(testSwarmPath, `\`, `\\`))

const (
	planCommandInfo    = `{"name":"plan","modelFacingText":"<PLAN>Plan before you change anything.</PLAN>","type":"SLASH_COMMAND_TYPE_SYSTEM","icon":"checklist"}`
	compactCommandInfo = `{"name":"compact","type":"SLASH_COMMAND_TYPE_SYSTEM","icon":"collapse_all"}`
	// A skill of the user's that has the name of a system command.
	planSkillInfo    = `{"name":"plan","type":"SLASH_COMMAND_TYPE_SKILL","definitionPath":"/work/.agents/skills/plan/SKILL.md"}`
	compactSkillInfo = `{"name":"compact","type":"SLASH_COMMAND_TYPE_SKILL","definitionPath":"/work/.agents/skills/compact/SKILL.md"}`
)

// listedSlashCommands is the list that loadSlashCommands keeps for the info
// objects.
func listedSlashCommands(t *testing.T, infos ...string) []listedSlashCommand {
	t.Helper()
	commands := make([]listedSlashCommand, 0, len(infos))
	for _, info := range infos {
		var header struct {
			DefinitionPath string `json:"definitionPath"`
			Name           string `json:"name"`
			Type           string `json:"type"`
		}
		require.NoError(t, json.Unmarshal([]byte(info), &header))
		commands = append(commands, listedSlashCommand{DefinitionPath: header.DefinitionPath, Name: header.Name, Type: header.Type, Info: json.RawMessage(info)})
	}
	return commands
}

// slashCommandTestAgent returns a test agent whose language server listed the
// commands of the info objects, and the requests that the agent sent to it.
func slashCommandTestAgent(t *testing.T, infos ...string) (*Agent, func(string) []map[string]any) {
	t.Helper()
	a, _, requests := rpcTestAgent(t)
	a.swarmPath = testSwarmPath
	a.slashCommands = listedSlashCommands(t, infos...)
	return a, requests
}

// commandItem is the JSON of the input item that runs the command info.
func commandItem(info string) string {
	return `{"item":{"slashCommand":{"info":` + info + `}}}`
}

// sentMessage returns the only SendUserCascadeMessage request, and its items
// as JSON.
func sentMessage(t *testing.T, requests func(string) []map[string]any) (map[string]any, string) {
	t.Helper()
	sent := requests("SendUserCascadeMessage")
	require.Len(t, sent, 1)
	items, err := json.Marshal(sent[0]["items"])
	require.NoError(t, err)
	return sent[0], string(items)
}

// A typed command matches only a listed name, and the language server gets
// back the whole info object that it listed: a skill command such as /swarm
// reaches the model only through its modelFacingText and definitionPath. The
// language server renders "/", the name, and the text item with nothing
// between them, so the text keeps the whitespace after the name.
func TestAntigravityTypedSlashCommandSendsTheListedInfo(t *testing.T) {
	everyCommand := []string{swarmCommandInfo, planCommandInfo, compactCommandInfo}
	for _, scenario := range []struct {
		name, content string
		listed        []string
		wantItems     string
	}{
		{name: "a skill command with a task", content: "/swarm build it", listed: everyCommand,
			wantItems: `[` + commandItem(swarmCommandInfo) + `,{"text":" build it"}]`},
		{name: "a newline after the name", content: "/plan\nstep one", listed: everyCommand,
			wantItems: `[` + commandItem(planCommandInfo) + `,{"text":"\nstep one"}]`},
		{name: "a tab after the name", content: "/swarm\tbuild it", listed: everyCommand,
			wantItems: `[` + commandItem(swarmCommandInfo) + `,{"text":"\tbuild it"}]`},
		{name: "a Unicode space after the name", content: "/swarm\u3000build it", listed: everyCommand,
			wantItems: `[` + commandItem(swarmCommandInfo) + `,{"text":"\u3000build it"}]`},
		{name: "a command alone", content: "/compact", listed: everyCommand,
			wantItems: `[` + commandItem(compactCommandInfo) + `]`},
		{name: "a command with whitespace only", content: "/swarm   ", listed: everyCommand,
			wantItems: `[` + commandItem(swarmCommandInfo) + `]`},
		{name: "a name that only starts with a listed name", content: "/swarmx task", listed: []string{swarmCommandInfo},
			wantItems: `[{"text":"/swarmx task"}]`},
		{name: "a slash alone", content: "/", listed: everyCommand,
			wantItems: `[{"text":"/"}]`},
		{name: "an empty list", content: "/swarm task",
			wantItems: `[{"text":"/swarm task"}]`},
		{name: "a slash after other text", content: "run /swarm task", listed: everyCommand,
			wantItems: `[{"text":"run /swarm task"}]`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			a, requests := slashCommandTestAgent(t, scenario.listed...)
			require.NoError(t, agenttest.SendInput(a, scenario.content, nil))
			request, items := sentMessage(t, requests)
			assert.JSONEq(t, scenario.wantItems, items)
			// A message that runs a command gets no input receipt, and any
			// other message gets one.
			_, receipt := request["clientMessageId"]
			assert.Equal(t, !strings.Contains(scenario.wantItems, "slashCommand"), receipt)
		})
	}
}

// Plan mode asks the model to plan first through the plan command, which
// LeapMux sends with the info that the language server listed. A list that
// lacks it, as after a failed GetSlashCommands call, falls back to the name
// and the system type, which the language server resolves by the name.
func TestAntigravityPlanModePrependsThePlanCommand(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		listed   []string
		content  string
		wantInfo string
		wantText string
	}{
		// The language server renders "/", the name, and the text with nothing
		// between them, so the text starts with a space: "/plan design it",
		// never "/plandesign it".
		{name: "listed", listed: []string{planCommandInfo}, content: "design it", wantInfo: planCommandInfo, wantText: " design it"},
		{name: "not listed", content: "design it", wantInfo: `{"name":"plan","type":"SLASH_COMMAND_TYPE_SYSTEM"}`, wantText: " design it"},
		{name: "a text that starts with a line break", listed: []string{planCommandInfo}, content: "\ndesign it", wantInfo: planCommandInfo, wantText: "\ndesign it"},
		// Plan mode is the system command, never a skill that has its name.
		{name: "a skill of the same name listed first", listed: []string{planSkillInfo, planCommandInfo}, content: "design it", wantInfo: planCommandInfo, wantText: " design it"},
		{name: "only a skill of the same name", listed: []string{planSkillInfo}, content: "design it", wantInfo: `{"name":"plan","type":"SLASH_COMMAND_TYPE_SYSTEM"}`, wantText: " design it"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			a, requests := slashCommandTestAgent(t, scenario.listed...)
			a.mode = contracts.AntigravityModePlan
			require.NoError(t, agenttest.SendInput(a, scenario.content, nil))
			_, items := sentMessage(t, requests)
			text, err := json.Marshal(scenario.wantText)
			require.NoError(t, err)
			assert.JSONEq(t, `[`+commandItem(scenario.wantInfo)+`,{"text":`+string(text)+`}]`, items)
		})
	}
}

// A typed command with nothing after its name but a text attachment sends the
// attachment as the text item. The text starts with a space, so the model
// never reads the attachment glued to the command's name.
func TestAntigravitySlashCommandSeparatesAnAttachment(t *testing.T) {
	a, requests := slashCommandTestAgent(t, swarmCommandInfo)
	attachment := &leapmuxv1.Attachment{Filename: "brief.txt", MimeType: "text/plain", Data: []byte("Own src/parser.rs.")}
	require.NoError(t, agenttest.SendInput(a, "/swarm", []*leapmuxv1.Attachment{attachment}))

	request, _ := sentMessage(t, requests)
	items, ok := request["items"].([]any)
	require.True(t, ok)
	require.Len(t, items, 2)
	textItem, ok := items[1].(map[string]any)
	require.True(t, ok)
	text, _ := textItem["text"].(string)
	assert.True(t, strings.HasPrefix(text, " <attached-file"), "the text item is %q", text)
}

// CompactContext sends the compact command with the info that the language
// server listed, else with the name and the system type.
func TestAntigravityCompactContextSendsTheCompactCommand(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		listed   []string
		wantInfo string
	}{
		{name: "listed", listed: []string{swarmCommandInfo, compactCommandInfo}, wantInfo: compactCommandInfo},
		{name: "not listed", listed: []string{swarmCommandInfo}, wantInfo: `{"name":"compact","type":"SLASH_COMMAND_TYPE_SYSTEM"}`},
		// The compaction is the system command, never a skill that has its name.
		{name: "a skill of the same name listed first", listed: []string{compactSkillInfo, compactCommandInfo}, wantInfo: compactCommandInfo},
		{name: "only a skill of the same name", listed: []string{compactSkillInfo}, wantInfo: `{"name":"compact","type":"SLASH_COMMAND_TYPE_SYSTEM"}`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			a, requests := slashCommandTestAgent(t, scenario.listed...)
			require.NoError(t, a.CompactContext())
			request, items := sentMessage(t, requests)
			assert.JSONEq(t, `[`+commandItem(scenario.wantInfo)+`]`, items)
			assert.NotContains(t, request, "clientMessageId")
		})
	}
}

func TestAntigravityCompactionFollowsNativeCommandAndCheckpoint(t *testing.T) {
	command := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"executionId":"compact-turn"},"userInput":{"items":[{"item":{"slashCommand":{"info":{"name":"compact","type":"SLASH_COMMAND_TYPE_SYSTEM"}}}}],"tags":["leapmux:queue-input"]}}`)
	checkpoint := func(executionID string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"type":"CORTEX_STEP_TYPE_CHECKPOINT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"executionId":%q},"checkpoint":{"sessionSummary":"Compacted from native context"}}`, executionID))
	}
	for _, completed := range []bool{true, false} {
		t.Run(fmt.Sprintf("checkpoint completes=%t", completed), func(t *testing.T) {
			a, sink := testAgent(t)
			a.sink.AdoptNativeSession(a.root.id)
			emit := func(index int, step json.RawMessage) {
				feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning, MainTrajectory: trajectoryPatch{StepsUpdate: &stepsPatch{Indices: []int{index}, Steps: []json.RawMessage{step}}}})
			}
			emit(0, command)
			emit(0, command)
			manual := map[string]any{contracts.CompactionFieldTrigger: "manual"}
			assert.Equal(t, []any{manual}, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction))
			emit(1, checkpoint("another-execution"))
			assert.Equal(t, []any{manual}, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction))
			messages := sink.Messages()
			require.Len(t, messages, 1)
			assert.NotContains(t, string(messages[0].Content), `"trigger":"manual"`)
			if completed {
				emit(2, checkpoint("compact-turn"))
				assert.Equal(t, []any{manual, nil}, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction))
				messages := sink.Messages()
				require.Len(t, messages, 2)
				assert.Contains(t, string(messages[1].Content), `"trigger":"manual"`)
			}
			feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
			assert.Equal(t, []any{manual, nil}, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction))
			emit(3, checkpoint("compact-turn"))
			messages = sink.Messages()
			assert.NotContains(t, string(messages[len(messages)-1].Content), `"trigger":"manual"`)
		})
	}
}

func TestAntigravitySteerPolicy(t *testing.T) {
	a, _, requests := rpcTestAgent(t)
	assert.ErrorIs(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "early"}), agent.ErrNoActiveTurn)
	a.beginTurn(a.root)
	require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "steer"}))
	require.Len(t, requests("SendUserCascadeMessage"), 1)
	assert.True(t, a.SteerSurvivesTurnEnd())
	_, echo := any(a).(agent.SteerEchoReporter)
	assert.False(t, echo)
}

func TestAntigravityInterruptCancelsRootOnly(t *testing.T) {
	a, _, requests := rpcTestAgent(t)
	child := newCascadeState("child", a.sink.ChildSink("child"), 0, false)
	child.parent = a.root
	a.cascades["child"] = child
	a.beginTurn(a.root)
	a.beginTurn(child)
	require.NoError(t, a.Interrupt(agent.StopContext{}))
	require.Len(t, requests("CancelCascadeInvocation"), 1)
	assert.Equal(t, "cascade", requests("CancelCascadeInvocation")[0]["cascadeId"])
	assert.Equal(t, "/exa.language_server_pb.LanguageServerService/CancelCascadeInvocation", requests("CancelCascadeInvocation")[0]["method"])
}

func TestAntigravityInterruptCancelsNativeBackgroundWork(t *testing.T) {
	for _, active := range []bool{false, true} {
		t.Run(fmt.Sprintf("active=%t", active), func(t *testing.T) {
			a, sink, requests := rpcTestAgent(t)
			if active {
				a.beginTurn(a.root)
			}
			a.root.background["shell"] = backgroundTask{rowKey: "shell", stepIndex: 4}
			require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "shell", Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
			require.NoError(t, a.Interrupt(agent.StopContext{}))
			calls := requests("CancelCascadeInvocation")
			require.Len(t, calls, 1)
			assert.Equal(t, "cascade", calls[0]["cascadeId"])
			assert.Equal(t, true, calls[0]["killBackgroundTasks"])
			row, ok := sink.BackgroundTask("shell")
			require.True(t, ok)
			assert.Equal(t, bgtask.StatusRunning, row.Status, "the native completion must close the task")
		})
	}
}

func TestAntigravityInterruptBackgroundCancellationFailureKeepsTaskOpen(t *testing.T) {
	a, sink := testAgent(t)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	a.root.background["shell"] = backgroundTask{rowKey: "shell", stepIndex: 4}
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "shell", Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
	assert.ErrorContains(t, a.Interrupt(agent.StopContext{}), "cancel the Antigravity turn")
	row, ok := sink.BackgroundTask("shell")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
}

func TestAntigravityInterruptChildCancelsOnlyItsNativeBackgroundWork(t *testing.T) {
	a, sink, child := childLifecycleTestAgent(t)
	rpc, requests := fakeAntigravityRPC(t)
	a.rpc = rpc
	child.background["child-shell"] = backgroundTask{rowKey: "child-shell", stepIndex: 4}
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "child-shell", Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
	require.NoError(t, a.InterruptChild(child.id, agent.StopContext{}))
	calls := requests("CancelCascadeInvocation")
	require.Len(t, calls, 1)
	assert.Equal(t, child.id, calls[0]["cascadeId"])
	assert.Equal(t, true, calls[0]["killBackgroundTasks"])
}

func TestAntigravitySteerPreservesUncertainDelivery(t *testing.T) {
	for _, childInput := range []bool{false, true} {
		t.Run(fmt.Sprintf("child=%t", childInput), func(t *testing.T) {
			var accepted atomic.Int32
			a, _ := testAgent(t)
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				_, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				accepted.Add(1)
				w.Header().Set("Content-Length", "5")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			})
			var err error
			if childInput {
				child := newCascadeState("child", a.sink.ChildSink("child-agent"), a.generation, false)
				child.parent = a.root
				a.cascades[child.id] = child
				close(child.connected)
				a.beginTurn(child)
				_, err = a.SteerChildInput(child.id, agent.SteerRequest{Content: "steer once"})
			} else {
				a.beginTurn(a.root)
				_, err = a.SteerInput(agent.SteerRequest{Content: "steer once"})
			}
			assert.Equal(t, int32(1), accepted.Load())
			assert.ErrorIs(t, err, agent.ErrDeliveryUncertain)
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
			assert.NotErrorIs(t, err, agent.ErrAgentBusy)
		})
	}
}

func TestAntigravitySendRefusesRetiredCascade(t *testing.T) {
	for _, childInput := range []bool{false, true} {
		t.Run(fmt.Sprintf("child=%t", childInput), func(t *testing.T) {
			var delivered atomic.Int32
			a, sink := testAgent(t)
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
				delivered.Add(1)
				_, _ = w.Write([]byte(`{}`))
			})
			retired := a.root
			if childInput {
				retired = newCascadeState("child", a.sink.ChildSink("child-agent"), a.generation, false)
				retired.parent = a.root
				a.cascades[retired.id] = retired
			}
			a.Mu.Lock()
			a.generation++
			a.installRoot("replacement", false)
			a.Mu.Unlock()
			_, err := a.sendToStateCommand(retired, "do not send", "", nil, deliverPrompt, nil)
			if childInput {
				assert.ErrorIs(t, err, agent.ErrChildRouteNotReady)
			} else {
				assert.ErrorIs(t, err, agent.ErrInputSessionChanged)
			}
			assert.Zero(t, delivered.Load())
			assert.False(t, retired.sendInFlight)
			assert.Empty(t, sink.TurnActiveCalls)
		})
	}
}

func TestAntigravityPendingChildInputPublishesItsActualSteeringState(t *testing.T) {
	a, sink := testAgent(t)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	})
	childSink := sink.Child("child-agent")
	child := newCascadeState("child", a.sink.ChildSink("child-agent"), a.generation, false)
	child.parent = a.root
	child.childAgentID = "child-agent"
	child.rowOpen = true
	a.cascades[child.id] = child
	close(child.connected)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: child.id, ChildAgentID: child.childAgentID, Kind: bgtask.KindSubagent, Status: bgtask.StatusRunning,
	}))
	require.NoError(t, agenttest.SendChildInput(a, child.id, agent.ChildInput{Content: "start the child turn"}))
	states := childSink.TurnStates()
	require.NotEmpty(t, states)
	assert.Equal(t, agent.TurnState{Active: true, Steerable: false}, states[len(states)-1])
	assert.Equal(t, a.ActiveChildTurnState(child.id), states[len(states)-1])
	_, err := a.SteerChildInput(child.id, agent.SteerRequest{Content: "too early"})
	assert.ErrorIs(t, err, agent.ErrNoActiveTurn)
}

func TestAntigravityTurnSnapshotRequiresAnOpenObserverForSteering(t *testing.T) {
	for _, childSnapshot := range []bool{false, true} {
		for _, scenario := range []string{"closed", "switching", "stale generation", "canceled generation"} {
			t.Run(fmt.Sprintf("child=%t/%s", childSnapshot, scenario), func(t *testing.T) {
				a, _ := testAgent(t)
				state := a.root
				if childSnapshot {
					state = newCascadeState("child", a.sink.ChildSink("child-agent"), a.generation, false)
					state.parent = a.root
					a.cascades[state.id] = state
				}
				state.turnPhase = cascadeTurnActive
				switch scenario {
				case "closed":
					state.closed = true
				case "switching":
					a.sessionSwitching = true
				case "stale generation":
					a.generation++
				case "canceled generation":
					a.streamCancel()
				}
				actual := agent.TurnState{}
				if childSnapshot {
					actual = a.ActiveChildTurnState(state.id)
				} else {
					actual = a.PublishTurnActive()
				}
				assert.False(t, actual.Steerable)
				assert.Equal(t, scenario != "stale generation", actual.Active)
			})
		}
	}
}
func TestAntigravityClosedRootDoesNotReportAChildRouteFailure(t *testing.T) {
	a, _ := testAgent(t)
	a.root.closed = true
	_, err := a.sendToStateCommand(a.root, "do not send", "", nil, deliverPrompt, nil)
	require.Error(t, err)
	assert.NotErrorIs(t, err, agent.ErrChildRouteNotReady)
	assert.Contains(t, err.Error(), "Antigravity")
}

func compactInputStep(execution string) json.RawMessage {
	return json.RawMessage(`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"executionId":"` + execution + `"},"userInput":{"items":[{"item":{"slashCommand":{"info":{"name":"compact","type":"SLASH_COMMAND_TYPE_SYSTEM"}}}}]}}`)
}

func completedCheckpointStep(execution string) json.RawMessage {
	return json.RawMessage(`{"type":"CORTEX_STEP_TYPE_CHECKPOINT","status":"CORTEX_STEP_STATUS_DONE","metadata":{"executionId":"` + execution + `"},"checkpoint":{"sessionSummary":"Summary."}}`)
}

func TestAntigravityDoesNotCorrelateMissingCompactionIDs(t *testing.T) {
	a, sink := testAgent(t)
	a.sink.AdoptNativeSession(a.root.id)
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0, 1}, []json.RawMessage{compactInputStep(""), completedCheckpointStep("")}))
	require.Len(t, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction), 1)
	rows := transcriptMessages(sink)
	require.Len(t, rows, 1)
	assert.NotContains(t, string(rows[0].Content), `"trigger":"manual"`)
}

func TestAntigravityOrdersCompactionStepsByTrajectoryIndex(t *testing.T) {
	a, sink := testAgent(t)
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{1, 0}, []json.RawMessage{completedCheckpointStep("execution"), compactInputStep("execution")}))
	rows := transcriptMessages(sink)
	require.Len(t, rows, 1)
	assert.Contains(t, string(rows[0].Content), `"trigger":"manual"`)
}

func TestAntigravityPersistsFailedCompactionWithoutCheckpoint(t *testing.T) {
	a, sink := testAgent(t)
	a.sink.AdoptNativeSession(a.root.id)
	failure := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_ERROR_MESSAGE","status":"CORTEX_STEP_STATUS_DONE","errorMessage":{"error":{"shortError":"Summary failed."}}}`)
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0, 1}, []json.RawMessage{compactInputStep("execution"), failure}))
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	assert.Contains(t, sink.LeapMuxNotifications(), map[string]any{
		contracts.NotificationFieldType:    contracts.NotificationTypeCompactionEnded,
		contracts.NotificationFieldOutcome: contracts.CompactionEndOutcomeFailed,
	})
}

func TestAntigravityClearKeepsOldSessionWhenReplacementStreamIsRefused(t *testing.T) {
	a, sink := testAgent(t)
	var requestsMu sync.Mutex
	var touchedOld bool
	var removed []string
	var sent atomic.Bool
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "StartCascade":
			_, _ = w.Write([]byte(`{"cascadeId":"replacement"}`))
		case languageServerService + "StreamAgentStateUpdates":
			http.Error(w, "The replacement conversation was not found.", http.StatusNotFound)
		case languageServerService + "CancelCascadeInvocation":
			requestsMu.Lock()
			touchedOld = true
			requestsMu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		case languageServerService + "ForceStopCascadeTree":
			var request map[string]string
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			requestsMu.Lock()
			removed = append(removed, request["conversationId"])
			requestsMu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		case languageServerService + "SendUserCascadeMessage":
			sent.Store(true)
			_, _ = w.Write([]byte(`{}`))
		}
	})
	a.memoryStartText = "old"
	id, err := a.ClearContext("new")
	require.Error(t, err)
	assert.Empty(t, id)
	assert.Equal(t, "old", a.memoryStartText, "the previous conversation goes on with its own text")
	assert.Empty(t, sink.SessionIDs())
	requestsMu.Lock()
	assert.False(t, touchedOld)
	assert.Equal(t, []string{"replacement"}, removed)
	requestsMu.Unlock()
	require.NoError(t, agenttest.SendInputForSession(a, "cascade", "continue here", nil))
	assert.True(t, sent.Load())
}

type delayedCompactionSink struct {
	agent.ProviderServices
	entered chan struct{}
	release <-chan struct{}
}

type delayedCompactionPublication struct {
	agent.TranscriptPublication
	sink *delayedCompactionSink
}

type delayedCompactionOwner struct {
	agent.TranscriptOwner
	sink *delayedCompactionSink
}

func (s *delayedCompactionSink) CaptureMessage(content agent.MessageContent, span agent.SpanInfo) agent.MessageContent {
	content = s.ProviderServices.CaptureMessage(content, span)
	if content.Publication != nil {
		content.Publication = delayedCompactionPublication{TranscriptPublication: content.Publication, sink: s}
	}
	return content
}

func (s *delayedCompactionSink) BroadcastSessionInfo(info map[string]any) {
	s.waitBeforeCompactionStart(info)
	s.ProviderServices.BroadcastSessionInfo(info)
}

func (s *delayedCompactionSink) waitBeforeCompactionStart(info map[string]any) {
	if info[contracts.SessionInfoKeyCompaction] != nil {
		s.entered <- struct{}{}
		<-s.release
	}
}

func (p delayedCompactionPublication) Owner() agent.TranscriptOwner {
	return delayedCompactionOwner{TranscriptOwner: p.TranscriptPublication.Owner(), sink: p.sink}
}

func (o delayedCompactionOwner) PublishSessionInfo(info map[string]any) bool {
	o.sink.waitBeforeCompactionStart(info)
	return o.TranscriptOwner.PublishSessionInfo(info)
}

func TestAntigravityRetiredCompactionCannotPublishToReplacement(t *testing.T) {
	a, sink := testAgent(t)
	a.sink.AdoptNativeSession(a.root.id)
	release, unblock := newTestGate(t)
	old := a.root
	var gated *delayedCompactionSink
	old.sink = agent.DecorateProviderServices(old.sink, func(direct agent.ProviderServices) agent.ProviderServices {
		gated = &delayedCompactionSink{ProviderServices: direct, entered: make(chan struct{}, 1), release: release}
		return gated
	})
	done := make(chan error, 1)
	go func() {
		update := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{compactInputStep("execution")})
		done <- a.applyUpdate(old, update, false)
	}()
	receiveTestValue(t, gated.entered)
	a.Mu.Lock()
	a.generation++
	a.installRoot("replacement", false)
	a.Mu.Unlock()
	a.sink.AdoptNativeSession("replacement")
	a.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyCompaction: nil})
	unblock()
	require.NoError(t, receiveTestValue(t, done))
	assert.Equal(t, []any{nil}, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction))
}

type compactionNoticeSessionSink struct {
	agent.ProviderServices
	sessionIDs []string
}

func (s *compactionNoticeSessionSink) PersistLeapMuxNotification(info map[string]any) {
	s.sessionIDs = append(s.sessionIDs, s.MessageSessionID())
	s.ProviderServices.PersistLeapMuxNotification(info)
}

func (s *compactionNoticeSessionSink) PersistWorkerNotification(content agent.MessageContent) (bool, error) {
	s.sessionIDs = append(s.sessionIDs, content.AgentSessionID)
	return s.ProviderServices.PersistWorkerNotification(content)
}

func TestAntigravityRetiredCompactionOutcomeKeepsItsSession(t *testing.T) {
	a, _ := testAgent(t)
	old := a.root
	a.sink.AdoptNativeSession(old.id)
	var sink *compactionNoticeSessionSink
	old.sink = agent.DecorateProviderServices(old.sink, func(direct agent.ProviderServices) agent.ProviderServices {
		sink = &compactionNoticeSessionSink{ProviderServices: direct}
		return sink
	})
	a.beginManualCompaction(old, "execution")
	a.Mu.Lock()
	a.generation++
	a.installRoot("replacement", false)
	a.Mu.Unlock()
	a.sink.AdoptNativeSession("replacement")
	a.endManualCompaction(old, providerkit.CompactionEndAborted)
	assert.Equal(t, []string{old.id}, sink.sessionIDs)
}

func TestAntigravityIdleInterruptDoesNotLatchInterruptedFlagAndRollbackUsesGen(t *testing.T) {
	t.Parallel()

	t.Run("idle interrupt leaves interrupted flag false and closes idle non-background tool", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := rpcTestAgent(t)
		cmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"cmd-1"}},"runCommand":{"command":"sleep 30"}}`)
		feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{cmd}))
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
		require.Empty(t, sink.ClosedSpans())

		var preserved bool
		require.NoError(t, a.Interrupt(agent.StopContext{}.WithPreserveOpenSpans(func() { preserved = true })))
		assert.False(t, a.root.interrupted, "idle interrupt must not latch root.interrupted for Turn 2")
		assert.False(t, preserved)
		assert.Contains(t, sink.ClosedSpans(), "cmd-1")
		assert.Contains(t, sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, sink.ProgressUpdates(), agent.ResetProgress())
	})

	t.Run("idle interrupt with background task sets PreserveOpenSpans and preserves background tail", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := rpcTestAgent(t)
		a.root.background["shell"] = backgroundTask{rowKey: "shell", stepIndex: 4}

		var preserved bool
		require.NoError(t, a.Interrupt(agent.StopContext{}.WithPreserveOpenSpans(func() { preserved = true })))
		assert.True(t, preserved, "live background shell must set PreserveOpenSpans on idle interrupt")
		assert.NotContains(t, sink.TurnLifecycle(), "reset_spans")
		assert.NotContains(t, sink.ProgressUpdates(), agent.ResetProgress())
		assert.Contains(t, sink.ProgressUpdates(), agent.ResetModelProgress())
	})

	t.Run("failed active cancel rolls back interrupted flag using interruptGen", func(t *testing.T) {
		t.Parallel()
		a, _ := testAgent(t)
		endpoint, err := providerkit.NewHTTPEndpoint("http://127.0.0.1:1", nil)
		require.NoError(t, err)
		t.Cleanup(endpoint.Close)
		a.rpc = antigravityRPC{endpoint: endpoint, timeout: time.Second}
		a.beginTurn(a.root)
		err = a.Interrupt(agent.StopContext{})
		require.Error(t, err)
		assert.False(t, a.root.interrupted, "failed cancel must roll back root.interrupted")
	})

	t.Run("stale failed cancel does not roll back newer concurrent cancel", func(t *testing.T) {
		t.Parallel()
		a, _ := testAgent(t)
		var calls atomic.Int32
		firstEntered := make(chan struct{})
		releaseFirst, unblockFirst := newTestGate(t)
		a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, languageServerService+"CancelCascadeInvocation", r.URL.Path)
			if calls.Add(1) == 1 {
				close(firstEntered)
				<-releaseFirst
				http.Error(w, "stale cancel failed", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		})
		a.beginTurn(a.root)

		firstErr := make(chan error, 1)
		go func() {
			firstErr <- a.Interrupt(agent.StopContext{})
		}()
		receiveTestValue(t, firstEntered)

		require.NoError(t, a.Interrupt(agent.StopContext{}))
		unblockFirst()
		require.Error(t, receiveTestValue(t, firstErr))

		a.Mu.Lock()
		interrupted := a.root.interrupted
		gen := a.root.interruptGen
		a.Mu.Unlock()
		assert.True(t, interrupted, "stale failed cancel must preserve root.interrupted set by a newer concurrent cancel")
		assert.Equal(t, uint64(2), gen)
	})

	t.Run("concurrent idle interrupt and stream update serialize without racing or duplicate rows", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := rpcTestAgent(t)
		cmd := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"id":"cmd-race-0"}},"runCommand":{"command":"sleep 30"}}`)
		feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{cmd}))
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})

		doneStep := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_RUN_COMMAND","status":"CORTEX_STEP_STATUS_DONE","metadata":{"toolCall":{"id":"cmd-race-0"}},"runCommand":{"command":"sleep 30"}}`)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			assert.NoError(t, a.Interrupt(agent.StopContext{}))
		}()
		go func() {
			defer wg.Done()
			assert.NoError(t, a.applyUpdate(a.root, updateWithSteps(cascadeStatusIdle, []int{0}, []json.RawMessage{doneStep}), false))
		}()
		wg.Wait()

		closingCount := 0
		for _, msg := range sink.Messages() {
			if msg.SpanID == "cmd-race-0" && msg.Closing {
				closingCount++
			}
		}
		assert.Equal(t, 1, closingCount, "concurrent idle interrupt and step completion must persist exactly one closing row")
	})
}

// The slash command list tries a failed read again on the agent's clock, so
// one failed read at the start does not leave every typed skill command plain
// text. A read that keeps failing keeps the list that the agent holds.
func TestAntigravityLoadSlashCommandsRetriesAFailedRead(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		failures int32
		waits    []time.Duration
		listed   bool
	}{
		{name: "a second read succeeds", failures: 1, waits: []time.Duration{100 * time.Millisecond}, listed: true},
		{name: "every read fails", failures: languageServerReadAttempts, waits: []time.Duration{100 * time.Millisecond, 200 * time.Millisecond}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			a, _ := testAgent(t)
			a.slashCommands = listedSlashCommands(t, compactCommandInfo)
			var reads atomic.Int32
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, languageServerService+"GetSlashCommands", r.URL.Path)
				if reads.Add(1) <= scenario.failures {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"message":"busy"}`))
					return
				}
				_, _ = w.Write([]byte(`{"commands":[{"info":` + swarmCommandInfo + `}]}`))
			})
			clock := testutil.NewQuartzMock(t)
			a.clock = clock
			newTimer, _ := testutil.NewTimerTraps(t, clock, antigravityStreamReconnectTimerTag)
			ctx := testutil.DeadlineContext(t)
			done := make(chan struct{})
			go func() {
				defer close(done)
				a.loadSlashCommands(t.Context())
			}()
			var waits []time.Duration
			for range scenario.waits {
				delay := testutil.WaitForTimer(t, ctx, newTimer)
				waits = append(waits, delay)
				clock.Advance(delay).MustWait(ctx)
			}
			receiveTestValue(t, done)

			assert.Equal(t, scenario.waits, waits)
			assert.Equal(t, min(scenario.failures+1, languageServerReadAttempts), reads.Load())
			a.Mu.Lock()
			defer a.Mu.Unlock()
			info, _, matched := a.slashCommand("/swarm build it")
			_, compactListed := a.listedSlashCommandLocked(antigravityCompactCommand, "")
			if scenario.listed {
				require.True(t, matched, "the typed skill command runs")
				assert.JSONEq(t, swarmCommandInfo, string(info))
				assert.False(t, compactListed, "the new list replaces the old one")
			} else {
				assert.False(t, matched)
				assert.True(t, compactListed, "a read that keeps failing keeps the old list")
			}
		})
	}
}

func TestSwarmModeUsesOnlyTheNativeSkillForOrdinaryPrompts(t *testing.T) {
	t.Parallel()
	const shadow = `{"name":"swarm","type":"SLASH_COMMAND_TYPE_SKILL","definitionPath":"/repo/.agents/skills/swarm/SKILL.md"}`
	for _, tc := range []struct {
		name, content, mode, command string
		listed                       []string
	}{
		{"ordinary", "work", "", swarmCommandInfo, []string{shadow, swarmCommandInfo}},
		{"project skill alone", "work", "", "", []string{shadow}},
		{"no skills", "work", "", "", nil},
		{"explicit command", "/plan work", "", planCommandInfo, []string{planCommandInfo, swarmCommandInfo}},
		{"Plan mode", "work", contracts.AntigravityModePlan, planCommandInfo, []string{planCommandInfo, swarmCommandInfo}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, requests := slashCommandTestAgent(t, tc.listed...)
			a.swarm = true
			a.mode = tc.mode
			err := agenttest.SendInput(a, tc.content, nil)
			if tc.command == "" {
				require.ErrorContains(t, err, "native swarm skill")
				assert.Empty(t, requests("SendUserCascadeMessage"))
				return
			}
			require.NoError(t, err)
			request, items := sentMessage(t, requests)
			assert.JSONEq(t, `[`+commandItem(tc.command)+`,{"text":" work"}]`, items)
			if tc.content == "work" {
				assert.NotEmpty(t, request["clientMessageId"])
			}
		})
	}
}

func TestSwarmModeKeepsTheLastExplicitChoice(t *testing.T) {
	t.Parallel()
	a, requests := slashCommandTestAgent(t, swarmCommandInfo)
	const key = contracts.AntigravityOptionSwarmMode
	for _, value := range []string{"true", "", "invalid"} {
		result := a.UpdateSettings(map[string]string{key: value})
		assert.Equal(t, "true", result.ConfirmedOptions()[key])
	}
	a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.AntigravityModeDefault})
	require.NoError(t, agenttest.SendInput(a, "work", nil))
	_, items := sentMessage(t, requests)
	assert.JSONEq(t, `[`+commandItem(swarmCommandInfo)+`,{"text":" work"}]`, items)
}

func TestSwarmRejectsProjectBuiltinSuffix(t *testing.T) {
	t.Parallel()
	a := &Agent{slashCommands: []listedSlashCommand{{Name: "swarm", Type: "SLASH_COMMAND_TYPE_SKILL", Info: json.RawMessage(`{"definitionPath":"/project/builtin/skills/native_swarm/SKILL.md"}`)}}}
	_, err := a.swarmCommandLocked()
	require.Error(t, err)
}

func TestSwarmCatalogDistinguishesMissingUnavailableAndPlan(t *testing.T) {
	t.Parallel()
	a, _ := slashCommandTestAgent(t)
	const key = contracts.AntigravityOptionSwarmMode
	group := func() *leapmuxv1.AvailableOptionGroup {
		for _, g := range a.OptionGroups() {
			if g.Id == key {
				return g
			}
		}
		return nil
	}
	assert.Nil(t, group())
	a.slashDiscoveryFailed = true
	require.NotNil(t, group())
	assert.False(t, group().Mutable, "a failed probe cannot confirm a new selection")
	assert.NotEmpty(t, group().ReadOnlyReason)
	a.swarm = true
	assert.True(t, group().Mutable, "the user can turn off a saved choice")
	a.slashDiscoveryFailed = false
	assert.Contains(t, group().Label, "unavailable")
	a.slashCommands = listedSlashCommands(t, swarmCommandInfo)
	a.mode = contracts.AntigravityModePlan
	assert.Contains(t, group().Label, "paused")
}

func TestSwarmCatalogRestoresLauncherDefaults(t *testing.T) {
	t.Parallel()
	a, _ := testAgent(t)
	a.root = nil
	groups := a.OptionGroups()
	var found bool
	for _, group := range groups {
		if group.Id == contracts.AntigravityOptionSwarmMode {
			found = true
		}
	}
	assert.True(t, found)
	reg, err := agent.NewRegistry(Registration())
	require.NoError(t, err)
	paused := swarmGroup(true)
	paused.Label = "Swarm (paused in Plan mode)"
	clean := reg.SanitizeProviderOptionCatalog(Registration().Provider, []*leapmuxv1.AvailableOptionGroup{paused})
	require.Len(t, clean, 1)
	assert.Equal(t, "Swarm", clean[0].Label)
}

func TestSwarmRecoversMissingServerPath(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	a.swarm = true
	a.slashDiscoveryFailed = true
	dir := t.TempDir()
	path := filepath.Join(dir, "builtin", "skills", "native_swarm", "SKILL.md")
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "GetServerConfiguration":
			_ = json.NewEncoder(w).Encode(map[string]any{"config": map[string]string{"appDataDir": dir}})
		case languageServerService + "GetSlashCommands":
			_ = json.NewEncoder(w).Encode(map[string]any{"commands": []any{map[string]any{"info": map[string]string{"name": "swarm", "type": "SLASH_COMMAND_TYPE_SKILL", "definitionPath": path}}}})
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	require.NoError(t, agenttest.SendInput(a, "work", nil))
	assert.Positive(t, sink.SettingsRefreshCount())
}
