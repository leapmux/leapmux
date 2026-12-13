//go:build unix

package gemini

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
)

func TestNativeDirectoryLaunch(t *testing.T) {
	acptest.CheckDirectoryLaunch(t, Registration(), "session/load", "--include-directories", true, nil)
}

func TestHelperDirectoryACP(t *testing.T) {
	acptest.ServeDirectoryLaunchFixture(t, nil, nil)
}
