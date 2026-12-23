//go:build !windows

package service

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func testArtifactSourcePathPlatformGuards(t *testing.T, dispatcher *testServiceDispatcher, direct channel.Caller, dir string) {
	t.Helper()
	// Unreadable file returns PermissionDenied (unless running as root).
	if os.Geteuid() != 0 {
		unreadable := filepath.Join(dir, "secret.md")
		require.NoError(t, os.WriteFile(unreadable, []byte("# Secret"), 0o000))
		t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })
		res := callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
			&leapmuxv1.PublishArtifactRequest{RequestId: "unreadable", SourcePath: unreadable}, nil)
		require.Len(t, res.errors, 1)
		assert.EqualValues(t, codes.PermissionDenied, res.errors[0].code)
	}
	// The open of a FIFO does not wait for a writer, and the check of the descriptor refuses it.
	fifoPath := filepath.Join(dir, "pipe.md")
	require.NoError(t, syscall.Mkfifo(fifoPath, 0o600))
	res := callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "fifo", SourcePath: fifoPath}, nil)
	require.Len(t, res.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, res.errors[0].code)
}
