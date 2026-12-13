//go:build unix

package kiro

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
)

func TestNativeDirectoryLaunch(t *testing.T) {
	acptest.CheckDirectoryLaunch(t, Registration(), "session/load", "", false, nil)
}

func TestHelperDirectoryACP(t *testing.T) {
	acptest.ServeDirectoryLaunchFixture(t, nil, func(sessionID, text string) []byte {
		update, err := json.Marshal(map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]string{"type": "text", "text": text},
			"_meta":         map[string]any{"kiro": map[string]string{"replayId": "directory-marker-reply"}},
		})
		if err != nil {
			panic(err)
		}
		return acptest.SessionUpdate(t, sessionID, update)
	})
}
