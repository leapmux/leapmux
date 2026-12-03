package developertools

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	pty "github.com/aymanbagabas/go-pty"
	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/procutil"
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
[[ $(type -t -- "$n") == file && $(type -P -- "$n") == "$LEAPMUX_SETUP_CHECK_EXE" ]] || exit 1
if ! complete -p "$n" >/dev/null 2>&1; then
    if declare -F _comp_load >/dev/null; then _comp_load "$n"; elif declare -F _completion_loader >/dev/null; then _completion_loader "$n"; fi
fi
[[ "$(complete -p "$n") " == *" -F __start_leapmux "* ]] || exit 1
COMP_WORDS=("$n" completi); COMP_CWORD=1; COMP_LINE="$n completi"; COMP_POINT=${#COMP_LINE}
__start_leapmux "$n" completi "$n"
for c in "${COMPREPLY[@]}"; do [[ "${c% }" == completion ]] && { printf '%s\n' "$LEAPMUX_SETUP_CHECK_MARK"; exit 0; }; done
exit 1
`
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

func verifySpelling(ctx context.Context, h *Host, a Account, v shellVerification, name string) error {
	if v.winners[name] == "" {
		return errors.New("the command is unavailable on the inspected PATH")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	marker := "leapmux-verified-" + uuid.NewString()
	env := v.probeEnv(h, a, name, marker)
	inst := v.profile.installation
	var args []string
	switch inst.Shell {
	case pb.SetupShell_SETUP_SHELL_ZSH:
		args = []string{"-i", "-l", "-c", checkZsh}
	case pb.SetupShell_SETUP_SHELL_BASH:
		args = []string{"-i"}
		if inst.ProfileScope == bashLoginProfileScope {
			args = append(args, "-l")
		}
		args = append(args, "-c", checkBash)
	case pb.SetupShell_SETUP_SHELL_FISH:
		args = []string{"-i", "-c", checkFish}
	case pb.SetupShell_SETUP_SHELL_NUSHELL:
		if !inst.ProfileResolved {
			return errors.New("confirm the Nushell configuration before verification")
		}
		module := filepath.Join(v.profile.scriptDir, completionFileNames(inst.Shell)[0])
		env = append(env, "LEAPMUX_SETUP_CHECK_MODULE="+module)
		args = []string{"--config", inst.InteractiveProfile, "--interactive", "--commands", checkNu}
	case pb.SetupShell_SETUP_SHELL_POWERSHELL:
		args = []string{"-NoLogo", "-Command", checkPwsh}
	case pb.SetupShell_SETUP_SHELL_ELVISH:
		return verifyElvish(ctx, a, inst, env, marker)
	default:
		return errors.New("unsupported verification shell")
	}
	cmd := exec.CommandContext(ctx, inst.Executable, args...)
	cmd.Dir = a.Home
	cmd.Env = env
	var output scriptOutput
	cmd.Stdout = &output
	cmd.WaitDelay = time.Second
	owner := procutil.PrepareProcess(cmd)
	if err := owner.Start(); err != nil {
		return err
	}
	defer func() { _ = owner.Close() }()
	if err := owner.Wait(); err != nil {
		return errors.New("the interactive shell did not confirm command completion")
	}
	for _, line := range strings.Split(output.buffer.String(), "\n") {
		if strings.TrimSuffix(line, "\r") == marker {
			return nil
		}
	}
	return errors.New("the shell did not offer the completion candidate")
}

func verifyElvish(ctx context.Context, a Account, inst *pb.SetupShellInstallation, env []string, marker string) error {
	terminal, err := pty.New()
	if err != nil {
		return err
	}
	defer func() { _ = terminal.Close() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	args := []string{}
	if inst.ProfileResolved {
		args = []string{"-rc", inst.InteractiveProfile}
	}
	owner, err := procutil.PreparePTYProcess(ctx, terminal, procutil.PTYLaunch{Program: inst.Executable, Args: args, Env: env, Dir: a.Home})
	if err != nil {
		return err
	}
	if err := owner.Start(); err != nil {
		return err
	}
	defer func() { _ = owner.Close() }()
	// Elvish provides edit:completion only in the interactive editor. A pipe
	// starts a reduced REPL that cannot exercise the registered completer.
	const command = `var n = $E:LEAPMUX_SETUP_CHECK_NAME; if (eq (search-external $n) $E:LEAPMUX_SETUP_CHECK_EXE) { for c [( $edit:completion:arg-completer[$n] $n completi )] { if (eq $c[stem] completion) { echo $E:LEAPMUX_SETUP_CHECK_MARK } } }; exit`
	if _, err := io.WriteString(terminal, command+"\r"); err != nil {
		return err
	}
	result := make(chan bool, 1)
	go func() {
		var out bytes.Buffer
		block := make([]byte, 4096)
		for out.Len() < maxSetupText {
			n, e := terminal.Read(block)
			out.Write(block[:n])
			if bytes.Contains(out.Bytes(), []byte(marker)) {
				result <- true
				return
			}
			if e != nil {
				break
			}
		}
		result <- false
	}()
	select {
	case ok := <-result:
		if !ok {
			return errors.New("the Elvish shell did not offer the completion candidate")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
