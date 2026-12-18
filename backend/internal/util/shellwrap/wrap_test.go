package shellwrap

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func wrapTestCommand(t *testing.T, ctx context.Context, spec WrapSpec) (*exec.Cmd, string, string) {
	t.Helper()
	prepared, err := Wrap(ctx, spec)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, prepared.Close()) })
	return prepared.Cmd, prepared.Delimiter, prepared.MetaPrefix
}

func renderedWrapScript(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	script, err := RenderedScriptForTest(cmd)
	require.NoError(t, err)
	return script
}

func homeEnv(home string) []string {
	return []string{
		"HOME=" + home, "ZDOTDIR=" + home, "XDG_CONFIG_HOME=" + home,
		"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"), "XDG_STATE_HOME=" + filepath.Join(home, ".state"),
		"POWERSHELL_TELEMETRY_OPTOUT=1", "DOTNET_CLI_TELEMETRY_OPTOUT=1",
		"XONSHRC=" + filepath.Join(home, "xonsh", "rc.xsh") + string(os.PathListSeparator) + filepath.Join(home, ".xonshrc"),
		"XONSHRC_DIR=" + filepath.Join(home, "xonsh", "rc.d"),
		"XONSH_HISTORY_BACKEND=dummy",
	}
}

const requiredProfileShellsEnv = "LEAPMUX_REQUIRE_PROFILE_SHELLS"

func requireProfileShell(t *testing.T, row, name string) string {
	t.Helper()
	if testing.Short() && os.Getenv(requiredProfileShellsEnv) == "" {
		t.Skipf("skipping %s real-shell integration test in -short mode", row)
	}
	shell, err := exec.LookPath(name)
	if err == nil {
		return shell
	}
	if slices.Contains(strings.Split(os.Getenv(requiredProfileShellsEnv), ","), row) ||
		runtime.GOOS == "windows" && os.Getenv("GITHUB_ACTIONS") == "true" {
		require.NoError(t, err, "required shell %s", row)
	}
	t.Skipf("%s is unavailable: %v", row, err)
	return ""
}

// Load the fixture in the command's scope without an on-disk script or a policy change.
func prependPowerShellProfile(cmd *exec.Cmd, source string) {
	cmd.Args = slices.Insert(cmd.Args, 1, "-NoProfile")
	last := len(cmd.Args) - 1
	cmd.Args[last] = ". {\n" + source + "\n}\n" + cmd.Args[last]
}

// wrapShellCmd is a positional adapter over wrapTestCommand(t, ctx,
// WrapSpec) for the table-style tests below, which predate the struct and
// vary mostly by shell path.
func wrapShellCmd(t *testing.T, ctx context.Context, shell string, loginShell bool, binaryName string,
	stripEnvKeys, baseArgs []string, gate *EnvGatedArgs, workingDir string) (*exec.Cmd, string, string) {
	return wrapTestCommand(t, ctx, WrapSpec{
		Shell:        shell,
		LoginShell:   loginShell,
		Launch:       Spec{Program: binaryName},
		StripEnvKeys: stripEnvKeys,
		BaseArgs:     baseArgs,
		EnvGated:     gate,
		WorkingDir:   workingDir,
	})
}

// testEnvGate is an env gate over two neutral variables.
func testEnvGate(args ...string) *EnvGatedArgs {
	return &EnvGatedArgs{
		EnvVars: []string{"LEAPMUX_TEST_GATE_A", "LEAPMUX_TEST_GATE_B"},
		MetaKey: "test_gate_open",
		Args:    args,
	}
}

func TestBuildShellWrappedCommand_Bash_Interactive(t *testing.T) {
	cmd, delimiter, metaPrefix := wrapShellCmd(t,
		context.Background(), "/bin/bash", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, testEnvGate("--model", "opus"), "/tmp",
	)
	require.NotEmpty(t, delimiter)
	assert.True(t, strings.HasPrefix(delimiter, "__LEAPMUX_READY_"))
	assert.True(t, strings.HasSuffix(delimiter, "__"))
	require.NotEmpty(t, metaPrefix)
	assert.True(t, strings.HasPrefix(metaPrefix, "__LEAPMUX_META_"))

	assert.Equal(t, "/bin/bash", cmd.Path)
	assert.Equal(t, "/tmp", cmd.Dir)
	script := renderedWrapScript(t, cmd)
	require.Len(t, cmd.Args, 5) // bash -i -l -c <cmd>
	assert.Equal(t, "-i", cmd.Args[1])
	assert.Equal(t, "-l", cmd.Args[2])
	assert.Equal(t, "-c", cmd.Args[3])
	for _, state := range []string{"false", "true"} {
		assert.Contains(t, script,
			"__leapmux_print '\\n%s\\n' '"+metaPrefix+"test_gate_open="+state+"' || exit $?\n__leapmux_invoke")
	}
	assert.Contains(t, script, "__leapmux_invoke() {\n__leapmux_print '%s\\n' '"+delimiter+"'")
	assert.Contains(t, script, "unset CLAUDECODE")
	assert.Contains(t, script, "__lm_path='claude'")
	assert.Contains(t, script, "'--output-format'")
	assert.Contains(t, script, "'--model'")
	assert.Contains(t, script, "'opus'")
	assert.Contains(t, script, "LEAPMUX_TEST_GATE_A")
}

func TestBuildShellWrappedCommand_Bash_NonInteractive(t *testing.T) {
	cmd, _, _ := wrapShellCmd(t,
		context.Background(), "/bin/bash", false, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, testEnvGate("--model", "opus"), "/tmp",
	)
	assert.Equal(t, "/bin/bash", cmd.Path)
	require.Len(t, cmd.Args, 3) // bash -c <cmd>
	assert.Equal(t, "-c", cmd.Args[1])
	assert.Contains(t, renderedWrapScript(t, cmd), "__lm_path='claude'")
}

