// Package agentdirtest builds agent directories for the tests of the
// providers. The directories lie under a base of the test, never under the
// user's own $XDG_RUNTIME_DIR, $TMPDIR or /tmp.
package agentdirtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
)

// NewDirs returns the agent directories of specs under bases, or under one
// short base (see testutil.ShortTempDir) when bases is empty. It returns once
// the sweep ended.
func NewDirs(t testing.TB, specs []agentdir.Spec, bases ...string) *agentdir.Dirs {
	t.Helper()
	if len(bases) == 0 {
		bases = []string{testutil.ShortTempDir(t, "ad")}
	}
	dirs, err := agentdir.Start(context.Background(), agentdir.Config{Specs: specs, Bases: bases})
	require.NoError(t, err)
	<-dirs.Swept()
	return dirs
}

// NewDir returns one agent directory of spec, which the end of the test
// closes.
func NewDir(t testing.TB, spec agentdir.Spec) *agentdir.Dir {
	t.Helper()
	dir, err := NewDirs(t, []agentdir.Spec{spec}).New(context.Background(), spec)
	require.NoError(t, err)
	t.Cleanup(func() { _ = dir.Close() })
	return dir
}
