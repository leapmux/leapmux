//go:build unix

package copilot

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/require"
)

// startCopilotConnectionForTest runs the three startup calls in the order
// startNativeCopilot runs them: launch the process, start the reader, then verify the
// protocol. The agent splits them so it can adopt the connection before the reader
// reaches it, and a test that needs a running connection needs all three.
func startCopilotConnectionForTest(t *testing.T, opts agent.Options, handle providerkit.LineHandler) (*copilotConnection, error) {
	t.Helper()
	connection, err := startCopilotConnection(t.Context(), opts)
	if err != nil {
		return nil, err
	}
	connection.startReading(handle, nil)
	if err := connection.verifyNativeProtocol(opts); err != nil {
		return nil, err
	}
	return connection, nil
}

func TestCopilotNativeConnection(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE", ArgsFile: argsFile, ForwardArgs: true,
	})
	notifications := make(chan []byte, 1)
	connection, err := startCopilotConnectionForTest(t, agent.Options{
		AgentID: "copilot-native", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		APITimeout: time.Second,
	}, func(line *providerkit.ParsedLine) { notifications <- line.Raw })
	require.NoError(t, err)
	t.Cleanup(func() { connection.Stop(); _ = connection.Wait() })
	args, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	require.Equal(t, "--server --stdio --sync-session=off", strings.TrimSpace(string(args)))
	result, err := connection.SendRequest("probe.echo", json.RawMessage(`{"text":"한글"}`), time.Second)
	require.NoError(t, err)
	require.JSONEq(t, `{"text":"한글"}`, string(result))
	for _, value := range []string{
		`{"kind":"completed","message":"Switched to interactive mode."}`,
		`{"code":429,"message":"This is tool output, not a protocol error."}`,
		`null`, `false`, `0`, `""`,
	} {
		result, err := connection.SendRequest("probe.echo", json.RawMessage(value), time.Second)
		require.NoError(t, err, value)
		require.JSONEq(t, value, string(result))
	}
	select {
	case raw := <-notifications:
		require.Equal(t, " {\"jsonrpc\":\"2.0\",\"method\":\"probe.notification\", \"params\":{\"counter\":9007199254740993}} ", string(raw))
	case <-time.After(time.Second):
		t.Fatal("The connection lost a native notification during startup")
	}
}

func TestCopilotNativeConnectionRejectsAnUnknownProtocol(t *testing.T) {
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE", Env: []string{"LEAPMUX_TEST_COPILOT_PROTOCOL=99"},
	})
	_, err := startCopilotConnectionForTest(t, agent.Options{
		AgentID: "copilot-native", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		APITimeout: time.Second,
	}, func(*providerkit.ParsedLine) {})
	require.ErrorContains(t, err, "protocol 99")
}