func TestBuildShellWrappedCommand_Zsh(t *testing.T) {
	cmd, delimiter, _ := wrapShellCmd(t,
		context.Background(), "/bin/zsh", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--verbose"}, testEnvGate("--model", "sonnet"), "/home/user",
	)
	assert.Equal(t, "/bin/zsh", cmd.Path)
	require.Len(t, cmd.Args, 5) // zsh -i -l -c <cmd>
	assert.Equal(t, "-i", cmd.Args[1])
	assert.Equal(t, "-l", cmd.Args[2])
	assert.Equal(t, "-c", cmd.Args[3])
	assert.Contains(t, cmd.Args[4], "unset CLAUDECODE")
	assert.Contains(t, cmd.Args[4], "__lm_path='claude'")
	assert.Contains(t, cmd.Args[4], delimiter)
}

func TestBuildShellWrappedCommand_Fish(t *testing.T) {
	cmd, _, _ := wrapShellCmd(t,
		context.Background(), "/usr/bin/fish", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--model", "sonnet"}, nil, "/tmp",
	)
	assert.Equal(t, "/usr/bin/fish", cmd.Path)
	require.Len(t, cmd.Args, 5) // fish -i -l -c <cmd>
	assert.Equal(t, "-i", cmd.Args[1])
	assert.Equal(t, "-l", cmd.Args[2])
	assert.Equal(t, "-c", cmd.Args[3])
	assert.Contains(t, cmd.Args[4], "set --global --unexport CLAUDECODE")
	assert.Contains(t, cmd.Args[4], "set __lm_path 'claude'")
	assert.NotContains(t, cmd.Args[4], "LEAPMUX_TEST_GATE_A")
}

func TestBuildShellWrappedCommand_Tcsh_Interactive(t *testing.T) {
	cmd, delimiter, _ := wrapShellCmd(t,
		context.Background(), "/bin/tcsh", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, testEnvGate("--model", "opus"), "/tmp",
	)
	assert.Equal(t, "/bin/tcsh", cmd.Path)
	require.Len(t, cmd.Args, 3) // tcsh -ic <cmd>
	assert.Equal(t, "-ic", cmd.Args[1])
	script := renderedWrapScript(t, cmd)
	assert.Contains(t, script, "echo' '"+delimiter+"'")
	assert.Contains(t, script, "unsetenv CLAUDECODE")
	assert.NotContains(t, script, "unset CLAUDECODE")
	assert.Contains(t, script, "exec 'claude'")
	assert.NotContains(t, script, `[ -n "$`)
	assert.Contains(t, script, "endif")
	assert.Contains(t, script, "if ( $?LEAPMUX_TEST_GATE_B ) then")
	assert.NotContains(t, script, `$?LEAPMUX_TEST_GATE_B && `)
}

func TestBuildShellWrappedCommand_Tcsh_NonInteractive(t *testing.T) {
	cmd, _, _ := wrapShellCmd(t,
		context.Background(), "/bin/tcsh", false, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, testEnvGate("--model", "opus"), "/tmp",
	)
	assert.Equal(t, "/bin/tcsh", cmd.Path)
	require.Len(t, cmd.Args, 3) // tcsh -c <cmd>
	assert.Equal(t, "-c", cmd.Args[1])
}

func TestBuildShellWrappedCommand_Csh(t *testing.T) {
	cmd, _, _ := wrapShellCmd(t,
		context.Background(), "/bin/csh", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--verbose"}, testEnvGate("--model", "opus"), "/tmp",
	)
	assert.Equal(t, "/bin/csh", cmd.Path)
	require.Len(t, cmd.Args, 3) // csh -ic <cmd>
	assert.Equal(t, "-ic", cmd.Args[1])
	script := renderedWrapScript(t, cmd)
	assert.Contains(t, script, "unsetenv CLAUDECODE")
	assert.NotContains(t, script, "unset CLAUDECODE")
	assert.Contains(t, script, "exec 'claude'")
}

// A csh launch with no probe emits no conditional at all, so the simple path must stay
// free of the seed lines the conditional path needs.
func TestBuildShellWrappedCommand_Csh_NoProbeEmitsNoConditional(t *testing.T) {
	cmd, delimiter, meta := wrapTestCommand(t, context.Background(), WrapSpec{
		Shell:         "/bin/tcsh",
		Launch:        Spec{Program: "/usr/local/bin/node"},
		ControlCLIVar: "LEAPMUX_TEST_CONTROL_CLI",
		StripEnvKeys:  []string{"CLAUDECODE"},
		BaseArgs:      []string{"app-server", "--stdio"},
		WorkingDir:    "/tmp",
	})
	assert.Empty(t, meta)
	script := renderedWrapScript(t, cmd)
	assert.True(t, strings.HasSuffix(script,
		"unsetenv CLAUDECODE; '/bin/echo' ''\n'/bin/echo' '"+delimiter+"' && exec '/usr/local/bin/node' 'app-server' '--stdio'\n"))
	// The control CLI step holds a conditional of its own, which the gate
	// does not need.
	launch, found := strings.CutPrefix(script, cshUnaliasBuiltins+cshReprependControlCLI("LEAPMUX_TEST_CONTROL_CLI"))
	require.True(t, found, "the command starts with the line that frees the builtins and the control CLI step: %q", script)
	assert.NotContains(t, launch, "then")
}

