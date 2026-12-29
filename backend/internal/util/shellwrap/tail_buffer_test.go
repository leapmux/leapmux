package shellwrap

import (
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestCleanOutput(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ raw, want string }{
		"an empty output":                      {},
		"plain lines":                          {raw: "one\n\ttwo\n", want: "one\n\ttwo\n"},
		"Korean":                               {raw: "디스크가 가득 찼습니다", want: "디스크가 가득 찼습니다"},
		"Latin-1":                              {raw: "caf\xe9 cr\xe8me\n", want: "caf\uFFFD cr\uFFFDme\n"},
		"each invalid byte":                    {raw: "a\xff\xfeb", want: "a\uFFFD\uFFFDb"},
		"an escape sequence":                   {raw: "\x1b[31mred\x1b[0m", want: `\u{1b}[31mred\u{1b}[0m`},
		"a NUL, a bell, and a delete":          {raw: "a\x00b\ac\x7f", want: `a\u{0}b\u{7}c\u{7f}`},
		"a control character of Latin-1":       {raw: "a\u0085b\u009bc", want: `a\u{85}b\u{9b}c`},
		"a line break of Windows":              {raw: "one\r\ntwo\r\n", want: "one\ntwo\n"},
		"a return that overwrites the line":    {raw: "10 %\r20 %", want: `10 %\u{d}20 %`},
		"a change of the direction":            {raw: "a\u202eb\u200bc", want: `a\u{202e}b\u{200b}c`},
		"an emoji keeps its joiner":            {raw: "👩🏽\u200D💻", want: "👩🏽\u200D💻"},
		"the replacement character itself":     {raw: "a\uFFFDb", want: "a\uFFFDb"},
		"a cut at the start: one byte of 2":    {raw: "\xa9té", want: "té"},
		"a cut at the start: two bytes of 3":   {raw: "\xb0\x80나", want: "나"},
		"a cut at the start: three bytes of 4": {raw: "\x9f\x98\x80x", want: "x"},
		"a longer row is no cut character":     {raw: "\x80\x80\x80\x80x", want: "\uFFFD\uFFFD\uFFFD\uFFFDx"},
		"a cut at the end: one byte of 3":      {raw: "가\xeb", want: "가"},
		"a cut at the end: two bytes of 3":     {raw: "가\xeb\x82", want: "가"},
		"a cut at the end: three bytes of 4":   {raw: "x\xf0\x9f\x98", want: "x"},
		"a whole character at the end":         {raw: "x😀", want: "x😀"},
		"a wrong byte at the end":              {raw: "x\xff", want: "x\uFFFD"},
		"a wrong start before the end":         {raw: "x\xf5\x80", want: "x\uFFFD\uFFFD"},
		"only the rest of a character":         {raw: "\x98\x80"},
		"only the start of a character":        {raw: "\xf0\x9f"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := CleanOutput([]byte(tc.raw))
			assert.Equal(t, tc.want, got)
			assert.Equal(t, got, CleanOutput([]byte(got)), "a clean text stays")
		})
	}
}

// A message with a string that is no valid UTF-8 cannot go to a device.
func TestCleanOutput_EveryCutOfAText(t *testing.T) {
	t.Parallel()
	text := "디스크 é 😀 \x1b[0m \xe9\xff ok"
	for start := range len(text) + 1 {
		for end := start; end <= len(text); end++ {
			clean := CleanOutput([]byte(text[start:end]))
			require.True(t, utf8.ValidString(clean), "%d to %d", start, end)
			_, err := proto.Marshal(&leapmuxv1.AutomationEventState{Failure: clean})
			require.NoError(t, err)
		}
	}
}

func TestCleanOutput_ACutKoreanText(t *testing.T) {
	t.Parallel()
	// No character of three bytes ends at 1,024 or starts 4,096 bytes before the end.
	text := strings.Repeat("가", 2000)
	assert.Equal(t, strings.Repeat("가", contracts.AutomationCommandStartBytes/3), CleanOutput([]byte(text[:contracts.AutomationCommandStartBytes])))
	tail := TailBuffer{Limit: contracts.AutomationCheckOutputTailBytes}
	_, _ = tail.Write([]byte(text))
	assert.Equal(t, "[cut]\n"+strings.Repeat("가", (contracts.AutomationCheckOutputTailBytes-6)/3), tail.Lines("[cut]"))
}

