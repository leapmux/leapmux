package qoder

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir/agentdirtest"
)

func TestSDKInputRoutesSessionFrames(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"user input", `{"type":"user","message":{"role":"user","content":"hello"}}`, "session-1"},
		{"session control", `{"type":"control_request","request_id":"r","request":{"subtype":"interrupt"}}`, "session-1"},
		{"control answer", `{"type":"control_response","response":{"request_id":"r","subtype":"success","response":{}}}`, "session-1"},
		{"explicit session", `{"type":"control_response","session_id":"child-session","response":{"request_id":"r","subtype":"success","response":{}}}`, "child-session"},
		{"daemon control", `{"type":"control_request","request_id":"r","request":{"subtype":"daemon.get_usage_info"}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _, stdin := newGoalAgent(t)
			require.NoError(t, a.SendRawInput(agent.RawInput{Data: []byte(tc.raw)}))
			var frame map[string]json.RawMessage
			require.NoError(t, json.Unmarshal([]byte(stdin.String()), &frame))
			if tc.want == "" {
				assert.NotContains(t, frame, "session_id")
			} else {
				assert.JSONEq(t, `"`+tc.want+`"`, string(frame["session_id"]))
			}
			var original map[string]json.RawMessage
			require.NoError(t, json.Unmarshal([]byte(tc.raw), &original))
			delete(frame, "session_id")
			delete(original, "session_id")
			assert.Equal(t, original, frame)
		})
	}
}

type daemonHandshakeStdin struct {
	agent       *Agent
	frames      []map[string]json.RawMessage
	failure     string
	directories string
	beforeOpen  []string
	initFrame   string
	output      func([]byte)
}

func (s *daemonHandshakeStdin) Write(raw []byte) (int, error) {
	var frame map[string]json.RawMessage
	if err := json.Unmarshal(raw, &frame); err != nil {
		return 0, err
	}
	s.frames = append(s.frames, frame)
	var request struct {
		Subtype string `json:"subtype"`
	}
	if err := json.Unmarshal(frame["request"], &request); err != nil {
		return 0, err
	}
	var id string
	if err := json.Unmarshal(frame["request_id"], &id); err != nil {
		return 0, err
	}
	payload := `{}`
	session := ""
	switch request.Subtype {
	case "daemon.initialize":
		payload = `{"daemon_protocol_version":2,"capabilities":["multi_session_v2"]}`
		if s.failure == "protocol" {
			payload = `{"daemon_protocol_version":1}`
		}
		if s.failure == "capability" {
			payload = `{"daemon_protocol_version":2,"capabilities":[]}`
		}
	case "daemon.authenticate":
		payload = `{"authenticated":true}`
		if s.failure == "unauthenticated" {
			payload = `{"authenticated":false}`
		}
	case "daemon.open_session":
		if s.failure != "missing session" {
			session = "opened-session"
		}
	case "daemon.list_byok_configs":
		payload = `{"configs":[]}`
	case "add_directories":
		payload = s.directories
	case "mcp_status":
		payload = `{"servers":[]}`
	}
	output := s.output
	if output == nil {
		output = s.agent.HandleOutput
	}
	if request.Subtype == "initialize" && s.initFrame != "" {
		output([]byte(s.initFrame))
	}
	if request.Subtype == "daemon.open_session" {
		for _, early := range s.beforeOpen {
			output([]byte(early))
		}
	}
	if s.failure == request.Subtype {
		output([]byte(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"native refusal"}}`, id)))
	} else {
		output([]byte(fmt.Sprintf(`{"type":"control_response","session_id":%q,"response":{"subtype":"success","request_id":%q,"response":%s}}`, session, id, payload)))
	}
	return len(raw), nil
}

func (*daemonHandshakeStdin) Close() error { return nil }

func TestStartDaemonOpensAndInitializesOneSession(t *testing.T) {
	t.Parallel()
	a, _, _ := newGoalAgent(t)
	a.sessionID = ""
	a.opts.WorkingDir = t.TempDir()
	stdin := &daemonHandshakeStdin{agent: a}
	a.SetStdinForTest(stdin)
	args := []string{"--session-id", "opened-session", "--model", "provider/model"}
	require.NoError(t, a.startDaemon(args))
	require.Len(t, stdin.frames, 6)
	assert.Equal(t, "opened-session", a.nativeSessionID())
	for i, method := range []string{"daemon.initialize", "daemon.authenticate", "daemon.list_byok_configs", "daemon.open_session", "initialize", "mcp_status"} {
		var request map[string]any
		require.NoError(t, json.Unmarshal(stdin.frames[i]["request"], &request))
		assert.Equal(t, method, request["subtype"])
		if i < 4 {
			assert.NotContains(t, stdin.frames[i], "session_id")
		} else {
			assert.JSONEq(t, `"opened-session"`, string(stdin.frames[i]["session_id"]))
		}
		if i == 0 {
			assert.Equal(t, float64(2), request["daemon_protocol_version"])
			assert.Equal(t, []any{"multi_session_v2"}, request["capabilities"])
			assert.Equal(t, map[string]any{"type": "qodercli"}, request["auth"])
		}
		if i == 3 {
			assert.Equal(t, a.opts.WorkingDir, request["cwd"])
			assert.Equal(t, []any{"--session-id", "opened-session", "--model", "provider/model"}, request["worker_args"])
		}
	}
}

