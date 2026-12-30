//go:build unix

package service

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
	"github.com/leapmux/leapmux/util/pathutil"
)

func TestCodexDirectoryResumeRefusalDoesNotDispatchInitialInput(t *testing.T) {
	for _, echo := range []string{"missing", "stale"} {
		t.Run(echo, func(t *testing.T) {
			primary, extra, previous := pathutil.Canonicalize(t.TempDir()), pathutil.Canonicalize(t.TempDir()), pathutil.Canonicalize(t.TempDir())
			traffic := filepath.Join(t.TempDir(), "requests.jsonl")
			agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
				Binary: "codex", HelperRun: "TestHelperCodexDirectoryResume", WantEnv: "LEAPMUX_TEST_CODEX_DIRECTORY_RESUME",
				Env: []string{
					"CODEX_HOME=" + t.TempDir(),
					"LEAPMUX_TEST_CODEX_REQUESTS=" + traffic,
					"LEAPMUX_TEST_CODEX_PREVIOUS_ROOT=" + previous,
					"LEAPMUX_TEST_CODEX_ECHO=" + echo,
				},
			})
			svc, dispatcher, _ := setupTestService(t, withRemoteIPC(&fakeRemoteIPC{}))
			defer drainAllInFlight(svc)
			svc.startAgentFn = startWith(svc.Agents, func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
				opts.LoginShell = false
				return codex.Start(ctx, opts, sink)
			})

			const agentID = "directory-resume-with-prompt"
			failed := watchFailedQueuedInput(svc, agentID)
			statusRec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
			method, payload := creationRequestForTest(t, leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, primary)
			req := payload.(*leapmuxv1.OpenAgentRequest)
			req.Launch.AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
			req.Launch.AdditionalDirs = []string{extra}
			req.SessionSource = &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: "stored-thread"}
			req.InitialMessage = new("This prompt must never reach Codex")
			writer := newTestWriter()
			dispatch(dispatcher, method, req, writer)
			require.Empty(t, writer.rejections())
			response := &leapmuxv1.OpenAgentResponse{}
			lastResponse(t, writer, response)
			require.Equal(t, agentID, response.GetPublication().GetTab().GetTabId())

			ctx := testutil.WallClockContext(t)
			select {
			case input := <-failed:
				assert.Equal(t, req.GetInitialMessage(), input.GetText())
			case <-ctx.Done():
				t.Fatal("the startup refusal did not fail the queued input")
			}
			svc.AgentStartup.WaitForInFlight()
			require.False(t, svc.Agents.HasAgent(agentID))
			status, detail, _, ok := svc.AgentStartup.status(agentID)
			require.True(t, ok)
			require.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED, status)
			require.Contains(t, detail, "different working folders")
			var publishedStatuses []leapmuxv1.AgentStatus
			require.Eventually(t, func() bool {
				publishedStatuses = nil
				sawFailed := false
				for _, evt := range statusRec.snapshot() {
					if st := evt.GetStateUpdate().GetAgentState(); st != nil && st.GetAgentId() == agentID {
						publishedStatuses = append(publishedStatuses, st.GetStatus())
						if st.GetStatus() == leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED {
							sawFailed = true
						}
					}
				}
				return sawFailed
			}, inputQueueWait, 10*time.Millisecond)
			require.Contains(t, publishedStatuses, leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED)
			require.NotContains(t, publishedStatuses, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE)
			row, err := svc.Queries.GetAgentByID(ctx, agentID)
			require.NoError(t, err)
			require.Empty(t, row.AgentSessionID, "the Worker must not publish the refused native session")

			requests, err := os.ReadFile(traffic)
			require.NoError(t, err)
			var resumeRequests []map[string]any
			for line := range strings.SplitSeq(strings.TrimSpace(string(requests)), "\n") {
				var native agenttest.RecordedRequest
				require.NoError(t, json.Unmarshal([]byte(line), &native))
				require.NotContains(t, []string{"turn/start", "turn/steer", "thread/start"}, native.Method)
				if native.Method == "thread/resume" {
					resumeRequests = append(resumeRequests, native.Params)
				}
			}
			require.Len(t, resumeRequests, 1)
			assert.Equal(t, "stored-thread", resumeRequests[0]["threadId"])
			assert.Equal(t, []any{primary, extra}, resumeRequests[0]["runtimeWorkspaceRoots"])
		})
	}
}

func TestHelperCodexDirectoryResume(t *testing.T) {
	if os.Getenv("LEAPMUX_TEST_CODEX_DIRECTORY_RESUME") != "1" {
		return
	}
	log, err := os.OpenFile(os.Getenv("LEAPMUX_TEST_CODEX_REQUESTS"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	cwd, err := os.Getwd()
	require.NoError(t, err)

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &request))
		_, err := fmt.Fprintln(log, scanner.Text())
		require.NoError(t, err)
		if len(request.ID) == 0 {
			continue
		}
		body := map[string]any{}
		if request.Method == "thread/resume" {
			body["thread"] = map[string]string{"id": "stored-thread"}
			body["cwd"] = cwd
			body["model"] = "gpt-5.4"
			if os.Getenv("LEAPMUX_TEST_CODEX_ECHO") == "stale" {
				body["runtimeWorkspaceRoots"] = []string{cwd, os.Getenv("LEAPMUX_TEST_CODEX_PREVIOUS_ROOT")}
			}
		}
		require.NoError(t, json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": body}))
	}
	require.NoError(t, scanner.Err())
	require.NoError(t, log.Close())
	os.Exit(0)
}
