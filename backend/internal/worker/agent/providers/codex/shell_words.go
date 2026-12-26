package codex

import (
	"path"
	"slices"
	"strings"
)

// codexShellDirectories are the directories of the shells whose name LeapMux trusts. The model can
// choose the shell of a command by its path, so a shell in another directory, such as the
// repository, can be any program.
var codexShellDirectories = []string{
	"/bin", "/usr/bin", "/usr/local/bin", "/opt/homebrew/bin",
	"/home/linuxbrew/.linuxbrew/bin", "/run/current-system/sw/bin",
}

// codexCommandOfShell returns the command that runs in command, the text of a command approval.
// Codex runs a command as `/bin/zsh -lc '<command>'`, and it states these three words with the
// quoting of a POSIX shell. A text without a shell comes back as it stands. ok is false for a shell
// that LeapMux does not trust, for other words around the command, and for a quoting that it cannot
// undo for certain.
func codexCommandOfShell(command string) (string, bool) {
	if command == "" {
		return "", false
	}
	if !strings.HasPrefix(command, "/") {
		return command, true
	}
	words, ok := splitPOSIXWords(command)
	if !ok || len(words) != 3 || words[1] != "-lc" || words[2] == "" {
		return "", false
	}
	if !slices.Contains(codexShellDirectories, path.Dir(words[0])) || !slices.Contains([]string{"sh", "bash", "zsh"}, path.Base(words[0])) {
		return "", false
	}
	return words[2], true
}

// splitPOSIXWords splits a text into the words that a POSIX shell reads, and undoes their quoting.
// It returns false for each text that needs more than quoting, such as an expansion, and for an
// escape outside of double quotes, which Codex never writes.
func splitPOSIXWords(text string) ([]string, bool) {
	var words []string
	for rest := strings.TrimLeft(text, " "); rest != ""; rest = strings.TrimLeft(rest, " ") {
		var word strings.Builder
		for rest != "" && rest[0] != ' ' {
			switch {
			case rest[0] == '\'':
				quoted, after, closed := strings.Cut(rest[1:], "'")
				if !closed {
					return nil, false
				}
				word.WriteString(quoted)
				rest = after
			case rest[0] == '"':
				length, ok := readDoubleQuotes(rest, &word)
				if !ok {
					return nil, false
				}
				rest = rest[length:]
			case isPlainWordByte(rest[0]):
				word.WriteByte(rest[0])
				rest = rest[1:]
			default:
				return nil, false
			}
		}
		words = append(words, word.String())
	}
	return words, true
}

// readDoubleQuotes writes the content of the double quotes at the start of text to word, and returns
// their length with both quotes.
func readDoubleQuotes(text string, word *strings.Builder) (int, bool) {
	for i := 1; i < len(text); i++ {
		switch text[i] {
		case '"':
			return i + 1, true
		case '$', '`', '!':
			return 0, false
		case '\\':
			i++
			if i == len(text) || !strings.ContainsRune("$`\"\\", rune(text[i])) {
				return 0, false
			}
		}
		word.WriteByte(text[i])
	}
	return 0, false
}

func isPlainWordByte(b byte) bool {
	return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' || strings.IndexByte("_-./:@,+=%", b) >= 0
}