// See TestStart_TheSharedMemoryAddsOnlyTheStartText for the process and its arguments.
func TestStartDaemonIsTheSameWithTheSharedMemory(t *testing.T) {
	t.Parallel()
	requests := map[bool][]string{}
	for _, shared := range []bool{false, true} {
		a, _, _ := newGoalAgent(t)
		a.sessionID = ""
		a.opts.SharedMemory = shared
		stdin := &daemonHandshakeStdin{agent: a}
		a.SetStdinForTest(stdin)
		require.NoError(t, a.startDaemon([]string{"--session-id", "opened-session"}))
		for _, frame := range stdin.frames {
			requests[shared] = append(requests[shared], string(frame["request"]))
		}
	}
	assert.NotEmpty(t, requests[false])
	assert.Equal(t, requests[false], requests[true])
}

func TestStartDaemonRejectsIncompleteHandshakes(t *testing.T) {
	t.Parallel()
	for failure, want := range map[string]string{
		"daemon.initialize":        "initialize the Qoder daemon: native refusal",
		"daemon.authenticate":      "authenticate the Qoder daemon: native refusal",
		"unauthenticated":          "has no authenticated identity",
		"protocol":                 "did not confirm protocol version 2",
		"capability":               "did not confirm protocol version 2",
		"daemon.open_session":      "open the Qoder session: native refusal",
		"daemon.list_byok_configs": "read the Qoder custom model catalog: native refusal",
		"missing session":          "did not identify the opened session",
		"initialize":               "initialize Qoder stream: native refusal",
	} {
		t.Run(failure, func(t *testing.T) {
			t.Parallel()
			a, _, _ := newGoalAgent(t)
			a.sessionID = ""
			a.SetStdinForTest(&daemonHandshakeStdin{agent: a, failure: failure})
			require.ErrorContains(t, a.startDaemon([]string{"--model", "provider/model"}), want)
		})
	}
}

func TestDaemonAuthenticationNeverPublishesTheJobToken(t *testing.T) {
	t.Parallel()
	a, _, stdin := newGoalAgent(t)
	sink := &agenttest.ControlSink{}
	a.sink = agent.NewModelProgressResetSink(agent.NewProviderServices(sink))
	a.credentials = qoderCredentials{jobToken: "controlled-job-token"}
	a.HandleOutput([]byte(`{"type":"control_request","request_id":"auth-1","request":{"type":"daemon.auth.fetch_job_token","reason":"initial"}}`))
	var response struct {
		SessionID string `json:"session_id"`
		Response  struct {
			Subtype    string         `json:"subtype"`
			RequestID  string         `json:"request_id"`
			Credential map[string]any `json:"response"`
		} `json:"response"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdin.String()), &response))
	assert.Empty(t, response.SessionID)
	assert.Equal(t, "auth-1", response.Response.RequestID)
	assert.Equal(t, "success", response.Response.Subtype)
	assert.Equal(t, map[string]any{"token": "controlled-job-token"}, response.Response.Credential)
	assert.Empty(t, sink.Messages())
	assert.Empty(t, sink.PublishedControls())
}

func TestDaemonAuthenticationWithoutACredentialRefusesTheCallback(t *testing.T) {
	t.Parallel()
	a, _, stdin := newGoalAgent(t)
	sink := &agenttest.ControlSink{}
	a.sink = agent.NewModelProgressResetSink(agent.NewProviderServices(sink))
	a.HandleOutput([]byte(`{"type":"control_request","request_id":"missing-token","request":{"type":"daemon.auth.fetch_job_token"}}`))
	assert.JSONEq(t, `{"type":"control_response","response":{"subtype":"error","request_id":"missing-token","error":"No Qoder job token is configured"}}`, stdin.String())
	assert.Empty(t, sink.PublishedControls())
}

func TestQoderForkCannotAttachToItsSource(t *testing.T) {
	t.Parallel()
	a, _, _ := newGoalAgent(t)
	a.sessionID = ""
	a.opts.Session = agent.ForkSession("opened-session", "/source")
	stdin := &daemonHandshakeStdin{agent: a}
	a.SetStdinForTest(stdin)
	err := a.startDaemon([]string{"--resume", "opened-session", "--fork-session"})
	require.ErrorContains(t, err, "source session")
	assert.Empty(t, a.nativeSessionID())
	assert.Len(t, stdin.frames, 4, "the stream must not initialize on the source")
}

func TestQoderRestoredDirectories(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		origin agent.SessionInit
		roots  []string
		reply  string
		want   string
	}{
		{"retained root on fork", agent.ForkSession("original", "/work"), []string{"/new"}, `{"directories":["/work","/old","/new"]}`, "unselected directory"},
		{"retained root on resume", agent.ResumeSession("opened-session"), nil, `{"directories":["/work","/old"]}`, "unselected directory"},
		{"missing selected", agent.ResumeSession("opened-session"), []string{"/new"}, `{"directories":["/work"]}`, "did not confirm"},
		{"empty response", agent.ResumeSession("opened-session"), nil, `{}`, "did not confirm"},
		{"same grant", agent.ResumeSession("opened-session"), []string{"/new"}, `{"directories":["/work","/new"]}`, ""},
		{"no extra grant", agent.ForkSession("original", "/work"), nil, `{"directories":["/work"]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _, _ := newGoalAgent(t)
			a.sessionID = ""
			a.opts.Session = tc.origin
			a.opts.WorkingDir = "/work"
			a.opts.AdditionalDirs = tc.roots
			stdin := &daemonHandshakeStdin{agent: a, directories: tc.reply}
			a.SetStdinForTest(stdin)
			err := a.openDaemonSession([]string{"--resume", tc.origin.SessionID})
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
			} else {
				require.NoError(t, err)
			}
			require.Len(t, stdin.frames, 6)
			assert.JSONEq(t, `{"subtype":"add_directories","directories":["/work"]}`, string(stdin.frames[5]["request"]))
		})
	}
}