func TestHelperCopilotNativeConnection(t *testing.T) {
	if os.Getenv("LEAPMUX_TEST_COPILOT_NATIVE") != "1" {
		return
	}
	if slices.Contains(os.Args, "--no-remote") {
		_, _ = fmt.Fprintln(os.Stderr, "error: --no-remote was removed. Use /remote off in a session; manage incoming connections in /environments.")
		os.Exit(1)
	}
	reader := bufio.NewReader(os.Stdin)
	headers := textproto.NewReader(reader)
	send := func(raw []byte) {
		_, err := fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n", len(raw))
		require.NoError(t, err)
		_, err = os.Stdout.Write(raw)
		require.NoError(t, err)
	}
	// effort is the session's effort override, as Copilot stores it. The runtime holds
	// none until a session states one, and session.model.switchTo with a null
	// reasoningEffort clears it.
	var sessionID, model, effort string
	// LEAPMUX_TEST_COPILOT_DEFAULT_EFFORT is the level that session.model.getCurrent
	// reports while the session holds no override. Unset, getCurrent reports no level.
	// Copilot 1.0.105 states that getCurrent reports "the level currently applied, when
	// one is set", and a test covers both readings.
	defaultEffort := os.Getenv("LEAPMUX_TEST_COPILOT_DEFAULT_EFFORT")
	// LEAPMUX_TEST_COPILOT_SECOND_MODEL_DEFAULT_EFFORT is that level for the second model,
	// so a test can tell the default of one model from the default of the other.
	secondDefaultEffort := os.Getenv("LEAPMUX_TEST_COPILOT_SECOND_MODEL_DEFAULT_EFFORT")
	var delayedSendID json.RawMessage
	sendCount := 0
	createCount := 0
	replacementFailure := os.Getenv("LEAPMUX_TEST_COPILOT_REPLACEMENT_FAILURE")
	mode, permissionMode := "interactive", "manual"
	// Copilot 1.0.87 refuses `assisted` at session.permissions.setMode, with
	// `{"success":false}`, unless the session was created or resumed with the
	// AUTO_APPROVAL feature flag on. This switch models that gate.
	requireApprovalFlag := os.Getenv("LEAPMUX_TEST_COPILOT_REQUIRE_APPROVAL_FLAG") == "1"
	approvalFlag := false
	// A runtime can refuse a permission mode although the session sent the flag. The
	// runtime's own `defaultPermissionMode` setting says that `assisted` is "ignored when
	// it is off or policy blocks auto-approval", so a policy refuses it for every flag.
	//
	//   - LEAPMUX_TEST_COPILOT_REFUSE_MODE lists the refused permission modes, separated
	//     by commas.
	//   - LEAPMUX_TEST_COPILOT_REFUSE_FROM_OPEN gives the first opened session that
	//     refuses it. A session.create or session.resume opens a session, and the first
	//     one is 1. The default is 1.
	//   - LEAPMUX_TEST_COPILOT_REFUSAL=error refuses with a JSON-RPC error, the frame that
	//     the runtime sends for a word that it does not know. Any other value refuses with
	//     `{"success":false}`, the frame of Copilot 1.0.87.
	var refusedModes []string
	if value := os.Getenv("LEAPMUX_TEST_COPILOT_REFUSE_MODE"); value != "" {
		refusedModes = strings.Split(value, ",")
	}
	refuseFromOpen := 1
	if value := os.Getenv("LEAPMUX_TEST_COPILOT_REFUSE_FROM_OPEN"); value != "" {
		parsed, parseErr := strconv.Atoi(value)
		require.NoError(t, parseErr)
		refuseFromOpen = parsed
	}
	refusalAsError := os.Getenv("LEAPMUX_TEST_COPILOT_REFUSAL") == "error"
	openedSessions := 0
	// LEAPMUX_TEST_COPILOT_FAIL_PERMISSION_READS_AFTER=<n> makes every read of the
	// permission mode after the first n reads fail with a JSON-RPC error.
	failPermissionReadsAfter := 0
	if value := os.Getenv("LEAPMUX_TEST_COPILOT_FAIL_PERMISSION_READS_AFTER"); value != "" {
		parsed, parseErr := strconv.Atoi(value)
		require.NoError(t, parseErr)
		failPermissionReadsAfter = parsed
	}
	permissionReads := 0
	// LEAPMUX_TEST_COPILOT_INITIAL_PERMISSION_MODE gives the mode that each opened session
	// starts in. The default is `manual`, the mode that Copilot 1.0.87 starts in. The
	// runtime setting `defaultPermissionMode` can start a session in another mode.
	initialPermissionMode := "manual"
	if value := os.Getenv("LEAPMUX_TEST_COPILOT_INITIAL_PERMISSION_MODE"); value != "" {
		initialPermissionMode = value
	}
	sendError := func(id json.RawMessage, message string) {
		frame, marshalErr := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32603, "message": message},
		})
		require.NoError(t, marshalErr)
		send(frame)
	}
	// The fake runtime's autopilot objective. An empty objective means none, which
	// getState reports as a null state.
	goal := fakeCopilotObjective{}
	releasedInterests := 0
	sessionClosed := false
	var lastControlValue json.RawMessage
	emitIdle := func() {
		raw, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "method": "session.event",
			"params": map[string]any{"sessionId": sessionID, "event": map[string]any{"type": "session.idle", "data": map[string]any{}}},
		})
		require.NoError(t, err)
		send(raw)
	}
	for {
		if next, err := reader.Peek(1); err == nil && next[0] == '{' {
			_, _ = fmt.Fprintln(os.Stderr, "The native probe rejects the ACP transport")
			os.Exit(2)
		}
		header, err := headers.ReadMIMEHeader()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		length, err := strconv.Atoi(header.Get("Content-Length"))
		require.NoError(t, err)
		payload := make([]byte, length)
		_, err = io.ReadFull(reader, payload)
		require.NoError(t, err)
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		require.NoError(t, json.Unmarshal(payload, &request))
		if path := os.Getenv("LEAPMUX_TEST_COPILOT_SESSION_REQUESTS"); path != "" {
			file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			require.NoError(t, err)
			_, err = fmt.Fprintln(file, string(payload))
			require.NoError(t, err)
			require.NoError(t, file.Close())
		}
		result := request.Params
		if request.Method == "status.get" {
			send([]byte(" {\"jsonrpc\":\"2.0\",\"method\":\"probe.notification\", \"params\":{\"counter\":9007199254740993}} "))
			protocol := copilotNativeProtocolVersion
			if value := os.Getenv("LEAPMUX_TEST_COPILOT_PROTOCOL"); value != "" {
				protocol, err = strconv.Atoi(value)
				require.NoError(t, err)
			}
			result = json.RawMessage(fmt.Sprintf(`{"version":"probe","protocolVersion":%d}`, protocol))
		} else if request.Method == "session.create" || request.Method == "session.resume" {
			if request.Method == "session.create" {
				createCount++
			}
			if createCount > 1 && (replacementFailure == "create" && request.Method == "session.create" || replacementFailure == "restore" && request.Method == "session.resume") {
				send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"The session could not open"}}`, request.ID)))
				continue
			}
			// The real runtime refuses to resume a session its store never recorded,
			// which is every session that ran no model turn. See CP-012.
			if request.Method == "session.resume" && os.Getenv("LEAPMUX_TEST_COPILOT_UNRESUMABLE") != "" {
				send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"Request session.resume failed with message: Failed to load session events: Session not found"}}`, request.ID)))
				continue
			}
			var params struct {
				SessionID   string                   `json:"sessionId"`
				Model       string                   `json:"model"`
				Inference   copilotInferenceOptions  `json:"inference"`
				Experiments copilotExperimentOptions `json:"experiments"`
			}
			require.NoError(t, json.Unmarshal(request.Params, &params))
			require.NotEmpty(t, params.SessionID)
			openedSessions++
			sessionID, model, effort = params.SessionID, params.Model, params.Inference.ReasoningEffort
			// LEAPMUX_TEST_COPILOT_RESUMED_EFFORT is the override that a resumed session's
			// journal restores when the resume states no effort.
			if resumed := os.Getenv("LEAPMUX_TEST_COPILOT_RESUMED_EFFORT"); request.Method == "session.resume" && effort == "" {
				effort = resumed
			}
			approvalFlag = params.Experiments.Flags["AUTO_APPROVAL"]
			mode, permissionMode = "interactive", initialPermissionMode
			if os.Getenv("LEAPMUX_TEST_COPILOT_RESUME_OUTPUT") == "true" {
				for _, text := range []string{"first", "second"} {
					frame, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "session.event", "params": map[string]any{
						"sessionId": sessionID,
						"event":     map[string]any{"type": "assistant.message", "data": map[string]any{"messageId": text, "content": text}},
					}})
					require.NoError(t, err)
					send(frame)
				}
			}
			if replacement := os.Getenv("LEAPMUX_TEST_COPILOT_SESSION_RETURN_ID"); replacement != "" {
				params.SessionID = replacement
			}
			if os.Getenv("LEAPMUX_TEST_COPILOT_SESSION_NO_ID") == "true" {
				result = json.RawMessage(`{}`)
			} else {
				result, err = json.Marshal(map[string]any{"sessionId": params.SessionID})
				require.NoError(t, err)
			}
		} else if request.Method == "sessions.close" {
			sessionClosed = true
			result = json.RawMessage(`{"closed":true}`)
		} else if request.Method == "probe.interests" {
			result, err = json.Marshal(map[string]any{"released": releasedInterests, "closed": sessionClosed})
			require.NoError(t, err)
		} else if request.Method == "probe.lastControlValue" {
			result, err = json.Marshal(map[string]any{"value": string(lastControlValue)})
			require.NoError(t, err)
		} else if request.Method == "probe.externalModelChange" {
			// A `/model` command in the composer: the runtime pins the level and reports
			// the change with its own source, not `sdk`.
			var params struct {
				Effort string `json:"effort"`
			}
			require.NoError(t, json.Unmarshal(request.Params, &params))
			effort = params.Effort
			event, marshalErr := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "session.event", "params": map[string]any{
				"sessionId": sessionID,
				"event": map[string]any{"type": "session.model_change", "data": map[string]any{
					"newModel": model, "reasoningEffort": effort, "source": "model_command",
				}},
			}})
			require.NoError(t, marshalErr)
			send(event)
			result = json.RawMessage(`{}`)
		} else if request.Method == "models.list" {
			result = json.RawMessage(`{"models":[{"id":"probe-model","name":"Probe model","supportedReasoningEfforts":["low","medium","high"]}]}`)
		} else if request.Method == "session.options.update" && os.Getenv("LEAPMUX_TEST_COPILOT_REJECT_REASONING_SUMMARIES") != "" {
			send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"Reasoning summaries refused"}}`, request.ID)))
			continue
		} else if strings.HasPrefix(request.Method, "session.") {
			var params struct {
				SessionID        string          `json:"sessionId"`
				RequestID        string          `json:"requestId"`
				ModelID          string          `json:"modelId"`
				ReasoningEffort  string          `json:"reasoningEffort"`
				Mode             string          `json:"mode"`
				RequireAvailable bool            `json:"requireAvailable"`
				WorkingDirectory string          `json:"workingDirectory"`
				Result           json.RawMessage `json:"result"`
				Response         json.RawMessage `json:"response"`
			}
			require.NoError(t, json.Unmarshal(request.Params, &params))
			if request.Method != "session.suspend" {
				require.Equal(t, sessionID, params.SessionID)
			}
			var value any = map[string]any{}
			switch request.Method {
			case "session.model.list":
				switch os.Getenv("LEAPMUX_TEST_COPILOT_MODEL_LIST_MODE") {
				case "signed-out":
					send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"Not authenticated","data":{"errorType":"authentication"}}}`, request.ID)))
					continue
				case "malformed":
					value = map[string]any{"list": "not-an-array"}
				default:
					models := []map[string]any{{
						"id": "probe-model", "name": "Probe model",
						"capabilities": map[string]any{"supports": map[string]any{"reasoning_effort": []string{"low", "medium", "high"}}},
					}}
					// A test that switches the model gives a second model. It offers the same tiers,
					// or the ones that LEAPMUX_TEST_COPILOT_SECOND_MODEL_EFFORTS lists, separated by
					// commas. An empty list offers no tier.
					if second := os.Getenv("LEAPMUX_TEST_COPILOT_SECOND_MODEL"); second != "" {
						secondEfforts := []string{"low", "medium", "high"}
						if listed, set := os.LookupEnv("LEAPMUX_TEST_COPILOT_SECOND_MODEL_EFFORTS"); set {
							secondEfforts = slices.DeleteFunc(strings.Split(listed, ","), func(effort string) bool { return effort == "" })
						}
						models = append(models, map[string]any{
							"id": second, "name": "Second model",
							"capabilities": map[string]any{"supports": map[string]any{"reasoning_effort": secondEfforts}},
						})
					}
					value = map[string]any{"list": models}
				}
			case "session.model.getCurrent":
				current := map[string]any{"modelId": model}
				unpinned := defaultEffort
				if model != "" && model == os.Getenv("LEAPMUX_TEST_COPILOT_SECOND_MODEL") {
					unpinned = cmp.Or(secondDefaultEffort, defaultEffort)
				}
				if reported := cmp.Or(effort, unpinned); reported != "" {
					current["reasoningEffort"] = reported
				}
				value = current
			case "session.model.switchTo":
				if params.RequireAvailable && params.ModelID == "missing-model" {
					value = map[string]any{"status": "cancelled", "deferred": false, "modelId": model}
					break
				}
				// An absent reasoningEffort keeps the override, a null clears it, and a
				// string sets it.
				var fields map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(request.Params, &fields))
				requestedEffort, statesEffort := fields["reasoningEffort"]
				clearsEffort := statesEffort && string(requestedEffort) == "null"
				// LEAPMUX_TEST_COPILOT_REFUSE_EFFORT_CLEAR=1 cancels a switch that clears the
				// override, and the session keeps its model and its override.
				if clearsEffort && os.Getenv("LEAPMUX_TEST_COPILOT_REFUSE_EFFORT_CLEAR") == "1" {
					value = map[string]any{"status": "cancelled", "deferred": false, "modelId": model}
					break
				}
				switch {
				case clearsEffort:
					effort = ""
				case statesEffort:
					effort = params.ReasoningEffort
				}
				model = params.ModelID
				value = map[string]any{"status": "applied", "deferred": false}
			case "session.model.setReasoningEffort":
				effort = params.ReasoningEffort
				value = map[string]any{"reasoningEffort": effort}
			case "session.mode.get":
				value = mode
			case "session.mode.set":
				mode = params.Mode
				value = map[string]any{"status": "unchanged", "modelChanged": false}
			case "session.permissions.getMode":
				permissionReads++
				if failPermissionReadsAfter > 0 && permissionReads > failPermissionReadsAfter {
					sendError(request.ID, "Request session.permissions.getMode failed with message: The mode is unavailable.")
					continue
				}
				value = map[string]any{"mode": permissionMode}
			case "session.permissions.setMode":
				policyRefusal := slices.Contains(refusedModes, params.Mode) && openedSessions >= refuseFromOpen
				if policyRefusal && refusalAsError {
					sendError(request.ID, fmt.Sprintf("Request session.permissions.setMode failed with message: Unsupported permission mode `%s`.", params.Mode))
					continue
				}
				if policyRefusal || requireApprovalFlag && params.Mode == "assisted" && !approvalFlag {
					value = map[string]any{"success": false, "mode": permissionMode}
					break
				}
				permissionMode = params.Mode
				value = map[string]any{"success": true, "mode": permissionMode}
			case "session.send":
				sendCount++
				if rejection := os.Getenv("LEAPMUX_TEST_COPILOT_REJECT_INPUT"); rejection != "" {
					if rejection == "after-new-turn" {
						emitIdle()
						send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":%q,"event":{"type":"assistant.turn_start","data":{"turnId":"autonomous-turn"}}}}`, sessionID)))
					}
					send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"The input was rejected"}}`, request.ID)))
					continue
				}
				if os.Getenv("LEAPMUX_TEST_COPILOT_LATE_SEND_ERROR") == "1" && sendCount == 1 {
					delayedSendID = append(json.RawMessage(nil), request.ID...)
					emitIdle()
					continue
				}
				value = map[string]any{"messageId": "delivered-message"}
			case "session.history.compact":
				if os.Getenv("LEAPMUX_TEST_COPILOT_COMPACTION_OUTCOME") == "pending" {
					continue
				}
				if os.Getenv("LEAPMUX_TEST_COPILOT_COMPACTION_OUTCOME") == "rpc-error" {
					send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"The summary failed"}}`, request.ID)))
					continue
				}
				if os.Getenv("LEAPMUX_TEST_COPILOT_COMPACTION_OUTCOME") == "invalid-result" {
					value = map[string]any{}
					break
				}
				if os.Getenv("LEAPMUX_TEST_COPILOT_COMPACTION_OUTCOME") == "refused" {
					value = map[string]any{"success": false, "tokensRemoved": 0, "messagesRemoved": 0}
					break
				}
				value = map[string]any{"success": true, "tokensRemoved": 4, "messagesRemoved": 1}
			case "session.eventLog.registerInterest":
				if createCount > 1 && (replacementFailure == "subscription" || replacementFailure == "restore") {
					replacementFailure = map[string]string{"subscription": "", "restore": "restore"}[replacementFailure]
					send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"The control subscription failed"}}`, request.ID)))
					continue
				}
				value = map[string]any{"handle": "interest-" + string(request.ID)}
			case "session.mcp.executeSampling":
				action := os.Getenv("LEAPMUX_TEST_COPILOT_SAMPLING_ACTION")
				if action == "" {
					action = "success"
				}
				value = map[string]any{"action": action}
				if action == "missing-result" {
					value = map[string]any{"action": "success"}
				}
				if action == "malformed" {
					value = map[string]any{"action": 7}
				}
				if action == "success" {
					value = map[string]any{"action": action, "result": map[string]any{
						"role": "assistant", "content": map[string]any{"type": "text", "text": "SAMPLED"}, "model": "mock-model",
					}}
				}

			case "session.permissions.handlePendingPermissionRequest", "session.ui.handlePendingUserInput", "session.ui.handlePendingExitPlanMode", "session.ui.handlePendingElicitation", "session.ui.handlePendingAutoModeSwitch", "session.ui.handlePendingSampling":
				lastControlValue = append(json.RawMessage(nil), params.Result...)
				switch os.Getenv("LEAPMUX_TEST_COPILOT_CONTROL_OUTCOME") {
				case "timeout":
					continue
				case "missing-receipt":
					send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"unrelated":true}}`, request.ID)))
					continue
				case "protocol-error":
					send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"The response is invalid"}}`, request.ID)))
					continue
				}
				accepted := os.Getenv("LEAPMUX_TEST_COPILOT_CONTROL_REJECT") != "1"
				value = map[string]any{"success": accepted}
				// LEAPMUX_TEST_COPILOT_CONTROL_UNREPORTED accepts the answer and
				// reports no completion of the request, so only the receipt tells the
				// agent that Copilot took the answer.
				if accepted && os.Getenv("LEAPMUX_TEST_COPILOT_CONTROL_UNREPORTED") != "1" {
					kind := map[string]string{
						"session.permissions.handlePendingPermissionRequest": "permission.completed",
						"session.ui.handlePendingUserInput":                  "user_input.completed",
						"session.ui.handlePendingExitPlanMode":               "exit_plan_mode.completed",
						"session.ui.handlePendingElicitation":                "elicitation.completed",
						"session.ui.handlePendingAutoModeSwitch":             "auto_mode_switch.completed",
						"session.ui.handlePendingSampling":                   "sampling.completed",
					}[request.Method]
					event, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "session.event", "params": map[string]any{"sessionId": sessionID, "event": map[string]any{"type": kind, "data": map[string]any{"requestId": params.RequestID}}}})
					require.NoError(t, err)
					send(event)
				}
				// An approved plan ends the Plan session mode, and the runtime reports that
				// change itself. A session log of Copilot records `session.mode_changed` right
				// before the end of the approved exit_plan_mode call, and no
				// `session.permissions_changed`: the permission mode stays as it is.
				var plan struct {
					Approved bool `json:"approved"`
				}
				if request.Method == "session.ui.handlePendingExitPlanMode" && accepted && mode == "plan" &&
					json.Unmarshal(params.Response, &plan) == nil && plan.Approved {
					mode = "interactive"
					event, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "session.event", "params": map[string]any{
						"sessionId": sessionID,
						"event":     map[string]any{"type": "session.mode_changed", "data": map[string]any{"previousMode": "plan", "newMode": mode}},
					}})
					require.NoError(t, err)
					send(event)
				}
			case "session.abort", "session.suspend":
				emitIdle()
			case "session.permissions.locations.resolve":
				if os.Getenv("LEAPMUX_TEST_COPILOT_NO_LOCATION") == "1" {
					value = map[string]any{"locationKey": ""}
					break
				}
				value = map[string]any{"locationKey": "location-" + params.WorkingDirectory, "locationType": "project"}
			case "session.eventLog.releaseInterest":
				releasedInterests++
				value = map[string]any{"released": true}
			case "session.commands.list":
				if raw := os.Getenv("LEAPMUX_TEST_COPILOT_COMMANDS_LIST"); raw != "" {
					value = json.RawMessage(raw)
				}
			case "session.commands.invoke":
				value = invokeFakeCopilotCommand(t, request.Params, &goal)
			case "session.autopilotObjective.getState":
				if goal.objective == "" {
					value = map[string]any{"state": nil}
					break
				}
				value = map[string]any{"state": map[string]any{
					"id": 1, "objective": goal.objective, "status": goal.status, "turnCount": goal.turns,
				}}
			case "session.shutdown":
				value = map[string]any{}
			case "session.workspaces.deleteAutopilotObjective":
				if os.Getenv("LEAPMUX_TEST_COPILOT_GOAL_CLEAR_SURVIVES") != "1" {
					goal = fakeCopilotObjective{}
				}
				value = map[string]any{"deleted": true}
			}
			result, err = json.Marshal(value)
			require.NoError(t, err)
		}
		send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, request.ID, result)))
		if request.Method == "session.send" && len(delayedSendID) > 0 {
			send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"The first input was rejected"}}`, delayedSendID)))
			delayedSendID = nil
		}
	}
	os.Exit(0)
}

