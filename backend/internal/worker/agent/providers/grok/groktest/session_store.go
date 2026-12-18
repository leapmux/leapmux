// Package groktest supplies a controlled peer of Grok Build's native protocol.
package groktest

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

const sessionRuntimeMarker = "grok-session-store"

// SessionsEnv holds the JSON array of the sessions that the peer's
// session/list reports. An absent value reports none.
const SessionsEnv = "LEAPMUX_TEST_GROK_SESSIONS"

// NewSessionRuntimeFixture supplies the process environment and the receipt of
// one controlled `grok agent --no-leader stdio`.
func NewSessionRuntimeFixture(t *testing.T, home, workingDir, helperPattern string) agenttest.SessionRuntimeFixture {
	t.Helper()
	return agenttest.CreateSessionRuntimeFixture(t, home, workingDir, helperPattern, sessionRuntimeMarker)
}

// RunSessionStorePeer serves `grok agent --no-leader stdio` as Grok Build 2.0
// does for a session listing: initialize advertises session/list, and
// session/list reports the sessions of SessionsEnv on one page. Any other
// request fails the peer.
func RunSessionStorePeer() bool {
	if os.Getenv(agenttest.SessionRuntimeMarkerEnv) != sessionRuntimeMarker {
		return false
	}
	if !slices.Equal(flag.Args(), []string{"agent", "--no-leader", "stdio"}) {
		os.Exit(2)
	}
	if err := agenttest.WriteSessionRuntimeInvocation(); err != nil {
		os.Exit(3)
	}
	sessions := json.RawMessage(`[]`)
	if listed := os.Getenv(SessionsEnv); listed != "" {
		sessions = json.RawMessage(listed)
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil || len(request.ID) == 0 {
			continue
		}
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{
				"sessionCapabilities": map[string]any{"list": map[string]any{}, "resume": map[string]any{}, "close": map[string]any{}},
			}}
		case "session/list":
			result = map[string]any{"sessions": sessions, "nextCursor": nil}
		default:
			os.Exit(4)
		}
		data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
		if err != nil {
			os.Exit(5)
		}
		fmt.Println(string(data))
	}
	if scanner.Err() != nil {
		os.Exit(6)
	}
	os.Exit(0)
	return true
}
