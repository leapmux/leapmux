package shellwrap

import "github.com/leapmux/leapmux/internal/util/shellquote"

// When WrapSpec.ControlCLIVar is set, each dialect emits a step that moves the
// directory of the CLI binary specified by that variable back to the front of
// PATH after the user's login profile runs:
//
//   - Only setup runs before the step, such as the definitions of functions
//     and the statements that protect the builtins from the profile.
//   - It runs before StripEnvKeys and SetEnv, so a PATH that a caller pins
//     through SetEnv reaches the program unchanged.
//   - It runs before candidate selection, so the lookup sees the CLI directory
//     first too, and before the program starts.
//
// The step reads the variable when the shell runs, not when Wrap builds the
// command, so callers may apply the control environment to cmd.Env after Wrap
// returns. When cliVar is empty, every helper below returns the empty string
// and omits the step.
//
// Rules enforced by every dialect step:
//
//   - The variable must hold an absolute path.
//   - A directory that holds the PATH separator stays off PATH.
//   - An unset PATH stays unset.
//   - The directory moves to the front while every other entry (including an
//     empty entry) keeps its place. csh and tcsh keep duplicate occurrences
//     because csh cannot split PATH at ":" without corrupting empty entries or
//     spaces.

// posixReprependControlCLI returns the step for bash, zsh, sh, ash, dash and
// ksh. posixLaunchEnvironment runs it inside the block that protects the
// builtins from profile functions, and it calls each builtin with the prefix of
// that block (see posixBuiltinPrefix). The assignment to PATH clears the command
// hash table of the shell, so the step keeps the entries of the profile (see
// posixCommandHash).
func posixReprependControlCLI(shell, cliVar string) string {
	if cliVar == "" {
		return ""
	}
	prefix := posixBuiltinPrefix(shell)
	hash := posixCommandHash(shell)
	return `case "${PATH+set}:${` + cliVar + `-}" in
set:/*)
	__lm_cli_dir="${` + cliVar + `%/*}"
	__lm_cli_dir="${__lm_cli_dir:-/}"
	case "$__lm_cli_dir" in
	*:*) ;;
	*)
		if { (PATH="$PATH"); } 2>/dev/null; then
			` + hash.save + `__lm_cli_path=":$PATH:"
			while ` + prefix + `:; do
				case "$__lm_cli_path" in
				*:"$__lm_cli_dir":*) __lm_cli_path="${__lm_cli_path%%:"$__lm_cli_dir":*}:${__lm_cli_path#*:"$__lm_cli_dir":}";;
				*) ` + prefix + `break;;
				esac
			done
			case "$__lm_cli_path" in
			:) PATH="$__lm_cli_dir";;
			*) __lm_cli_path="${__lm_cli_path#:}"; PATH="$__lm_cli_dir:${__lm_cli_path%:}";;
			esac
			` + hash.restore + `fi;;
	esac
	` + prefix + `unset __lm_cli_dir __lm_cli_path;;
esac
`
}

// cshReprependControlCLI returns the step for tcsh and csh.
func cshReprependControlCLI(cliVar string) string {
	if cliVar == "" {
		return ""
	}
	return "if ( $?" + cliVar + " && $?PATH ) then\n" +
		"set __lm_cli_dir = \"\"\n" +
		"if ( \"$" + cliVar + "\" =~ /* ) set __lm_cli_dir = \"$" + cliVar + ":h\"\n" +
		"if ( \"$" + cliVar + "\" =~ /* && \"$__lm_cli_dir\" == \"\" ) set __lm_cli_dir = /\n" +
		"if ( \"$__lm_cli_dir\" =~ *:* ) set __lm_cli_dir = \"\"\n" +
		"if ( \"$__lm_cli_dir\" != \"\" ) setenv PATH \"${__lm_cli_dir}:${PATH}\"\n" +
		"endif\n"
}

// fishReprependControlCLI returns the step for fish. The step ends with status
// 0 via `builtin true` so a non-matching filter does not trip the exit checks
// in fishClearEnv or fishSetEnv.
func fishReprependControlCLI(cliVar string) string {
	if cliVar == "" {
		return ""
	}
	return `if set --query PATH; and string match --quiet -- '/*' "$` + cliVar + `"; ` +
		`set --local __lm_cli_dir (string replace --regex -- '/[^/]*$' '' "$` + cliVar + `" | string collect); ` +
		`test -n "$__lm_cli_dir"; or set __lm_cli_dir /; ` +
		`if not string match --quiet -- '*:*' "$__lm_cli_dir"; ` +
		`set --local __lm_cli_path; ` +
		`for __lm_cli_entry in $PATH; test "$__lm_cli_entry" = "$__lm_cli_dir"; or set --append __lm_cli_path "$__lm_cli_entry"; end; ` +
		`set --global PATH "$__lm_cli_dir" $__lm_cli_path; ` +
		`end; end; builtin true; `
}

