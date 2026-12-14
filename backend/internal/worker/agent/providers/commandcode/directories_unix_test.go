//go:build unix

package commandcode

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestNativePrimaryDirectoryLaunch(t *testing.T) {
	agenttest.CheckPrimaryDirectoryLaunch(t, Registration(), agent.Options{})
}
