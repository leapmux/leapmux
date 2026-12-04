package developertools

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	pty "github.com/aymanbagabas/go-pty"
	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const checkZsh = `
n=$LEAPMUX_SETUP_CHECK_NAME
[[ $(whence -w -- "$n") == "$n: command" && $(whence -p -- "$n") == "$LEAPMUX_SETUP_CHECK_EXE" ]] || exit 1
[[ -n ${_comps[$n]} ]] || exit 1
words=("$n" completi)
CURRENT=2
_describe() { local c; for c in "${completions[@]}"; do [[ "${c%%:*}" == completion ]] && { print -r -- "$LEAPMUX_SETUP_CHECK_MARK"; return 0; }; done; return 1; }
"${_comps[$n]}"
`
const checkBash = `
n=$LEAPMUX_SETUP_CHECK_NAME
[[ -z "$LEAPMUX_SETUP_CHECK_MODULE" || -f "$LEAPMUX_SETUP_CHECK_MODULE" ]] || { printf '%s\n' "$LEAPMUX_SETUP_CHECK_MARK:script"; exit 1; }
[[ $(type -t -- "$n") == file && $(type -P -- "$n") == "$LEAPMUX_SETUP_CHECK_EXE" ]] || exit 1
if ! complete -p "$n" >/dev/null 2>&1; then
    if declare -F _comp_load >/dev/null; then _comp_load "$n"
    elif declare -F _completion_loader >/dev/null; then _completion_loader "$n"
    else printf '%s\n' "$LEAPMUX_SETUP_CHECK_MARK:loader"; exit 1
    fi
fi
[[ "$(complete -p "$n") " == *" -F __start_leapmux "* ]] || exit 1
if ! declare -F _init_completion >/dev/null && ! declare -F _get_comp_words_by_ref >/dev/null; then
    printf '%s\n' "$LEAPMUX_SETUP_CHECK_MARK:loader"; exit 1
fi
COMP_WORDS=("$n" completi); COMP_CWORD=1; COMP_LINE="$n completi"; COMP_POINT=${#COMP_LINE}
__start_leapmux "$n" completi "$n"
for c in "${COMPREPLY[@]}"; do [[ "${c% }" == completion ]] && { printf '%s\n' "$LEAPMUX_SETUP_CHECK_MARK"; exit 0; }; done
exit 1
`

var (
	errBashScriptMissing           = errors.New("the expected Bash completion script is missing")
	errBashLoaderUnavailable       = errors.New("bash-completion autoload support is unavailable")
	errVerificationImageUnprovable = errors.New("automatic verification requires a signed Mach-O executable that macOS can identify")
	errBashCandidateMissing        = errors.New("the Bash completion candidate is unavailable")
)

const checkFish = `
set -l n $LEAPMUX_SETUP_CHECK_NAME
test (type -t $n) = file; and test (command -s $n) = "$LEAPMUX_SETUP_CHECK_EXE"; or exit 1
for candidate in (complete -C "$n completi")
    test (string split -f1 \t -- $candidate) = completion; and echo $LEAPMUX_SETUP_CHECK_MARK; and exit 0
end
exit 1
`

// Nu describes both a declared extern and a PATH executable as "external".
// The caret asks which to bypass the declaration and resolve the program.
const checkNu = `
let n = $env.LEAPMUX_SETUP_CHECK_NAME
let declaration = (which --all $n | get -o 0)
let executable = (which --all $"^($n)" | get -o 0.path)
if $declaration.type? != 'external' or $declaration.path? != $env.LEAPMUX_SETUP_CHECK_MODULE or $executable != $env.LEAPMUX_SETUP_CHECK_EXE {exit 1}
if 'completion' in ($"($n) completi" | commandline complete) {print $env.LEAPMUX_SETUP_CHECK_MARK} else {exit 1}
`
const checkPwsh = `
$n = $env:LEAPMUX_SETUP_CHECK_NAME
$command = Get-Command -Name $n -ErrorAction Stop
if ($command.CommandType -ne 'Application' -or $command.Path -ne $env:LEAPMUX_SETUP_CHECK_EXE) {exit 1}
$line = "$n completi"
$matches = [System.Management.Automation.CommandCompletion]::CompleteInput($line,$line.Length,$null).CompletionMatches.CompletionText
if ($matches -ccontains 'completion' -or $matches -ccontains 'completion ') { Write-Output $env:LEAPMUX_SETUP_CHECK_MARK } else { exit 1 }
`

