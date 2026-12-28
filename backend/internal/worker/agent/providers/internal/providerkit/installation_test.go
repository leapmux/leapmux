package providerkit

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func programLocator(bin string) launch.Locator {
	return launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
		return shellwrap.Spec{Program: bin}, launch.Found
	})
}

func TestParseVersionOutput(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input string
		want  string
		ok    bool
	}{
		{name: "claude", input: "2.1.12 (Claude Code)\n", want: "2.1.12", ok: true},
		{name: "codex", input: "codex-cli 0.180.0\n", want: "0.180.0", ok: true},
		{name: "codex prerelease", input: "codex-cli 0.180.0-alpha.1\n", want: "0.180.0-alpha.1", ok: true},
		{name: "copilot multiline", input: "GitHub Copilot CLI 1.0.83.\nRun 'copilot update' to check for updates.\n", want: "1.0.83", ok: true},
		{name: "opencode", input: "1.2.3\n", want: "1.2.3", ok: true},
		{name: "pi", input: "0.67.1\n", want: "0.67.1", ok: true},
		{name: "ohmypi v prefix and build", input: "omp v0.5.0-beta.2+build.1\n", want: "0.5.0-beta.2+build.1", ok: true},
		{name: "hermes", input: "hermes 0.4.2 (git abc123)\n", want: "0.4.2", ok: true},
		{name: "qoder", input: "qodercli version 1.2.3-rc.1\n", want: "1.2.3-rc.1", ok: true},
		{name: "commandcode", input: "command-code 0.9.1\n", want: "0.9.1", ok: true},
		{name: "deepseekharness", input: "dsh 0.1.0\n", want: "0.1.0", ok: true},
		{name: "muse", input: "muse 1.0.0\n", want: "1.0.0", ok: true},
		{name: "antigravity", input: "agy 1.2.3\n", want: "1.2.3", ok: true},
		{name: "devin two-part", input: "devin 1.0\n", want: "1.0", ok: true},
		{name: "grok", input: "grok 2.0.0\n", want: "2.0.0", ok: true},
		{name: "ansi color wrapped", input: "\x1b[32mv3.4.5\x1b[0m\n", want: "3.4.5", ok: true},
		{name: "second line holds version", input: "Welcome\nversion 4.5.6\n", want: "4.5.6", ok: true},
		{name: "four-part version", input: "tool 1.2.3.4\n", want: "1.2.3.4", ok: true},
		{name: "four-part prerelease", input: "tool 1.2.3.4-rc.1\n", want: "1.2.3.4-rc.1", ok: true},
		{name: "rejects trailing letters", input: "token 1.2abc\n", want: "", ok: false},
		{name: "rejects protocol slash", input: "HTTP/1.1\n", want: "", ok: false},
		{name: "prefers version line over node runtime warning", input: "Warning: Node.js v22.14.0 is experimental\nmycli 1.2.3\n", want: "1.2.3", ok: true},
		{name: "no version", input: "usage: tool [flags]\n", want: "", ok: false},
		{name: "empty", input: "", want: "", ok: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := parseVersionOutput([]byte(tc.input))
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestInspectCLIAndCLIVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses /bin/sh")
	}
	t.Parallel()

	t.Run("parses version from program output", func(t *testing.T) {
		t.Parallel()
		bin := filepath.Join(t.TempDir(), "fake-cli")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho 'GitHub Copilot CLI 1.0.83.'\necho 'Update available'\n")
		inspect := InspectCLI(programLocator(bin), "Fake")
		inst := inspect(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh"}, launch.Lookup{})
		require.NoError(t, inst.VersionErr)
		assert.Equal(t, "1.0.83", inst.Version)
	})

	t.Run("returns ErrNoVersion when output has no version", func(t *testing.T) {
		t.Parallel()
		bin := filepath.Join(t.TempDir(), "fake-cli")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho 'hello world'\n")
		inspect := InspectCLI(programLocator(bin), "Fake")
		inst := inspect(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh"}, launch.Lookup{})
		assert.Empty(t, inst.Version)
		assert.ErrorIs(t, inst.VersionErr, ErrNoVersion)
	})

	t.Run("returns failure with stderr on non-zero exit", func(t *testing.T) {
		t.Parallel()
		bin := filepath.Join(t.TempDir(), "fake-cli")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho 'broken binary' >&2\nexit 2\n")
		inspect := InspectCLI(programLocator(bin), "Fake")
		inst := inspect(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh"}, launch.Lookup{})
		assert.Empty(t, inst.Version)
		require.Error(t, inst.VersionErr)
		assert.NotErrorIs(t, inst.VersionErr, ErrNoVersion)
		assert.Contains(t, inst.VersionErr.Error(), "broken binary")
	})

	t.Run("returns timeout error within limit when program hangs", func(t *testing.T) {
		t.Parallel()
		bin := filepath.Join(t.TempDir(), "fake-cli")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\nsleep 30\n")
		start := time.Now()
		version, err := CLIVersion(t.Context(), programLocator(bin), "Fake", agent.Options{Shell: "/bin/sh"}, 250*time.Millisecond)
		assert.Empty(t, version)
		require.Error(t, err)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Less(t, time.Since(start), 5*time.Second)
	})
}
