//go:build unix

package grok

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
)

func TestNativeDirectoryLaunch(t *testing.T) {
	acptest.CheckDirectoryLaunch(t, Registration(), "session/resume", "", true, nil)
}

func TestHelperDirectoryACP(t *testing.T) {
	acptest.ServeDirectoryLaunchFixture(t, nil, nil)
}
