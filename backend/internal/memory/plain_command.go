package memory

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxPlainCommandBytes is the longest command that LeapMux answers by itself.
const maxPlainCommandBytes = 16 << 10

// plainVerbs are the subcommands of `leapmux memory` that an agent can use, with their aliases.
// The Worker applies the rules of the shared memory to each of them, so nobody has to ask the
// user whether the command may run.
var plainVerbs = []string{
	"list", "get", "create", "edit", "move", "delete", "undo", "restore", "requests", "status", "set-file",
	"ls", "new", "mv", "rm",
}

// refusedPlainFlags select another Hub or another machine, or they read a file that the agent
// may not be allowed to read.
var refusedPlainFlags = []string{"--hub", "--ssh", "--via-worker", "--file"}

// PlainCommand reports whether a shell command is exactly one `leapmux memory` command that
// LeapMux can allow in place of the user. It accepts only words that `sh`, `bash`, `zsh`, and
// `fish` read in the same way, so it needs no knowledge of the shell. PowerShell reads some of
// them in another way: a caller must not ask on Windows, and not for a tool of PowerShell.
func PlainCommand(command string) bool {
	words, ok := plainWords(command)
	if !ok || len(words) < 3 || words[1] != "memory" || (words[0] != "leapmux" && words[0] != "lmx") {
		return false
	}
	verb, rest := words[2], words[3:]
	if verb == "instructions" {
		if len(rest) == 0 || rest[0] != "get" {
			return false
		}
	} else if !slices.Contains(plainVerbs, verb) {
		return false
	}
	return !slices.ContainsFunc(rest, func(word string) bool {
		flag, _, _ := strings.Cut(word, "=")
		return word == "-" || slices.Contains(refusedPlainFlags, flag)
	})
}

// plainWords splits a command into its words. It returns false for each command that needs more
// than the rules of PlainCommand, such as an expansion, an escape, a pipe, or a redirection.
func plainWords(command string) ([]string, bool) {
	if len(command) > maxPlainCommandBytes || !utf8.ValidString(command) {
		return nil, false
	}
	var words []string
	for rest := command; ; {
		rest = strings.TrimLeft(rest, " ")
		if rest == "" {
			return words, true
		}
		var word string
		if quote := rest[0]; quote == '\'' || quote == '"' {
			// The first three words select the command, and nobody has a reason to quote them.
			if len(words) < 3 {
				return nil, false
			}
			end := strings.IndexByte(rest[1:], quote)
			if end < 0 || strings.ContainsFunc(rest[1:1+end], isRefusedInQuotes) {
				return nil, false
			}
			word, rest = rest[1:1+end], rest[end+2:]
		} else {
			end := strings.IndexFunc(rest, func(r rune) bool { return !isBareRune(r) })
			if end < 0 {
				end = len(rest)
			}
			// zsh replaces `=name` with the path of a program.
			if end == 0 || rest[0] == '=' {
				return nil, false
			}
			word, rest = rest[:end], rest[end:]
		}
		// A quoted string beside another part would make one word of several forms.
		if rest != "" && rest[0] != ' ' {
			return nil, false
		}
		words = append(words, word)
	}
}

func isBareRune(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || strings.ContainsRune("_-./:@,+=", r)
}

// isRefusedInQuotes reports a character that some shell expands inside quotes, or that hides a
// part of the command from a person who reads it.
func isRefusedInQuotes(r rune) bool {
	return strings.ContainsRune("\\!$`‘’‚‛“”„", r) || (unicode.IsControl(r) && r != '\n' && r != '\t')
}
