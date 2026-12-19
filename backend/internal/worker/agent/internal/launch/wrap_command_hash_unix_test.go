//go:build unix

package launch

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// hashingShell is an installed shell whose profile can give a command name a path
// outside PATH.
type hashingShell struct {
	name, path string
	// hash returns the profile line that gives name the path.
	hash func(name, path string) string
	// lastProfile is the file that a login shell reads last. A line that changes how
	// the shell runs goes there, so no system profile runs under it.
	lastProfile string
}

// hashingShells lists the shells of this machine that keep such entries. macOS has
// two versions of bash when Homebrew installed one, and its sh is bash too.
func hashingShells(t *testing.T) []hashingShell {
	t.Helper()
	quote := shellquote.POSIX.Quote
	bashHash := func(name, path string) string { return "hash -p " + quote(path) + " " + name + "\n" }
	var shells []hashingShell
	seen := map[string]bool{}
	for _, candidate := range []string{"bash", "/bin/bash", "sh"} {
		path, err := exec.LookPath(candidate)
		if err != nil || seen[path] {
			continue
		}
		seen[path] = true
		if exec.Command(path, "-c", `test -n "${BASH_VERSION-}"`).Run() != nil {
			continue
		}
		shells = append(shells, hashingShell{name: path, path: path, hash: bashHash, lastProfile: ".profile"})
	}
	if path, err := exec.LookPath("zsh"); err == nil {
		shells = append(shells, hashingShell{name: path, path: path, hash: func(name, path string) string {
			return "hash " + quote(name+"="+path) + "\n"
		}, lastProfile: ".zlogin"})
	}
	require.NotEmpty(t, shells, "the machine has a shell with a command hash table")
	return shells
}

// A profile can give a command name a path outside PATH: `hash -p` in bash, and
// `hash name=path` in zsh. The assignment to PATH that puts the Worker's CLI first
// clears the table of those entries, so the step puts them back. The entry must work
// for the launch itself, and for a function of the profile that runs later.
func TestWrapKeepsTheCommandPathsThatAProfileHashes(t *testing.T) {
	t.Parallel()
	for _, shell := range hashingShells(t) {
		t.Run(shell.name, func(t *testing.T) {
			t.Parallel()
			fixture := newControlCLIFixture(t)
			// The path holds each character that a shell can split or expand.
			hashedDir := filepath.Join(t.TempDir(), `hashed $HOME 'quoted' "twice" * =x`)
			require.NoError(t, os.Mkdir(hashedDir, 0o700))
			hashed := filepath.Join(hashedDir, "program")
			testutil.WriteExecutable(t, hashed, "#!/bin/sh\necho hashed\n")
			profile := decoyProfiles(fixture.decoyDir).posix +
				shell.hash("leapmux_hashed", hashed) +
				// An entry for a name of the CLI directory must not hide the Worker's CLI.
				shell.hash("leapmux", filepath.Join(fixture.decoyDir, "leapmux")) +
				"leapmux_calls_hashed() { leapmux_hashed; }\n"

			for command, want := range map[string]string{
				"leapmux_hashed":       "hashed\n",
				"leapmux_calls_hashed": "hashed\n",
				"leapmux":              "worker\n",
			} {
				t.Run(command, func(t *testing.T) {
					home := t.TempDir()
					writeShellProfiles(t, home, shellProfiles{posix: profile})
					spec := shellwrap.WrapSpec{Shell: shell.path, LoginShell: true, Launch: shellwrap.ShellCommands(command), WorkingDir: home}

					without := runWrappedWithControlCLI(t, spec, "", homeEnv(home)...)
					got := runWrappedWithControlCLI(t, spec, fixture.cli, homeEnv(home)...)

					assert.Equal(t, want, got.program)
					assert.Equal(t, without.stderr, got.stderr, "the step prints nothing")
				})
			}
		})
	}
}