func TestBuildShellWrappedCommand_Nu_Interactive(t *testing.T) {
	cmd, delimiter, _ := wrapShellCmd(t,
		context.Background(), "/usr/bin/nu", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, testEnvGate("--model", "opus"), "/tmp",
	)
	assert.Equal(t, "/usr/bin/nu", cmd.Path)
	require.Len(t, cmd.Args, 5) // nu -i -l -c <cmd>
	assert.Equal(t, "-i", cmd.Args[1])
	assert.Equal(t, "-l", cmd.Args[2])
	assert.Equal(t, "-c", cmd.Args[3])
	assert.Contains(t, cmd.Args[4], "%print "+shellquote.Nushell.Quote(delimiter))
	assert.Contains(t, cmd.Args[4], "%hide-env -i CLAUDECODE")
	assert.Contains(t, cmd.Args[4], `^"claude"`)
	assert.NotContains(t, cmd.Args[4], "exec")
	assert.Contains(t, cmd.Args[4], "LEAPMUX_TEST_GATE_A")
	assert.Contains(t, cmd.Args[4], `"--output-format"`)
	assert.Contains(t, cmd.Args[4], `"stream-json"`)
	assert.Contains(t, cmd.Args[4], `"--model"`)
	assert.Contains(t, cmd.Args[4], `"opus"`)
}

func TestBuildNuCommand_SingleQuoteInArgs(t *testing.T) {
	inner, err := nuDialect{}.buildCommand(prepareShellLaunch(nuDialect{}, WrapSpec{
		Launch:       Spec{Program: "claude"},
		StripEnvKeys: []string{"CLAUDECODE"},
		BaseArgs:     []string{"--output-format", "stream-json"},
		EnvGated:     testEnvGate("--model", "it's-a-model"),
	}, "test", nil), &PreparedLaunch{Delimiter: "__DELIM__", MetaPrefix: "__META__ "})
	require.NoError(t, err)
	assert.Contains(t, inner, `"it's-a-model"`)
	assert.NotContains(t, inner, `'\''`)
}

func TestBuildShellWrappedCommand_Nu_NonInteractive(t *testing.T) {
	cmd, _, _ := wrapShellCmd(t,
		context.Background(), "/usr/bin/nu", false, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, testEnvGate("--model", "opus"), "/tmp",
	)
	assert.Equal(t, "/usr/bin/nu", cmd.Path)
	require.Len(t, cmd.Args, 3) // nu -c <cmd>
	assert.Equal(t, "-c", cmd.Args[1])
}

