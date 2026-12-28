package shellwrap

import (
	"fmt"
	"strings"

	"github.com/leapmux/leapmux/internal/util/shellquote"
)

// xonshLookupSetup defines the functions that every xonsh command of the
// package uses. The rc file of xonsh runs in the global namespace of the
// command, so a profile can define a function with the name of a Python
// builtin, such as any or next. The command calls each builtin through
// __lm_builtins, and it writes through __leapmux_write, never through print.
const xonshLookupSetup = `
import builtins as __lm_builtins
import os as __lm_os
import sys as __lm_sys

def __leapmux_write(stream, line):
    stream.write(line + "\n")
    stream.flush()

def __leapmux_lookup(name, native_only=False):
    if not native_only and name in __xonsh__.aliases:
        return ("callable", name)
    env = __xonsh__.env
    filenames = (name,)
    if __lm_os.name == "nt":
        extensions = {extension.lower() for extension in env.get("PATHEXT", ())}
        if native_only:
            extensions.intersection_update((".exe", ".com"))
        filenames = __lm_builtins.tuple(
            filename for filename in __xonsh__.commands_cache.get_possible_names(name)
            if __lm_os.path.splitext(filename)[1].lower() in extensions
        )
    # The command cache can still contain paths removed by this profile or
    # replaced by the launch environment. Search the current PATH in order.
    for directory in env.get("PATH", ()):
        for filename in filenames:
            path = __lm_os.path.join(directory, filename)
            if __lm_os.path.isfile(path) and __lm_os.access(path, __lm_os.X_OK):
                return ("external", __lm_os.path.abspath(path))
    return None
`

// xonshEnvironmentSetup defines __LeapmuxExactPath, through which the control
// CLI step stores PATH, and __leapmux_pin, which sets one pin after the
// profile. A program receives the string that the detype method of the xonsh
// environment gives for each variable: `![...]` passes those strings, and
// replace_env puts them into os.environ for a profile alias. xonsh converts a
// value when it stores the value and again in detype, so a plain assignment
// can change a value:
//
//   - xonsh stores a variable whose name ends in PATH or DIRS as an EnvPath,
//     a list of paths, and detype expands `~` and `$NAME` in each entry. A
//     __LeapmuxExactPath is an EnvPath that returns each entry unchanged, so
//     the entries join back to the exact value. A PATH stored this way stays
//     a list, which the candidate lookup and the command lookup of xonsh
//     need. Both then read each entry as the program receives it, without
//     expansion.
//   - xonsh converts the value of one of its own settings, such as the bool
//     AUTO_CD. The pin registers such a variable as a plain string first.
//
// Registering every pinned variable as a string would be simpler, but a
// pinned PATH would then be a string, and each lookup would iterate its
// characters. A program that the launch starts with its own copy of the
// environment would receive exact values too, but a profile alias starts its
// programs through the environment of xonsh.
//
// The name of a transport variable ends in a digit or "_" (see
// prepareShellLaunch), so no PATH or DIRS pattern applies to it, and pop
// returns its value as the environment held it.
const xonshEnvironmentSetup = `
from xonsh.environ import Env as __lm_Env
from xonsh.tools import env_path_to_str as __lm_env_path_to_str

# The converter returns the EnvPath class used by this Xonsh version.
__lm_convert_path = __lm_Env({}).get_converter("PATH")
class __LeapmuxExactPath(__lm_builtins.type(__lm_convert_path([]))):
    def __getitem__(self, item):
        return self._l[item]

def __leapmux_pin(target, source):
    env = __xonsh__.env
    value = env.pop(source)
    detype = env.get_detyper(target)
    if detype is __lm_env_path_to_str:
        value = __LeapmuxExactPath(value.split(__lm_os.pathsep))
    elif detype is None or not env.get_validator(target)(value) or detype(value) != value:
        env.register(target, type="str")
    env[target] = value
`

func (xonshDialect) protocolLine(line string, first bool) string {
	if first {
		line = "\n" + line
	}
	return "__leapmux_write(__lm_sys.stdout, " + shellquote.PythonString(line) + ")\n"
}

func (d xonshDialect) renderProbe(nonce string, names []string, nativeOnly, _ bool) string {
	return renderStandardProbe(xonshLookupSetup, d, xonshProbeResult, nonce, names, nativeOnly)
}

func xonshProbeResult(name, present, absent string, nativeOnly bool) string {
	if nativeOnly {
		return fmt.Sprintf("__lm_result = __leapmux_lookup(%s, True)\n__leapmux_write(__lm_sys.stdout, %s + __lm_result[1] if __lm_result else %s)\n",
			shellquote.PythonString(name), shellquote.PythonString(present+":"), shellquote.PythonString(absent))
	}
	return fmt.Sprintf("__lm_result = __leapmux_lookup(%s)\n__leapmux_write(__lm_sys.stdout, (%s + __lm_result[1] if __lm_result[0] == 'external' else %s) if __lm_result else %s)\n",
		shellquote.PythonString(name), shellquote.PythonString(present+":external:"), shellquote.PythonString(present+":shell"), shellquote.PythonString(absent))
}

