package memory

import (
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxPlainCommandBytes is the longest command that LeapMux answers by itself.
const maxPlainCommandBytes = 16 << 10

// plainVerbAliases maps shorthand subcommand aliases to their canonical plain verb.
var plainVerbAliases = map[string]string{
	"ls":  "list",
	"new": "create",
	"mv":  "move",
	"rm":  "delete",
}

// plainSharedFlags are the flags accepted on every plain memory command. The bool value reports
// whether the flag takes a separate argument when written without "=".
var plainSharedFlags = map[string]bool{
	"--json":      false,
	"--quiet":     false,
	"-q":          false,
	"--wide":      false,
	"-w":          false,
	"--no-header": false,
	"--help":      false,
	"-h":          false,
	"--format":    true,
	"--fields":    true,
	"--color":     true,
	"--worker":    true,
}

// plainVerbFlags lists the local flags allowed for each canonical plain `leapmux memory` verb.
// Flags outside this allowlist (such as --file, --hub, --ssh, --via-worker, or any future flag
// added without review) cause PlainCommand to return false so the user decides.
var plainVerbFlags = map[string]map[string]bool{
	"list": {
		"--deleted": false,
		"--level":   true,
		"--agent":   true,
		"--search":  true,
	},
	"get": {
		"--history": false,
	},
	"create": {
		"--title": true,
		"--level": true,
	},
	"edit": {
		"--title":   true,
		"--replace": true,
		"--with":    true,
		"--append":  true,
	},
	"move": {
		"--to": true,
	},
	"delete": {},
	"undo":   {},
	"restore": {
		"--revision": true,
		"--to":       true,
	},
	"requests": {
		"--all": false,
	},
	"status": {},
	"set-file": {
		"--path":    true,
		"--passage": true,
		"--branch":  true,
		"--task":    true,
	},
	"tidy-next": {
		"--done": true,
	},
	"check": {
		"--path":   true,
		"--search": true,
	},
	"instructions get": {},
}

// refusedPlainFlags are the flags on plain memory commands that PlainCommand intentionally refuses
// because they select another Hub or machine, or read a file that the agent may not be allowed to
// read. Exported via RefusedPlainFlags for CLI flag parity tests.
var refusedPlainFlags = []string{"--hub", "--ssh", "--via-worker", "--file"}

// PlainCommandFlags returns the allowed flags for every canonical plain `leapmux memory` verb
// (combining shared and per-verb flags), mapping each flag token to whether it takes a value.
func PlainCommandFlags() map[string]map[string]bool {
	out := make(map[string]map[string]bool, len(plainVerbFlags))
	for verb, local := range plainVerbFlags {
		flags := maps.Clone(plainSharedFlags)
		maps.Copy(flags, local)
		out[verb] = flags
	}
	return out
}

// RefusedPlainFlags returns the CLI flags intentionally excluded from PlainCommand's allowlist.
func RefusedPlainFlags() []string {
	return slices.Clone(refusedPlainFlags)
}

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
		verb, rest = "instructions get", rest[1:]
	} else if canonical, isAlias := plainVerbAliases[verb]; isAlias {
		verb = canonical
	}
	verbFlags, known := plainVerbFlags[verb]
	if !known {
		return false
	}
	afterEndOfFlags := false
	for i := 0; i < len(rest); i++ {
		word := rest[i]
		if word == "-" {
			return false
		}
		if afterEndOfFlags || !strings.HasPrefix(word, "-") {
			continue
		}
		if word == "--" {
			afterEndOfFlags = true
			continue
		}
		flag, _, hasEq := strings.Cut(word, "=")
		takesValue, allowed := verbFlags[flag]
		if !allowed {
			takesValue, allowed = plainSharedFlags[flag]
		}
		if !allowed {
			return false
		}
		if takesValue && !hasEq && i+1 < len(rest) {
			if rest[i+1] == "-" {
				return false
			}
			i++
		}
	}
	return true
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
