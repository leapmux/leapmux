package shellwrap

import (
	"fmt"
	"strings"

	"github.com/leapmux/leapmux/internal/util/shellquote"
)

func quotedArguments(args []string, quote func(string) string) []string {
	result := make([]string, len(args))
	for index, arg := range args {
		result[index] = quote(arg)
	}
	return result
}

func (d posixDialect) buildCommand(spec shellLaunchSpec, prepared *PreparedLaunch) (string, error) {
	script := d.renderCommand(spec, prepared)
	if spec.targetOS() == "windows" && d.shell == "bash" {
		return prepared.writeBashInvocation(script)
	}
	return script, nil
}

func (d posixDialect) renderCommand(spec shellLaunchSpec, prepared *PreparedLaunch) string {
	quote := shellquote.POSIX.Quote
	goos := spec.targetOS()
	var script strings.Builder
	script.WriteString(posixProtocolSetup(d.shell, goos))
	script.WriteString(posixLaunchEnvironment(d.shell, spec.StripEnvKeys, spec.pins, spec.ControlCLIVar, false))
	if len(prepared.candidates) == 0 {
		fmt.Fprintf(&script, "__lm_kind=external\n__lm_path=%s\n", quote(spec.Launch.Program))
	} else {
		script.WriteString(posixLookupSetup(d.shell, goos))
		fmt.Fprintf(&script, "for __lm_selected in %s; do __leapmux_lookup \"$__lm_selected\" command; [ \"$__lm_kind\" = missing ] || break; done\n",
			strings.Join(quotedArguments(prepared.candidates, quote), " "))
		fmt.Fprintf(&script, "if [ \"$__lm_kind\" = missing ]; then\n__leapmux_print '\\n%%s\\n' %s >&2\n__leapmux_missing\nelse\n", quote(prepared.exhaustedMarker))
		script.WriteString(`case "$__lm_path" in /*|[A-Za-z]:/*) ;; *) __lm_path=./$__lm_path;; esac
`)
	}
	if goos == "windows" {
		script.WriteString(posixLaunchEnvironment(d.shell, nil, spec.pins, "", true))
	}
	script.WriteString("__leapmux_invoke() {\n")
	if len(prepared.environmentProbe) == 0 {
		script.WriteString(d.protocolLine(prepared.Delimiter, spec.EnvGated == nil))
	} else {
		fmt.Fprintf(&script, "if [ \"$__lm_kind\" = external ] && %s; then\n%selse\n%sfi\n",
			strings.Join(quotedArguments(prepared.environmentProbe, quote), " "),
			d.protocolLine(prepared.Delimiter, false), d.protocolLine(prepared.Delimiter, spec.EnvGated == nil))
	}
	script.WriteString("case \"$__lm_kind\" in\n")
	switch d.shell {
	case "bash":
		script.WriteString(bashSelectionDispatch)
	case "zsh":
		script.WriteString(zshSelectionDispatch)
	default:
		script.WriteString(`external) \exec "$__lm_path" "$@";;
alias) \eval "$__lm_selected" '"$@"';;
`)
	}
	script.WriteString("callable) \"$__lm_selected\" \"$@\";;\nesac\n}\n")
	baseArgs := strings.Join(quotedArguments(spec.BaseArgs, quote), " ")
	if optional := spec.EnvGated; optional != nil {
		additionalArgs := strings.Join(quotedArguments(optional.Args, quote), " ")
		fmt.Fprintf(&script, "if %s; then\n%s__leapmux_invoke %s\nelse\n%s__leapmux_invoke %s %s\nfi\n",
			posixEnvCondition(optional.EnvVars), d.protocolLine(prepared.MetaPrefix+optional.MetaKey+"=false", true), baseArgs,
			d.protocolLine(prepared.MetaPrefix+optional.MetaKey+"=true", true), baseArgs, additionalArgs)
	} else {
		fmt.Fprintf(&script, "__leapmux_invoke %s\n", baseArgs)
	}
	if len(prepared.candidates) != 0 {
		script.WriteString("fi\n")
	}
	return script.String()
}

// Bash temporarily uses POSIX special-builtin precedence. Alias invocation
// restores the shell mode after parsing and before calling the user's wrapper.
const bashSelectionDispatch = `external)
	case ":$SHELLOPTS:" in
		*:posix:*) \exec "$__lm_path" "$@";;
		*) POSIXLY_CORRECT=y; \export -n POSIXLY_CORRECT; \exec "$__lm_path" "$@";;
	esac;;
alias)
	__lm_eval_prefix=''
	case ":$SHELLOPTS:" in
		*:posix:*) ;;
		*) __lm_eval_prefix='\set +o posix;';;
	esac
	POSIXLY_CORRECT=${POSIXLY_CORRECT-y}
	\eval "$__lm_eval_prefix" "$__lm_selected" '"$@"';;
`

