package copilot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit/providerkittest"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/repopaths"
)

// copilotTrusts reports whether Copilot 1.0.129 trusts path after the user trusted the
// folders. It stores the main checkout of each one. An entry covers the folders below
// it, and the linked worktrees of each repository there.
func copilotTrusts(t *testing.T, folders []string, path string) bool {
	return slices.ContainsFunc(folders, func(folder string) bool {
		entry := mainCheckout(t, folder)
		return pathutil.HasPathPrefix(path, entry) || pathutil.HasPathPrefix(mainCheckout(t, path), entry)
	})
}

// mainCheckout returns the main checkout of the repository that holds path, or path
// itself outside a repository.
func mainCheckout(t *testing.T, path string) string {
	t.Helper()
	top, ok := repopaths.GitToplevel(path)
	if !ok {
		return path
	}
	raw, err := os.ReadFile(filepath.Join(top, ".git"))
	if err != nil {
		return top // A main checkout has a directory there.
	}
	// A linked worktree states <main checkout>/.git/worktrees/<name>.
	gitDir := filepath.FromSlash(strings.TrimSpace(strings.TrimPrefix(string(raw), "gitdir:")))
	return filepath.Dir(filepath.Dir(filepath.Dir(gitDir)))
}

// newCopilotRunTrustHarness is an agent in workingDir on a Copilot that was told to
// trust the folders.
func newCopilotRunTrustHarness(t *testing.T, folders []string, workingDir string, run *agent.RunTrust) (copilotRuntimeHarness, *agenttest.ControlSink) {
	t.Helper()
	verdict, err := json.Marshal(map[string]bool{"trusted": copilotTrusts(t, folders, workingDir)})
	require.NoError(t, err)
	h, sink := newCopilotFolderTrustHarness(t, map[string]string{"session.permissions.folderTrust.isTrusted": string(verdict)})
	h.agent.opts.WorkingDir = workingDir
	h.agent.workspaceTrust.Run = run
	return h, sink
}

// A run asks nobody. Copilot itself trusts a new worktree of a trusted repository, so
// a run changes nothing in its list.
func TestFolderTrustOfARun(t *testing.T) {
	t.Parallel()
	for _, tc := range providerkittest.RunTrustCases(t, ".mcp.json") {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.WantShared, copilotTrusts(t, tc.Trusted, tc.WorkingDir), "the rule of Copilot")
			h, sink := newCopilotRunTrustHarness(t, tc.Trusted, tc.WorkingDir, &agent.RunTrust{SameAs: tc.SameAs})
			h.agent.checkFolderTrust()

			assert.Zero(t, sink.PublishedControlCount(), "a run has nobody to ask")
			assert.Equal(t, []string{"session.permissions.folderTrust.isTrusted"}, h.methods())
			if tc.HoldsFile && !tc.WantShared {
				assert.Equal(t, []agenttest.UntrustedFolder{{Path: tc.WorkingDir, Configuration: []string{"MCP servers"}}}, sink.UntrustedFolders())
			} else {
				assert.Empty(t, sink.UntrustedFolders())
			}
		})
	}
}

// An agent that starts after an input of the user asks about the folder that its run
// left untrusted.
func TestFolderTrustAsksAfterTheRunBelongsToTheUser(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	agenttest.WriteFixtureFile(t, filepath.Join(folder, ".mcp.json"), "{}")
	ofRun, sink := newCopilotRunTrustHarness(t, nil, folder, &agent.RunTrust{})
	ofRun.agent.checkFolderTrust()
	require.Zero(t, sink.PublishedControlCount())
	require.Len(t, sink.UntrustedFolders(), 1)

	later, sink := newCopilotRunTrustHarness(t, nil, folder, nil)
	later.agent.checkFolderTrust()
	assert.Equal(t, 1, sink.PublishedControlCount())
	assert.Empty(t, sink.UntrustedFolders())
}

// Copilot reads the MCP files of each folder from the working directory up to the
// top of the repository.
func TestCopilotProjectStatesMCPServers(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		file       string
		workingDir string
		repository bool
		want       bool
	}{
		"in the working directory":            {file: "a/b/.mcp.json", workingDir: "a/b", repository: true, want: true},
		"in a folder above":                   {file: "a/.mcp.json", workingDir: "a/b", repository: true, want: true},
		"at the top":                          {file: ".github/mcp.json", workingDir: "a/b", repository: true, want: true},
		"below the working directory":         {file: "a/b/c/.mcp.json", workingDir: "a/b", repository: true},
		"above, outside a repository":         {file: ".mcp.json", workingDir: "a/b"},
		"in the folder, outside a repository": {file: "a/b/.mcp.json", workingDir: "a/b", want: true},
		"a file that Copilot does not read":   {file: ".vscode/mcp.json", workingDir: "a/b", repository: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			workingDir := filepath.Join(root, filepath.FromSlash(tc.workingDir))
			require.NoError(t, os.MkdirAll(workingDir, 0o755))
			if tc.repository {
				agenttest.WriteFixtureFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
			}
			agenttest.WriteFixtureFile(t, filepath.Join(root, filepath.FromSlash(tc.file)), "{}")
			assert.Equal(t, tc.want, copilotProjectStatesMCPServers(workingDir))
		})
	}
}
