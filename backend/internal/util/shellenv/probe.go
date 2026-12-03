// Package shellenv probes environment variables from a user's interactive or
// non-interactive login shell by self-executing the current binary through
// internal/util/envprobe.
package shellenv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"

	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/procutil"
)

// Options configures a shell environment probe.
type Options struct {
	// Shell is the shell executable path or name. When empty, DefaultShell() is used.
	Shell      string
	LoginShell bool
	WorkingDir string
	// Env is ordered, with the last duplicate winning. Nil inherits the current
	// process environment with AppImage variables scrubbed.
	Env       []string
	Variables []string
	// PathVariables maps a variable to the characters its consumer trims.
	PathVariables map[string]string
}

// DefaultShell returns the fallback interactive shell for the host OS.
func DefaultShell() string {
	if runtime.GOOS == "windows" {
		if pwsh, err := exec.LookPath("pwsh"); err == nil {
			return pwsh
		}
		if ps, err := exec.LookPath("powershell"); err == nil {
			return ps
		}
		if comspec := strings.TrimSpace(os.Getenv("COMSPEC")); comspec != "" {
			return comspec
		}
		return "cmd.exe"
	}
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		return sh
	}
	return "/bin/sh"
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
		shellPath = DefaultShell()
	}
	workingDir := opts.WorkingDir
	if workingDir == "" {
		workingDir = os.TempDir()
	}

	cmd, ok := prepareProbeCommand(ctx, shellPath, opts.LoginShell, executable, probeArgs)
	if !ok {
		return envprobe.Snapshot{}, false
	}
	cmd.Dir = workingDir
	if opts.Env != nil {
		cmd.Env = append([]string{}, opts.Env...)
	} else {
		envutil.ScrubAppImageEnv(cmd)
	}
	procutil.HideConsoleWindow(cmd)
	procutil.DetachFromTerminal(cmd)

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
	cleanupErr := owner.Close()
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

func prepareProbeCommand(
	ctx context.Context,
	shellPath string,
	loginShell bool,
	executable string,
	probeArgs []string,
) (*exec.Cmd, bool) {
	shellName := terminal.ShellBaseName(shellPath)
	if shellName == "cmd" {
		return prepareCmdExeCommand(ctx, shellPath, loginShell, executable, probeArgs)
	}
	command := buildProbeCommand(shellName, executable, probeArgs)
	shellArgs := terminal.CommandArgs(shellPath, loginShell, command)
	return exec.CommandContext(ctx, shellPath, shellArgs...), true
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

func buildProbeCommand(shellName, executable string, probeArgs []string) string {
	switch {
	case terminal.IsPwsh(shellName):
		parts := make([]string, 0, len(probeArgs)+2)
		parts = append(parts, "&", shellquote.PowerShell.Quote(executable))
		for _, arg := range probeArgs {
			parts = append(parts, shellquote.PowerShell.Quote(arg))
		}
		return strings.Join(parts, " ")
	case shellName == "nu":
		parts := make([]string, 0, len(probeArgs)+1)
		parts = append(parts, "^"+nuQuote(executable))
		for _, arg := range probeArgs {
			parts = append(parts, nuQuote(arg))
		}
		return strings.Join(parts, " ")
	case shellName == "elvish":
		parts := make([]string, 0, len(probeArgs)+1)
		parts = append(parts, "(builtin:external "+elvishQuote(executable)+")")
		for _, arg := range probeArgs {
			parts = append(parts, elvishQuote(arg))
		}
		return "use builtin; " + strings.Join(parts, " ")
	case shellName == "xonsh":
		quoted := make([]string, 0, len(probeArgs)+1)
		quoted = append(quoted, strconv.Quote(executable))
		for _, arg := range probeArgs {
			quoted = append(quoted, strconv.Quote(arg))
		}
		return fmt.Sprintf(
			"import subprocess as __lm_sp, sys as __lm_sys; __lm_sys.exit(__lm_sp.call([%s], env=__xonsh__.env.detype()))",
			strings.Join(quoted, ", "),
		)
	case shellName == "csh" || shellName == "tcsh":
		parts := make([]string, 0, len(probeArgs)+1)
		parts = append(parts, cshQuote(executable))
		for _, arg := range probeArgs {
			parts = append(parts, cshQuote(arg))
		}
		return strings.Join(parts, " ")
	default:
		return "exec " + shellquote.POSIX.Command(executable, probeArgs...)
	}
}

var nuReplacer = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

func nuQuote(s string) string {
	return `"` + nuReplacer.Replace(s) + `"`
}

func elvishQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func cshQuote(s string) string {
	// csh single-quoted strings interpret ! for history expansion unless escaped.
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			b.WriteString(`'\''`)
		case '!':
			b.WriteString(`'\!'`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('\'')
	return b.String()
}
