//go:build unix

package grok

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestTheSessionMetadataDoesNotWaitForAFIFO(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	agenttest.WriteFixtureFile(t, filepath.Join(dir, "state.json"), `{"sessionId":"session-1"}`)
	var meta grokSessionMeta
	testutil.RequireNoFIFOWait(t, filepath.Join(dir, "session.json"), func() { meta = readGrokSessionMeta(dir) })
	assert.Equal(t, "session-1", meta.SessionID, "the other files still count")
}
