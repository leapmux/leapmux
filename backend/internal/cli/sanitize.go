package cli

import "github.com/leapmux/leapmux/util/termsanitize"

// TerminalSanitizer is a streaming escape and control sanitizer for terminal
// output.
type TerminalSanitizer = termsanitize.Sanitizer

// NewTerminalSanitizer returns a streaming sanitizer that preserves newlines
// and tabs while stripping escape sequences, carriage returns, control
// characters, and Unicode bidirectional (BiDi) overrides.
func NewTerminalSanitizer() *TerminalSanitizer {
	return termsanitize.New()
}

// NewSingleLineTerminalSanitizer returns a streaming sanitizer that strips
// escape sequences, control characters, and BiDi overrides and replaces
// carriage returns, newlines, and tabs with spaces.
func NewSingleLineTerminalSanitizer() *TerminalSanitizer {
	return termsanitize.NewSingleLine()
}

// SanitizeTerminalText removes terminal escape sequences, control characters,
// and Unicode bidirectional (BiDi) overrides from untrusted text before it is
// written to a human-readable terminal stream. Newlines and tabs are preserved
// so multi-line prose stays readable; use SanitizeSingleLine for table cells
// and one-line summaries.
func SanitizeTerminalText(s string) string {
	return termsanitize.Text(s)
}

// SanitizeSingleLine strips escape sequences, control characters, and BiDi
// overrides and collapses carriage returns, newlines, and tabs into spaces.
func SanitizeSingleLine(s string) string {
	return termsanitize.SingleLine(s)
}
