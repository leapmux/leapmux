package shellwrap

import (
	"io"
	"strings"
	"unicode/utf8"

	"github.com/leapmux/leapmux/internal/util/hiddenchars"
)

// TailBuffer keeps the last Limit bytes. LimitedBuffer keeps the first ones.
type TailBuffer struct {
	Limit int
	kept  []byte
	// dropped says that bytes came before the kept ones.
	dropped bool
}

func (b *TailBuffer) Write(data []byte) (int, error) {
	size := len(data)
	b.dropped = b.dropped || len(b.kept)+size > b.Limit
	data = data[max(0, len(data)-b.Limit):]
	if surplus := len(b.kept) + len(data) - b.Limit; surplus > 0 {
		b.kept = append(b.kept[:0], b.kept[surplus:]...)
	}
	b.kept = append(b.kept, data...)
	return size, nil
}

// Lines returns the last whole lines with the form of CleanOutput, without an empty line at their start or end. When the
// start of the text is missing, note stands in the first line. The result has at most Limit bytes with the note. When the
// last line alone is longer, only its end stays.
func (b *TailBuffer) Lines(note string) string {
	text := strings.Trim(CleanOutput(b.kept), "\n")
	if !b.dropped && len(text) <= b.Limit {
		return text
	}
	start := max(0, len(text)-(b.Limit-len(note)-1))
	if start == 0 || text[start-1] != '\n' {
		if end := strings.IndexByte(text[start:], '\n'); end >= 0 {
			start += end + 1
		}
	}
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return note + "\n" + strings.TrimLeft(text[start:], "\n")
}

var _ io.Writer = (*TailBuffer)(nil)

// CleanOutput makes the text of a program safe to keep. A string of a message must be valid UTF-8, and a control
// character would act on the terminal or on the app that shows the text.
//
//   - A character that a limit cut at the start or at the end goes away.
//   - Every other invalid byte becomes U+FFFD.
//   - A control character and a character without a picture show as a sign (hiddenchars.Sign). A line break and a tab
//     stay, and a line break of Windows becomes a line feed.
func CleanOutput(raw []byte) string {
	text := strings.ReplaceAll(string(wholeCharacters(raw)), "\r\n", "\n")
	return hiddenchars.Replace(text, hiddenchars.Sign)
}

// wholeCharacters removes the rest of a character that a cut left at the start of raw, and the first bytes of one that
// it left at the end. A cut leaves at most three bytes of a character, so a longer row of such bytes comes from a text
// with another encoding, and it stays.
func wholeCharacters(raw []byte) []byte {
	start := 0
	for start < len(raw) && !utf8.RuneStart(raw[start]) {
		start++
	}
	if start < utf8.UTFMax {
		raw = raw[start:]
	}
	for i := len(raw) - 1; i >= max(0, len(raw)-utf8.UTFMax+1); i-- {
		if !utf8.RuneStart(raw[i]) {
			continue
		}
		if !utf8.FullRune(raw[i:]) {
			return raw[:i]
		}
		break
	}
	return raw
}