// ShellVerificationProbeTimeout caps one spelling in the reviewed shell.
const ShellVerificationProbeTimeout = 15 * time.Second

type verificationProbe struct {
	Shell           pb.SetupShell
	Profile         string
	ProfileResolved bool
	BashLogin       bool
	Confirmed       bool
	ScriptDir       string
	Spelling        string
}

func (p verificationProbe) arguments(env []string) ([]string, []string, string, error) {
	var args []string
	var terminalInput string
	confirmed := p.Confirmed
	if confirmed {
		env = append(env, "LEAPMUX_SETUP_CHECK_PROFILE="+p.Profile)
	}
	switch p.Shell {
	case pb.SetupShell_SETUP_SHELL_ZSH:
		if confirmed {
			args = []string{"-f", "-i", "-c", `source "$LEAPMUX_SETUP_CHECK_PROFILE" || exit 1` + "\n" + checkZsh}
		} else {
			args = []string{"-i", "-c", checkZsh}
			if filepath.IsAbs(p.Profile) {
				env = append(env, "ZDOTDIR="+filepath.Dir(p.Profile))
			}
		}
	case pb.SetupShell_SETUP_SHELL_BASH:
		if p.ScriptDir != "" {
			env = append(env, "LEAPMUX_SETUP_CHECK_MODULE="+filepath.Join(p.ScriptDir, p.Spelling))
		}
		args = []string{"-i"}
		probe := checkBash
		if p.BashLogin {
			args = append(args, "-l")
			if confirmed {
				args = append([]string{"--noprofile"}, args...)
				probe = `source "$LEAPMUX_SETUP_CHECK_PROFILE" || exit 1` + "\n" + probe
			}
		} else if confirmed {
			args = append([]string{"--rcfile", p.Profile}, args...)
		}
		args = append(args, "-c", probe)
	case pb.SetupShell_SETUP_SHELL_FISH:
		args = []string{"-i", "-c", checkFish}
	case pb.SetupShell_SETUP_SHELL_NUSHELL:
		if !p.ProfileResolved {
			return nil, nil, "", errors.New("confirm the Nushell configuration before verification")
		}
		module := filepath.Join(p.ScriptDir, completionFileNames(p.Shell)[0])
		env = append(env, "LEAPMUX_SETUP_CHECK_MODULE="+module)
		args = []string{"--config", p.Profile, "--interactive", "--commands", checkNu}
	case pb.SetupShell_SETUP_SHELL_POWERSHELL:
		args = []string{"-NoLogo", "-Command", checkPwsh}
		if confirmed {
			args = []string{"-NoLogo", "-NoProfile", "-Command",
				". $env:LEAPMUX_SETUP_CHECK_PROFILE\nif (-not $?) { exit 1 }\n" + checkPwsh}
		}
	case pb.SetupShell_SETUP_SHELL_ELVISH:
		if p.ProfileResolved {
			args = []string{"-rc", p.Profile}
		}
		// Send no literal marker in the input that the terminal can echo.
		// Print the marker on a fresh line after the editor's control output.
		terminalInput = `var n = $E:LEAPMUX_SETUP_CHECK_NAME; if (eq (search-external $n) $E:LEAPMUX_SETUP_CHECK_EXE) { for c [( $edit:completion:arg-completer[$n] $n completi )] { if (eq $c[stem] completion) { echo; echo $E:LEAPMUX_SETUP_CHECK_MARK } } }; exit` + "\r"
	default:
		return nil, nil, "", errors.New("unsupported verification shell")
	}
	return args, env, terminalInput, nil
}

