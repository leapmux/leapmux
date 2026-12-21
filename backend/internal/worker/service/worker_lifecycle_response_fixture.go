//go:build setup_e2e

package service

import (
	"os"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func sendWorkerLifecycleOutcome(w channel.ResponseWriter, outcome v1.WorkerLifecycleOutcome) {
	// This fixture lets the admitted child complete its normal shutdown before
	// the client receives acceptance. Refusals still reach the client.
	if outcome == lifecycleAccepted && os.Getenv("LEAPMUX_E2E_SUPPRESS_WORKER_LIFECYCLE_ACCEPTANCE") == "1" {
		return
	}
	sendProtoResponse(w, &v1.ApplyWorkerLifecycleResponse{Outcome: outcome})
}
