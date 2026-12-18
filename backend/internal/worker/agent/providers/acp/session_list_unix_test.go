//go:build unix

package acp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	agentapi "github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

// fakeSessionListAgent writes a fake ACP agent that answers initialize with
// capabilities and session/list with the pages of answers: the first request
// gets pages[0], the next pages[1], and so on. It records every request in
// requests.log beside it, and it fails any other request.
func fakeSessionListAgent(t *testing.T, capabilities string, pages ...string) (binDir, log string) {
	t.Helper()
	binDir = t.TempDir()
	log = filepath.Join(binDir, "requests.log")
	script := `#!/bin/sh
page=0
while IFS= read -r line; do
  printf '%s\n' "$line" >> '` + log + `'
  id=$(printf '%s\n' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":` + capabilities + `}}\n' "$id"
      ;;
    *'"method":"session/list"'*)
      page=$((page + 1))
      case $page in
`
	for index, answer := range pages {
		script += "        " + strconv.Itoa(index+1) + `) printf '{"jsonrpc":"2.0","id":%s,"result":` + answer + `}\n' "$id" ;;` + "\n"
	}
	script += `        *) printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"no page"}}\n' "$id" ;;
      esac
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"unexpected RPC"}}\n' "$id"
      ;;
  esac
done
`
	testutil.WriteExecutable(t, filepath.Join(binDir, "fake-acp-list"), script)
	return binDir, log
}

// listFakeSessions lists the sessions of a fresh working directory, which it
// also returns.
func listFakeSessions(t *testing.T, binDir string, limit int) (string, []ListedSession, error) {
	t.Helper()
	dir := t.TempDir()
	sessions, err := ListSessions(t.Context(), agentapi.Options{
		AgentID:        "acp-list-test",
		WorkingDir:     dir,
		Shell:          "/bin/sh",
		StartupTimeout: 10 * time.Second,
		APITimeout:     10 * time.Second,
		ExtraEnv:       []string{"PATH=" + binDir + ":/usr/bin:/bin"},
	}, StartSpec[Base]{
		Registration: agentapi.Registration{Locator: launch.Binaries("fake-acp-list")},
		ProviderName: "fake-acp",
		NewAgent:     func() *Base { return &Base{} },
		Base:         func(b *Base) *Base { return b },
	}, nil, limit)
	return dir, sessions, err
}

const listCapabilities = `{"sessionCapabilities":{"list":{}}}`

// The listing reads every page for the working directory and opens no session.
func TestACPListSessionsReadsEveryPage(t *testing.T) {
	t.Parallel()
	binDir, log := fakeSessionListAgent(t, listCapabilities,
		`{"sessions":[{"sessionId":"s-1","cwd":"/work/repo","title":"First","updatedAt":"2026-12-17T08:06:05.682+00:00"}],"nextCursor":"c-1"}`,
		`{"sessions":[{"sessionId":"s-2","cwd":"/work/repo"}],"nextCursor":null}`,
	)

	dir, sessions, err := listFakeSessions(t, binDir, 10)
	require.NoError(t, err)
	assert.Equal(t, []ListedSession{
		{SessionID: "s-1", Cwd: "/work/repo", Title: "First", UpdatedAt: "2026-12-17T08:06:05.682+00:00"},
		{SessionID: "s-2", Cwd: "/work/repo"},
	}, sessions)
	requests, err := os.ReadFile(log)
	require.NoError(t, err)
	encoded, err := json.Marshal(dir)
	require.NoError(t, err)
	assert.Contains(t, string(requests), `"method":"session/list","params":{"cwd":`+string(encoded)+`}`)
	assert.Contains(t, string(requests), `"cursor":"c-1"`)
	assert.NotContains(t, string(requests), "session/new", "a listing opens no session")
}

func TestACPListSessionsStopsAtTheLimit(t *testing.T) {
	t.Parallel()
	binDir, log := fakeSessionListAgent(t, listCapabilities,
		`{"sessions":[{"sessionId":"s-1"},{"sessionId":"s-2"}],"nextCursor":"c-1"}`,
	)

	_, sessions, err := listFakeSessions(t, binDir, 1)
	require.NoError(t, err)
	assert.Equal(t, []ListedSession{{SessionID: "s-1"}}, sessions)
	requests, err := os.ReadFile(log)
	require.NoError(t, err)
	assert.NotContains(t, string(requests), "c-1", "a full listing reads no further page")
}

func TestACPListSessionsRefusesAnAgentWithoutTheList(t *testing.T) {
	t.Parallel()
	binDir, _ := fakeSessionListAgent(t, `{"sessionCapabilities":{"close":{}}}`)

	_, _, err := listFakeSessions(t, binDir, 10)
	require.ErrorIs(t, err, ErrSessionListUnsupported)
}

func TestACPListSessionsRefusesARepeatedCursor(t *testing.T) {
	t.Parallel()
	binDir, _ := fakeSessionListAgent(t, listCapabilities,
		`{"sessions":[{"sessionId":"s-1"}],"nextCursor":"c-1"}`,
		`{"sessions":[{"sessionId":"s-2"}],"nextCursor":"c-1"}`,
	)

	_, _, err := listFakeSessions(t, binDir, 10)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "repeated a cursor")
}

func TestACPListSessionsReportsARefusedList(t *testing.T) {
	t.Parallel()
	binDir, _ := fakeSessionListAgent(t, listCapabilities)

	_, _, err := listFakeSessions(t, binDir, 10)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "list the sessions")
}