func TestBuildShellWrappedCommand_PwshCore_Interactive(t *testing.T) {
	for _, shell := range []string{"/usr/bin/pwsh", "/usr/bin/pwsh-preview"} {
		t.Run(shell, func(t *testing.T) {
			cmd, delimiter, _ := wrapShellCmd(t,
				context.Background(), shell, true, "claude",
				[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, testEnvGate("--model", "opus"), "/tmp",
			)
			assert.Equal(t, shell, cmd.Path)
			require.Len(t, cmd.Args, 4) // pwsh -Login -Command <cmd>
			assert.Equal(t, "-Login", cmd.Args[1])
			assert.Equal(t, "-Command", cmd.Args[2])
			assert.Contains(t, cmd.Args[3], "[Console]::Out.WriteLine('"+delimiter+"')")
			assert.Contains(t, cmd.Args[3], "Microsoft.PowerShell.Management\\Remove-Item -LiteralPath 'Env:CLAUDECODE'")
			assert.Contains(t, cmd.Args[3], "__leapmux_lookup 'claude'")
			assert.NotContains(t, cmd.Args[3], "exec")
			assert.Contains(t, cmd.Args[3], "LEAPMUX_TEST_GATE_A")
		})
	}
}

func TestBuildShellWrappedCommand_WindowsPowerShell_Interactive(t *testing.T) {
	for _, shell := range []string{"/usr/bin/powershell", "/usr/bin/powershell-preview"} {
		t.Run(shell, func(t *testing.T) {
			cmd, delimiter, _ := wrapShellCmd(t,
				context.Background(), shell, true, "claude",
				[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, testEnvGate("--model", "opus"), "/tmp",
			)
			assert.Equal(t, shell, cmd.Path)
			require.Len(t, cmd.Args, 3) // powershell -Command <cmd>
			assert.Equal(t, "-Command", cmd.Args[1])
			assert.NotContains(t, cmd.Args, "-Login")
			assert.Contains(t, cmd.Args[2], "[Console]::Out.WriteLine('"+delimiter+"')")
			assert.Contains(t, cmd.Args[2], "Microsoft.PowerShell.Management\\Remove-Item -LiteralPath 'Env:CLAUDECODE'")
			assert.Contains(t, cmd.Args[2], "__leapmux_lookup 'claude'")
			assert.Contains(t, cmd.Args[2], "LEAPMUX_TEST_GATE_A")
		})
	}
}

func TestBuildShellWrappedCommand_Pwsh_NonInteractive(t *testing.T) {
	cmd, _, _ := wrapShellCmd(t,
		context.Background(), "/usr/bin/pwsh", false, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, testEnvGate("--model", "opus"), "/tmp",
	)
	assert.Equal(t, "/usr/bin/pwsh", cmd.Path)
	require.Len(t, cmd.Args, 3) // pwsh -Command <cmd>
	assert.Equal(t, "-Command", cmd.Args[1])
}

func TestBuildShellWrappedCommand_UnknownShell(t *testing.T) {
	cmd, _, _ := wrapShellCmd(t,
		context.Background(), "/usr/bin/profile-shim", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--verbose"}, testEnvGate("--model", "opus"), "/tmp",
	)
	assert.Equal(t, "/usr/bin/profile-shim", cmd.Path)
	require.Len(t, cmd.Args, 5) // defaults to -i -l -c
	assert.Equal(t, "-i", cmd.Args[1])
	assert.Equal(t, "-l", cmd.Args[2])
	assert.Equal(t, "-c", cmd.Args[3])
	assert.Contains(t, cmd.Args[4], "unset CLAUDECODE")
	assert.Contains(t, cmd.Args[4], "__lm_path='claude'")
}

func TestBuildShellWrappedCommand_AppImage_ScrubsEnv(t *testing.T) {
	t.Setenv("APPIMAGE", "/path/to/leapmux-desktop_0.0.1-dev_amd64.AppImage")
	t.Setenv("APPDIR", "/tmp/.mount_xxxxxx")
	t.Setenv("ARGV0", "leapmux-desktop_0.0.1-dev_amd64.AppImage")
	t.Setenv("OWD", "/home/user")
	t.Setenv("PATH_SHOULD_SURVIVE", "/usr/bin:/bin")

	cmd, _, _ := wrapShellCmd(t,
		context.Background(), "/bin/zsh", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, nil, "/tmp",
	)

	assert.Equal(t, "/bin/zsh", cmd.Path)
	require.Len(t, cmd.Args, 5)
	assert.Equal(t, "-i", cmd.Args[1])
	assert.Equal(t, "-l", cmd.Args[2])
	assert.Equal(t, "-c", cmd.Args[3])

	for _, key := range []string{"ARGV0", "APPIMAGE", "APPDIR", "OWD"} {
		assert.False(t, envutil.HasKey(cmd.Env, key), "env var %q should be scrubbed when running inside an AppImage", key)
	}
	assert.True(t, envutil.HasKey(cmd.Env, "PATH_SHOULD_SURVIVE"), "non-AppImage env vars must not be touched")
}

func TestBuildShellWrappedCommand_NoAppImage_PreservesEnv(t *testing.T) {
	t.Setenv("APPIMAGE", "")
	t.Setenv("ARGV0", "should-survive-when-not-in-appimage")

	cmd, _, _ := wrapShellCmd(t,
		context.Background(), "/bin/zsh", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, nil, "/tmp",
	)

	assert.Equal(t, "/bin/zsh", cmd.Path)
	require.Len(t, cmd.Args, 5)
	assert.Nil(t, cmd.Env)
}

func TestBuildShellWrappedCommand_NoModelEffort(t *testing.T) {
	cmd, _, metaPrefix := wrapShellCmd(t,
		context.Background(), "/bin/bash", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, nil, "/tmp",
	)
	assert.Empty(t, metaPrefix)
	script := renderedWrapScript(t, cmd)
	assert.Contains(t, script, "'--output-format'")
	assert.NotContains(t, script, "'--model'")
	assert.NotContains(t, script, "LEAPMUX_TEST_GATE_A")
	assert.NotContains(t, script, "test_gate_open")
}

func TestBuildShellWrappedCommand_NoModelEffort_Nu(t *testing.T) {
	cmd, _, metaPrefix := wrapShellCmd(t,
		context.Background(), "/usr/bin/nu", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, nil, "/tmp",
	)
	assert.Empty(t, metaPrefix)
	assert.NotContains(t, cmd.Args[4], "LEAPMUX_TEST_GATE_A")
}

func TestBuildShellWrappedCommand_NoModelEffort_Pwsh(t *testing.T) {
	cmd, _, metaPrefix := wrapShellCmd(t,
		context.Background(), "/usr/bin/pwsh", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, nil, "/tmp",
	)
	assert.Empty(t, metaPrefix)
	assert.NotContains(t, cmd.Args[3], "LEAPMUX_TEST_GATE_A")
}

func TestBuildShellWrappedCommand_ProbeThirdPartyDefaultModel(t *testing.T) {
	cmd, _, metaPrefix := wrapShellCmd(t,
		context.Background(), "/bin/bash", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, testEnvGate(), "/tmp",
	)
	require.NotEmpty(t, metaPrefix, "a gate writes a metadata prefix even with no conditional args")
	inner := renderedWrapScript(t, cmd)
	assert.Contains(t, inner, "LEAPMUX_TEST_GATE_A")
	assert.Contains(t, inner, metaPrefix+"test_gate_open=false")
	assert.Contains(t, inner, metaPrefix+"test_gate_open=true")
	assert.NotContains(t, inner, "'--model'")
	assert.NotContains(t, inner, "'--effort'")
	parts := strings.SplitN(inner, "\nelse\n", 2)
	require.Len(t, parts, 2, "expected if/else probe structure")
	for _, branch := range parts {
		assert.Contains(t, branch, "__leapmux_invoke '--output-format' 'stream-json'")
	}
}

func TestBuildShellWrappedCommand_ProbeThirdPartyDefaultModel_NuAndPwsh(t *testing.T) {
	nuCmd, _, nuMeta := wrapShellCmd(t,
		context.Background(), "/usr/bin/nu", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, testEnvGate(), "/tmp",
	)
	require.NotEmpty(t, nuMeta)
	assert.Contains(t, nuCmd.Args[4], "LEAPMUX_TEST_GATE_A")
	assert.Contains(t, nuCmd.Args[4], nuMeta+"test_gate_open=true")
	assert.NotContains(t, nuCmd.Args[4], `"--model"`)

	pwshCmd, _, pwshMeta := wrapShellCmd(t,
		context.Background(), "/usr/bin/pwsh", true, "claude",
		[]string{"CLAUDECODE"}, []string{"--output-format", "stream-json"}, testEnvGate(), "/tmp",
	)
	require.NotEmpty(t, pwshMeta)
	assert.Contains(t, pwshCmd.Args[3], "LEAPMUX_TEST_GATE_A")
	assert.Contains(t, pwshCmd.Args[3], pwshMeta+"test_gate_open=true")
	assert.NotContains(t, pwshCmd.Args[3], "'--model'")
}

func TestBuildShellWrappedCommand_ModelEffortInElseBranch(t *testing.T) {
	dialect := posixDialect{shell: "sh"}
	inner, err := dialect.buildCommand(prepareShellLaunch(dialect, WrapSpec{
		Launch:       Spec{Program: "claude"},
		StripEnvKeys: []string{"CLAUDECODE"},
		BaseArgs:     []string{"--output-format", "stream-json"},
		EnvGated:     testEnvGate("--model", "opus", "--effort", "high"),
	}, "test", nil), &PreparedLaunch{Delimiter: "__DELIM__", MetaPrefix: "__META__ "})
	require.NoError(t, err)

	parts := strings.SplitN(inner, "\nelse\n", 2)
	require.Len(t, parts, 2, "expected if/else structure")
	assert.Contains(t, parts[1], "'--model'")
	assert.Contains(t, parts[1], "'--effort'")
	assert.Contains(t, parts[1], "'opus'")
	assert.Contains(t, parts[1], "'high'")

	assert.NotContains(t, parts[0], "'--model'")
	assert.NotContains(t, parts[0], "'--effort'")
}

func TestBuildShellWrappedCommand_CodexUsesCodexEnvMarkers(t *testing.T) {
	cmd, delimiter, metaPrefix := wrapShellCmd(t,
		context.Background(), "/bin/zsh", true, "codex",
		[]string{"CODEX_CI"}, []string{"app-server"}, nil, "/tmp",
	)
	assert.Empty(t, metaPrefix)
	assert.Contains(t, cmd.Args[4], "unset CODEX_CI")
	assert.NotContains(t, cmd.Args[4], "CLAUDECODE")
	assert.Contains(t, cmd.Args[4], "__leapmux_print '\\n%s\\n' '"+delimiter+"'")
	assert.Contains(t, cmd.Args[4], "__lm_path='codex'")
}

func TestBuildShellWrappedCommand_CodexUsesCodexEnvMarkers_NuAndPwsh(t *testing.T) {
	nuCmd, _, _ := wrapShellCmd(t,
		context.Background(), "/usr/bin/nu", true, "codex",
		[]string{"CODEX_CI"}, []string{"app-server"}, nil, "/tmp",
	)
	assert.Contains(t, nuCmd.Args[4], "%hide-env -i CODEX_CI")
	assert.NotContains(t, nuCmd.Args[4], "CLAUDECODE")

	pwshCmd, _, _ := wrapShellCmd(t,
		context.Background(), "/usr/bin/pwsh", true, "codex",
		[]string{"CODEX_CI"}, []string{"app-server"}, nil, "/tmp",
	)
	assert.Contains(t, pwshCmd.Args[3], "Microsoft.PowerShell.Management\\Remove-Item -LiteralPath 'Env:CODEX_CI'")
	assert.NotContains(t, pwshCmd.Args[3], "CLAUDECODE")
}

func TestBuildShellWrappedCommand_QuotesProgramPathWithSpace(t *testing.T) {
	const program = `/Applications/My Tools/node`

	sh := posixDialect{shell: "sh"}
	posix, err := sh.buildCommand(prepareShellLaunch(sh, WrapSpec{
		Launch:   Spec{Program: program},
		BaseArgs: []string{"/opt/zcode.cjs", "app-server", "--stdio"},
	}, "test", nil), &PreparedLaunch{Delimiter: "__DELIM__"})
	require.NoError(t, err)
	assert.Contains(t, posix, "__lm_path='"+program+"'")

	nu, err := nuDialect{}.buildCommand(prepareShellLaunch(nuDialect{}, WrapSpec{
		Launch:   Spec{Program: program},
		BaseArgs: []string{"/opt/zcode.cjs"},
	}, "test", nil), &PreparedLaunch{Delimiter: "__DELIM__"})
	require.NoError(t, err)
	assert.Contains(t, nu, `^"`+program+`"`)

	pwsh, err := pwshDialect{}.buildCommand(prepareShellLaunch(pwshDialect{}, WrapSpec{
		Launch:   Spec{Program: program},
		BaseArgs: []string{"/opt/zcode.cjs"},
	}, "test", nil), &PreparedLaunch{Delimiter: "__DELIM__"})
	require.NoError(t, err)
	assert.Contains(t, pwsh, "__leapmux_lookup '"+program+"'")
}

func TestBuildShellWrappedCommand_EscapesQuoteInProgramPath(t *testing.T) {
	sh := posixDialect{shell: "sh"}
	posix, err := sh.buildCommand(prepareShellLaunch(sh, WrapSpec{Launch: Spec{Program: "/opt/it's/node"}}, "test", nil), &PreparedLaunch{Delimiter: "__DELIM__"})
	require.NoError(t, err)
	assert.Contains(t, posix, `__lm_path='/opt/it'\''s/node'`)

	pwsh, err := pwshDialect{}.buildCommand(prepareShellLaunch(pwshDialect{}, WrapSpec{Launch: Spec{Program: "/opt/it's/node"}}, "test", nil), &PreparedLaunch{Delimiter: "__DELIM__"})
	require.NoError(t, err)
	assert.Contains(t, pwsh, `__leapmux_lookup '/opt/it''s/node'`)

	nu, err := nuDialect{}.buildCommand(prepareShellLaunch(nuDialect{}, WrapSpec{Launch: Spec{Program: `/opt/say"hi"/node`}}, "test", nil), &PreparedLaunch{Delimiter: "__DELIM__"})
	require.NoError(t, err)
	assert.Contains(t, nu, `^"/opt/say\"hi\"/node"`)
}

func TestBuildPwshCommand_PropagatesExitCodes(t *testing.T) {
	pwsh, err := pwshDialect{}.buildCommand(prepareShellLaunch(pwshDialect{}, WrapSpec{Launch: Spec{Program: "/opt/node"}}, "test", nil), &PreparedLaunch{Delimiter: "__DELIM__"})
	require.NoError(t, err)
	assert.Contains(t, pwsh, "exit $LASTEXITCODE")
	assert.Contains(t, pwsh, "if ($null -eq $__lm_selected) { exit 127 }")

	gated, err := pwshDialect{}.buildCommand(prepareShellLaunch(pwshDialect{}, WrapSpec{
		Launch:   Spec{Program: "/opt/node"},
		EnvGated: &EnvGatedArgs{EnvVars: []string{"ELECTRON_RUN_AS_NODE"}, Args: []string{"--node"}},
	}, "test", nil), &PreparedLaunch{Delimiter: "__DELIM__", MetaPrefix: "__META__ "})
	require.NoError(t, err)
	assert.Contains(t, gated, "exit $LASTEXITCODE")
	assert.Contains(t, gated, "if ($null -eq $__lm_selected) { exit 127 }")
}

func TestIsPwsh(t *testing.T) {
	assert.True(t, terminal.IsPwsh("pwsh"))
	assert.True(t, terminal.IsPwsh("powershell"))
	assert.True(t, terminal.IsPwsh("pwsh-preview"))
	assert.True(t, terminal.IsPwsh("powershell-preview"))
	assert.False(t, terminal.IsPwsh("bash"))
	assert.False(t, terminal.IsPwsh("zsh"))
	assert.False(t, terminal.IsPwsh("pwsh-extra-stuff"))
}

func TestBuildShellWrappedCommand_PrefixArgsPrecedeTheBaseArgs(t *testing.T) {
	cmd, delimiter, _ := wrapTestCommand(t, context.Background(), WrapSpec{
		Shell: "/bin/bash",
		Launch: Spec{
			Program:    "/usr/local/bin/node",
			PrefixArgs: []string{"/Applications/ZCode.app/zcode.cjs"},
		},
		BaseArgs:   []string{"app-server", "--stdio"},
		WorkingDir: "/tmp",
	})

	script := renderedWrapScript(t, cmd)
	assert.Contains(t, script, "__lm_path='/usr/local/bin/node'")
	assert.Contains(t, script, delimiter)
	assert.True(t, strings.HasSuffix(script,
		"__leapmux_invoke '/Applications/ZCode.app/zcode.cjs' 'app-server' '--stdio'\n"))
}

func TestBuildShellWrappedCommand_LaunchEnvReachesTheProcess(t *testing.T) {
	cmd, _, _ := wrapTestCommand(t, context.Background(), WrapSpec{
		Shell:      "/bin/bash",
		Launch:     Spec{Program: "/opt/electron", Env: []string{"ELECTRON_RUN_AS_NODE=1"}},
		BaseArgs:   []string{"app-server"},
		WorkingDir: "/tmp",
	})

	assert.Contains(t, cmd.Env, "ELECTRON_RUN_AS_NODE=1")
}

func TestBuildShellWrappedCommand_NoLaunchEnvLeavesTheEnvironmentInherited(t *testing.T) {
	cmd, _, _ := wrapTestCommand(t, context.Background(), WrapSpec{
		Shell:      "/bin/bash",
		Launch:     Spec{Program: "claude"},
		BaseArgs:   []string{"--print"},
		WorkingDir: "/tmp",
	})

	assert.Nil(t, cmd.Env)
	assert.NotEmpty(t, cmd.Environ(), "a nil Env means the parent's environment, not an empty one")
}

func TestBuildShellWrappedCommand_EveryDialectPrependsThePrefixArgs(t *testing.T) {
	for _, shell := range []string{"/bin/bash", "/bin/zsh", "/usr/bin/fish", "/usr/bin/nu", "/usr/bin/elvish", "/usr/bin/pwsh", "/bin/tcsh", "/usr/bin/xonsh"} {
		t.Run(shell, func(t *testing.T) {
			cmd, _, _ := wrapTestCommand(t, context.Background(), WrapSpec{
				Shell:      shell,
				Launch:     Spec{Program: "/opt/node", PrefixArgs: []string{"/opt/zcode.cjs"}},
				BaseArgs:   []string{"app-server"},
				WorkingDir: "/tmp",
			})
			inner := renderedWrapScript(t, cmd)
			script := strings.Index(inner, "zcode.cjs")
			serve := strings.Index(inner, "app-server")
			require.NotEqual(t, -1, script, "the script must reach the command line")
			require.NotEqual(t, -1, serve)
			assert.Less(t, script, serve, "the interpreter's script comes before the program's own args")
		})
	}
}

func TestBuildShellWrappedCommand_EnvGateWithoutVarsIsUnconditional(t *testing.T) {
	cmd, delimiter, metaPrefix := wrapShellCmd(t,
		context.Background(), "/bin/bash", false, "prog",
		nil, []string{"--base"}, &EnvGatedArgs{MetaKey: "unused", Args: []string{"--gated"}}, "/tmp",
	)
	assert.Empty(t, metaPrefix)
	script := renderedWrapScript(t, cmd)
	assert.Contains(t, script, delimiter)
	assert.True(t, strings.HasSuffix(script, "__leapmux_invoke '--base' '--gated'\n"))
}

func TestBuildShellWrappedCommand_EnvGateRejectsUnsafeNames(t *testing.T) {
	for _, gate := range []*EnvGatedArgs{
		{EnvVars: []string{"OK"}, MetaKey: "bad key"},
		{EnvVars: []string{"OK"}, MetaKey: ""},
		{EnvVars: []string{"BAD;echo pwned"}, MetaKey: "ok"},
		{EnvVars: []string{"1STARTS_WITH_DIGIT"}, MetaKey: "ok"},
		{EnvVars: []string{"$HOME"}, MetaKey: "ok"},
	} {
		assert.Panics(t, func() {
			wrapShellCmd(t, context.Background(), "/bin/bash", false, "prog", nil, nil, gate, "/tmp")
		}, "gate %+v", gate)
	}
}

func TestBuildShellWrappedCommand_EveryDialectSetsTheSetEnvEntries(t *testing.T) {
	cases := []struct {
		shell string
		want  []string
	}{
		{"/bin/bash", []string{`export LEAPMUX_TEST_PORT="$__LEAPMUX_PIN_`, `export LEAPMUX_TEST_PATH="$__LEAPMUX_PIN_`}},
		{"/usr/bin/fish", []string{`set --global --export LEAPMUX_TEST_PORT "$__LEAPMUX_PIN_`, `set --global --export LEAPMUX_TEST_PATH "$__LEAPMUX_PIN_`}},
		{"/bin/tcsh", []string{`setenv LEAPMUX_TEST_PORT ${__LEAPMUX_PIN_`, `setenv LEAPMUX_TEST_PATH ${__LEAPMUX_PIN_`}},
		{"/usr/bin/nu", []string{`$env.LEAPMUX_TEST_PORT = $env.__LEAPMUX_PIN_`, `$env.LEAPMUX_TEST_PATH = $env.__LEAPMUX_PIN_`}},
		{"/usr/bin/elvish", []string{`__lm_builtin:set-env 'LEAPMUX_TEST_PORT' (__lm_builtin:get-env '__LEAPMUX_PIN_`, `__lm_builtin:set-env 'LEAPMUX_TEST_PATH' (__lm_builtin:get-env '__LEAPMUX_PIN_`}},
		{"/usr/bin/pwsh", []string{`$env:LEAPMUX_TEST_PORT = $env:__LEAPMUX_PIN_`, `$env:LEAPMUX_TEST_PATH = $env:__LEAPMUX_PIN_`}},
		{"/usr/bin/xonsh", []string{`__leapmux_pin("LEAPMUX_TEST_PORT", "__LEAPMUX_PIN_`, `__leapmux_pin("LEAPMUX_TEST_PATH", "__LEAPMUX_PIN_`}},
	}
	for _, c := range cases {
		t.Run(c.shell, func(t *testing.T) {
			cmd, _, _ := wrapTestCommand(t, context.Background(), WrapSpec{
				Shell:        c.shell,
				Launch:       Spec{Program: "claude"},
				StripEnvKeys: []string{"LEAPMUX_TEST_STRIP"},
				SetEnv:       []string{"LEAPMUX_TEST_PORT=4321", "LEAPMUX_TEST_PATH=/tmp/a b"},
				BaseArgs:     []string{"--port", "4321"},
				WorkingDir:   "/tmp",
			})
			inner := renderedWrapScript(t, cmd)
			for _, want := range c.want {
				assert.Contains(t, inner, want)
			}
			assert.NotContains(t, inner, "/tmp/a b")
			var values []string
			for _, entry := range cmd.Env {
				name, value, _ := strings.Cut(entry, "=")
				if strings.HasPrefix(name, "__LEAPMUX_PIN_") {
					values = append(values, value)
				}
			}
			assert.ElementsMatch(t, []string{"4321", "/tmp/a b"}, values)
			strip := strings.Index(inner, "LEAPMUX_TEST_STRIP")
			set := strings.Index(inner, "LEAPMUX_TEST_PORT")
			program := strings.Index(inner, "claude")
			require.NotEqual(t, -1, strip)
			assert.Less(t, strip, set, "the strip runs before the set, so a key in both keeps the set value")
			assert.Less(t, set, program, "the set runs before the program starts")
		})
	}
}

func TestBuildShellWrappedCommand_SetEnvWinsOverTheInheritedValue(t *testing.T) {
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skip("the test needs /bin/sh")
	}
	cmd, delimiter, _ := wrapTestCommand(t, context.Background(), WrapSpec{
		Shell:      "/bin/sh",
		Launch:     Spec{Program: "/bin/sh"},
		SetEnv:     []string{"LEAPMUX_TEST_VALUE=private value"},
		BaseArgs:   []string{"-c", `printf '%s\n' "$LEAPMUX_TEST_VALUE"`},
		WorkingDir: t.TempDir(),
	})
	cmd.Env = append(cmd.Environ(), "LEAPMUX_TEST_VALUE=inherited")
	out, err := cmd.Output()
	require.NoError(t, err)
	_, after, found := strings.Cut(string(out), delimiter+"\n")
	require.True(t, found, "the wrapper prints its delimiter: %q", out)
	assert.Equal(t, "private value\n", after)
}

func TestBuildShellWrappedCommand_SetEnvRejectsUnsafeEntries(t *testing.T) {
	for _, entry := range []string{"NO_VALUE", "BAD NAME=1", "BAD;rm -rf=1", "=1"} {
		t.Run(entry, func(t *testing.T) {
			assert.Panics(t, func() {
				wrapTestCommand(t, context.Background(), WrapSpec{
					Shell:  "/bin/bash",
					Launch: Spec{Program: "claude"},
					SetEnv: []string{entry},
				})
			})
		})
	}
}

func runWrapped(t *testing.T, spec WrapSpec, extraEnv ...string) (meta, program string) {
	t.Helper()
	cmd, delimiter, _ := wrapTestCommand(t, context.Background(), spec)
	cmd.Env = append(append(cmd.Environ(), "HOME="+t.TempDir()), extraEnv...)
	out, err := cmd.Output()
	require.NoError(t, err, "output: %q", out)
	before, after, found := strings.Cut(string(out), delimiter+"\n")
	require.True(t, found, "the wrapper prints its delimiter: %q", out)
	return before, after
}

func requireShell(t *testing.T, path string) {
	t.Helper()
	if _, err := exec.LookPath(path); err != nil {
		t.Skipf("the test needs %s", path)
	}
}

func TestBuildShellWrappedCommand_SetEnvKeepsTheValueAsStated(t *testing.T) {
	requireShell(t, "/bin/sh")
	_, out := runWrapped(t, WrapSpec{
		Shell:        "/bin/sh",
		Launch:       Spec{Program: "/bin/sh"},
		StripEnvKeys: []string{"LEAPMUX_TEST_BOTH"},
		SetEnv:       []string{"LEAPMUX_TEST_EMPTY=", "LEAPMUX_TEST_EQUALS=a=b", "LEAPMUX_TEST_BOTH=set"},
		BaseArgs:     []string{"-c", `printf '%s|%s|%s\n' "${LEAPMUX_TEST_EMPTY-unset}" "$LEAPMUX_TEST_EQUALS" "$LEAPMUX_TEST_BOTH"`},
		WorkingDir:   t.TempDir(),
	}, "LEAPMUX_TEST_EMPTY=inherited", "LEAPMUX_TEST_BOTH=inherited")
	assert.Equal(t, "|a=b|set\n", out, "an empty value is set and empty, not unset")
}

func TestBuildShellWrappedCommand_TheEnvGateReadsTheSetEnvValue(t *testing.T) {
	requireShell(t, "/bin/sh")
	for _, tc := range []struct {
		name     string
		setEnv   []string
		wantMeta string
		wantArg  string
	}{
		{"the wrapper sets the gate variable", []string{"LEAPMUX_TEST_GATE_A=on"}, "test_gate_open=false", ""},
		{"nothing sets the gate variable", nil, "test_gate_open=true", "gated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta, out := runWrapped(t, WrapSpec{
				Shell:      "/bin/sh",
				Launch:     Spec{Program: "/bin/sh"},
				SetEnv:     tc.setEnv,
				BaseArgs:   []string{"-c", `printf '%s\n' "$1"`, "sh"},
				EnvGated:   testEnvGate("gated"),
				WorkingDir: t.TempDir(),
			}, "LEAPMUX_TEST_GATE_A=", "LEAPMUX_TEST_GATE_B=")
			assert.Contains(t, meta, tc.wantMeta)
			assert.Equal(t, tc.wantArg+"\n", out)
		})
	}
}