// The step reads and writes the entries past the functions of the profile, and it
// leaves no variable of its own to the program. bash before 4.0 writes an entry only
// through a builtin, so a profile that replaces both `hash` and `builtin` loses its
// entries there. The launch itself must still work.
func TestWrapRestoresHashedCommandsPastProfileFunctions(t *testing.T) {
	t.Parallel()
	const intercepted = "profile-intercepted"
	// The program states which one it is, and the names of the step's variables in its
	// environment. It prints no other part of the environment, which can hold secrets.
	program := func(source string) string {
		return "#!/bin/sh\necho " + source + "\n/usr/bin/env | /usr/bin/sed -n 's/^\\(__lm_hash[^=]*\\)=.*/\\1/p'\n"
	}
	override := func(names ...string) string {
		var script strings.Builder
		for _, name := range names {
			script.WriteString(name + "() { /bin/echo " + intercepted + "; }\n")
		}
		return script.String()
	}
	for _, shell := range hashingShells(t) {
		for _, tc := range []struct {
			name      string
			functions []string
		}{
			{"hash", []string{"hash"}},
			{"builtin", []string{"builtin"}},
			{"type and command", []string{"type", "command"}},
			{"every one", []string{"hash", "builtin", "command", "type", "unset"}},
		} {
			t.Run(shell.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				fixture := newControlCLIFixture(t)
				home := t.TempDir()
				hashed := filepath.Join(t.TempDir(), "program")
				testutil.WriteExecutable(t, hashed, program("hashed"))
				onPath := t.TempDir()
				testutil.WriteExecutable(t, filepath.Join(onPath, "leapmux_hashed"), program("path"))
				writeShellProfiles(t, home, shellProfiles{posix: "PATH=" + shellquote.POSIX.Quote(onPath) + ":\"$PATH\"; export PATH\n" +
					shell.hash("leapmux_hashed", hashed) + "set -a\n"})
				appendFile(t, filepath.Join(home, shell.lastProfile), override(tc.functions...))
				spec := shellwrap.WrapSpec{Shell: shell.path, LoginShell: true, Launch: shellwrap.ShellCommands("leapmux_hashed"), WorkingDir: home}

				got := runWrappedWithControlCLI(t, spec, fixture.cli, homeEnv(home)...)

				assert.NotContains(t, got.preamble+got.program+got.stderr, intercepted, "no function of the profile runs")
				source, variables, _ := strings.Cut(got.program, "\n")
				if bashWithoutHashArray(t, shell.path) && len(tc.functions) > 2 {
					assert.Contains(t, []string{"hashed", "path"}, source)
				} else {
					assert.Equal(t, "hashed", source)
				}
				assert.Empty(t, variables, "the launch environment keeps no variable of the step")
			})
		}
	}
}

// bashWithoutHashArray reports whether shell is a bash before 4.0, which has no
// BASH_CMDS.
func bashWithoutHashArray(t *testing.T, shell string) bool {
	t.Helper()
	return exec.Command(shell, "-c", `[ -n "${BASH_VERSION-}" ] && [ "${BASH_VERSION%%.*}" -lt 4 ]`).Run() == nil
}

func appendFile(t *testing.T, path, content string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = file.WriteString(content)
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

// A shell without any entry must take the step as before.
func TestWrapTakesTheControlCLIStepWithAnEmptyHashTable(t *testing.T) {
	t.Parallel()
	for _, shell := range hashingShells(t) {
		t.Run(shell.name, func(t *testing.T) {
			t.Parallel()
			fixture := newControlCLIFixture(t)
			home := t.TempDir()
			writeShellProfiles(t, home, shellProfiles{posix: decoyProfiles(fixture.decoyDir).posix})
			appendFile(t, filepath.Join(home, shell.lastProfile), "set -eu\n")
			spec := shellwrap.WrapSpec{Shell: shell.path, LoginShell: true, Launch: shellwrap.ShellCommands("leapmux"), WorkingDir: home}

			without := runWrappedWithControlCLI(t, spec, "", homeEnv(home)...)
			got := runWrappedWithControlCLI(t, spec, fixture.cli, homeEnv(home)...)

			assert.Equal(t, "decoy\n", without.program)
			assert.Equal(t, "worker\n", got.program)
			assert.Equal(t, without.stderr, got.stderr, "the step prints nothing")
		})
	}
}
