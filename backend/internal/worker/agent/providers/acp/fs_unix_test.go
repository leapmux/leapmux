//go:build unix

package acp

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// handleACPOutput dispatches every frame of the agent, so a request for a FIFO must not hold
// it. The agent gets an error for its request, and the next frame gets its answer.
func TestACPFSRefusesAFIFOAndHandlesTheNextFrame(t *testing.T) {
	t.Parallel()
	for _, method := range []string{acpMethodFSReadTextFile, acpMethodFSWriteTextFile} {
		t.Run(filepath.Base(method), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			fifo, file := filepath.Join(dir, "fifo"), filepath.Join(dir, "file")
			agenttest.WriteFixtureFile(t, file, "text")
			frame := func(id int, method, path string) *providerkit.ParsedLine {
				return providerkit.ParseLine(fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%d,"method":%q,"params":{"sessionId":"session-1","path":%q,"content":"x"}}`, id, method, path))
			}
			stdin := &agenttest.Stdin{}
			base, _ := newACPTurnBase(t, stdin)
			testutil.RequireNoFIFOWait(t, fifo, func() { base.handleACPOutput(frame(7, method, fifo)) })
			base.handleACPOutput(frame(8, acpMethodFSReadTextFile, file))

			var replies []string
			testutil.RequireEventually(t, func() bool {
				replies = strings.Split(strings.TrimSpace(stdin.String()), "\n")
				return len(replies) == 2
			}, "each request gets a reply")
			byID := map[string]acpFSWireResponse{}
			for _, reply := range replies {
				var response acpFSWireResponse
				require.NoError(t, json.Unmarshal([]byte(reply), &response))
				byID[string(response.ID)] = response
			}
			require.NotNil(t, byID["7"].Error)
			assert.Equal(t, method+": open "+fifo+": path is not a regular file", byID["7"].Error.Message)
			assert.Nil(t, byID["8"].Error)
			assert.JSONEq(t, `{"content":"text"}`, string(byID["8"].Result))
		})
	}
}