func TestBuildShellWrappedCommand_CshSetsTheSetEnvValue(t *testing.T) {
	requireShell(t, "/bin/tcsh")
	for _, tc := range []struct {
		name    string
		gate    *EnvGatedArgs
		setEnv  []string
		wantOut string
	}{
		{"the simple path", nil, []string{"LEAPMUX_TEST_VALUE=private value"}, "private value|\n"},
		{
			"the conditional path",
			testEnvGate("gated"),
			[]string{"LEAPMUX_TEST_VALUE=private value", "LEAPMUX_TEST_GATE_B=on"},
			"private value|\n",
		},
		{"the conditional path with no gate variable", testEnvGate("gated"), []string{"LEAPMUX_TEST_VALUE=private value"}, "private value|gated\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, out := runWrapped(t, WrapSpec{
				Shell:      "/bin/tcsh",
				Launch:     Spec{Program: "/bin/sh"},
				SetEnv:     tc.setEnv,
				BaseArgs:   []string{"-c", `printf '%s|%s\n' "$LEAPMUX_TEST_VALUE" "$1"`, "sh"},
				EnvGated:   tc.gate,
				WorkingDir: t.TempDir(),
			}, "LEAPMUX_TEST_VALUE=inherited", "LEAPMUX_TEST_GATE_A=", "LEAPMUX_TEST_GATE_B=")
			assert.Equal(t, tc.wantOut, out)
		})
	}
}

