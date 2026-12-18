package shellwrap

import "github.com/leapmux/leapmux/internal/util/shellquote"

// A profile can give a command name a path outside PATH: `hash -p path name` in bash,
// and `hash name=path` in zsh. The shell keeps these entries in its command hash table,
// and each assignment to PATH clears that table. So the step that puts the CLI directory
// first (posixReprependControlCLI) saves the entries before its assignment and puts them
// back after it.
//
// The step does not put back an entry whose name the CLI directory provides, because
// that entry would hide the CLI which the step puts first.
//
// No other dialect needs this. ksh and dash keep only what they found on PATH, and they
// find it again. fish, csh, Nushell, Elvish, PowerShell and xonsh have no entries that a
// profile sets by path.

// commandHashScript is the two halves of the save and restore. Each one is empty for a
// shell without such entries. save needs the functions of posixProtocolSetup, and
// restore needs __lm_cli_dir.
type commandHashScript struct {
	save, restore string
}

// posixCommandHash returns the halves for a POSIX shell.
func posixCommandHash(shell string) commandHashScript {
	switch shell {
	case "bash":
		return commandHashScript{save: bashSaveCommandHash, restore: bashRestoreCommandHash}
	case "zsh":
		return commandHashScript{save: zshSaveCommandHash, restore: zshRestoreCommandHash}
	case "ksh":
		return commandHashScript{}
	default:
		// sh can be bash, as on macOS. Another sh must not parse the arrays, so only
		// bash evaluates the text.
		evaluate := func(script string) string {
			return "case \"${BASH_VERSION-}\" in ?*) \\eval " + shellquote.POSIX.Quote(script) + ";; esac\n"
		}
		return commandHashScript{save: evaluate(bashSaveCommandHash), restore: evaluate(bashRestoreCommandHash)}
	}
}

// bash 4.0 and later give the table as the array BASH_CMDS, so no builtin takes part, and
// no function of the profile can interfere. An older bash, such as /bin/bash of macOS,
// prints the table as `builtin hash -p path name` lines without any quotes. The last word
// is the name, because a name with a space is no name that a person types.
//
// The redirections discard what the shell prints about a fork of its own (see
// posixReprependControlCLI).
const bashSaveCommandHash = `__lm_hash_names=() __lm_hash_paths=()
if (( BASH_VERSINFO[0] >= 4 )); then
	for __lm_hash_name in "${!BASH_CMDS[@]}"; do
		__lm_hash_names+=("$__lm_hash_name") __lm_hash_paths+=("${BASH_CMDS[$__lm_hash_name]}")
	done
else
	{ __lm_hash_list=$(__leapmux_builtin hash -l 2>/dev/null) || \:; } 2>/dev/null
	while [[ -n $__lm_hash_list ]]; do
		__lm_hash_line=${__lm_hash_list%%$'\n'*}
		case "$__lm_hash_list" in
		*$'\n'*) __lm_hash_list=${__lm_hash_list#*$'\n'};;
		*) __lm_hash_list='';;
		esac
		case "$__lm_hash_line" in
		"builtin hash -p "*" "*)
			__lm_hash_line=${__lm_hash_line#builtin hash -p }
			__lm_hash_names+=("${__lm_hash_line##* }") __lm_hash_paths+=("${__lm_hash_line% *}");;
		esac
	done
fi
`

// An older bash writes an entry only through the builtin. The launch shell must run that
// builtin itself, and the profile can have functions named hash and builtin. The step
// calls the builtin past one of them. A profile that replaces both loses its entries,
// because the step removes no function of the profile. __leapmux_builtin cannot tell
// whether `builtin` is a function, because it removes that function in its subshell.
const bashRestoreCommandHash = `if (( ${#__lm_hash_names[@]} )); then
	__lm_hash_call=''
	if (( BASH_VERSINFO[0] < 4 )); then
		{ __lm_hash_list=$(__leapmux_builtin type -at hash 2>/dev/null) || \:; } 2>/dev/null
		case "$__lm_hash_list" in
		*function*)
			{ __lm_hash_list=$(\unset -f command; \command type -at builtin 2>/dev/null) || \:; } 2>/dev/null
			case "$__lm_hash_list" in *function*) ;; *builtin*) __lm_hash_call=builtin;; esac;;
		*builtin*) __lm_hash_call=hash;;
		esac
	fi
	for (( __lm_hash_index = 0; __lm_hash_index < ${#__lm_hash_names[@]}; __lm_hash_index++ )); do
		__lm_hash_name=${__lm_hash_names[__lm_hash_index]}
		if [[ -f $__lm_cli_dir/$__lm_hash_name && -x $__lm_cli_dir/$__lm_hash_name ]]; then \continue; fi
		__lm_hash_path=${__lm_hash_paths[__lm_hash_index]}
		if (( BASH_VERSINFO[0] >= 4 )); then
			BASH_CMDS[$__lm_hash_name]=$__lm_hash_path
			\continue
		fi
		case "$__lm_hash_call" in
		builtin) \builtin hash -p "$__lm_hash_path" "$__lm_hash_name" 2>/dev/null || \:;;
		hash) \hash -p "$__lm_hash_path" "$__lm_hash_name" 2>/dev/null || \:;;
		esac
	done
fi
\unset __lm_hash_names __lm_hash_paths __lm_hash_name __lm_hash_path __lm_hash_list __lm_hash_line __lm_hash_index __lm_hash_call
`

// zsh prints each entry as one quoted name=path line, and takes the same form. The block
// around the step already frees `builtin` from a function of the profile.
const zshSaveCommandHash = `{ __lm_hash_list=$(\builtin hash 2>/dev/null) || \builtin \:; } 2>/dev/null
`

const zshRestoreCommandHash = `for __lm_hash_entry in "${(@Qf)__lm_hash_list}"; do
	case "$__lm_hash_entry" in
	?*=?*)
		if [[ ! -f $__lm_cli_dir/${__lm_hash_entry%%=*} || ! -x $__lm_cli_dir/${__lm_hash_entry%%=*} ]]; then
			\builtin hash -- "$__lm_hash_entry" 2>/dev/null || \builtin \:
		fi;;
	esac
done
\builtin \unset __lm_hash_list __lm_hash_entry
`