const zshSelectionDispatch = `external)
	if (( $+functions[builtin] && !$+functions[unfunction] )); then
		\unfunction builtin
	fi
	if (( !$+functions[builtin] )); then
		\builtin exec \builtin \command "$__lm_path" "$@"
	else
		case "$__lm_path" in /*) ;; *) __lm_path="$PWD/$__lm_path";; esac
		while (( $+functions[$__lm_path] )); do
			__lm_path="${__lm_path%/*}/./${__lm_path##*/}"
		done
		if (( !$+functions[exec] )); then \exec "$__lm_path" "$@"; else "$__lm_path" "$@"; fi
	fi;;
alias)
	__lm_alias_argzero=$0
	functions[__leapmux_alias]='0=$__lm_alias_argzero; '"$__lm_selected"' "$@"'
	__leapmux_alias "$@";;
`

// Apply environment changes in the launch shell. A subshell would lose them
// when it returned. Keep profile functions available to the selected command.
//
// The call with msys false runs after the profile and before candidate
// selection. When cliVar is non-empty it puts the directory of that CLI first
// on PATH again (see posixReprependControlCLI), and then removes strip and sets
// pins, so a PATH that a caller pins wins. The call with msys true runs on
// Windows after selection, and it only stops MSYS2 argument conversion.
func posixLaunchEnvironment(shell string, strip []string, pins []environmentPin, cliVar string, msys bool) string {
	if !msys && cliVar == "" && len(strip) == 0 && len(pins) == 0 {
		return ""
	}
	var script strings.Builder
	prefix := posixBuiltinPrefix(shell)
	switch shell {
	case "bash":
		script.WriteString(`__lm_restore_mode=false
case ":$SHELLOPTS:" in
	*:posix:*) ;;
	*) POSIXLY_CORRECT=y; __lm_restore_mode=true;;
esac
`)
	case "zsh":
		script.WriteString(`__lm_restore_builtin=false
if (( $+functions[builtin] )); then
	__lm_builtin_definition=$functions[builtin]
	if (( !$+functions[unfunction] )); then
		\unfunction builtin
	elif (( !$+functions[unset] )); then
		\unset -f builtin
	else
		\disable -f builtin
	fi
	__lm_restore_builtin=true
fi
`)
	}
	if !msys {
		script.WriteString(posixReprependControlCLI(prefix, cliVar))
	}
	if len(strip) != 0 {
		fmt.Fprintf(&script, "%sunset %s || %sexit $?\n", prefix, strings.Join(strip, " "), prefix)
	}
	if !msys {
		for _, pin := range pins {
			fmt.Fprintf(&script, "%sexport %s=\"$%s\" || %sexit $?\n", prefix, pin.target, pin.source, prefix)
			fmt.Fprintf(&script, "%sunset %s || %sexit $?\n", prefix, pin.source, prefix)
		}
	} else {
		fmt.Fprintf(&script, "%sexport MSYS2_ARG_CONV_EXCL='*' || %sexit $?\n", prefix, prefix)
		for _, pin := range pins {
			if !strings.EqualFold(pin.target, "PATH") {
				fmt.Fprintf(&script, "%sexport MSYS2_ENV_CONV_EXCL=\"${MSYS2_ENV_CONV_EXCL-};%s=\" || %sexit $?\n", prefix, pin.target, prefix)
			}
		}
	}
	switch shell {
	case "bash":
		script.WriteString("if [ \"$__lm_restore_mode\" = true ]; then \\unset __lm_restore_mode; \\set +o posix; else \\unset __lm_restore_mode; fi\n")
	case "zsh":
		script.WriteString("if [ \"$__lm_restore_builtin\" = true ]; then () { \\builtin \\unset __lm_restore_builtin __lm_builtin_definition; functions[builtin]=$1; } \"$__lm_builtin_definition\"; else \\builtin \\unset __lm_restore_builtin __lm_builtin_definition; fi\n")
	}
	return script.String()
}

// posixBuiltinPrefix is the prefix that posixLaunchEnvironment writes before
// each builtin that it calls. A backslash stops alias expansion. Bash runs the
// block in POSIX mode, where a special builtin wins over a function. zsh lets
// a function replace any builtin, so the block calls each one through
// `builtin`, which it first frees from a profile function.
func posixBuiltinPrefix(shell string) string {
	if shell == "zsh" {
		return "\\builtin \\"
	}
	return "\\"
}

