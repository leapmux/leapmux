//go:build !windows

package service

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

func TestBrowserAgentUploadRefusesAFIFO(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	wd := seedUploadingAgent(t, svc, "agent-tab")
	registerStoredBrowserTab(t, svc, "b-fifo", "agent-tab")
	fifo := filepath.Join(wd, "pipe")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	w := callBrowser(t, d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, uploadRequest("b-fifo", fifo))
	requireBrowserCode(t, w, codes.FailedPrecondition, "not a regular file")
	require.Empty(t, fake.session("b-fifo").actions())
}