func verifySpelling(ctx context.Context, h *Host, a Account, v shellVerification, name string) error {
	if v.winners[name] == "" {
		return errors.New("the command is unavailable on the inspected PATH")
	}
	ctx, cancel := context.WithTimeout(ctx, ShellVerificationProbeTimeout)
	defer cancel()
	marker := "leapmux-verified-" + uuid.NewString()
	env := v.probeEnv(h, a, name, marker)
	inst := v.profile.installation
	probe := verificationProbe{
		Shell: inst.Shell, Profile: inst.InteractiveProfile, ProfileResolved: inst.ProfileResolved,
		BashLogin: inst.ProfileScope == bashLoginProfileScope, Confirmed: v.profile.confirmedProfile != nil,
		ScriptDir: v.profile.scriptDir, Spelling: name,
	}
	args, env, terminalInput, err := probe.arguments(env)
	if err != nil {
		return err
	}
	var output []byte
	var waitErr error
	switch inst.Shell {
	case pb.SetupShell_SETUP_SHELL_BASH, pb.SetupShell_SETUP_SHELL_ZSH, pb.SetupShell_SETUP_SHELL_ELVISH:
		output, waitErr = runTerminalVerification(ctx, v, a, probe, args, env, terminalInput)
	default:
		var launchErr error
		output, waitErr, launchErr = runProgramVerification(ctx, v, a, args, env)
		if launchErr != nil {
			return launchErr
		}
	}
	if errors.Is(waitErr, ErrReviewChanged) || errors.Is(waitErr, errVerificationImageUnprovable) {
		return waitErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, line := range strings.Split(string(output), "\n") {
		switch strings.TrimSuffix(line, "\r") {
		case marker:
			if waitErr == nil {
				return nil
			}
		case marker + ":script":
			if inst.Shell == pb.SetupShell_SETUP_SHELL_BASH {
				return errBashScriptMissing
			}
		case marker + ":loader":
			if inst.Shell == pb.SetupShell_SETUP_SHELL_BASH {
				return errBashLoaderUnavailable
			}
		}
	}
	if inst.Shell == pb.SetupShell_SETUP_SHELL_BASH {
		return errBashCandidateMissing
	}
	if waitErr != nil {
		return errors.New("the interactive shell did not confirm command completion")
	}
	return errors.New("the shell did not offer the completion candidate")
}

type verificationProcess interface {
	Wait() error
	Close() error
}

func runTerminalVerification(ctx context.Context, v shellVerification, account Account, probe verificationProbe, args, env []string, input string) ([]byte, error) {
	terminal, err := pty.New()
	if err != nil {
		return nil, err
	}
	defer func() { _ = terminal.Close() }()
	owner, file, err := startTerminalVerification(ctx, terminal, v, account, probe, args, env)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	defer func() {
		_ = owner.Close()
		_ = owner.Wait()
	}()
	if unixTerminal, ok := terminal.(pty.UnixPty); ok {
		// Only the child should hold the slave. Otherwise an exited child
		// cannot end the read from the master.
		_ = unixTerminal.Slave().Close()
	}
	if input != "" {
		if _, err := io.WriteString(terminal, input); err != nil {
			return nil, err
		}
	}
	// Unix PTYs can return an I/O error when the child closes the slave.
	// The output limit also ends the read, but the child may still run.
	type terminalOutput struct {
		data []byte
		err  error
	}
	read := make(chan terminalOutput, 1)
	go func() {
		var output scriptOutput
		_, err := io.Copy(&output, terminal)
		read <- terminalOutput{data: output.buffer.Bytes(), err: err}
	}()
	wait := make(chan error, 1)
	go func() {
		wait <- owner.Wait()
	}()
	select {
	case err := <-wait:
		if runtime.GOOS == "windows" {
			_ = terminal.Close()
		}
		select {
		case output := <-read:
			if errors.Is(output.err, errSetupOutputLimit) {
				return output.data, output.err
			}
			return output.data, err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	case output := <-read:
		if errors.Is(output.err, errSetupOutputLimit) {
			return output.data, output.err
		}
		select {
		case err := <-wait:
			if errors.Is(output.err, errSetupOutputLimit) {
				return output.data, output.err
			}
			return output.data, err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func verificationExecutableForProbe(ctx context.Context, v shellVerification) (verificationExecutable, error) {
	target := v.executable
	if target.resolved == "" {
		var err error
		target, err = executableEvidence(ctx, &inventory{}, v.profile.installation.Executable)
		if err != nil {
			return verificationExecutable{}, err
		}
	}
	return target, nil
}