func (d pwshDialect) buildCommand(spec shellLaunchSpec, prepared *PreparedLaunch) (string, error) {
	quote := shellquote.PowerShell.Quote
	var script strings.Builder
	script.WriteString(pwshLookupSetup)
	// The step runs after the profile and before StripEnvKeys and the pins, so
	// a PATH that a caller pins wins (see pwshReprependControlCLI).
	script.WriteString(pwshReprependControlCLI(spec.ControlCLIVar))
	script.WriteString("$ErrorActionPreference = 'Stop'; ")
	script.WriteString(pwshClearEnv(spec.StripEnvKeys) + pwshSetEnv(spec.pins))
	if len(prepared.candidates) == 0 {
		fmt.Fprintf(&script, "$__lm_selected = __leapmux_lookup %s; if ($null -eq $__lm_selected) { exit 127 }; ", quote(spec.Launch.Program))
	} else {
		fmt.Fprintf(&script, "$__lm_selected = $null; foreach ($__lm_candidate in @(%s)) { $__lm_selected = __leapmux_lookup $__lm_candidate; if ($null -ne $__lm_selected) { break } }; ",
			strings.Join(quotedArguments(prepared.candidates, quote), ", "))
		fmt.Fprintf(&script, "if ($null -eq $__lm_selected) { [Console]::Error.WriteLine(''); [Console]::Error.WriteLine(%s); exit 127 }; ", quote(prepared.exhaustedMarker))
	}
	writeArgs := func(args []string, appendArgs bool) {
		native := make([]string, len(args))
		for index, arg := range args {
			native[index] = quote(legacyNativeArgument(arg))
		}
		assignment := "="
		if appendArgs {
			assignment = "+="
		}
		fmt.Fprintf(&script, "if ($__lm_selected.Native) { $__lm_args %s @(%s) } else { $__lm_args %s @(%s) }; ",
			assignment, strings.Join(native, ", "), assignment, strings.Join(quotedArguments(args, quote), ", "))
	}
	writeArgs(spec.BaseArgs, false)
	if gate := spec.EnvGated; gate != nil {
		fmt.Fprintf(&script, "if (%s) { %s} else { %s",
			pwshEnvCondition(gate.EnvVars), d.protocolLine(prepared.MetaPrefix+gate.MetaKey+"=false", true), d.protocolLine(prepared.MetaPrefix+gate.MetaKey+"=true", true))
		writeArgs(gate.Args, true)
		script.WriteString("}; ")
	}
	if len(prepared.environmentProbe) == 0 {
		script.WriteString(d.protocolLine(prepared.Delimiter, spec.EnvGated == nil))
	} else {
		// PowerShell can buffer native output in its pipeline. Write the
		// captured record through the same console stream as readiness.
		fmt.Fprintf(&script, `$__lm_observed = $false
if ($__lm_selected.Native) {
  $PSNativeCommandUseErrorActionPreference = $false
  try {
    $__lm_probe_lines = @(& %s)
    $__lm_observed = ($LASTEXITCODE -eq 0)
  } catch {
    $__lm_observed = $false
  }
}
if ($__lm_observed) {
  [Console]::Out.WriteLine('')
  foreach ($__lm_probe_line in $__lm_probe_lines) {
    if ($__lm_probe_line.Length -ne 0) { [Console]::Out.WriteLine($__lm_probe_line) }
  }
  %s
} else {
  %s
}
`, strings.Join(quotedArguments(prepared.environmentProbe, quote), " "),
			d.protocolLine(prepared.Delimiter, false), d.protocolLine(prepared.Delimiter, spec.EnvGated == nil))
	}
	script.WriteString(`$global:LASTEXITCODE = $null
$PSNativeCommandUseErrorActionPreference = $false
if ($__lm_selected.Native) { $PSNativeCommandArgumentPassing = 'Legacy' }
& $__lm_selected.Token @__lm_args
$__lm_success = $?
if ($null -ne $LASTEXITCODE) { exit $LASTEXITCODE }
if ($__lm_success) { exit 0 }
exit 1
`)
	return script.String(), nil
}

func (d nuDialect) buildCommand(spec shellLaunchSpec, prepared *PreparedLaunch) (string, error) {
	if len(prepared.candidates) != 0 {
		scripts, err := prepared.writeNuInvocations(spec.WrapSpec)
		if err != nil {
			return "", err
		}
		return d.buildSelection(spec, prepared, scripts), nil
	}
	return d.buildDirect(spec, prepared), nil
}

