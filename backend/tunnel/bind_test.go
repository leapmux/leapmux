package tunnel

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bindAddrConformanceFixture is the shared cross-language fixture described in
// testdata/tunnel_bind_addr_conformance.json -- read that file's _readme first.
//
// The frontend hand-mirrors net.ParseIP + IsLoopback (frontend/src/lib/ipAddress.ts)
// so the Add-Tunnel dialog can say WHY an address is refused. This side of the
// fixture pins the mirror's ground truth: change what RequireLoopbackBindAddr
// accepts without changing ipAddress.ts, and the TS suite reading the same file
// goes red (and vice versa). Fields mirror the JSON exactly; `Why` is
// documentation, not asserted on.
type bindAddrConformanceFixture struct {
	Cases []struct {
		Input      string `json:"input"`
		Normalized string `json:"normalized"`
		Loopback   bool   `json:"loopback"`
		Why        string `json:"why"`
	} `json:"cases"`
}

// loadBindAddrConformance reads the fixture shared with the frontend suite.
//
// go test runs with CWD = the package dir (backend/tunnel), so the repo-level
// testdata/ dir -- the one home reachable from both backend/tunnel and
// frontend/src/lib -- is two levels up. A file the go tool ignores by name
// ("testdata") but both languages can read is exactly the point.
func loadBindAddrConformance(t *testing.T) bindAddrConformanceFixture {
	t.Helper()
	path := testutil.RepoPath(t, "testdata", "tunnel_bind_addr_conformance.json")
	raw, err := os.ReadFile(path)
	require.NoError(t, err, "the conformance fixture is shared with frontend/src/lib/ipAddress.test.ts")

	var fixture bindAddrConformanceFixture
	require.NoError(t, json.Unmarshal(raw, &fixture))
	// A fixture that silently loads zero cases would make this test pass while
	// asserting nothing -- the one failure mode a shared fixture must not have.
	require.NotEmpty(t, fixture.Cases, "fixture %s loaded no cases", path)
	return fixture
}

// A tunnel listener must not be bindable beyond loopback.
//
// A tunnel forwards into the worker's private network, and its listener
// authenticates nobody. "0.0.0.0" -- from hostile webview content, or from a
// user who just typed it -- turns the machine into an open gateway that any
// host on its network can pivot through.
//
// The cases come from the fixture shared with frontend/src/lib/ipAddress.test.ts.
// This side asserts the Go half of the contract: the rule accepts the value the
// dialog would SUBMIT (`normalized`) iff the dialog predicted acceptance
// (`loopback`). The dialog's own half -- that it normalizes and predicts that way --
// is asserted by the TS suite against the same file.
func TestRequireLoopbackBindAddr(t *testing.T) {
	fixture := loadBindAddrConformance(t)

	seen := make(map[string]bool, len(fixture.Cases))
	for _, c := range fixture.Cases {
		require.False(t, seen[c.Input], "duplicate fixture input %q", c.Input)
		seen[c.Input] = true

		t.Run(fmt.Sprintf("%s=>%q", accepts(c.Loopback), c.Normalized), func(t *testing.T) {
			err := RequireLoopbackBindAddr(c.Normalized)
			if c.Loopback {
				assert.NoError(t, err,
					"fixture says the dialog submits %q for input %q and expects it accepted (%s)",
					c.Normalized, c.Input, c.Why)
				return
			}
			assert.Error(t, err,
				"fixture says %q (from input %q) must be refused (%s); an unauthenticated listener must not be reachable off-machine",
				c.Normalized, c.Input, c.Why)
		})
	}
}

// accepts gives the word for a fixture verdict in a subtest title.
func accepts(loopback bool) string {
	if loopback {
		return "allows"
	}
	return "refuses"
}

// The error must say WHICH rule refused, since the dialog mirrors both separately.
func TestRequireLoopbackBindAddr_ErrorMessages(t *testing.T) {
	assert.ErrorContains(t, RequireLoopbackBindAddr("localhost"), "must be an IP address",
		"a hostname is not parseable, and the message should say so rather than blame loopback")
	assert.ErrorContains(t, RequireLoopbackBindAddr("0.0.0.0"), "loopback",
		"a valid non-loopback IP must be refused for being off-machine")
	assert.ErrorContains(t, RequireLoopbackBindAddr(""), "must be an IP address",
		"an empty address is no IP address; the caller applies its default before the rule")
}
