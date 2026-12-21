//go:build setup_e2e

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestWorkerLifecycleAcceptanceFixture(t *testing.T) {
	t.Setenv("LEAPMUX_E2E_SUPPRESS_WORKER_LIFECYCLE_ACCEPTANCE", "1")
	refused := &testResponseWriter{}
	sendWorkerLifecycleOutcome(refused, lifecycleStale)
	require.Len(t, refused.responses, 1)
	var reply v1.ApplyWorkerLifecycleResponse
	require.NoError(t, proto.Unmarshal(refused.responses[0].GetPayload(), &reply))
	require.Equal(t, lifecycleStale, reply.Outcome)

	accepted := &testResponseWriter{}
	sendWorkerLifecycleOutcome(accepted, lifecycleAccepted)
	require.Empty(t, accepted.responses)

	t.Setenv("LEAPMUX_E2E_SUPPRESS_WORKER_LIFECYCLE_ACCEPTANCE", "")
	sendWorkerLifecycleOutcome(accepted, lifecycleAccepted)
	require.Len(t, accepted.responses, 1)
	require.NoError(t, proto.Unmarshal(accepted.responses[0].GetPayload(), &reply))
	require.Equal(t, lifecycleAccepted, reply.Outcome)
}
