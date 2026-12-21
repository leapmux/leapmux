package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/version"
)

func TestWorkerPreflight(t *testing.T) {
	t.Parallel()
	registered := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
	cfg := filepath.Join(t.TempDir(), "worker.yaml")
	require.NoError(t, os.WriteFile(cfg, []byte("{}\n"), 0o600))
	valid := []string{"daemon", "worker", "run", "--config", cfg, "--data-dir", registered.DataDir}
	var buf bytes.Buffer
	for _, args := range [][]string{nil, valid} {
		buf.Reset()
		require.NoError(t, runWorkerPreflight(args, &buf))
		require.Equal(t, 1, bytes.Count(buf.Bytes(), []byte("\n")))
		build, err := sshworker.ParseWorkerPreflight(buf.Bytes())
		require.NoError(t, err)
		require.True(t, proto.Equal(version.BuildInfoProto(), build))
	}
	require.NoError(t, os.WriteFile(cfg, []byte("bad: [\n"), 0o600))
	for _, args := range [][]string{valid, {"daemon", "hub", "run"}, {"daemon", "worker", "stop"}, {"daemon", "worker", "run", "--data-dir", t.TempDir()}} {
		buf.Reset()
		require.Error(t, runWorkerPreflight(args, &buf))
		require.Empty(t, buf.String())
	}
	require.NoFileExists(t, registered.DBPath())
	require.NoFileExists(t, lifecycle.PathsOf(registered.DataDir).RuntimeRecord)
}
