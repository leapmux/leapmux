//go:build unix

package muse

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestTheUsageScanDoesNotWaitForAFIFO(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	var err error
	testutil.RequireNoFIFOWait(t, path, func() {
		_, _, err = scanMuseSessionFile(t.Context(), path, agent.UsageScanCursor{}, func(agent.UsageRecord) error { return nil })
	})
	assert.ErrorIs(t, err, regularfile.ErrNotRegular)
}
