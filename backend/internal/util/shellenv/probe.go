// Package shellenv probes environment variables from a user's interactive or
// non-interactive login shell by self-executing the current binary through
// internal/util/envprobe.
package shellenv

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/procutil"
)

// Options configures a shell environment probe.
type Options struct {
	// Shell is the shell executable path or name. When empty,
	// terminal.ResolveDefaultShell() is used.
	Shell      string
	LoginShell bool
	WorkingDir string
	// Env is ordered, with the last duplicate winning. Nil inherits the current
	// process environment with AppImage variables scrubbed and Windows PATH refreshed.
	Env       []string
	Variables []string
	// PathVariables maps a variable to the characters its consumer trims.
	PathVariables map[string]string
}

// Probe runs the user's shell (optionally as an interactive login shell) to
// execute the current binary's internal envprobe command, returning the
// captured snapshot. Requested values travel only through envprobe stdout JSON,
// never command arguments or temporary files.
func Probe(ctx context.Context, opts Options) (envprobe.Snapshot, bool) {
	request := envprobe.Request{
		Variables:     opts.Variables,
		PathVariables: opts.PathVariables,
	}
	probeArgs, err := request.Arguments()
	if err != nil {
		panic(err)
	}
	executable, err := os.Executable()
	if err != nil {
		return envprobe.Snapshot{}, false
	}
	shellPath := opts.Shell
	if shellPath == "" {
		shellPath = terminal.ResolveDefaultShell()
	}
	workingDir := opts.WorkingDir
	if workingDir == "" {
		workingDir = os.TempDir()
	}

	var (
		cmd     *exec.Cmd
		cleanup func() error
		ok      bool
	)
	if terminal.ShellBaseName(shellPath) == "cmd" {
		program, preparedEnv, envOK := prepareCmdExeEnvironment(shellPath, workingDir, opts.Env)
		if !envOK {
			return envprobe.Snapshot{}, false
		}
		cmd, ok = prepareCmdExeCommand(ctx, program, opts.LoginShell, executable, probeArgs)
		if !ok {
			return envprobe.Snapshot{}, false
		}
		cmd.Dir = workingDir
		cmd.Env = preparedEnv
		procutil.HideConsoleWindow(cmd)
		procutil.DetachFromTerminal(cmd)
	} else {
		cmd, cleanup, ok = prepareWrappedProbeCommand(ctx, shellPath, opts.LoginShell, workingDir, opts.Env, executable, probeArgs)
		if !ok {
			return envprobe.Snapshot{}, false
		}
	}

	var stdout bytes.Buffer
	cmd.Stdout = &stdout

	// A profile can leave a descendant holding stdout after the probe exits.
	// ProcessOwner limits that pipe wait and terminates the shell process tree
	// on context cancellation or cleanup.
	owner := procutil.PrepareProcess(cmd)
	runErr := owner.Start()
	if runErr == nil {
		runErr = owner.Wait()
	}
	cleanupErr := errors.Join(owner.Close(), closeProbeFiles(cleanup))
	if errors.Is(runErr, exec.ErrWaitDelay) {
		runErr = nil
	}
	if ctx.Err() != nil || errors.Join(runErr, cleanupErr) != nil {
		return envprobe.Snapshot{}, false
	}
	snapshot, err := envprobe.Decode(stdout.Bytes())
	if err != nil {
		return envprobe.Snapshot{}, false
	}
	for _, name := range opts.Variables {
		if _, present := snapshot.Values[name]; !present {
			return envprobe.Snapshot{}, false
		}
	}
	return snapshot, true
}

func prepareCmdExeEnvironment(shellPath, workingDir string, explicitEnv []string) (program string, env []string, ok bool) {
	if explicitEnv != nil {
		env = slices.Clone(explicitEnv)
		resolved, err := shellwrap.ResolvePreparedShell(&exec.Cmd{Dir: workingDir, Env: env}, shellPath)
		if err != nil {
			// Fall back to the refreshed host PATH when the explicit snapshot
			// narrows PATH (for example, to a test directory without the shell).
			host := &exec.Cmd{Dir: workingDir}
			_ = shellwrap.RefreshCommandPath(host)
			resolved, err = shellwrap.ResolvePreparedShell(host, shellPath)
			if err != nil {
				return "", nil, false
			}
		}
		return resolved, env, true
	}

	host := &exec.Cmd{Dir: workingDir}
	// A Windows PATH refresh failure falls back to the last known PATH.
	_ = shellwrap.RefreshCommandPath(host)
	envutil.ScrubAppImageEnv(host)
	resolved, err := shellwrap.ResolvePreparedShell(host, shellPath)
	if err != nil {
		return "", nil, false
	}
	return resolved, host.Env, true
}

