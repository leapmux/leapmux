package codex

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestCodexBaseArgsAlwaysEnableRequiredFeatures(t *testing.T) {
	t.Parallel()

	for shared, ownMemory := range map[bool]string{false: "--enable", true: "--disable"} {
		args := codexBaseArgs(agent.Options{SharedMemory: shared})
		assert.Equal(t, []string{
			"--enable", "multi_agent_v2",
			ownMemory, "memories",
			"--enable", "code_mode_interrupt",
			"app-server",
			"--listen", "stdio://",
		}, args)
		// One independently owned app-server process per tab: never a daemon or
		// proxy lifecycle command, whose shared process no tab owns.
		assert.NotContains(t, args, "daemon")
		assert.NotContains(t, args, "proxy")
	}
}
