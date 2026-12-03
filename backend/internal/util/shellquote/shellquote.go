// Package shellquote renders quoted arguments and command lines for POSIX
// shells (sh, bash, zsh), PowerShell, Nushell, Elvish, Fish, and C shells
// (csh, tcsh), plus printable-ASCII Python string literals for xonsh.
package shellquote

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Shell identifies the syntax of a command line.
type Shell int

const (
	// POSIX is the syntax of sh, bash, and zsh.
	POSIX Shell = iota
	// PowerShell is the syntax of Windows PowerShell and PowerShell 7.
	PowerShell
	// Nushell is the syntax of Nushell (nu).
	Nushell
	// Elvish is the syntax of Elvish.
	Elvish
	// Fish is the syntax of fish.
	Fish
	// Csh is the syntax of csh and tcsh.
	Csh
)

// ForOS returns the shell that a person most likely types commands into on
// the operating system goos (a runtime.GOOS value).
func ForOS(goos string) Shell {
	if goos == "windows" {
		return PowerShell
	}
	return POSIX
}

// Quote renders one argument in quotes for the shell syntax, whatever value
// holds:
//
//   - POSIX uses single quotes and escapes each single quote as '\”.
//   - PowerShell uses single quotes and doubles each ASCII and typographic
//     single-quote delimiter.
//   - Nushell uses double quotes and escapes \ and " with a backslash.
//   - Elvish uses single quotes and doubles each single quote.
//   - Fish uses single quotes and escapes \ and ' with a backslash.
//   - Csh uses single quotes, escapes ' outside quotes as \', escapes ! as \!
//     and newlines as \<newline>, and moves trailing backslashes outside the
//     quotes as \\ so csh conditional scanning never treats them as escaping
//     the closing quote.
func (s Shell) Quote(value string) string {
	switch s {
	case POSIX:
		return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
	case PowerShell:
		return "'" + powerShellQuoteReplacer.Replace(value) + "'"
	case Nushell:
		return `"` + nuQuoteReplacer.Replace(value) + `"`
	case Elvish:
		return "'" + strings.ReplaceAll(value, "'", "''") + "'"
	case Fish:
		return "'" + fishQuoteReplacer.Replace(value) + "'"
	case Csh:
		return cshQuote(value)
	default:
		return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
	}
}

// Arg renders one argument. For POSIX and PowerShell, it leaves value unquoted
// when the shell reads every character of it literally, and calls Quote
// otherwise. For Nushell, Elvish, Fish, and Csh, it always calls Quote. An
// empty argument is always quoted so it stays an argument.
func (s Shell) Arg(value string) string {
	switch s {
	case POSIX, PowerShell:
		if value != "" && strings.IndexFunc(value, func(r rune) bool { return !s.literal(r) }) < 0 {
			return value
		}
		return s.Quote(value)
	default:
		return s.Quote(value)
	}
}

// Command renders a command line from a program and its arguments:
//
//   - POSIX leaves literal words unquoted and single-quotes the rest.
//   - PowerShell prepends the call operator "&" when the program is quoted,
//     because a quoted string alone is a value and not a command.
//   - Nushell prepends "^" to the quoted program so Nushell executes an
//     external command rather than parsing the quoted string as a value.
//   - Elvish, Fish, and Csh quote the program and every argument directly;
//     each shell executes a quoted head word as a command.
func (s Shell) Command(program string, args ...string) string {
	words := make([]string, 0, len(args)+2)
	quoted := s.Arg(program)
	switch s {
	case PowerShell:
		if quoted != program {
			words = append(words, "&")
		}
	case Nushell:
		quoted = "^" + quoted
	case POSIX, Elvish, Fish, Csh:
	}
	words = append(words, quoted)
	for _, arg := range args {
		words = append(words, s.Arg(arg))
	}
	return strings.Join(words, " ")
}