func prepareWrappedProbeCommand(
	ctx context.Context,
	shellPath string,
	loginShell bool,
	workingDir string,
	explicitEnv []string,
	executable string,
	probeArgs []string,
) (*exec.Cmd, func() error, bool) {
	resolvedShell := shellPath
	if explicitEnv != nil {
		if resolved, err := shellwrap.ResolvePreparedShell(&exec.Cmd{Dir: workingDir, Env: explicitEnv}, shellPath); err == nil {
			resolvedShell = resolved
		}
	}
	spec := shellwrap.WrapSpec{
		Shell:      resolvedShell,
		LoginShell: loginShell,
		WorkingDir: workingDir,
		Launch:     shellwrap.Spec{Program: executable},
		BaseArgs:   probeArgs,
	}
	prepared, err := shellwrap.Wrap(ctx, spec)
	if err != nil {
		return nil, nil, false
	}
	cmd := prepared.Cmd
	if explicitEnv != nil {
		cmd.Env = slices.Clone(explicitEnv)
	}
	return cmd, prepared.Close, true
}

func closeProbeFiles(cleanup func() error) error {
	if cleanup == nil {
		return nil
	}
	return cleanup()
}

func prepareProbeCommand(
	ctx context.Context,
	shellPath string,
	loginShell bool,
	executable string,
	probeArgs []string,
) (*exec.Cmd, func() error, bool) {
	if terminal.ShellBaseName(shellPath) == "cmd" {
		cmd, ok := prepareCmdExeCommand(ctx, shellPath, loginShell, executable, probeArgs)
		return cmd, nil, ok
	}
	return prepareWrappedProbeCommand(ctx, shellPath, loginShell, "", nil, executable, probeArgs)
}

// buildCmdExeCommandLine formats a raw Win32 CreateProcess command line for
// cmd.exe /C. Go's syscall.EscapeArg escapes embedded quotes as \" for
// CommandLineToArgvW, which cmd.exe does not unescape. Passing the command
// line directly via SysProcAttr.CmdLine with an outer quote pair around the
// quoted executable and arguments ensures cmd.exe strips only the outer quotes
// (Rule 2 of `cmd /?`), preserving spaces and metacharacters such as & and ()
// in paths like `C:\Program Files (x86)\...`.
func buildCmdExeCommandLine(shellPath string, loginShell bool, executable string, probeArgs []string) (string, bool) {
	if shellPath == "" || executable == "" {
		return "", false
	}
	if strings.ContainsAny(shellPath, "\"\r\n\x00") || strings.ContainsAny(executable, "\"\r\n\x00") {
		return "", false
	}
	if strings.HasSuffix(shellPath, `\`) || strings.HasSuffix(executable, `\`) {
		return "", false
	}
	var b strings.Builder
	b.WriteString(quoteCmdExeArg0(shellPath))
	if loginShell {
		for _, flag := range terminal.LoginShellArgs(shellPath) {
			b.WriteByte(' ')
			b.WriteString(flag)
		}
	}
	b.WriteString(` /C ""`)
	b.WriteString(executable)
	b.WriteByte('"')
	for _, arg := range probeArgs {
		if strings.ContainsAny(arg, "\"\r\n\x00") {
			return "", false
		}
		b.WriteByte(' ')
		b.WriteString(quoteCmdExeArgument(arg))
	}
	b.WriteByte('"')
	return b.String(), true
}

func quoteCmdExeArg0(s string) string {
	if strings.ContainsAny(s, " \t/&<>()@^|;,=%!") {
		return `"` + s + `"`
	}
	return s
}

func quoteCmdExeArgument(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t&<>()@^|;,=%!") {
		return s
	}
	trailingSlashes := len(s) - len(strings.TrimRight(s, `\`))
	return `"` + s + strings.Repeat(`\`, trailingSlashes) + `"`
}