const environmentObservationPeerArgument = "--leapmux-test-observed-provider"

func TestMain(m *testing.M) {
	if code, handled := envprobe.Run(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	if len(os.Args) == 2 && os.Args[1] == environmentObservationPeerArgument {
		if _, err := os.Stdout.WriteString("provider output\n"); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestWrapObservesTheExternalProviderEnvironment(t *testing.T) {
	t.Parallel()
	if testing.Short() && os.Getenv(requiredProfileShellsEnv) == "" {
		t.Skip("skipping multi-shell observation integration test in -short mode")
	}
	for _, shell := range []string{"sh", "bash", "zsh", "fish", "nu", "pwsh", "powershell", "csh", "tcsh", "xonsh"} {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			shellPath, err := exec.LookPath(shell)
			if err != nil {
				t.Skip("the shell is unavailable")
			}
			executable, err := os.Executable()
			require.NoError(t, err)
			work := t.TempDir()
			const pinned = "first=second;third\nnext line"
			prepared, err := Wrap(t.Context(), WrapSpec{
				Shell: shellPath, WorkingDir: work,
				Launch: Spec{Program: executable}, BaseArgs: []string{environmentObservationPeerArgument},
				SetEnv: []string{"LEAPMUX_OBSERVATION_PIN=" + pinned, "LEAPMUX_OBSERVATION_PATH=state"},
				ObserveEnvironment: &ObservationRequest{
					Variables:     []string{"LEAPMUX_OBSERVATION_PIN", "LEAPMUX_OBSERVATION_UNSET"},
					PathVariables: map[string]string{"LEAPMUX_OBSERVATION_PATH": ""},
				},
			})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, prepared.Close()) })
			output, err := prepared.Cmd.Output()
			require.NoError(t, err)
			lines := strings.Split(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n")
			require.Len(t, lines, 5, string(output))
			require.Empty(t, lines[0])
			encoded, found := strings.CutPrefix(lines[1], prepared.MetaPrefix+envprobe.ObservationKey+"=")
			require.True(t, found, string(output))
			assert.Equal(t, prepared.Delimiter, lines[2])
			assert.Equal(t, "provider output", lines[3])
			data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
			require.NoError(t, err)
			var snapshot envprobe.Snapshot
			require.NoError(t, json.Unmarshal(data, &snapshot))
			assert.Equal(t, pinned, snapshot.Values["LEAPMUX_OBSERVATION_PIN"])
			assert.Contains(t, snapshot.Values, "LEAPMUX_OBSERVATION_UNSET")
			assert.Empty(t, snapshot.Values["LEAPMUX_OBSERVATION_UNSET"])
			assert.Equal(t, filepath.Join(snapshot.WorkingDir, "state"), snapshot.Paths["LEAPMUX_OBSERVATION_PATH"])
		})
	}
}
