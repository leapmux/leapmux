//go:build unix

package cursor

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
)

func TestNativeDirectoryLaunch(t *testing.T) {
	acptest.CheckDirectoryLaunch(t, Registration(), "session/load", "", true, func(t *testing.T, options agent.Options) {
		if options.Session.IsResume() {
			writeCursorACPPolicyFixture(t, options.HomeDir, options.Session.ResumeID(), `{"agentId":"stored-directory-session","isRunEverything":false}`)
		}
	})
}

func TestHelperDirectoryACP(t *testing.T) {
	acptest.ServeDirectoryLaunchFixture(t, nil, nil)
}
