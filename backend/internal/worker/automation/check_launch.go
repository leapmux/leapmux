package automation

import (
	"strconv"

	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

// launchScript starts the second shell in the folder of the check, because the profile can change the folder. It gets
// each value as an argument, so no value becomes a part of the script. "command" passes over a function with the name cd,
// which a /bin/sh that is a Bash takes from its environment.
const launchScript = `command cd -- "$1" || exit 126
shift
exec "$@"`

// strictZshScript is launchScript for the arguments of a zsh. The option -n only reads the command.
const strictZshScript = `command cd -- "$1" || exit 126
shift
"$1" -f -n -c "$4" || exit 126
exec "$@"`

// checkLaunch returns the program that the shell of a check or of a condition starts after it read the profile, with its
// arguments. This is the same shell once more, without its profile, and it runs the command.
//
// zsh ends with 1 for a syntax error, and PowerShell for an exception. This is also the code of a condition that is not
// met. With strict, both end with 126. No other shell needs this: sh, bash, and dash end with 2 for a syntax error, and
// fish with 127.
func checkLaunch(goos, shell, command, dir string, strict bool) (program string, args []string) {
	name, script, exceptionCode := terminal.ShellBaseName(shell), launchScript, 1
	if strict {
		exceptionCode = 126
	}
	if terminal.IsPwsh(name) {
		return shell, []string{"-NoProfile", "-Command", powerShellScript(command, dir, exceptionCode)}
	}
	if strict && name == "zsh" {
		script = strictZshScript
	}
	second := append([]string{shell}, plainShellArgs(name, command)...)
	switch {
	case goos != "windows":
		program = "/bin/sh"
	case name == "bash" || name == "sh":
		// A native program cannot find the /bin/sh of Git Bash, so the shell itself takes this part.
		program = shell
	default:
		// No other shell of Windows can run launchScript. The command then starts in the folder where the profile ended.
		return second[0], second[1:]
	}
	return program, append([]string{"-c", script, "leapmux-check", dir}, second...)
}

// plainShellArgs are the arguments with which a shell runs a command without a profile. A shell without a flag here reads
// no profile for a command. Bash still reads the file of BASH_ENV, because the user sets this variable for each command.
func plainShellArgs(name, command string) []string {
	var flags []string
	switch name {
	case "zsh", "csh", "tcsh":
		flags = []string{"-f"}
	case "fish":
		flags = []string{"--no-config"}
	case "nu":
		flags = []string{"--no-config-file"}
	case "xonsh":
		flags = []string{"--no-rc"}
	}
	return append(flags, "-c", command)
}

// powerShellScript runs a command in PowerShell. PowerShell ends with 1 for every failure, so the script finds out why:
// it ends with 127 when a command does not exist, with exceptionCode after another exception, and otherwise with the exit
// code of the last program.
func powerShellScript(command, dir string, exceptionCode int) string {
	quote := shellquote.PowerShell.Quote
	// PowerShell 7 colors its texts also without a terminal. The variable stops this for an error, and the setting does it
	// for the rest.
	return "$env:__SuppressAnsiEscapeSequences = '1'\n" +
		"if ($PSStyle) { $PSStyle.OutputRendering = 'PlainText' }\n" +
		// A return in the text of the user skips the line that LeapMux adds, and it is no failure.
		"$__lm_success = $true\n" +
		"try {\n" +
		"  try { Set-Location -LiteralPath " + quote(dir) + " -ErrorAction Stop } catch { [Console]::Error.WriteLine($_.Exception.Message); exit 126 }\n" +
		"  $global:LASTEXITCODE = $null\n" +
		// The text of the user becomes a script of its own, so no bracket or comment in it can end this one. The first
		// call finds an error in this text, before the line of LeapMux could stand in the message.
		"  $__lm_command = " + quote(command) + "\n" +
		"  $null = [ScriptBlock]::Create($__lm_command)\n" +
		"  . ([ScriptBlock]::Create($__lm_command + \"`n`$__lm_success = `$?\"))\n" +
		"} catch [System.Management.Automation.CommandNotFoundException] {\n" +
		"  [Console]::Error.WriteLine($_.Exception.Message)\n" +
		"  exit 127\n" +
		"} catch {\n" +
		"  [Console]::Error.WriteLine($_.Exception.Message)\n" +
		"  exit " + strconv.Itoa(exceptionCode) + "\n" +
		"}\n" +
		"if ($null -ne $LASTEXITCODE) { exit $LASTEXITCODE }\n" +
		"if ($__lm_success) { exit 0 }\n" +
		"exit 1\n"
}
