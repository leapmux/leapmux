package deepseekharness

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestSearchTextConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunSearchTextConformance(t, Registration())
}