// pythonArguments renders args as a Python list of string literals.
func pythonArguments(args []string) string {
	return "[" + strings.Join(quotedArguments(args, shellquote.PythonString), ", ") + "]"
}

// buildCommand builds the inner command string for xonsh.
//
// `xonsh -c` prints the value of each expression statement outside a
// function, also inside a loop or an if statement. Each statement outside a
// function is therefore an assignment, a compound statement, or a call that
// returns None, which xonsh does not print.
func (d xonshDialect) buildCommand(spec shellLaunchSpec, prepared *PreparedLaunch) (string, error) {
	var script strings.Builder
	script.WriteString(xonshLookupSetup)
	if spec.ControlCLIVar != "" || len(spec.pins) != 0 {
		script.WriteString(xonshEnvironmentSetup)
	}
	script.WriteString("import subprocess as __lm_subprocess\n")
	script.WriteString("$XONSH_INTERACTIVE = False\n")
	// The step reads __lm_os from xonshLookupSetup and __LeapmuxExactPath from
	// xonshEnvironmentSetup. It runs before StripEnvKeys and the pins, so a
	// PATH that a caller pins wins (see xonshReprependControlCLI).
	script.WriteString(xonshReprependControlCLI(spec.ControlCLIVar))
	if len(spec.StripEnvKeys) != 0 {
		// pop returns the value that it removes. The assignment keeps each
		// stripped value, such as a credential, off stdout.
		fmt.Fprintf(&script, "for __lm_key in %s:\n    __lm_stripped = __xonsh__.env.pop(__lm_key, None)\n", pythonArguments(spec.StripEnvKeys))
	}
	for _, pin := range spec.pins {
		fmt.Fprintf(&script, "__leapmux_pin(%s, %s)\n", shellquote.PythonString(pin.target), shellquote.PythonString(pin.source))
	}
	if len(prepared.candidates) == 0 {
		fmt.Fprintf(&script, "__lm_selected = ('external', %s)\n", shellquote.PythonString(spec.Launch.Program))
	} else {
		fmt.Fprintf(&script, "__lm_selected = __lm_builtins.next((result for name in %s if (result := __leapmux_lookup(name))), None)\n", pythonArguments(prepared.candidates))
		fmt.Fprintf(&script, "if __lm_selected is None:\n    __leapmux_write(__lm_sys.stderr, %s)\n    raise __lm_builtins.SystemExit(127)\n", shellquote.PythonString("\n"+prepared.exhaustedMarker))
		// Python subprocesses inside profile aliases inherit os.environ.
		// Give them the same environment as native Xonsh subprocesses.
		script.WriteString("if __lm_selected[0] == 'callable':\n    __xonsh__.env.replace_env()\n")
	}
	fmt.Fprintf(&script, "__lm_args = %s\n", pythonArguments(spec.BaseArgs))
	if gate := spec.EnvGated; gate != nil {
		fmt.Fprintf(&script, "__lm_gate_environ = __xonsh__.env.detype()\nif __lm_builtins.any(__lm_gate_environ.get(name) for name in %s):\n    __leapmux_write(__lm_sys.stdout, %s)\nelse:\n    __leapmux_write(__lm_sys.stdout, %s)\n    __lm_args.extend(%s)\n",
			pythonArguments(gate.EnvVars), shellquote.PythonString("\n"+prepared.MetaPrefix+gate.MetaKey+"=false"), shellquote.PythonString("\n"+prepared.MetaPrefix+gate.MetaKey+"=true"), pythonArguments(gate.Args))
	}
	if len(prepared.environmentProbe) == 0 {
		script.WriteString(d.protocolLine(prepared.Delimiter, spec.EnvGated == nil))
	} else {
		script.WriteString("__lm_observed = False\nif __lm_selected[0] == 'external':\n    __lm_sys.stdout.flush()\n    try:\n")
		fmt.Fprintf(&script, "        __lm_observed = (__lm_subprocess.call(%s, env=__xonsh__.env.detype()) == 0)\n", pythonArguments(prepared.environmentProbe))
		script.WriteString("    except __lm_builtins.OSError:\n        pass\n")
		fmt.Fprintf(&script, "if __lm_observed:\n    %selse:\n    %s",
			d.protocolLine(prepared.Delimiter, false), d.protocolLine(prepared.Delimiter, spec.EnvGated == nil))
	}
	// Xonsh 0.14.4 interprets argv entries such as ">" as redirections even
	// inside an interpolated list. Pass the external program its argv directly.
	script.WriteString(`__lm_argv = [__lm_selected[1]] + __lm_args
if __lm_selected[0] == 'external':
    raise __lm_builtins.SystemExit(__lm_subprocess.call(__lm_argv, env=__xonsh__.env.detype()))
raise __lm_builtins.SystemExit(![@(__lm_argv)].returncode)
`)
	return script.String(), nil
}
