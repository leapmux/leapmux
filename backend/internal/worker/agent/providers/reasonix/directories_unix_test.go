//go:build unix

package reasonix

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
)

func TestNativeDirectoryLaunch(t *testing.T) {
	acptest.CheckDirectoryLaunch(t, Registration(), "session/load", "", true, nil)
}

func TestHelperDirectoryACP(t *testing.T) {
	acptest.ServeDirectoryLaunchFixture(t, json.RawMessage(`{
            "sessionId":"stored-directory-session",
            "models":{"currentModelId":"deepseek-flash","availableModels":[{"modelId":"deepseek-flash","name":"DeepSeek Flash"}]}
        }`), nil)
}
