package codex

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodexProviderSupportsFork(t *testing.T) {
	t.Parallel()
	assert.True(t, Registration().Plugin.SupportsFork())
}

func TestCodexForkThread(t *testing.T) {
	t.Parallel()

	const timeout = 30 * time.Second

	t.Run("sends thread/fork with target cwd and adopts returned thread ID", func(t *testing.T) {
		t.Parallel()
		a, _, requests := newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
			require.Equal(t, "thread/fork", method)
			return agenttest.RPCReply{Result: json.RawMessage(`{
				"thread":{"id":"thread-forked"},
				"cwd":"/work/worktree-branch","runtimeWorkspaceRoots":["/work/worktree-branch"],"model":"gpt-5.6-sol",
				"reasoningEffort":"high",
				"approvalPolicy":"on-request",
				"approvalsReviewer":"user",
				"activePermissionProfile":{"id":":workspace","extends":null}
			}`)}
		})

		params := codexThreadParams(
			"gpt-5.6-luna",
			"/work/worktree-branch",
			codexPermissionSettings{mode: DefaultPermissionMode, profile: ProfileWorkspace},
			ServiceTierFast,
		)
		thread, err := a.forkThread(params, "thread-source", timeout)
		require.NoError(t, err)
		assert.Equal(t, "thread-forked", thread.ID)

		// Caller's params map must not be mutated with threadId.
		assert.NotContains(t, params, "threadId")

		a.applyThreadResult(thread)
		assert.Equal(t, "gpt-5.6-sol", a.model)

		sent := requests()
		require.Len(t, sent, 1)
		assert.Equal(t, "thread/fork", sent[0].Method)
		assert.Equal(t, "thread-source", sent[0].Params["threadId"])
		assert.Equal(t, "/work/worktree-branch", sent[0].Params["cwd"])
		assert.Equal(t, []any{"/work/worktree-branch"}, sent[0].Params["runtimeWorkspaceRoots"])
		assert.Equal(t, "gpt-5.6-luna", sent[0].Params["model"])
		assert.Equal(t, ModeAskForApproval, sent[0].Params["approvalPolicy"])
		assert.Equal(t, ProfileWorkspace, sent[0].Params["permissions"])
		assert.Equal(t, ServiceTierFast, sent[0].Params["serviceTier"])
		assert.NotContains(t, sent[0].Params, "excludeTurns")
		assert.NotContains(t, sent[0].Params, "historyMode")
	})

	t.Run("omits model when account default sentinel is requested", func(t *testing.T) {
		t.Parallel()
		a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
			return agenttest.RPCReply{Result: json.RawMessage(`{"thread":{"id":"thread-forked"},"cwd":"/work/tree","runtimeWorkspaceRoots":["/work/tree"],"model":"gpt-5.6-sol"}`)}
		})
		params := codexThreadParams(
			agent.DefaultModelSentinel,
			"/work/tree",
			codexPermissionSettings{mode: DefaultPermissionMode, profile: ProfileWorkspace},
			contracts.CodexOptionDefaultServiceTier,
		)
		thread, err := a.forkThread(params, "thread-source", timeout)
		require.NoError(t, err)
		assert.Equal(t, "thread-forked", thread.ID)

		sent := requests()
		require.Len(t, sent, 1)
		assert.Equal(t, "thread/fork", sent[0].Method)
		assert.NotContains(t, sent[0].Params, "model")
	})

	t.Run("fails when thread/fork returns an RPC error", func(t *testing.T) {
		t.Parallel()
		a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"source thread missing"}`)}
		})
		_, err := a.forkThread(map[string]interface{}{"cwd": "/work"}, "thread-source", timeout)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "thread-source")
		assert.Contains(t, err.Error(), "source thread missing")
		require.Len(t, requests(), 1)
	})

	t.Run("fails when thread/fork returns the source thread ID unchanged", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
			return agenttest.RPCReply{Result: json.RawMessage(`{"thread":{"id":"thread-source"},"cwd":"/work","runtimeWorkspaceRoots":["/work"],"model":"gpt-5.6-sol"}`)}
		})
		_, err := a.forkThread(map[string]interface{}{"cwd": "/work"}, "thread-source", timeout)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "source thread ID")
	})

	t.Run("keeps the source subscription when thread/fork returns malformed roots", func(t *testing.T) {
		t.Parallel()
		a, _, requests := newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
			if method == "thread/fork" {
				return agenttest.RPCReply{Result: json.RawMessage(`{"thread":{"id":"thread-source"},"cwd":"/work","runtimeWorkspaceRoots":{},"model":"gpt-5.6-sol"}`)}
			}
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		})
		_, err := a.forkThread(map[string]interface{}{"cwd": "/work"}, "thread-source", timeout)
		require.ErrorContains(t, err, "runtimeWorkspaceRoots")
		sent := requests()
		require.Len(t, sent, 1)
		assert.Equal(t, "thread/fork", sent[0].Method)
	})

	t.Run("fails when thread/fork omits thread ID", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
			return agenttest.RPCReply{Result: json.RawMessage(`{"thread":{},"model":"gpt-5.6-sol"}`)}
		})
		_, err := a.forkThread(map[string]interface{}{"cwd": "/work"}, "thread-source", timeout)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no thread ID")
	})
}

func TestCodexStartRejectsInvalidSessionInit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		session agent.SessionInit
		wantErr string
	}{
		{
			name:    "fresh session with session ID",
			session: agent.SessionInit{Kind: agent.SessionInitFresh, SessionID: "thread-x"},
			wantErr: "fresh session must not set",
		},
		{
			name:    "resume session with fork source working dir",
			session: agent.SessionInit{Kind: agent.SessionInitResume, SessionID: "thread-resume", SourceWorkingDir: "/src"},
			wantErr: "resume session must not set fork source working dir",
		},
		{
			name:    "fork session without source session ID",
			session: agent.SessionInit{Kind: agent.SessionInitFork},
			wantErr: "fork session requires a non-empty source session ID",
		},
		{
			name:    "unknown session init kind",
			session: agent.SessionInit{Kind: agent.SessionInitKind(99), SessionID: "thread-x"},
			wantErr: "unknown session init kind",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Start(t.Context(), agent.Options{
				AgentID:    "codex-invalid-session",
				WorkingDir: t.TempDir(),
				Session:    tc.session,
			}, agent.NewProviderServices(&agenttest.Sink{}))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}
