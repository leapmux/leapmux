package grok

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/grok/groktest"
)

const grokSessionPeerPattern = "^TestGrokSessionStorePeer$"

// TestGrokSessionStorePeer is the controlled Grok of the listing tests.
func TestGrokSessionStorePeer(*testing.T) {
	groktest.RunSessionStorePeer()
}

// listGrokSessions lists the sessions of a project directory, whose Grok
// reports sessions on session/list. It requires that the listing started the
// controlled Grok.
func listGrokSessions(t *testing.T, sessions []map[string]any, limit int) (string, []agent.StoredSession) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "workspace", "project")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	for _, session := range sessions {
		if session["cwd"] == "$dir" {
			session["cwd"] = dir
		}
	}
	listed, err := json.Marshal(sessions)
	require.NoError(t, err)
	fixture := groktest.NewSessionRuntimeFixture(t, home, dir, grokSessionPeerPattern)
	got, err := grokStoredSessions(context.Background(), agent.StoredSessionQuery{
		WorkingDir:     dir,
		HomeDir:        home,
		EnvEntries:     append(fixture.EnvEntries, groktest.SessionsEnv+"="+string(listed)),
		RuntimeLocator: &fixture.Locator,
		Shell:          testutil.TestShell(),
		Limit:          limit,
	}, nil)
	require.NoError(t, err)
	fixture.AssertInvoked(t)
	return dir, got
}

// The picker lists what Grok's session/list reports for the directory, newest
// first, with the title and the update time of each session.
func TestGrokListsTheSessionsOfItsSessionList(t *testing.T) {
	t.Parallel()
	_, got := listGrokSessions(t, []map[string]any{
		{"sessionId": "older", "cwd": "$dir", "title": "Fix the build", "updatedAt": "2026-12-17T08:06:05.682+00:00"},
		{"sessionId": "newer", "cwd": "$dir", "title": "  Ship the release  ", "updatedAt": "2026-12-18T01:00:00+00:00"},
	}, 0)

	require.Len(t, got, 2)
	assert.Equal(t, "newer", got[0].Handle)
	assert.Equal(t, "Ship the release", got[0].Title)
	assert.Equal(t, time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC), got[0].UpdatedAt.UTC())
	assert.Equal(t, "older", got[1].Handle)
	assert.Equal(t, "Fix the build", got[1].Title)
}

// Grok's list holds only a session with a title, and a subagent's session
// never has one. The picker drops an untitled entry too, so a subagent's
// session never reaches it. A session of another directory, or with no id,
// does not either: Grok resumes a session only under the cwd that it stored.
func TestGrokLeavesOutSubagentAndForeignSessions(t *testing.T) {
	t.Parallel()
	_, got := listGrokSessions(t, []map[string]any{
		{"sessionId": "kept", "cwd": "$dir", "title": "Kept"},
		{"sessionId": "child", "cwd": "$dir"},
		{"sessionId": "blank", "cwd": "$dir", "title": "   "},
		{"sessionId": "elsewhere", "cwd": "/other/project", "title": "Elsewhere"},
		{"sessionId": "", "cwd": "$dir", "title": "No id"},
	}, 0)

	require.Len(t, got, 1)
	assert.Equal(t, "kept", got[0].Handle)
}

func TestGrokCapsTheSessionList(t *testing.T) {
	t.Parallel()
	_, got := listGrokSessions(t, []map[string]any{
		{"sessionId": "a", "cwd": "$dir", "title": "A", "updatedAt": "2026-12-18T01:00:00Z"},
		{"sessionId": "b", "cwd": "$dir", "title": "B", "updatedAt": "2026-12-18T02:00:00Z"},
		{"sessionId": "c", "cwd": "$dir", "title": "C", "updatedAt": "2026-12-18T03:00:00Z"},
	}, 2)

	require.Len(t, got, 2)
	assert.Equal(t, "c", got[0].Handle)
	assert.Equal(t, "b", got[1].Handle)
}

// A Grok that is not installed lists nothing, as an absent store does.
func TestGrokListsNothingWithoutGrok(t *testing.T) {
	t.Parallel()
	missing := launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
		return shellwrap.Spec{}, launch.Missing
	})
	got, err := grokStoredSessions(context.Background(), agent.StoredSessionQuery{
		WorkingDir: t.TempDir(), RuntimeLocator: &missing, Shell: testutil.TestShell(),
	}, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestGrokListsNothingWithoutAWorkingDirectory(t *testing.T) {
	t.Parallel()
	got, err := grokStoredSessions(context.Background(), agent.StoredSessionQuery{WorkingDir: "  "}, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestGrokTrimCwdKeepsARoot(t *testing.T) {
	t.Parallel()
	sep := string(os.PathSeparator)
	assert.Equal(t, sep, grokTrimCwd(sep))
	assert.Equal(t, sep, grokTrimCwd(sep+sep))
	assert.Equal(t, sep+"w", grokTrimCwd(sep+"w"+sep))
	assert.Empty(t, grokTrimCwd("  "))
}

// grokStoredSessionPeerEnv selects the peer of TestGrokStoredSessionPeer.
const grokStoredSessionPeerEnv = "LEAPMUX_GROK_STORED_SESSION_PEER"

// grokStoredSessionPeerHandle is the one session that the peer reports.
const grokStoredSessionPeerHandle = "grok-peer-stored-session"

// TestGrokStoredSessionPeer is a controlled Grok whose session/list reports
// one titled session of the directory that the request states. The peer
// re-executes the test binary, so no shell profile can put the developer's
// real Grok in its place.
func TestGrokStoredSessionPeer(*testing.T) {
	if os.Getenv(grokStoredSessionPeerEnv) != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Cwd string `json:"cwd"`
			} `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil || len(request.ID) == 0 {
			continue
		}
		var result any = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"sessionCapabilities": map[string]any{"list": map[string]any{}}}}
		if request.Method == "session/list" {
			result = map[string]any{"sessions": []any{map[string]any{
				"sessionId": grokStoredSessionPeerHandle, "cwd": request.Params.Cwd, "title": "Peer session", "updatedAt": "2026-12-17T08:06:05Z",
			}}, "nextCursor": nil}
		}
		data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
		if err != nil {
			os.Exit(2)
		}
		fmt.Println(string(data))
	}
	os.Exit(0)
}

func TestGrokReadsItsSessionStore(t *testing.T) {
	t.Parallel()
	executable, err := os.Executable()
	require.NoError(t, err)
	locator := launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
		return shellwrap.Spec{
			Program:    executable,
			PrefixArgs: []string{"-test.run=^TestGrokStoredSessionPeer$", "--"},
			Env:        []string{grokStoredSessionPeerEnv + "=1"},
		}, launch.Found
	})
	agenttest.RequireReadsSessionStore(t, grokProvider{locator: &locator}, func(t *testing.T, _, dir string) string {
		require.NoError(t, os.MkdirAll(dir, 0o700))
		return grokStoredSessionPeerHandle
	})
}