func TestQoderProbeCatalogSignIn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell script")
	}
	t.Parallel()

	for _, tc := range []struct {
		name       string
		authReply  string
		wantSignIn leapmuxv1.AgentSignInState
		wantErr    bool
	}{
		{
			name:       "signed in",
			authReply:  `{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"authenticated":true}}}`,
			wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
		},
		{
			name:       "signed out when daemon reports no authenticated identity",
			authReply:  `{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"authenticated":false}}}`,
			wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
			wantErr:    true,
		},
		{
			name:       "unspecified when daemon.authenticate RPC fails",
			authReply:  `{"type":"control_response","response":{"subtype":"error","request_id":"%s","error":"daemon connection reset"}}`,
			wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED,
			wantErr:    true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			binDir := t.TempDir()
			script := `#!/bin/sh
while IFS= read -r line; do
  req_id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
  case "$line" in
    *'"subtype":"daemon.initialize"'*)
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"daemon_protocol_version":2,"capabilities":["multi_session_v2"]}}}\n' "$req_id"
      ;;
    *'"subtype":"daemon.authenticate"'*)
      printf '` + tc.authReply + `\n' "$req_id"
      ;;
    *'"subtype":"daemon.list_byok_configs"'*)
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"configs":[]}}}\n' "$req_id"
      ;;
    *'"subtype":"daemon.open_session"'*)
      printf '{"type":"control_response","session_id":"qoder-probe-1","response":{"subtype":"success","request_id":"%s","response":{}}}\n' "$req_id"
      ;;
    *'"subtype":"initialize"'*)
      printf '{"type":"control_response","session_id":"qoder-probe-1","response":{"subtype":"success","request_id":"%s","response":{"models":[{"value":"auto","displayName":"Auto"}]}}}\n' "$req_id"
      ;;
  esac
done
`
			testutil.WriteExecutable(t, filepath.Join(binDir, "qodercli"), script)
			probe, err := ProbeCatalog(testutil.WallClockContext(t), agent.Options{
				AgentID:        "qoder-probe-" + tc.name,
				WorkingDir:     t.TempDir(),
				HomeDir:        t.TempDir(),
				Shell:          "/bin/sh",
				StartupTimeout: 30 * time.Second,
				APITimeout:     10 * time.Second,
				AgentDirs:      agentdirtest.NewDirs(t, []agentdir.Spec{*Registration().AgentDir}),
				ExtraEnv:       []string{"PATH=" + binDir + ":/usr/bin:/bin"},
			}, agent.NewProbeProviderServices())
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.NotEmpty(t, probe.OptionGroups)
			}
			assert.Equal(t, tc.wantSignIn, probe.SignIn)
		})
	}
}