// PythonString renders value as a Python string literal, which xonsh reads in
// Python mode. Python mode substitutes nothing inside a plain string literal:
// `$HOME`, `@(...)`, `!(...)`, `{}` and backquotes stay as they are.
//
// The literal holds printable ASCII only. xonsh fails to start on a byte of
// its arguments that is not valid UTF-8: its setproctitle module raises
// UnicodeDecodeError, and xonsh then runs another shell in its place.
//
//   - A quote and a backslash take a backslash.
//   - Another printable ASCII character stays as it is.
//   - An ASCII control character takes \xNN, and a character outside ASCII
//     takes \UNNNNNNNN. Each escape has a fixed length, so the character
//     after it cannot extend it.
//   - A byte that is not part of valid UTF-8 takes \U0000dcNN, the surrogate
//     U+DCNN. Python decodes such a byte of an argument or an environment
//     value to this surrogate, and encodes the surrogate back to the byte
//     when it starts a program. Go's strconv.Quote writes the byte as \xNN,
//     which Python reads as the character U+00NN, so a program would receive
//     the UTF-8 encoding of that character instead.
func PythonString(value string) string {
	var literal strings.Builder
	literal.Grow(len(value) + 2)
	literal.WriteByte('"')
	for index := 0; index < len(value); {
		character, size := utf8.DecodeRuneInString(value[index:])
		switch {
		case character == utf8.RuneError && size == 1:
			fmt.Fprintf(&literal, `\U0000dc%02x`, value[index])
		case character == '"' || character == '\\':
			literal.WriteByte('\\')
			literal.WriteRune(character)
		case character >= 0x20 && character < 0x7f:
			literal.WriteRune(character)
		case character < 0x80:
			fmt.Fprintf(&literal, `\x%02x`, character)
		default:
			fmt.Fprintf(&literal, `\U%08x`, character)
		}
		index += size
	}
	literal.WriteByte('"')
	return literal.String()
}

// literal reports whether the shell reads r as itself in an unquoted word.
// Only ASCII qualifies; every other rune is quoted.
func (s Shell) literal(r rune) bool {
	switch s {
	case POSIX:
		if isCommonLiteral(r) {
			return true
		}
		// A backslash escapes in a POSIX word, so it is not literal there.
		return r == ',' || r == '+' || r == '=' || r == '@' || r == '%'
	case PowerShell:
		if isCommonLiteral(r) {
			return true
		}
		// PowerShell reads a comma as an array separator, @ as splatting,
		// and = and + as operators in places, but a backslash literally.
		return r == '\\'
	default:
		return false
	}
}

func isCommonLiteral(r rune) bool {
	return ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9') ||
		r == '_' || r == '.' || r == '/' || r == ':' || r == '-'
}

func cshQuote(value string) string {
	var quoted strings.Builder
	parts := strings.Split(value, "'")
	for index, part := range parts {
		if index != 0 {
			quoted.WriteString(`\'`)
		}
		prefix := strings.TrimRight(part, `\`)
		quoted.WriteByte('\'')
		quoted.WriteString(cshQuoteReplacer.Replace(prefix))
		quoted.WriteByte('\'')
		// Csh skips conditional blocks by scanning their quotes. A trailing
		// backslash escapes the quote in that scan, even inside a literal.
		quoted.WriteString(strings.Repeat(`\\`, len(part)-len(prefix)))
	}
	return quoted.String()
}

// powerShellQuoteReplacer doubles every single-quote delimiter. PowerShell
// accepts the typographic single quotes as delimiters too.
var powerShellQuoteReplacer = strings.NewReplacer(
	"'", "''",
	"‘", "‘‘",
	"’", "’’",
	"‚", "‚‚",
	"‛", "‛‛",
)

// nuQuoteReplacer escapes the characters that Nushell interprets inside
// double-quoted strings.
var nuQuoteReplacer = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// fishQuoteReplacer escapes the two characters that fish interprets inside
// single-quoted strings.
var fishQuoteReplacer = strings.NewReplacer(`\`, `\\`, "'", `\'`)

// cshQuoteReplacer escapes history expansion and embedded newlines inside csh
// single-quoted segments.
var cshQuoteReplacer = strings.NewReplacer("!", `\!`, "\n", "\\\n")
