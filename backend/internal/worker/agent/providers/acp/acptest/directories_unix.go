//go:build unix

package acptest

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

const directoryFixtureEnv = "LEAPMUX_TEST_ACP_DIRECTORY_LAUNCH"

// CheckDirectoryLaunch runs the concrete adapter with an ACP peer that
// obtains marker files only through its actual native directory inputs.
func CheckDirectoryLaunch(t *testing.T, registration agent.Registration, resumeMethod, argumentFlag string, withExtras bool, prepare func(*testing.T, agent.Options)) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	primary := t.TempDir()
	extras := []string(nil)
	if withExtras {
		for _, label := range []string{"other project", "third"} {
			dir := filepath.Join(t.TempDir(), label)
			require.NoError(t, os.Mkdir(dir, 0o700))
			extras = append(extras, dir)
		}
	}
	roots := append([]string{primary}, extras...)
	markers := make([]string, len(roots))
	for i, root := range roots {
		markers[i] = filepath.Base(root) + "-native-directory-marker"
		require.NoError(t, os.WriteFile(filepath.Join(root, "directory-marker"), []byte(markers[i]), 0o600))
	}

	for _, mode := range []struct {
		method  string
		session agent.SessionInit
	}{
		{method: "session/new", session: agent.FreshSession()},
		{method: resumeMethod, session: agent.ResumeSession("stored-directory-session")},
	} {
		t.Run(mode.method, func(t *testing.T) {
			traffic := filepath.Join(t.TempDir(), "requests.jsonl")
			agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
				Binary: contracts.ProviderExecutables[registration.Provider][0], HelperRun: "^TestHelperDirectoryACP$",
				WantEnv: directoryFixtureEnv, ForwardArgs: true,
				Env: []string{"LEAPMUX_TEST_ACP_DIRECTORY_TRAFFIC=" + traffic, "LEAPMUX_TEST_ACP_DIRECTORY_FLAG=" + argumentFlag},
			})
			sink := &agenttest.Sink{}
			options := agent.Options{
				AgentID: "directory-test", AgentProvider: registration.Provider, WorkingDir: primary,
				HomeDir: t.TempDir(), Shell: testutil.TestShell(), Session: mode.session,
				AdditionalDirs: extras, StartupTimeout: 10 * time.Second,
			}
			if prepare != nil {
				prepare(t, options)
			}
			started, err := registration.Start(testutil.WallClockContext(t), options, agent.NewProviderServices(sink))
			require.NoError(t, err)
			defer func() { started.Stop(); _ = started.Wait() }()
			require.Equal(t, []string{"stored-directory-session"}, sink.StatusActives())

			require.NoError(t, agenttest.SendInput(started, "Read the selected directory markers.", nil))
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				var result strings.Builder
				for _, message := range sink.Messages() {
					result.Write(message.Content)
				}
				for _, marker := range markers {
					assert.Contains(c, result.String(), marker)
				}
			}, 10*time.Second, 10*time.Millisecond)

			nativeInput, err := os.ReadFile(traffic)
			require.NoError(t, err)
			var nativeSessions []agenttest.RecordedRequest
			var launchArgs []any
			for line := range strings.SplitSeq(strings.TrimSpace(string(nativeInput)), "\n") {
				var request agenttest.RecordedRequest
				require.NoError(t, json.Unmarshal([]byte(line), &request))
				if request.Method == "launch/argv" {
					launchArgs, _ = request.Params["additionalDirectories"].([]any)
				}
				if request.Method == "session/new" || request.Method == "session/load" || request.Method == "session/resume" {
					nativeSessions = append(nativeSessions, request)
				}
			}
			require.NotEmpty(t, nativeSessions)
			require.Equal(t, mode.method, nativeSessions[0].Method)
			expectedExtras := make([]any, len(extras))
			for i := range extras {
				expectedExtras[i] = extras[i]
			}
			if argumentFlag != "" {
				require.Equal(t, expectedExtras, launchArgs)
			}
			for _, request := range nativeSessions {
				assert.Equal(t, primary, request.Params["cwd"])
				if request.Method != "session/new" {
					assert.Equal(t, "stored-directory-session", request.Params["sessionId"])
				}
				if argumentFlag == "" && len(extras) != 0 {
					assert.Equal(t, expectedExtras, request.Params["additionalDirectories"])
				} else {
					assert.NotContains(t, request.Params, "additionalDirectories")
				}
			}
		})
	}
}

// ServeDirectoryLaunchFixture answers the concrete adapter's startup and
// prompt requests. The provider fixture calls it from the fake executable.
func ServeDirectoryLaunchFixture(t *testing.T, sessionResponse json.RawMessage, replyChunk func(sessionID, text string) []byte) {
	t.Helper()
	if os.Getenv(directoryFixtureEnv) != "1" {
		return
	}
	if sessionResponse == nil {
		sessionResponse = json.RawMessage(`{"sessionId":"stored-directory-session"}`)
	}
	if replyChunk == nil {
		replyChunk = func(sessionID, text string) []byte {
			return Chunk(sessionID, contracts.ACPUpdateAgentMessageChunk, text)
		}
	}
	traffic, err := os.OpenFile(os.Getenv("LEAPMUX_TEST_ACP_DIRECTORY_TRAFFIC"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	argv := os.Args[slices.Index(os.Args, "--")+1:]
	flag := os.Getenv("LEAPMUX_TEST_ACP_DIRECTORY_FLAG")
	var argDirs []string
	for i := 0; i+1 < len(argv); i++ {
		if flag != "" && argv[i] == flag {
			argDirs = append(argDirs, argv[i+1])
			i++
		}
	}

	if flag != "" {
		require.NoError(t, json.NewEncoder(traffic).Encode(agenttest.RecordedRequest{
			Method: "launch/argv", Params: map[string]any{"additionalDirectories": argDirs},
		}))
	}

	var roots []string
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Cwd            string   `json:"cwd"`
				AdditionalDirs []string `json:"additionalDirectories"`
			} `json:"params"`
		}
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &request))
		_, err := traffic.Write(append(slices.Clone(scanner.Bytes()), '\n'))
		require.NoError(t, err)
		if len(request.ID) == 0 {
			continue
		}
		result := json.RawMessage(`{}`)
		switch request.Method {
		case "initialize":
			result = json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"additionalDirectories":{},"resume":{}}}}`)
		case "session/new", "session/load", "session/resume":
			if request.Params.Cwd != "" {
				roots = append([]string{request.Params.Cwd}, request.Params.AdditionalDirs...)
				roots = append(roots, argDirs...)
			}
			result = sessionResponse
		case "session/prompt":
			for _, root := range roots {
				marker, err := os.ReadFile(filepath.Join(root, "directory-marker"))
				require.NoError(t, err)
				_, err = os.Stdout.Write(append(replyChunk("stored-directory-session", string(marker)), '\n'))
				require.NoError(t, err)
			}
			result = json.RawMessage(`{"stopReason":"end_turn"}`)
		}
		require.NoError(t, json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}))
	}
	require.NoError(t, scanner.Err())
	require.NoError(t, traffic.Close())
	os.Exit(0)
}
