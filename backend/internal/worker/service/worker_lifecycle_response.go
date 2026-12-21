//go:build !setup_e2e

package service

import (
	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func sendWorkerLifecycleOutcome(w channel.ResponseWriter, outcome v1.WorkerLifecycleOutcome) {
	sendProtoResponse(w, &v1.ApplyWorkerLifecycleResponse{Outcome: outcome})
}
