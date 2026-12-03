package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSanitizeWrappersDelegateToTermSanitize(t *testing.T) {
	t.Run("one-shot helpers strip escapes and BiDi marks", func(t *testing.T) {
		assert.Equal(t, "line 1\n\tline 2", SanitizeTerminalText("\x1b[31mline 1\x1b[0m\r\n\t\u202eline 2"))
		assert.Equal(t, "line 1   line 2", SanitizeSingleLine("\x1b[31mline 1\x1b[0m\r\n\t\u2066line 2"))
	})

	t.Run("streaming constructors preserve mode and Reset behavior", func(t *testing.T) {
		ml := NewTerminalSanitizer()
		assert.Equal(t, "a\nb", ml.Write([]byte("a\x1b]0;title"))+ml.Write([]byte("\x07\nb"))+ml.Flush())

		sl := NewSingleLineTerminalSanitizer()
		assert.Equal(t, "a b", sl.Write([]byte("a\x1b[31m\n"))+sl.Write([]byte("b"))+sl.Flush())
		sl.Reset()
		assert.Equal(t, "x y", sl.Write([]byte("x\ty"))+sl.Flush())
	})

	t.Run("clean ASCII fast path stays allocation-free through wrappers", func(t *testing.T) {
		clean := "workspace-123: ready (42ms)"
		multiline := "line 1\n\tline 2"

		allocsText := testing.AllocsPerRun(50, func() {
			_ = SanitizeTerminalText(multiline)
		})
		assert.Zero(t, allocsText, "clean multi-line ASCII must not allocate")

		allocsSingle := testing.AllocsPerRun(50, func() {
			_ = SanitizeSingleLine(clean)
		})
		assert.Zero(t, allocsSingle, "clean single-line ASCII must not allocate")
	})
}