func TestTailBuffer(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		writes []string
		want   string
	}{
		"nothing":             {},
		"less than the limit": {writes: []string{"abc", "de"}, want: "abcde"},
		"exactly the limit":   {writes: []string{"abcde", "fgh"}, want: "abcdefgh"},
		"one byte more":       {writes: []string{"abcde", "fghi"}, want: "bcdefghi"},
		"many small writes":   {writes: strings.Split("abcdefghijklmnop", ""), want: "ijklmnop"},
		"one large write":     {writes: []string{"xyz", "abcdefghijklmnop"}, want: "ijklmnop"},
		"an empty write":      {writes: []string{"abcdefghi", ""}, want: "bcdefghi"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tail := TailBuffer{Limit: 8}
			for _, write := range tc.writes {
				data := []byte(write)
				n, err := tail.Write(data)
				require.NoError(t, err)
				require.Equal(t, len(write), n)
				clear(data) // The caller can use its buffer again.
			}
			assert.Equal(t, tc.want, string(tail.kept))
		})
	}
}

func TestTailBuffer_KeepsNoMoreThanItsLimit(t *testing.T) {
	t.Parallel()
	tail := TailBuffer{Limit: 1024}
	written, err := io.Copy(&tail, io.LimitReader(endless{}, 5<<20))
	require.NoError(t, err)
	assert.EqualValues(t, 5<<20, written)
	assert.LessOrEqual(t, cap(tail.kept), 4*1024)
	assert.Equal(t, strings.Repeat("x", 1024), string(tail.kept))
}

type endless struct{}

func (endless) Read(data []byte) (int, error) {
	for i := range data {
		data[i] = 'x'
	}
	return len(data), nil
}

func TestTailBuffer_Lines(t *testing.T) {
	t.Parallel()
	const note = "[cut]"
	for name, tc := range map[string]struct {
		text, want string
	}{
		"no text":                            {},
		"only line breaks":                   {text: "\n\n"},
		"a text that fits":                   {text: "\none\ntwo\n", want: "one\ntwo"},
		"a text with the size of the limit":  {text: strings.Repeat("0123456789012345678\n", 2), want: "0123456789012345678\n0123456789012345678"},
		"one byte more":                      {text: "xaaaaaaaaaaaaaaa\nbbbbbbbbbbb\nccccccccccc\n", want: "[cut]\nbbbbbbbbbbb\nccccccccccc"},
		"a cut at the end of a line":         {text: "aaaaaaaaaa\nbbbbbbbbbbbbbbbb\ncccccccccccccccc\n", want: "[cut]\nbbbbbbbbbbbbbbbb\ncccccccccccccccc"},
		"a cut between two lines":            {text: "aaaaaaaaaa\nbbbbbbbbbbbbbbbbb\ncccccccccccccccc\n", want: "[cut]\nbbbbbbbbbbbbbbbbb\ncccccccccccccccc"},
		"a cut inside of a line":             {text: "aaaaaaaaaa\nbbbbbbbbbbbbbbbbbb\ncccccccccccccccc\n", want: "[cut]\ncccccccccccccccc"},
		"a last line that is longer":         {text: "one\n" + strings.Repeat("x", 60) + "\n", want: "[cut]\n" + strings.Repeat("x", 34)},
		"a last line of Korean":              {text: strings.Repeat("가", 20), want: "[cut]\n" + strings.Repeat("가", 11)},
		"signs that need more bytes":         {text: "one\n\x1b\x1b\x1b\x1b\x1b\x1b\x1b\ntwo\n", want: "[cut]\ntwo"},
		"line breaks of Windows, and a loss": {text: strings.Repeat("a\r\n", 20), want: "[cut]" + strings.Repeat("\na", 12)},
	} {
		for size := 1; size <= max(1, len(tc.text)); size++ {
			buffer := &TailBuffer{Limit: 40}
			for rest := tc.text; rest != ""; {
				n := min(size, len(rest))
				_, _ = buffer.Write([]byte(rest[:n]))
				rest = rest[n:]
			}
			got := buffer.Lines(note)
			require.Equal(t, tc.want, got, "%s, parts of %d", name, size)
			require.LessOrEqual(t, len(got), 40)
		}
	}
}
