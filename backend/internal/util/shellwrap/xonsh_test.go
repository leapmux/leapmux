package shellwrap

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// xonsh fails to start on a byte of its arguments that is not valid UTF-8
// (see shellquote.PythonString). Each command that the package gives xonsh
// holds printable ASCII and newlines only, whatever the program, the
// arguments, the candidates, the env gate and the probe names hold.
func TestXonshCommandsHoldPrintableASCIIOnly(t *testing.T) {
	t.Parallel()
	const name = "tab\t ctrl\x01 del\x7f quote\" apostrophe' $HOME ${HOME} {} @(x) !(y) $(z) `q` ~ 한 \u0080 \x80\xff"
	const text = name + ` back\slash`
	for _, launch := range []Spec{
		{Program: "/opt/" + name + "/agent", PrefixArgs: []string{text}},
		ShellCommands("leapmux-test-missing", "leapmux-test-agent"),
	} {
		for _, gate := range []*EnvGatedArgs{nil, testEnvGate(text, "")} {
			cmd, _, _ := wrapTestCommand(t, t.Context(), WrapSpec{
				Shell: "/usr/bin/xonsh", Launch: launch, BaseArgs: []string{text, ""},
				ControlCLIVar: "LEAPMUX_TEST_CONTROL_CLI",
				StripEnvKeys:  []string{"LEAPMUX_TEST_STRIP"}, SetEnv: []string{"LEAPMUX_TEST_PIN=" + text},
				EnvGated: gate, WorkingDir: "/tmp",
			})
			assertPrintableASCII(t, renderedWrapScript(t, cmd))
		}
	}
	for _, native := range []bool{false, true} {
		assertPrintableASCII(t, RenderCommandProbe("xonsh", "__LEAPMUX_PROBE_TEST__", []string{name}, native, false))
	}
}

// assertPrintableASCII fails for the first byte of script that is neither a
// newline nor printable ASCII.
func assertPrintableASCII(t *testing.T, script string) {
	t.Helper()
	for index := range len(script) {
		if c := script[index]; c != '\n' && (c < 0x20 || c > 0x7e) {
			assert.Failf(t, "the script holds a byte outside printable ASCII",
				"byte %#02x at %d: %q", c, index, script[max(0, index-40):min(len(script), index+40)])
			return
		}
	}
}

func TestXonshEnvCheckUsesDetypedEnvironment(t *testing.T) {
	t.Parallel()
	cmd, _, _ := wrapTestCommand(t, t.Context(), WrapSpec{
		Shell:      "/usr/bin/xonsh",
		Launch:     Spec{Program: "/bin/sh"},
		EnvGated:   testEnvGate("--extra"),
		WorkingDir: "/tmp",
	})
	script := renderedWrapScript(t, cmd)
	assert.Contains(t, script, "__xonsh__.env.detype()")
	assert.NotContains(t, script, "__xonsh__.env.get(name)")
}

func TestElvishFollowsSymlinkProfileAndTracksObservedProbe(t *testing.T) {
	t.Parallel()
	assert.Contains(t, elvishLoadProfile, "&follow-symlink=$true")
	cmd, delimiter, _ := wrapTestCommand(t, t.Context(), WrapSpec{
		Shell:              "/usr/bin/elvish",
		Launch:             Spec{Program: "/bin/sh"},
		ObserveEnvironment: &ObservationRequest{Variables: []string{"LEAPMUX_TEST_OBS"}},
		WorkingDir:         "/tmp",
	})
	script := renderedWrapScript(t, cmd)
	assert.Contains(t, script, "__lm_builtin:printf \"%s\\n\" '"+delimiter+"'")
}