// nuReprependControlCLI returns the step for Nushell.
func nuReprependControlCLI(cliVar string) string {
	if cliVar == "" {
		return ""
	}
	return `let __lm_cli = ($env.` + cliVar + `? | %default ''); ` +
		`let __lm_cli_abs = (if (%char esep) == ';' { $__lm_cli =~ '^([A-Za-z]:[\\/]|[\\/][\\/])' } else { $__lm_cli =~ '^/' }); ` +
		`let __lm_cli_dir = ($__lm_cli | %path dirname); ` +
		`if ($env.PATH? != null) and $__lm_cli_abs and ($__lm_cli_dir != '') and not ($__lm_cli_dir | %str contains (%char esep)) { ` +
		`$env.PATH = ($env.PATH | %split row (%char esep) | where {|entry| $entry != $__lm_cli_dir } | %prepend $__lm_cli_dir) }; `
}

// elvishReprependControlCLI returns the step for Elvish.
func elvishReprependControlCLI(cliVar string) string {
	if cliVar == "" {
		return ""
	}
	return `use str __lm_str
if (and (__lm_builtin:has-env PATH) (__lm_builtin:has-env ` + cliVar + `)) {
  var cli = (__lm_builtin:get-env ` + cliVar + `)
  if (__lm_path:is-abs $cli) {
    var directory = (__lm_path:dir $cli)
    if (not (__lm_str:contains $directory $__lm_path:list-separator)) {
      var entries = [(__lm_str:split $__lm_path:list-separator (__lm_builtin:get-env PATH))]
      var reordered = [$directory (for entry $entries {
        if (not (__lm_builtin:eq $entry $directory)) { __lm_builtin:put $entry }
      })]
      __lm_builtin:set-env PATH (__lm_str:join $__lm_path:list-separator $reordered)
    }
  }
}
`
}

// pwshReprependControlCLI returns the step for PowerShell 7 and Windows
// PowerShell 5.1.
func pwshReprependControlCLI(cliVar string) string {
	if cliVar == "" {
		return ""
	}
	return `$__lm_cli = [string]$env:` + cliVar + `; ` +
		`$__lm_separator = [string][System.IO.Path]::PathSeparator; ` +
		`$__lm_abs_pattern = if ($__lm_separator -eq ';') { '^([A-Za-z]:[\\/]|[\\/][\\/])' } else { '^/' }; ` +
		`if ($null -ne $env:PATH -and $__lm_cli -match $__lm_abs_pattern) { ` +
		`$__lm_cli_dir = [System.IO.Path]::GetDirectoryName($__lm_cli); ` +
		`if ($__lm_cli_dir -and -not $__lm_cli_dir.Contains($__lm_separator)) { ` +
		`$env:PATH = (@($__lm_cli_dir) + @($env:PATH.Split([char]$__lm_separator) | Microsoft.PowerShell.Core\Where-Object { $_ -cne $__lm_cli_dir })) -join $__lm_separator } }; `
}

// xonshReprependControlCLI returns the step for xonsh. It follows
// xonshLookupSetup (which imports os as __lm_os) and xonshEnvironmentSetup
// (which defines __LeapmuxExactPath).
func xonshReprependControlCLI(cliVar string) string {
	if cliVar == "" {
		return ""
	}
	return "__lm_cli_environ = __xonsh__.env.detype()\n" +
		"__lm_cli = __lm_cli_environ.get(" + shellquote.PythonString(cliVar) + ", \"\")\n" +
		"if \"PATH\" in __lm_cli_environ and __lm_os.path.isabs(__lm_cli):\n" +
		"    __lm_cli_dir = __lm_os.path.dirname(__lm_cli)\n" +
		"    if __lm_os.pathsep not in __lm_cli_dir:\n" +
		"        __xonsh__.env[\"PATH\"] = __LeapmuxExactPath([__lm_cli_dir] + [__lm_entry for __lm_entry in __lm_cli_environ[\"PATH\"].split(__lm_os.pathsep) if __lm_entry != __lm_cli_dir])\n"
}