// buildDirect builds the inner command string for Nushell with an explicit program.
func (d nuDialect) buildDirect(spec shellLaunchSpec, prepared *PreparedLaunch) string {
	// `^"<program>"` is Nushell's documented form for running an external
	// command whose path contains a space.
	return nuLaunchEnvironment(spec) +
		d.launchArguments(spec.WrapSpec, prepared.MetaPrefix) +
		d.readiness(prepared, spec.EnvGated == nil, "") +
		"^" + shellquote.Nushell.Quote(spec.Launch.Program) + " ...$__lm_args\n"
}

// nuLaunchEnvironment is the head of both Nushell builders. It runs after the
// profile: when ControlCLIVar is set it puts that CLI directory first on PATH
// again (see nuReprependControlCLI), then removes StripEnvKeys and sets the
// pins, so a PATH that a caller pins wins.
func nuLaunchEnvironment(spec shellLaunchSpec) string {
	body := nuReprependControlCLI(spec.ControlCLIVar) + nuClearEnv(spec.StripEnvKeys) + nuSetEnv(spec.pins)
	if body == "" {
		return ""
	}
	return body + "\n"
}

func (d nuDialect) buildSelection(spec shellLaunchSpec, prepared *PreparedLaunch, invocations map[string]nuInvocationFiles) string {
	quote := shellquote.Nushell.Quote
	var script strings.Builder
	script.WriteString(nuLaunchEnvironment(spec))
	script.WriteString(nuLookupSetup)
	fmt.Fprintf(&script, "let __lm_selected = ([%s] | %%each {|name| let target = (leapmux-lookup $name false); if $target != null { {name: $name, target: $target} } } | %%take 1 | %%get -o 0)\n",
		strings.Join(quotedArguments(prepared.candidates, quote), ", "))
	fmt.Fprintf(&script, "if $__lm_selected == null { %%print -e ''; %%print -e %s; %%exit 127 }\n", quote(prepared.exhaustedMarker))
	script.WriteString(d.launchArguments(spec.WrapSpec, prepared.MetaPrefix))
	script.WriteString(d.readiness(prepared, spec.EnvGated == nil, "$__lm_selected.target.type == 'external'"))
	script.WriteString("if $__lm_selected.target.type == 'external' { ^$__lm_selected.target.path ...$__lm_args } else {\nmatch $__lm_selected.name {\n")
	for _, name := range prepared.candidates {
		files := invocations[name]
		fmt.Fprintf(&script, "%s => { ", quote(name))
		if files.optional != "" {
			fmt.Fprintf(&script, "if ($__lm_args | %%length) == %d { run --full-reparse %s $__lm_args } else { run --full-reparse %s $__lm_args }", len(spec.BaseArgs), quote(files.base), quote(files.optional))
		} else {
			fmt.Fprintf(&script, "run --full-reparse %s $__lm_args", quote(files.base))
		}
		script.WriteString(" }\n")
	}
	script.WriteString("}\n}\n")
	return script.String()
}

func (d nuDialect) launchArguments(spec WrapSpec, metaPrefix string) string {
	quote := shellquote.Nushell.Quote
	var script strings.Builder
	fmt.Fprintf(&script, "let __lm_base = [%s]\n", strings.Join(quotedArguments(spec.BaseArgs, quote), ", "))
	if gate := spec.EnvGated; gate != nil {
		fmt.Fprintf(&script, "let __lm_args = if (%s) { %s$__lm_base } else { %s$__lm_base ++ [%s] }\n",
			nuEnvCondition(gate.EnvVars), d.protocolLine(metaPrefix+gate.MetaKey+"=false", true),
			d.protocolLine(metaPrefix+gate.MetaKey+"=true", true), strings.Join(quotedArguments(gate.Args, quote), ", "))
	} else {
		script.WriteString("let __lm_args = $__lm_base\n")
	}
	return script.String()
}

// readiness writes the helper's bytes unchanged and falls back to ordinary
// framing if it could not observe the selected command's environment.
func (d nuDialect) readiness(p *PreparedLaunch, first bool, external string) string {
	ordinary := d.protocolLine(p.Delimiter, first)
	if len(p.environmentProbe) == 0 {
		return ordinary
	}
	observe := fmt.Sprintf("let __lm_probe = (try { do { ^%s } | complete } catch { {exit_code: 127} })\nif $__lm_probe.exit_code == 0 { %%print -n $__lm_probe.stdout; %s} else { %s}\n",
		strings.Join(quotedArguments(p.environmentProbe, shellquote.Nushell.Quote), " "),
		d.protocolLine(p.Delimiter, false), ordinary)
	if external == "" {
		return observe
	}
	return fmt.Sprintf("if %s {\n%s} else { %s}\n", external, observe, ordinary)
}

