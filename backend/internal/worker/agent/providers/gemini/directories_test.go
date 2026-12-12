//go:build unix

package gemini

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/require"
)

func TestAgentDirectories(t *testing.T) {
	agenttest.CheckDirectories(t, Registration(), agent.DirectorySupport{Fresh: true, Resume: true})
	extra := filepath.Join(t.TempDir(), "more files")
	require.NoError(t, os.Mkdir(extra, 0700))
	for _, session := range []agent.SessionInit{agent.FreshSession(), agent.ResumeSession("61c85e0b-c5a4-43c2-9fbb-9fde4f8869b1")} {
		for _, dirs := range [][]string{nil, {extra, t.TempDir()}} {
			runs := agenttest.RunLaunch(t, agenttest.LaunchProbe{Binary: "gemini", Start: func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
				opts.AdditionalDirs, opts.Session = dirs, session
				return Start(ctx, opts, sink)
			}})
			require.Len(t, runs, 1)
			var got []string
			for i, arg := range runs[0].Args {
				if arg == "--include-directories" {
					require.Less(t, i+1, len(runs[0].Args))
					got = append(got, runs[0].Args[i+1])
				}
			}
			require.Equal(t, dirs, got)
		}
	}
	for _, bad := range []string{"/two,paths", "/spaces "} {
		_, err := Start(t.Context(), agent.Options{AdditionalDirs: []string{bad}}, agent.NewProviderServices(&agenttest.Sink{}))
		require.ErrorContains(t, err, "additional directory")
	}
}
