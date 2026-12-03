package shellwrap

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every dialect runs the step that puts the control CLI directory first on PATH
// once when ControlCLIVar is set, and omits it when ControlCLIVar is empty.
func TestWrapRunsTheControlCLIStepBeforeTheLaunchInEveryDialect(t *testing.T) {
	const cliVar = "LEAPMUX_TEST_CONTROL_CLI"
	posix := func(shell string) string { return posixReprependControlCLI(posixBuiltinPrefix(shell), cliVar) }
	const program, absent = "leapmux-test-program", "leapmux-test-absent"
	for _, tc := range []struct {
		shell string
		step  string
	}{
		{"/bin/sh", posix("sh")},
		{"/bin/bash", posix("bash")},
		{"/bin/zsh", posix("zsh")},
		{"/bin/dash", posix("dash")},
		{"/bin/ksh", posix("ksh")},
		{"/usr/bin/profile-shim", posix("profile-shim")},
		{"/usr/bin/fish", fishReprependControlCLI(cliVar)},
		{"/usr/bin/nu", nuReprependControlCLI(cliVar)},
		{"/usr/bin/elvish", elvishReprependControlCLI(cliVar)},
		{"/bin/tcsh", cshReprependControlCLI(cliVar)},
		{"/bin/csh", cshReprependControlCLI(cliVar)},
		{"/usr/bin/pwsh", pwshReprependControlCLI(cliVar)},
		{"/usr/bin/powershell", pwshReprependControlCLI(cliVar)},
		{"/usr/bin/xonsh", xonshReprependControlCLI(cliVar)},
	} {
		for _, launch := range []struct {
			name  string
			spec  Spec
			first string // the first name that the selection or the launch reads
		}{
			{"program", Spec{Program: program}, program},
			{"candidates", ShellCommands(absent, program), absent},
		} {
			for _, login := range []bool{false, true} {
				for _, gate := range []*EnvGatedArgs{nil, testEnvGate("--gated")} {
					t.Run(fmt.Sprintf("%s/%s/login=%t/gated=%t", tc.shell, launch.name, login, gate != nil), func(t *testing.T) {
						cmd, delimiter, _ := wrapTestCommand(t, t.Context(), WrapSpec{
							Shell: tc.shell, LoginShell: login, Launch: launch.spec,
							ControlCLIVar: cliVar,
							StripEnvKeys:  []string{"LEAPMUX_TEST_STRIP"}, SetEnv: []string{"LEAPMUX_TEST_PIN=1"},
							EnvGated: gate, WorkingDir: "/tmp",
						})
						script := renderedWrapScript(t, cmd)
						require.Equal(t, 1, strings.Count(script, tc.step), "the step runs once: %q", script)
						end := strings.Index(script, tc.step) + len(tc.step)
						later := []string{"LEAPMUX_TEST_STRIP", "LEAPMUX_TEST_PIN", launch.first, delimiter}
						if gate != nil {
							later = append(later, gate.EnvVars[0])
						}
						for _, text := range later {
							index := strings.Index(script, text)
							require.NotEqual(t, -1, index, "the script holds %q: %q", text, script)
							assert.GreaterOrEqual(t, index, end, "the step runs before %q: %q", text, script)
						}
					})
				}
			}
		}
	}
}

func TestWrapOmitsControlCLIStepWhenUnsetAndRejectsInvalidIdentifiers(t *testing.T) {
	t.Parallel()
	for _, shell := range []string{"/bin/sh", "/bin/bash", "/bin/zsh", "/usr/bin/fish", "/usr/bin/nu", "/usr/bin/elvish", "/bin/tcsh", "/usr/bin/pwsh", "/usr/bin/xonsh"} {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			cmd, _, _ := wrapTestCommand(t, t.Context(), WrapSpec{
				Shell:      shell,
				Launch:     Spec{Program: "provider"},
				WorkingDir: "/tmp",
			})
			script := renderedWrapScript(t, cmd)
			assert.NotContains(t, script, "__lm_cli")
		})
	}

	for _, bad := range []string{"BAD NAME", "BAD;echo pwned", "1DIGIT", "$HOME"} {
		t.Run("invalid/"+bad, func(t *testing.T) {
			t.Parallel()
			assert.Panics(t, func() {
				_, _ = Wrap(t.Context(), WrapSpec{
					Shell:         "/bin/sh",
					Launch:        Spec{Program: "provider"},
					ControlCLIVar: bad,
				})
			})
		})
	}
}