func (d cshDialect) buildCommand(spec shellLaunchSpec, prepared *PreparedLaunch) (string, error) {
	return prepared.writeCshInvocation(d.renderCommand(spec, prepared))
}

// Csh substitutes variables before evaluating a line. Keep each existence
// check in cshEnvSeed on a separate line from the read it guards.
// shellquote.Csh.Quote protects the program and arguments from history
// expansion and trailing backslashes even in branches the shell skips.
func (d cshDialect) renderCommand(spec shellLaunchSpec, prepared *PreparedLaunch) string {
	quote := shellquote.Csh.Quote
	ordered := len(prepared.candidates) != 0
	var script strings.Builder
	// The step runs after the profile and before StripEnvKeys and the pins, so
	// a PATH that a caller pins wins (see cshReprependControlCLI). Only the
	// line that frees the builtins from the profile's aliases comes first.
	script.WriteString(cshUnaliasBuiltins + cshReprependControlCLI(spec.ControlCLIVar) + cshClearEnv(spec.StripEnvKeys) + cshSetEnv(spec.pins))
	if ordered {
		script.WriteString("\nset __lm_chosen = 0\nset __lm_status = 127\n")
	}
	baseArgs := strings.Join(quotedArguments(spec.BaseArgs, quote), " ")
	optional := spec.EnvGated
	var argsWithOptional string
	if optional != nil {
		script.WriteString(cshEnvSeed(optional.EnvVars))
		argsWithOptional = baseArgs + " " + strings.Join(quotedArguments(optional.Args, quote), " ")
	}
	writeInvocation := func(recordTerminator string, dispatch func(string) string) {
		writeRecord := func(record string, first bool) {
			script.WriteString(strings.TrimSuffix(d.protocolLine(record, first), "\n"))
			script.WriteString(recordTerminator)
		}
		writeReady := func(first bool) {
			if len(prepared.environmentProbe) == 0 {
				writeRecord(prepared.Delimiter, first)
				return
			}
			if ordered {
				script.WriteString("if ( \"$__lm_kind\" == external ) then\n")
			}
			script.WriteString(strings.Join(quotedArguments(prepared.environmentProbe, quote), " ") + "\n")
			script.WriteString("if ( $status == 0 ) then\n")
			script.WriteString(d.protocolLine(prepared.Delimiter, false))
			script.WriteString("else\n")
			script.WriteString(d.protocolLine(prepared.Delimiter, first))
			script.WriteString("endif\n")
			if ordered {
				script.WriteString("else\n")
				script.WriteString(d.protocolLine(prepared.Delimiter, first))
				script.WriteString("endif\n")
			}
		}
		if optional == nil {
			writeReady(true)
			script.WriteString(dispatch(baseArgs) + "\n")
			return
		}
		fmt.Fprintf(&script, "if ( $%s ) then\n", cshEnvGateVar)
		writeRecord(prepared.MetaPrefix+optional.MetaKey+"=false", true)
		writeReady(false)
		script.WriteString(dispatch(baseArgs) + "\nelse\n")
		writeRecord(prepared.MetaPrefix+optional.MetaKey+"=true", true)
		writeReady(false)
		script.WriteString(dispatch(argsWithOptional) + "\nendif\n")
	}
	if !ordered {
		terminator := " && "
		if len(prepared.environmentProbe) != 0 {
			terminator = "\n"
		}
		writeInvocation(terminator, func(args string) string {
			return "exec " + quote(spec.Launch.Program) + " " + args
		})
		return strings.TrimSuffix(script.String(), "\n")
	}
	for _, name := range prepared.candidates {
		script.WriteString("if ( ! $__lm_chosen ) then\n")
		script.WriteString(cshLookup(name, true))
		script.WriteString("if ( \"$__lm_kind\" != missing ) then\nset __lm_chosen = 1\n")
		// Save the command status before Tcsh leaves the conditional.
		writeInvocation("\n", func(arguments string) string {
			return fmt.Sprintf("if ( \"$__lm_kind\" == external ) then\nexec \"$__lm_path\" %s\nset __lm_status = $status\nelse\n%s %s\nset __lm_status = $status\nendif", arguments, name, arguments)
		})
		script.WriteString("endif\nendif\n")
	}
	fmt.Fprintf(&script, "if ( ! $__lm_chosen ) then\n'/bin/echo' '' > /dev/stderr\n'/bin/echo' %s > /dev/stderr\nendif\nunalias exit\nexit $__lm_status\n", quote(prepared.exhaustedMarker))
	return script.String()
}
