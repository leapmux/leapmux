package codex

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/require"
)

func TestAgentDirectories(t *testing.T) {
	t.Parallel()
	agenttest.CheckDirectories(t, Registration(), agent.DirectorySupport{Fresh: true, Resume: true, CheckAtStart: true, Fork: true})
	for _, roots := range []string{`["/work","/extra one","/third"]`, `null`, `[]`, `["/work"]`, `["/work","/third","/extra one"]`, `["/work","/extra one","/third","/old"]`} {
		t.Run(roots, func(t *testing.T) {
			t.Parallel()
			a, _, requests := newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
				if method == "thread/unsubscribe" {
					return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
				}
				return agenttest.RPCReply{Result: json.RawMessage(`{"thread":{"id":"opened"},"model":"gpt-5.4","cwd":"/work","runtimeWorkspaceRoots":` + roots + `,"activePermissionProfile":{"id":":read-only"}}`)}
			})
			a.additionalDirs = []string{"/extra one", "/third"}
			params := map[string]any{"cwd": "/work", "permissions": ":read-only"}
			_, err := a.forkThread(params, "source", time.Second)
			if roots == `["/work","/extra one","/third"]` {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "different working folders")
			}
			sent := requests()[0]
			require.Equal(t, []any{"/work", "/extra one", "/third"}, sent.Params["runtimeWorkspaceRoots"])
			require.Equal(t, ":read-only", sent.Params["permissions"])
			require.NotContains(t, sent.Params, "sandbox")
		})
	}
}
