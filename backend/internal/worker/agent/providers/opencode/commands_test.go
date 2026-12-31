package opencode

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenCodeCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, opencodeProvider{})
}

func TestOpenCodeCommandRouteSyncCompletionSteerAndAttachmentGuards(t *testing.T) {
	t.Parallel()

	var (
		commandCalled atomic.Int32
		lastCmd       openCodeCommandRequest
		activeResp    atomic.Bool
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/command":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"name": "review", "description": "Review code", "source": "project"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/skill":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/session/ses_1/command":
			commandCalled.Add(1)
			_ = json.NewDecoder(r.Body).Decode(&lastCmd)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/api/session/active":
			activeMap := map[string]bool{}
			if activeResp.Load() {
				activeMap["ses_1"] = true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": activeMap})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
	require.NoError(t, err)
	sink := &agenttest.Sink{}
	var seq atomic.Uint64
	runtime, err := newOpenCodeSessionRuntime(
		context.Background(),
		openCodeRPC{endpoint: endpoint},
		openCodeSessionInfo{ID: "ses_1"},
		openCodeCatalog{},
		openCodeSessionServices{
			sink:              agent.NewProviderServices(sink),
			claimTurnSequence: func() uint64 { return seq.Add(1) },
			requestRecovery:   func() {},
		},
	)
	require.NoError(t, err)

	// Synchronous command (activeSessions returns idle) completes without turn and checks /command before JoinMemory.
	receipt, err := runtime.SendInput(agent.Input{
		Text:   "/review main",
		Memory: "<leapmux-memory>fact</leapmux-memory>",
	})
	require.NoError(t, err)
	assert.True(t, receipt.CompletedWithoutTurn)
	assert.Equal(t, int32(1), commandCalled.Load())
	assert.Equal(t, "review", lastCmd.Name)
	assert.Contains(t, lastCmd.Text, "main")
	assert.Contains(t, lastCmd.Text, "leapmux-memory")
	assert.Empty(t, runtime.admissions)
	assert.Empty(t, runtime.replyInputs)
	assert.Empty(t, runtime.steers)

	// Rejects attachments on /command explicitly.
	_, err = runtime.SendInput(agent.Input{
		Text:        "/review",
		Attachments: []*leapmuxv1.Attachment{{Filename: "a.txt", MimeType: "text/plain", Data: []byte("hi")}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "attachments")

	// Rejects steering on /command with ErrSteeringUnsupported.
	runtime.setNativeActivity(true, false)
	_, err = runtime.steerQueuedInput(nil, agent.SteerRequest{Content: "/review main", InputID: "in-1", AttemptID: "att-1"})
	assert.ErrorIs(t, err, agent.ErrSteeringUnsupported)
}