// fakeCopilotObjective is the autopilot objective the fake runtime stores.
type fakeCopilotObjective struct {
	objective string
	status    string
	turns     int
}

// invokeFakeCopilotCommand models the autopilot command that CP-002 and CP-003
// verified against Copilot 1.0.83:
//
//   - `off` pauses the stored objective and returns a completion.
//   - `on` changes the mode only, and leaves a paused objective paused.
//   - `--max-ai-credits <N>` resumes a paused objective and returns the prompt effect.
//   - `-- <text>` sets that literal objective and returns the prompt effect.
func invokeFakeCopilotCommand(t *testing.T, params json.RawMessage, goal *fakeCopilotObjective) any {
	t.Helper()
	var command struct {
		Name  string `json:"name"`
		Input string `json:"input"`
	}
	require.NoError(t, json.Unmarshal(params, &command))
	require.Equal(t, "autopilot", command.Name)
	switch {
	case command.Input == "off":
		if goal.objective != "" {
			goal.status = "paused"
		}
		return map[string]any{"kind": "completed", "message": "Autopilot is off."}
	case command.Input == "on":
		return map[string]any{"kind": "completed", "message": "Autopilot is on."}
	case strings.HasPrefix(command.Input, "--max-ai-credits"):
		if goal.objective == "" {
			return map[string]any{"kind": "text", "text": "There is no objective to resume."}
		}
		goal.status = "active"
		goal.turns++
		return map[string]any{"kind": "agent-prompt", "prompt": "Continue the objective.", "displayPrompt": "Continue"}
	default:
		goal.objective = strings.TrimPrefix(command.Input, "-- ")
		goal.status = "active"
		goal.turns = 0
		return map[string]any{"kind": "agent-prompt", "prompt": "Pursue: " + goal.objective, "displayPrompt": goal.objective}
	}
}

// The agent adopts its connection between the launch and the reader, because the reader
// reaches the agent through that field. This test pins the half that makes the window
// real: startCopilotConnection delivers nothing until startReading runs, so nothing can
// reach a field the caller has not assigned yet.
func TestCopilotNativeConnectionDeliversNothingBeforeItsReaderStarts(t *testing.T) {
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE",
	})
	opts := agent.Options{
		AgentID: "copilot-native", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		APITimeout: time.Second,
	}
	connection, err := startCopilotConnection(t.Context(), opts)
	require.NoError(t, err)
	t.Cleanup(func() { connection.Stop(); _ = connection.Wait() })

	// The runtime answers, but no goroutine reads its answer yet.
	_, err = connection.SendRequest("status.get", json.RawMessage(`{}`), 200*time.Millisecond)
	require.Error(t, err, "a connection with no reader delivers no response")

	delivered := make(chan []byte, 8)
	connection.startReading(func(line *providerkit.ParsedLine) { delivered <- line.Raw }, nil)
	require.NoError(t, connection.verifyNativeProtocol(opts))
	select {
	case <-delivered:
	case <-time.After(time.Second):
		t.Fatal("the reader delivered no frame after it started")
	}
}
