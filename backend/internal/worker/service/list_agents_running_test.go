//go:build unix

package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// installBlockingGit puts a `git` on PATH that records its start and then waits for a
// release file. A git that answers at once would close the window between the rows
// that ListAgents reads and the process check that follows, so a test could not
// place an event inside it. The caller must not run in parallel: PATH is process state.
func installBlockingGit(t *testing.T) (started, release string) {
	t.Helper()
	dir := t.TempDir()
	started = filepath.Join(dir, "git-started")
	release = filepath.Join(dir, "git-release")
	script := "#!/bin/sh\n: > '" + started + "'\nwhile [ ! -e '" + release + "' ]; do sleep 0.01; done\nexit 128\n"
	testutil.WriteExecutable(t, filepath.Join(dir, "git"), script)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return started, release
}

func listTabsDuringGit(t *testing.T, d testRPCDispatcher, procedure string, request proto.Message, change func()) *testResponseWriter {
	t.Helper()
	gitStarted, gitRelease := installBlockingGit(t)
	writer := newTestWriter()
	ctx, cancel := context.WithCancel(t.Context())
	listed := make(chan struct{})
	go func() {
		defer close(listed)
		dispatchWithContext(d, ctx, procedure, request, writer)
	}()
	defer func() {
		cancel()
		<-listed
	}()
	require.Eventually(t, func() bool { _, err := os.Stat(gitStarted); return err == nil }, inputQueueWait, 10*time.Millisecond,
		"the list request must reach Git status")

	change()
	require.NoError(t, os.WriteFile(gitRelease, nil, 0o600))
	<-listed
	require.Empty(t, writer.errors)
	require.Len(t, writer.responses, 1)
	return writer
}

// A process that runs has stored its native session ID, because startup stores the ID
// before the Manager registers the process. ListAgents reads the rows, runs git for
// each working directory, asks whether the process runs, and then reads the rows of
// the running agents again. A startup that completes in the middle of that work left
// a row from before it, beside a process from after it: an ACTIVE agent with no
// session ID. A picker that reopens a session compares the ID of that row with the
// stored one, and failed on the empty ID. The second read of the rows follows the
// process check, so it states the ID that the process owns.
func TestListAgents_AnActiveAgentStatesTheSessionThatItsStartupStored(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	svc, d, _ := setupTestService(t)
	const id = "agent-starting"
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: provider, ID: id, WorkingDir: initRepo(t),
	}))
	info := listAgentsDuringGit(t, d, id, func() {
		// Startup stores the session ID before registering the process.
		require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: id, AgentSessionID: "session-1"}))
		startRunningTestProcess(ctx, t, svc, id, provider)
	})
	require.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, info.GetStatus())
	require.Equal(t, "session-1", info.GetAgentSessionId(), "an active agent must report the session that startup stored")
}
