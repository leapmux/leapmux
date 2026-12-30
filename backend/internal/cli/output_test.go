package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/util/termsanitize"
)

type testRow struct {
	ID       string `json:"id" table:"ID,short"`
	Title    string `json:"title" table:"TITLE"`
	State    string `json:"state,omitempty" table:"STATE"`
	WorkerID string `json:"worker_id"`
}

type testList struct {
	Rows []testRow `json:"rows"`
}

func newTestPrinter(format Format) (*Printer, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return &Printer{Out: &out, Err: &errOut, Format: format}, &out, &errOut
}

func TestPrinterResultPrintsAListAsATableWithTaggedColumns(t *testing.T) {
	p, out, _ := newTestPrinter(FormatText)
	require.NoError(t, p.Result(testList{Rows: []testRow{
		{ID: "87a19d5f-4838-4e34-9f0f-56130f0a62b1", Title: "CLI Design", State: "working", WorkerID: "w-1"},
		{ID: "4cbb3f34abcdef", Title: "Fix flaky spec", WorkerID: "w-2"},
	}}))
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	require.Len(t, lines, 3)
	assert.Equal(t, []string{"ID", "TITLE", "STATE"}, strings.Fields(lines[0]))
	assert.Equal(t, []string{"87a19d5f", "CLI", "Design", "working"}, strings.Fields(lines[1]), "a short column prints the first 8 characters")
	assert.Equal(t, []string{"4cbb3f34", "Fix", "flaky", "spec", "-"}, strings.Fields(lines[2]), "an empty cell prints a dash")
	assert.NotContains(t, out.String(), "w-1", "an untagged field stays out of the table")
}

func TestPrinterResultPrintsAnEmptyListAsTheHeaderOnly(t *testing.T) {
	p, out, _ := newTestPrinter(FormatText)
	require.NoError(t, p.Result(testList{Rows: []testRow{}}))
	assert.Equal(t, []string{"ID", "TITLE", "STATE"}, strings.Fields(out.String()))
}

func TestPrinterResultPrintsAnObjectAsAlignedKeyValueLines(t *testing.T) {
	p, out, _ := newTestPrinter(FormatText)
	require.NoError(t, p.Result(testRow{ID: "87a19d5f-4838-4e34-9f0f-56130f0a62b1", Title: "CLI Design", WorkerID: "w-1"}))
	assert.Equal(t, "id:        87a19d5f-4838-4e34-9f0f-56130f0a62b1\ntitle:     CLI Design\nworker_id: w-1\n", out.String(),
		"a key-value view prints the whole id, and omitempty drops the empty state")
}

func TestPrinterResultNestsObjectsAndListsUnderTheirKey(t *testing.T) {
	type inner struct {
		Branch string `json:"branch"`
	}
	type outer struct {
		Name    string    `json:"name"`
		Tags    []string  `json:"tags"`
		Empty   []string  `json:"empty"`
		Git     *inner    `json:"git"`
		Rows    []testRow `json:"rows"`
		Skipped string    `json:"-"`
	}
	p, out, _ := newTestPrinter(FormatText)
	require.NoError(t, p.Result(outer{
		Name:    "x",
		Tags:    []string{"a", "b"},
		Empty:   []string{},
		Git:     &inner{Branch: "main"},
		Rows:    []testRow{{ID: "1", Title: "t"}},
		Skipped: "secret",
	}))
	text := out.String()
	assert.Contains(t, text, "name:  x\n")
	assert.Contains(t, text, "tags:  a, b\n")
	assert.Contains(t, text, "empty: -\n")
	assert.Contains(t, text, "git:\n  branch: main\n")
	assert.Contains(t, text, "rows:\n  ID")
	assert.NotContains(t, text, "secret", `a "-" field never prints`)
}

func TestPrinterResultIndentsTheContinuationOfAMultiLineValue(t *testing.T) {
	p, out, _ := newTestPrinter(FormatText)
	require.NoError(t, p.Result(map[string]string{"a": "one\ntwo"}))
	assert.Equal(t, "a: one\n   two\n", out.String())
}

func TestPrinterResultTruncatesALongCell(t *testing.T) {
	p, out, _ := newTestPrinter(FormatText)
	long := strings.Repeat("x", maxCellRunes+10)
	require.NoError(t, p.Result(testList{Rows: []testRow{{ID: "1", Title: long}}}))
	assert.Contains(t, out.String(), strings.Repeat("x", maxCellRunes-1)+"…")
	assert.NotContains(t, out.String(), long)
}

func TestPrinterResultReplacesTabsAndNewlinesInACell(t *testing.T) {
	p, out, _ := newTestPrinter(FormatText)
	require.NoError(t, p.Result(testList{Rows: []testRow{{ID: "1", Title: "a\tb\nc"}}}))
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	require.Len(t, lines, 2, "a newline inside a cell must not add a row")
	assert.Contains(t, lines[1], "a b c")
}

func TestPrinterResultDerivesColumnsForAnUntaggedList(t *testing.T) {
	p, out, _ := newTestPrinter(FormatText)
	require.NoError(t, p.Result(map[string]any{"items": []map[string]any{{"b": 2, "a": "x"}, {"c": true}}}))
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	assert.Equal(t, []string{"A", "B", "C"}, strings.Fields(lines[0]))
	assert.Equal(t, []string{"x", "2", "-"}, strings.Fields(lines[1]))
	assert.Equal(t, []string{"-", "-", "true"}, strings.Fields(lines[2]))
}

func TestPrinterResultPrintsTimesInUTC(t *testing.T) {
	type when struct {
		At time.Time `json:"at"`
	}
	p, out, _ := newTestPrinter(FormatText)
	at := time.Date(2026, 11, 19, 10, 0, 0, 0, time.FixedZone("KST", 9*3600))
	require.NoError(t, p.Result(when{At: at}))
	assert.Equal(t, "at: 2026-11-19T01:00:00Z\n", out.String())
}

func TestPrinterResultReadsATypeThatEncodesItself(t *testing.T) {
	p, out, _ := newTestPrinter(FormatText)
	require.NoError(t, p.Result(selfEncoding{}))
	assert.Equal(t, "kind: custom\n", out.String())
}

type selfEncoding struct{}

func (selfEncoding) MarshalJSON() ([]byte, error) { return []byte(`{"kind":"custom"}`), nil }

// valuedCell is an object whose text form is one line.
type valuedCell struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func (c valuedCell) TextValue() string { return c.Name + " (" + c.Kind + ")" }

type valuedRow struct {
	ID   string      `json:"id" table:"ID"`
	From *valuedCell `json:"from,omitempty" table:"FROM"`
}

func TestPrinterResultPrintsATextValuerInOneCell(t *testing.T) {
	p, out, _ := newTestPrinter(FormatText)
	require.NoError(t, p.Result(map[string][]valuedRow{"rows": {
		{ID: "1", From: &valuedCell{Name: "agent 87a19d5f", Kind: "Claude Code"}},
		{ID: "2"},
	}}))
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	require.Len(t, lines, 3)
	assert.Equal(t, []string{"1", "agent", "87a19d5f", "(Claude", "Code)"}, strings.Fields(lines[1]))
	assert.Equal(t, []string{"2", "-"}, strings.Fields(lines[2]), "an absent value prints a dash")
}

func TestPrinterResultPrintsATextValuerOnItsKeyLine(t *testing.T) {
	p, out, _ := newTestPrinter(FormatText)
	require.NoError(t, p.Result(valuedRow{ID: "1", From: &valuedCell{Name: "a", Kind: "b"}}))
	assert.Equal(t, "id:   1\nfrom: a (b)\n", out.String())
}

func TestPrinterResultEncodesATextValuerAsItsFieldsInJSON(t *testing.T) {
	p, out, _ := newTestPrinter(FormatJSON)
	require.NoError(t, p.Result(valuedRow{ID: "1", From: &valuedCell{Name: "a", Kind: "b"}}))
	assert.JSONEq(t, `{"data":{"id":"1","from":{"name":"a","kind":"b"}}}`, out.String())
}

// mappedRows is a result with a list, and mappedRow is one with a nested object.
type mappedRows struct {
	Rows []mappedRow `json:"rows"`
}

func (mappedRows) MapText(text string) string { return "<" + text + ">" }

type mappedRow struct {
	ID    string      `json:"id" table:"ID"`
	From  *valuedCell `json:"from,omitempty" table:"FROM"`
	Inner struct {
		Tags []string `json:"tags,omitempty"`
	} `json:"inner"`
}

func (mappedRow) MapText(text string) string { return strings.ReplaceAll(text, "\u200b", "[200b]") }

func TestPrinterResultMapsEachTextOfATextMapper(t *testing.T) {
	row := mappedRow{ID: "1\u200b", From: &valuedCell{Name: "a\u200b", Kind: "b"}}
	row.Inner.Tags = []string{"x", "y\u200b"}
	for _, tc := range []struct {
		name   string
		format Format
		fields []string
		value  any
		want   string
	}{
		{"an object", FormatText, nil, row, "id:   1[200b]\nfrom: a[200b] (b)\ninner:\n  tags: x, y[200b]\n"},
		{"a pointer to an object", FormatText, nil, &row, "id:   1[200b]\nfrom: a[200b] (b)\ninner:\n  tags: x, y[200b]\n"},
		{"some fields", FormatText, []string{"id"}, row, "id: 1[200b]\n"},
		{"a list", FormatText, nil, mappedRows{Rows: []mappedRow{{ID: "1"}}}, "ID   FROM\n<1>  -\n"},
		{"TSV", FormatTSV, []string{"id", "from"}, row, "id\t1[200b]\nfrom\ta[200b] (b)\n"},
		{"JSON", FormatJSON, []string{"id"}, row, "{\"data\":{\"id\":\"1\u200b\"}}\n"},
		{"IDs", FormatQuiet, nil, row, "1\u200b\n"},
		{"nothing", FormatText, nil, (*mappedRow)(nil), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, out, _ := newTestPrinter(tc.format)
			p.Fields = tc.fields
			require.NoError(t, p.Result(tc.value))
			assert.Equal(t, tc.want, out.String())
		})
	}
}

func TestPrinterResultUsesATextRenderer(t *testing.T) {
	p, out, _ := newTestPrinter(FormatText)
	require.NoError(t, p.Result(rendered("raw\x1b[0m bytes")))
	assert.Equal(t, "raw\x1b[0m bytes", out.String())
}

type rendered string

func (r rendered) RenderText(w io.Writer) error {
	_, err := io.WriteString(w, string(r))
	return err
}

func TestPrinterResultPrintsNothingForNil(t *testing.T) {
	p, out, _ := newTestPrinter(FormatJSON)
	require.NoError(t, p.Result(nil))
	var nilRow *testRow
	require.NoError(t, p.Result(nilRow))
	assert.Empty(t, out.String())
}

func TestPrinterResultPrintsOneJSONEnvelopeLine(t *testing.T) {
	p, out, _ := newTestPrinter(FormatJSON)
	require.NoError(t, p.Result(testList{Rows: []testRow{{ID: "87a19d5f-4838", Title: "t"}}}))
	assert.Equal(t, 1, strings.Count(out.String(), "\n"), "an envelope is one line")
	var env struct {
		Data testList `json:"data"`
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &env))
	assert.Equal(t, "87a19d5f-4838", env.Data.Rows[0].ID, "JSON keeps the whole id")
}

type quietLinesStub []string

func (q quietLinesStub) QuietLines() []string { return q }

func TestPrinterQuietPrintsTheIDs(t *testing.T) {
	t.Run("of an object", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatQuiet)
		require.NoError(t, p.Result(testRow{ID: "abc", Title: "t"}))
		assert.Equal(t, "abc\n", out.String())
	})
	t.Run("of the one list an object holds", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatQuiet)
		require.NoError(t, p.Result(testList{Rows: []testRow{{ID: "a"}, {ID: "b"}}}))
		assert.Equal(t, "a\nb\n", out.String())
	})
	t.Run("of a top-level slice and a paginated wrapper with sibling metadata", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatQuiet)
		require.NoError(t, p.Result([]testRow{{ID: "s1"}, {ID: "s2"}}))
		assert.Equal(t, "s1\ns2\n", out.String())

		out.Reset()
		wrapper := struct {
			Cursor string    `json:"cursor"`
			Rows   []testRow `json:"rows"`
		}{Cursor: "next", Rows: []testRow{{ID: "p1"}, {ID: "p2"}}}
		require.NoError(t, p.Result(wrapper))
		assert.Equal(t, "p1\np2\n", out.String())
	})
	t.Run("sanitizes ANSI and line breaks while preserving tabs in QuietRenderer", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatQuiet)
		require.NoError(t, p.Result(quietLinesStub{"id-1\t\x1b[31mhandle\x1b[0m\nnext\r\nend"}))
		assert.Equal(t, "id-1\thandle next end\n", out.String())
	})
	t.Run("of nothing when the result has no id", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatQuiet)
		require.NoError(t, p.Result(map[string]string{"name": "x"}))
		assert.Empty(t, out.String())
	})
}

func TestPrinterEvent(t *testing.T) {
	t.Run("prints a JSON envelope per event", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatJSON)
		require.NoError(t, p.Event(testRow{ID: "a"}))
		require.NoError(t, p.Event(testRow{ID: "b"}))
		lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
		require.Len(t, lines, 2)
		assert.JSONEq(t, `{"data":{"id":"a","title":"","worker_id":""}}`, lines[0])
	})
	t.Run("prints unwrapped NDJSON with optional field projection", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatNDJSON)
		p.Fields = []string{"id"}
		require.NoError(t, p.Event(testRow{ID: "e1", Title: "secret"}))
		assert.JSONEq(t, `{"id":"e1"}`, strings.TrimSpace(out.String()))
	})
	t.Run("prints IDs in quiet mode", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatQuiet)
		require.NoError(t, p.Event(testRow{ID: "e1", Title: "ignored"}))
		require.NoError(t, p.Event(quietLinesStub{"q1\th1"}))
		assert.Equal(t, "e1\nq1\th1\n", out.String())
	})
	t.Run("prints TSV for object with fields and for scalar events", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatTSV)
		p.Fields = []string{"id", "title"}
		require.NoError(t, p.Event(testRow{ID: "e1", Title: "hello\tworld", WorkerID: "w1"}))
		assert.Equal(t, "e1\thello world\n", out.String())

		out.Reset()
		require.NoError(t, p.Event("plain-scalar"))
		assert.Equal(t, "plain-scalar\n", out.String())
	})
	t.Run("prints the text line of an event and sanitizes single-line vs multi-line", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Event(liner("seq\t1\x1b[31mred\x1b[0m")))
		assert.Equal(t, "seq 1red\n", out.String())

		out.Reset()
		require.NoError(t, p.Event(liner("line1\n\t\x1b[31mline2\x1b[0m")))
		assert.Equal(t, "line1\n\tline2\n", out.String())
	})
	t.Run("prints compact JSON for an event without a text line", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Event(map[string]int{"n": 1}))
		assert.Equal(t, "{\"n\":1}\n", out.String())
	})
}

type liner string

func (l liner) TextLine() string { return string(l) }

func TestPrinterFailure(t *testing.T) {
	e := Newf(CodeTabBusyRefused, "tab 87a19d5f has an agent turn in progress").WithHint("pass --allow-busy to close it anyway")
	t.Run("prints the code, the message and the hints on stderr in text", func(t *testing.T) {
		p, out, errOut := newTestPrinter(FormatText)
		p.Failure(e)
		assert.Empty(t, out.String())
		assert.Equal(t, "error: tab_busy_refused: tab 87a19d5f has an agent turn in progress\nhint: pass --allow-busy to close it anyway\n", errOut.String())
	})
	t.Run("applies ANSI styling to text failures when ColorAlways is set", func(t *testing.T) {
		p, out, errOut := newTestPrinter(FormatText)
		p.Color = ColorAlways
		p.Failure(e)
		assert.Empty(t, out.String())
		assert.Contains(t, errOut.String(), ansiBoldRed+"error:"+ansiReset)
		assert.Contains(t, errOut.String(), ansiCyan+"hint:"+ansiReset)
	})
	t.Run("prints quiet failures on stderr without ANSI or stdout envelope", func(t *testing.T) {
		p, out, errOut := newTestPrinter(FormatQuiet)
		p.Color = ColorAlways
		p.Failure(e)
		assert.Empty(t, out.String())
		assert.Equal(t, "error: tab_busy_refused: tab 87a19d5f has an agent turn in progress\nhint: pass --allow-busy to close it anyway\n", errOut.String())
	})
	t.Run("prints the envelope on stdout and the error line on stderr in JSON and NDJSON", func(t *testing.T) {
		withReceipt := Newf(CodeTimeout, "timed out").WithHint("retry safely").WithReceipt(&RetryReceipt{
			RequestID:   "req-42",
			Disposition: "uncertain",
		})
		for _, format := range []Format{FormatJSON, FormatNDJSON} {
			p, out, errOut := newTestPrinter(format)
			p.Failure(withReceipt)
			assert.JSONEq(t, `{"error":{"code":"timeout","message":"timed out","hints":["retry safely"],"retryable":false,"receipt":{"request_id":"req-42","disposition":"uncertain"}}}`, out.String())
			assert.Equal(t, "error: timeout: timed out\n", errOut.String())
		}
	})
	t.Run("lists the candidates of an ambiguous target", func(t *testing.T) {
		amb := Newf(CodeAmbiguousTarget, "2 tabs match")
		amb.Candidates = []Candidate{{ID: "87a19d5f-1", Kind: "agent", Title: "One"}, {ID: "87a19d5f-2", Kind: "terminal", Title: "Two"}}
		p, _, errOut := newTestPrinter(FormatText)
		p.Failure(amb)
		assert.Contains(t, errOut.String(), "candidates:\n  ID")
		assert.Contains(t, errOut.String(), "87a19d5f-1")
		jp, out, _ := newTestPrinter(FormatJSON)
		jp.Failure(amb)
		assert.Contains(t, out.String(), `"candidates":[{"id":"87a19d5f-1","kind":"agent","title":"One"}`)
	})
	t.Run("prints nothing for nil", func(t *testing.T) {
		p, out, errOut := newTestPrinter(FormatJSON)
		p.Failure(nil)
		assert.Empty(t, out.String()+errOut.String())
	})
}

func TestParseFormatParseColorModeAndTerminalWidth(t *testing.T) {
	for raw, want := range map[string]Format{
		"":       FormatText,
		" text ": FormatText,
		"JSON":   FormatJSON,
		"ndjson": FormatNDJSON,
		"TSV":    FormatTSV,
	} {
		got, err := ParseFormat(raw)
		require.NoError(t, err, "raw=%q", raw)
		assert.Equal(t, want, got, "raw=%q", raw)
	}
	_, err := ParseFormat("yaml")
	require.Error(t, err)
	assert.Equal(t, CodeUsage, FromError(err).Code)

	for raw, want := range map[string]ColorMode{
		"":       ColorAuto,
		" auto ": ColorAuto,
		"ALWAYS": ColorAlways,
		"never":  ColorNever,
	} {
		got, err := ParseColorMode(raw)
		require.NoError(t, err, "raw=%q", raw)
		assert.Equal(t, want, got, "raw=%q", raw)
	}
	_, err = ParseColorMode("sometimes")
	require.Error(t, err)
	assert.Equal(t, CodeUsage, FromError(err).Code)

	assert.Zero(t, TerminalWidth(&bytes.Buffer{}))
	assert.Zero(t, TerminalWidth((*os.File)(nil)))
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})
	assert.Zero(t, TerminalWidth(r))
}

func TestPrinterNoticeGoesToStderr(t *testing.T) {
	p, out, errOut := newTestPrinter(FormatJSON)
	require.NoError(t, p.Notice("open %s", "https://example.invalid"))
	assert.Empty(t, out.String())
	assert.Equal(t, "open https://example.invalid\n", errOut.String())
}

func TestPrinterNotice_NilSafetyAndSanitization(t *testing.T) {
	var nilPrinter *Printer
	require.NoError(t, nilPrinter.Notice("ignored"))

	p := &Printer{Out: &bytes.Buffer{}, Err: nil}
	require.NoError(t, p.Notice("ignored"))

	var errOut bytes.Buffer
	p = &Printer{Out: &bytes.Buffer{}, Err: &errOut}
	require.NoError(t, p.Notice("warn: %s", "\x1b[31mred\x1b[0m\u202esafe"))
	assert.Equal(t, "warn: redsafe\n", errOut.String())
}

func TestPrinterShortWritesReturnErrShortWrite(t *testing.T) {
	t.Run("Result fails with io.ErrShortWrite across formats", func(t *testing.T) {
		cases := []struct {
			name   string
			format Format
			value  any
		}{
			{name: "text", format: FormatText, value: testRow{ID: "id-1", Title: "hello"}},
			{name: "json", format: FormatJSON, value: testRow{ID: "id-1", Title: "hello"}},
			{name: "ndjson", format: FormatNDJSON, value: testRow{ID: "id-1", Title: "hello"}},
			{name: "tsv", format: FormatTSV, value: testRow{ID: "id-1", Title: "hello"}},
			{name: "quiet", format: FormatQuiet, value: testRow{ID: "id-1", Title: "hello"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				qw := &quotaWriter{remaining: 2, failErr: nil}
				p := &Printer{
					Out:    qw,
					Err:    &bytes.Buffer{},
					Format: tc.format,
				}
				err := p.Result(tc.value)
				require.ErrorIs(t, err, io.ErrShortWrite)
			})
		}
	})

	t.Run("Event fails with io.ErrShortWrite across formats", func(t *testing.T) {
		cases := []struct {
			name   string
			format Format
			value  any
		}{
			{name: "text single-line", format: FormatText, value: liner("event line")},
			{name: "text multi-line", format: FormatText, value: liner("line 1\nline 2")},
			{name: "text json fallback", format: FormatText, value: map[string]string{"k": "value"}},
			{name: "json", format: FormatJSON, value: testRow{ID: "id-1", Title: "hello"}},
			{name: "ndjson", format: FormatNDJSON, value: testRow{ID: "id-1", Title: "hello"}},
			{name: "tsv", format: FormatTSV, value: testRow{ID: "id-1", Title: "hello"}},
			{name: "quiet", format: FormatQuiet, value: testRow{ID: "id-1", Title: "hello"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				qw := &quotaWriter{remaining: 2, failErr: nil}
				p := &Printer{
					Out:    qw,
					Err:    &bytes.Buffer{},
					Format: tc.format,
				}
				err := p.Event(tc.value)
				require.ErrorIs(t, err, io.ErrShortWrite)
			})
		}
	})

	t.Run("Notice fails with io.ErrShortWrite and propagates writer errors", func(t *testing.T) {
		shortErr := &quotaWriter{remaining: 2, failErr: nil}
		p := &Printer{Out: &bytes.Buffer{}, Err: shortErr}
		require.ErrorIs(t, p.Notice("notice payload"), io.ErrShortWrite)

		writeErr := errors.New("broken pipe")
		failErr := &quotaWriter{remaining: 2, failErr: writeErr}
		p = &Printer{Out: &bytes.Buffer{}, Err: failErr}
		require.ErrorIs(t, p.Notice("notice payload"), writeErr)
	})
}

func TestShortID(t *testing.T) {
	assert.Equal(t, "", ShortID(""))
	assert.Equal(t, "abc", ShortID("abc"))
	assert.Equal(t, "12345678", ShortID("12345678"))
	assert.Equal(t, "12345678", ShortID("123456789"))
	assert.Equal(t, "日本語のタブです", ShortID("日本語のタブですよね"), "the cut counts characters, not bytes")
}

type ptrSelfEncoding struct {
	Label string
}

func (p *ptrSelfEncoding) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"encoded": p.Label})
}

type ptrValuedCell struct {
	Name string
}

func (p *ptrValuedCell) TextValue() string { return "ptr:" + p.Name }

func TestToNode_PointerReceiverMarshalerAndTextValuer(t *testing.T) {
	t.Run("pointer-receiver MarshalJSON", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(&ptrSelfEncoding{Label: "ok"}))
		assert.Equal(t, "encoded: ok\n", out.String())
	})
	t.Run("pointer-receiver TextValuer", func(t *testing.T) {
		type row struct {
			ID   string         `json:"id" table:"ID"`
			From *ptrValuedCell `json:"from" table:"FROM"`
		}
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(row{ID: "1", From: &ptrValuedCell{Name: "alice"}}))
		assert.Equal(t, "id:   1\nfrom: ptr:alice\n", out.String())
	})
	t.Run("pointer to time.Time still formats UTC and skips zero", func(t *testing.T) {
		type when struct {
			At   *time.Time `json:"at"`
			Zero *time.Time `json:"zero"`
		}
		at := time.Date(2026, 11, 19, 10, 0, 0, 0, time.FixedZone("KST", 9*3600))
		zero := time.Time{}
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(when{At: &at, Zero: &zero}))
		assert.Equal(t, "at: 2026-11-19T01:00:00Z\n", out.String())
	})
}

func TestToNode_Float32Precision(t *testing.T) {
	type metric struct {
		Ratio float32 `json:"ratio"`
	}
	p, out, _ := newTestPrinter(FormatText)
	require.NoError(t, p.Result(metric{Ratio: float32(0.1)}))
	assert.Equal(t, "ratio: 0.1\n", out.String())
}

type customZeroFlag struct {
	Sentinel int
}

func (c customZeroFlag) IsZero() bool { return c.Sentinel < 0 }

type unexportedEmbeddedBase struct {
	ID    string `json:"id" table:"ID"`
	Title string `json:"title" table:"TITLE"`
}

func TestToNode_OmitZeroMethodAndUnexportedEmbeddedStruct(t *testing.T) {
	t.Run("omitzero honors IsZero method", func(t *testing.T) {
		type sample struct {
			Hidden customZeroFlag `json:"hidden,omitzero"`
			Shown  customZeroFlag `json:"shown,omitzero"`
		}
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(sample{
			Hidden: customZeroFlag{Sentinel: -1},
			Shown:  customZeroFlag{Sentinel: 2},
		}))
		assert.NotContains(t, out.String(), "hidden")
		assert.Contains(t, out.String(), "shown:")
	})

	t.Run("unexported embedded struct promotes exported fields and table columns", func(t *testing.T) {
		type derived struct {
			unexportedEmbeddedBase
			State string `json:"state" table:"STATE"`
		}
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(derived{
			ID: "a1", Title: "Hello",
			State: "ready",
		}))
		assert.Equal(t, "id:    a1\ntitle: Hello\nstate: ready\n", out.String())

		out.Reset()
		require.NoError(t, p.Result(struct {
			Rows []derived `json:"rows"`
		}{Rows: []derived{{
			ID: "a1", Title: "Hello",
			State: "ready",
		}}}))
		lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
		require.Len(t, lines, 2)
		assert.Equal(t, []string{"ID", "TITLE", "STATE"}, strings.Fields(lines[0]))
		assert.Equal(t, []string{"a1", "Hello", "ready"}, strings.Fields(lines[1]))
	})

	t.Run("nil embedded struct pointer does not panic", func(t *testing.T) {
		type derivedPtr struct {
			*unexportedEmbeddedBase
			State string `json:"state"`
		}
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(derivedPtr{State: "idle"}))
		assert.Equal(t, "state: idle\n", out.String())
	})

	t.Run("byte slice encodes base64 and skips nil", func(t *testing.T) {
		type payload struct {
			Data  []byte `json:"data"`
			Empty []byte `json:"empty"`
			Nil   []byte `json:"nil"`
		}
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(payload{Data: []byte("hi"), Empty: []byte{}, Nil: nil}))
		assert.Equal(t, "data:  aGk=\nempty: \n", out.String())
	})
}

type optionsRenderedStub struct {
	seenOpts TableOptions
	called   bool
}

func (o *optionsRenderedStub) RenderTextWithOptions(w io.Writer, opts TableOptions) error {
	o.called = true
	o.seenOpts = opts
	_, err := io.WriteString(w, "custom-options-output\n")
	return err
}

func TestRenderText_HonorsOptionsTextRenderer(t *testing.T) {
	stub := &optionsRenderedStub{}
	var out bytes.Buffer
	p := &Printer{
		Out:    &out,
		Err:    &bytes.Buffer{},
		Format: FormatText,
		Wide:   true,
		Color:  ColorAlways,
	}
	require.NoError(t, p.Result(stub))
	assert.True(t, stub.called, "FormatText must dispatch OptionsTextRenderer")
	assert.Equal(t, "custom-options-output\n", out.String())
	assert.True(t, stub.seenOpts.opts.wide)
	assert.True(t, stub.seenOpts.opts.style.enabled)
}

type quotaWriter struct {
	buf       bytes.Buffer
	remaining int
	failErr   error
}

func (q *quotaWriter) Write(p []byte) (int, error) {
	if q.remaining <= 0 {
		return 0, q.failErr
	}
	if len(p) <= q.remaining {
		q.buf.Write(p)
		q.remaining -= len(p)
		return len(p), nil
	}
	n := q.remaining
	q.buf.Write(p[:n])
	q.remaining = 0
	return n, q.failErr
}

func TestPrefixWriter_FailingAndShortWriter(t *testing.T) {
	t.Run("partial write mid-line returns accurate source count and preserves atLineStart", func(t *testing.T) {
		errFull := errors.New("disk full")
		// Allow "  line1\n" (8) + "  " (2) + "lin" (3) = 13 bytes.
		qw := &quotaWriter{remaining: 13, failErr: errFull}
		pw := indentWriter(qw, "  ")

		input := []byte("line1\nline2\n")
		n, err := pw.Write(input)
		require.ErrorIs(t, err, errFull)
		assert.Equal(t, 9, n, "must report exact source bytes written (line1\\n + lin)")

		// Restore quota and finish writing the remaining source bytes.
		qw.remaining = 100
		n2, err := pw.Write(input[n:])
		require.NoError(t, err)
		assert.Equal(t, len(input)-n, n2)
		assert.Equal(t, "  line1\n  line2\n", qw.buf.String(), "continuation must not emit a duplicate prefix")
	})

	t.Run("failure before first byte keeps atLineStart true", func(t *testing.T) {
		errFail := errors.New("broken pipe")
		qw := &quotaWriter{remaining: 0, failErr: errFail}
		pw := indentWriter(qw, "  ")

		n, err := pw.Write([]byte("hello\n"))
		require.ErrorIs(t, err, errFail)
		assert.Equal(t, 0, n)

		qw.remaining = 100
		n2, err := pw.Write([]byte("hello\n"))
		require.NoError(t, err)
		assert.Equal(t, 6, n2)
		assert.Equal(t, "  hello\n", qw.buf.String())
	})

	t.Run("short write without error returns io.ErrShortWrite", func(t *testing.T) {
		// Allow prefix "  " (2) + 2 bytes of "hello\n", with nil error.
		qw := &quotaWriter{remaining: 4, failErr: nil}
		pw := indentWriter(qw, "  ")

		n, err := pw.Write([]byte("hello\n"))
		require.ErrorIs(t, err, io.ErrShortWrite)
		assert.Equal(t, 2, n)
	})
}

type hiddenColRow struct {
	ID     string `json:"id" table:"ID,short"`
	Title  string `json:"title" table:"TITLE"`
	Status string `json:"status" table:"STATUS,state"`
	Age    string `json:"age" table:"AGE,dim"`
}

type valueHiderList struct {
	Rows   []hiddenColRow `json:"rows"`
	hidden []string
}

func (l valueHiderList) DefaultHiddenColumns() []string { return l.hidden }

type ptrHiderList struct {
	Rows   []hiddenColRow `json:"rows"`
	hidden []string
}

func (l *ptrHiderList) DefaultHiddenColumns() []string { return l.hidden }

type hiddenSlice []hiddenColRow

func (hiddenSlice) DefaultHiddenColumns() []string { return []string{"status"} }

type scalarHiderObject struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

func (scalarHiderObject) DefaultHiddenColumns() []string { return []string{"status"} }

func TestDefaultColumnHider(t *testing.T) {
	rows := []hiddenColRow{
		{ID: "87a19d5f-4838-4e34-9f0f-56130f0a62b1", Title: "Alpha", Status: "active", Age: "5m"},
		{ID: "4cbb3f34-1234-5678-9abc-def012345678", Title: "Beta", Status: "stopped", Age: "2h"},
	}
	classifier := func(v string) StateTone {
		switch v {
		case "active":
			return StateToneGreen
		case "stopped":
			return StateToneRed
		default:
			return StateToneNone
		}
	}

	t.Run("hides specified columns case-insensitively in default FormatText", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(valueHiderList{Rows: rows, hidden: []string{"STATUS", " Age "}}))
		lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
		require.Len(t, lines, 3)
		assert.Equal(t, []string{"ID", "TITLE"}, strings.Fields(lines[0]))
		assert.Equal(t, []string{"87a19d5f", "Alpha"}, strings.Fields(lines[1]))
		assert.Equal(t, []string{"4cbb3f34", "Beta"}, strings.Fields(lines[2]))
		assert.NotContains(t, out.String(), "STATUS")
		assert.NotContains(t, out.String(), "active")
		assert.NotContains(t, out.String(), "AGE")
	})

	t.Run("works with value receiver via value or pointer and with pointer receiver", func(t *testing.T) {
		for name, input := range map[string]any{
			"value receiver passed by value":   valueHiderList{Rows: rows, hidden: []string{"status"}},
			"value receiver passed by pointer": &valueHiderList{Rows: rows, hidden: []string{"status"}},
			"pointer receiver":                 &ptrHiderList{Rows: rows, hidden: []string{"status"}},
			"top-level slice":                  hiddenSlice(rows),
		} {
			t.Run(name, func(t *testing.T) {
				p, out, _ := newTestPrinter(FormatText)
				require.NoError(t, p.Result(input))
				lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
				require.Len(t, lines, 3)
				assert.Equal(t, []string{"ID", "TITLE", "AGE"}, strings.Fields(lines[0]))
				assert.Equal(t, []string{"87a19d5f", "Alpha", "5m"}, strings.Fields(lines[1]))
				assert.NotContains(t, out.String(), "STATUS")
			})
		}
	})

	t.Run("explicit --fields includes hidden columns and preserves ,state and ,dim TTY styling", func(t *testing.T) {
		var out bytes.Buffer
		p := &Printer{
			Out:             &out,
			Err:             &bytes.Buffer{},
			Format:          FormatText,
			Fields:          []string{"id", "status", "age"},
			Color:           ColorAlways,
			StateClassifier: classifier,
		}
		require.NoError(t, p.Result(valueHiderList{Rows: rows, hidden: []string{"status", "age"}}))
		lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
		require.Len(t, lines, 3)
		assert.Equal(t, []string{"ID", "STATUS", "AGE"}, strings.Fields(termsanitize.Text(lines[0])))

		row1 := strings.Fields(lines[1])
		require.Len(t, row1, 3)
		assert.Equal(t, "87a19d5f", row1[0])
		assert.Equal(t, ansiGreen+"active"+ansiReset, row1[1])
		assert.Equal(t, ansiDim+"5m"+ansiReset, row1[2])

		row2 := strings.Fields(lines[2])
		require.Len(t, row2, 3)
		assert.Equal(t, ansiRed+"stopped"+ansiReset, row2[1])
		assert.Equal(t, ansiDim+"2h"+ansiReset, row2[2])
	})

	t.Run("FormatTSV ignores DefaultColumnHider and keeps stable column count and order", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatTSV)
		require.NoError(t, p.Result(valueHiderList{Rows: rows, hidden: []string{"status", "age"}}))
		assert.Equal(t, "ID\tTITLE\tSTATUS\tAGE\n87a19d5f\tAlpha\tactive\t5m\n4cbb3f34\tBeta\tstopped\t2h\n", out.String())

		out.Reset()
		p.NoHeader = true
		require.NoError(t, p.Result(&ptrHiderList{Rows: rows, hidden: []string{"status"}}))
		assert.Equal(t, "87a19d5f\tAlpha\tactive\t5m\n4cbb3f34\tBeta\tstopped\t2h\n", out.String())
	})

	t.Run("FormatJSON, FormatNDJSON, and FormatQuiet are unaffected", func(t *testing.T) {
		pJSON, outJSON, _ := newTestPrinter(FormatJSON)
		require.NoError(t, pJSON.Result(valueHiderList{Rows: rows, hidden: []string{"id", "status"}}))
		var env struct {
			Data struct {
				Rows []hiddenColRow `json:"rows"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(outJSON.Bytes(), &env))
		require.Len(t, env.Data.Rows, 2)
		assert.Equal(t, "active", env.Data.Rows[0].Status)
		assert.Equal(t, "stopped", env.Data.Rows[1].Status)

		pND, outND, _ := newTestPrinter(FormatNDJSON)
		require.NoError(t, pND.Result(valueHiderList{Rows: rows, hidden: []string{"id", "status"}}))
		ndLines := strings.Split(strings.TrimRight(outND.String(), "\n"), "\n")
		require.Len(t, ndLines, 2)
		assert.Contains(t, ndLines[0], `"status":"active"`)
		assert.Contains(t, ndLines[1], `"status":"stopped"`)

		pQuiet, outQuiet, _ := newTestPrinter(FormatQuiet)
		require.NoError(t, pQuiet.Result(valueHiderList{Rows: rows, hidden: []string{"id", "status"}}))
		assert.Equal(t, "87a19d5f-4838-4e34-9f0f-56130f0a62b1\n4cbb3f34-1234-5678-9abc-def012345678\n", outQuiet.String())
	})

	t.Run("nil, empty, whitespace, and unknown hidden column names hide nothing", func(t *testing.T) {
		for name, hidden := range map[string][]string{
			"nil":        nil,
			"empty":      {},
			"whitespace": {"", "   "},
			"unknown":    {"nonexistent", "other"},
		} {
			t.Run(name, func(t *testing.T) {
				p, out, _ := newTestPrinter(FormatText)
				require.NoError(t, p.Result(valueHiderList{Rows: rows, hidden: hidden}))
				lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
				require.Len(t, lines, 3)
				assert.Equal(t, []string{"ID", "TITLE", "STATUS", "AGE"}, strings.Fields(lines[0]))
			})
		}
	})

	t.Run("hiding all columns renders empty output without panicking", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(valueHiderList{Rows: rows, hidden: []string{"id", "title", "status", "age"}}))
		assert.Empty(t, out.String())
	})

	t.Run("empty list prints only non-hidden headers and does not mutate cached struct columns", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(valueHiderList{Rows: []hiddenColRow{}, hidden: []string{"status"}}))
		assert.Equal(t, []string{"ID", "TITLE", "AGE"}, strings.Fields(out.String()))

		// Subsequent render with no hidden columns still sees all four columns.
		out.Reset()
		require.NoError(t, p.Result(valueHiderList{Rows: rows, hidden: nil}))
		lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
		require.Len(t, lines, 3)
		assert.Equal(t, []string{"ID", "TITLE", "STATUS", "AGE"}, strings.Fields(lines[0]))
	})

	t.Run("WriteTableWithOptions honors DefaultColumnHider when fields is empty", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, WriteTableWithOptions(&out, hiddenSlice(rows), TableOptions{}))
		lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
		require.Len(t, lines, 3)
		assert.Equal(t, []string{"ID", "TITLE", "AGE"}, strings.Fields(lines[0]))

		out.Reset()
		require.NoError(t, WriteTableWithOptions(&out, hiddenSlice(rows), TableOptions{
			opts: tableOptions{fields: []string{"id", "status"}},
		}))
		lines = strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
		require.Len(t, lines, 3)
		assert.Equal(t, []string{"ID", "STATUS"}, strings.Fields(lines[0]))
	})

	t.Run("typed nil pointer receiver implementing DefaultColumnHider does not panic", func(t *testing.T) {
		var nilHider *ptrHiderList

		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(nilHider))
		assert.Empty(t, out.String())

		out.Reset()
		require.NoError(t, renderTextOpts(out, nilHider, tableOptions{}))
		assert.Empty(t, out.String())

		out.Reset()
		require.NoError(t, WriteTableWithOptions(out, nilHider, TableOptions{}))
		assert.Empty(t, out.String())
	})

	t.Run("duplicate and mixed-case hidden column entries hide each column once", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(valueHiderList{
			Rows:   rows,
			hidden: []string{"StAtUs", "status", "STATUS", " Age ", "age"},
		}))
		lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
		require.Len(t, lines, 3)
		assert.Equal(t, []string{"ID", "TITLE"}, strings.Fields(lines[0]))
		assert.Equal(t, []string{"87a19d5f", "Alpha"}, strings.Fields(lines[1]))
		assert.Equal(t, []string{"4cbb3f34", "Beta"}, strings.Fields(lines[2]))
	})

	t.Run("non-table struct implementing DefaultColumnHider keeps all key-value fields", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatText)
		require.NoError(t, p.Result(scalarHiderObject{ID: "a1", Title: "Alpha", Status: "active"}))
		assert.Equal(t, "id:     a1\ntitle:  Alpha\nstatus: active\n", out.String())
	})
}

func TestMultiFieldStructWithScalarSliceIsNotUnwrapped(t *testing.T) {
	type renderedScreen struct {
		ID    string   `json:"id"`
		Cols  int      `json:"cols"`
		Rows  int      `json:"rows"`
		Lines []string `json:"lines"`
	}
	type sendResult struct {
		ID        string   `json:"id"`
		Keys      []string `json:"keys"`
		TextBytes int      `json:"text_bytes"`
	}
	type shellList struct {
		Shells []string `json:"shells"`
	}
	type untaggedRow struct {
		Name string `json:"name"`
	}

	screen := renderedScreen{
		ID:    "term-1",
		Cols:  80,
		Rows:  24,
		Lines: []string{"prompt$ ls", "README.md"},
	}
	emptySend := sendResult{
		ID:        "term-1",
		Keys:      []string{},
		TextBytes: 12,
	}

	t.Run("NDJSON keeps sibling fields and honors --fields for non-empty scalar slice", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatNDJSON)
		require.NoError(t, p.Result(screen))
		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		require.Len(t, lines, 1, "multi-field struct with []string must emit one object line, not one line per string")
		assert.JSONEq(t, `{"id":"term-1","cols":80,"rows":24,"lines":["prompt$ ls","README.md"]}`, lines[0])

		out.Reset()
		p.Fields = []string{"id", "cols"}
		require.NoError(t, p.Result(screen))
		assert.JSONEq(t, `{"id":"term-1","cols":80}`, strings.TrimSpace(out.String()))
	})

	t.Run("NDJSON keeps sibling fields for empty scalar slice", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatNDJSON)
		require.NoError(t, p.Result(emptySend))
		assert.JSONEq(t, `{"id":"term-1","keys":[],"text_bytes":12}`, strings.TrimSpace(out.String()))
	})

	t.Run("TSV keeps sibling fields and honors --fields for non-empty and empty scalar slices", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatTSV)
		require.NoError(t, p.Result(screen))
		assert.Equal(t, "id\tterm-1\ncols\t80\nrows\t24\nlines\tprompt$ ls, README.md\n", out.String())

		out.Reset()
		p.Fields = []string{"id", "rows"}
		require.NoError(t, p.Result(screen))
		assert.Equal(t, "id\tterm-1\nrows\t24\n", out.String())

		out.Reset()
		p.Fields = nil
		require.NoError(t, p.Result(emptySend))
		assert.Equal(t, "id\tterm-1\nkeys\t-\ntext_bytes\t12\n", out.String())
	})

	t.Run("Text with --fields filters sibling fields instead of unwrapping scalar slice", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatText)
		p.Fields = []string{"id", "cols"}
		require.NoError(t, p.Result(screen))
		assert.Equal(t, "id:   term-1\ncols: 80\n", out.String())
	})

	t.Run("single-field scalar slice wrapper still unwraps in NDJSON and TSV", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatNDJSON)
		require.NoError(t, p.Result(shellList{Shells: []string{"/bin/zsh", "/bin/bash"}}))
		assert.Equal(t, "\"/bin/zsh\"\n\"/bin/bash\"\n", out.String())

		pTSV, outTSV, _ := newTestPrinter(FormatTSV)
		require.NoError(t, pTSV.Result(shellList{Shells: []string{"/bin/zsh", "/bin/bash"}}))
		assert.Equal(t, "/bin/zsh\n/bin/bash\n", outTSV.String())
	})

	t.Run("multi-field wrapper with empty struct or map slice still unwraps in NDJSON and TSV", func(t *testing.T) {
		wrapper := struct {
			Cursor string        `json:"cursor"`
			Items  []untaggedRow `json:"items"`
		}{Cursor: "next", Items: []untaggedRow{}}

		p, out, _ := newTestPrinter(FormatNDJSON)
		require.NoError(t, p.Result(wrapper))
		assert.Empty(t, out.String(), "empty []struct list wrapper emits zero NDJSON lines")

		pTSV, outTSV, _ := newTestPrinter(FormatTSV)
		require.NoError(t, pTSV.Result(wrapper))
		assert.Empty(t, outTSV.String(), "empty untagged []struct list wrapper emits zero TSV rows")

		mapWrapper := struct {
			Cursor string           `json:"cursor"`
			Items  []map[string]any `json:"items"`
		}{Cursor: "next", Items: []map[string]any{}}

		out.Reset()
		require.NoError(t, p.Result(mapWrapper))
		assert.Empty(t, out.String(), "empty []map list wrapper emits zero NDJSON lines")

		outTSV.Reset()
		require.NoError(t, pTSV.Result(mapWrapper))
		assert.Empty(t, outTSV.String(), "empty []map list wrapper emits zero TSV rows")
	})

	t.Run("multi-field wrappers with time.Time, TextValuer, and []any holding them do not unwrap in NDJSON or TSV", func(t *testing.T) {
		t1 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.FixedZone("KST", 9*3600))
		t2 := time.Date(2026, 11, 19, 11, 0, 0, 0, time.FixedZone("KST", 9*3600))

		type timedWrapper struct {
			ID         string      `json:"id"`
			Timestamps []time.Time `json:"timestamps"`
		}
		type valuedWrapper struct {
			ID      string       `json:"id"`
			Senders []valuedCell `json:"senders"`
		}
		type ptrValuedWrapper struct {
			ID      string           `json:"id"`
			Senders []*ptrValuedCell `json:"senders"`
		}
		type anyWrapper struct {
			ID    string `json:"id"`
			Items []any  `json:"items"`
		}

		cases := []struct {
			name       string
			input      any
			wantNDJSON string
			wantTSV    string
		}{
			{
				name: "[]time.Time",
				input: timedWrapper{
					ID:         "w-time",
					Timestamps: []time.Time{t1, t2},
				},
				wantNDJSON: `{"id":"w-time","timestamps":["2026-11-19T10:00:00+09:00","2026-11-19T11:00:00+09:00"]}`,
				wantTSV:    "id\tw-time\ntimestamps\t2026-11-19T01:00:00Z, 2026-11-19T02:00:00Z\n",
			},
			{
				name: "empty []time.Time",
				input: timedWrapper{
					ID:         "w-time-empty",
					Timestamps: []time.Time{},
				},
				wantNDJSON: `{"id":"w-time-empty","timestamps":[]}`,
				wantTSV:    "id\tw-time-empty\ntimestamps\t-\n",
			},
			{
				name: "[]TextValuer value receiver",
				input: valuedWrapper{
					ID:      "w-val",
					Senders: []valuedCell{{Name: "alice", Kind: "human"}, {Name: "bot", Kind: "agent"}},
				},
				wantNDJSON: `{"id":"w-val","senders":[{"name":"alice","kind":"human"},{"name":"bot","kind":"agent"}]}`,
				wantTSV:    "id\tw-val\nsenders\talice (human), bot (agent)\n",
			},
			{
				name: "[]*TextValuer pointer receiver",
				input: ptrValuedWrapper{
					ID:      "w-ptr",
					Senders: []*ptrValuedCell{{Name: "alice"}, {Name: "bob"}},
				},
				wantNDJSON: `{"id":"w-ptr","senders":[{"Name":"alice"},{"Name":"bob"}]}`,
				wantTSV:    "id\tw-ptr\nsenders\tptr:alice, ptr:bob\n",
			},
			{
				name: "[]any holding time.Time",
				input: anyWrapper{
					ID:    "w-any-time",
					Items: []any{t1, t2},
				},
				wantNDJSON: `{"id":"w-any-time","items":["2026-11-19T10:00:00+09:00","2026-11-19T11:00:00+09:00"]}`,
				wantTSV:    "id\tw-any-time\nitems\t2026-11-19T01:00:00Z, 2026-11-19T02:00:00Z\n",
			},
			{
				name: "[]any holding value-receiver TextValuer",
				input: anyWrapper{
					ID:    "w-any-val",
					Items: []any{valuedCell{Name: "alice", Kind: "human"}},
				},
				wantNDJSON: `{"id":"w-any-val","items":[{"name":"alice","kind":"human"}]}`,
				wantTSV:    "id\tw-any-val\nitems\talice (human)\n",
			},
			{
				name: "[]any holding pointer-receiver TextValuer",
				input: anyWrapper{
					ID:    "w-any-ptr",
					Items: []any{&ptrValuedCell{Name: "alice"}},
				},
				wantNDJSON: `{"id":"w-any-ptr","items":[{"Name":"alice"}]}`,
				wantTSV:    "id\tw-any-ptr\nitems\tptr:alice\n",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				pND, outND, _ := newTestPrinter(FormatNDJSON)
				require.NoError(t, pND.Result(tc.input))
				lines := strings.Split(strings.TrimSuffix(outND.String(), "\n"), "\n")
				require.Len(t, lines, 1, "wrapper must emit a single JSON object line in NDJSON")
				assert.JSONEq(t, tc.wantNDJSON, lines[0])

				pTSV, outTSV, _ := newTestPrinter(FormatTSV)
				require.NoError(t, pTSV.Result(tc.input))
				assert.Equal(t, tc.wantTSV, outTSV.String())
			})
		}
	})
}

type multiListItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type multiListWorker struct {
	WorkerID string `json:"worker_id"`
}

type multiListReport struct {
	Healthy bool              `json:"healthy"`
	Items   []multiListItem   `json:"items"`
	Workers []multiListWorker `json:"workers"`
	key     string
}

func (r multiListReport) PrimaryListKey() string { return r.key }

func TestPrimaryListKeyer(t *testing.T) {
	t.Parallel()

	sample := multiListReport{
		Healthy: true,
		Items: []multiListItem{
			{ID: "i-1", Title: "Alpha"},
			{ID: "i-2", Title: "Beta"},
		},
		Workers: []multiListWorker{{WorkerID: "w-1"}},
		key:     "items",
	}

	t.Run("JSON --fields projects primary list and preserves sibling metadata", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatJSON)
		p.Fields = []string{"id"}
		require.NoError(t, p.Result(sample))
		assert.JSONEq(t, `{"data":{"healthy":true,"items":[{"id":"i-1"},{"id":"i-2"}],"workers":[{"worker_id":"w-1"}]}}`, out.String())
	})

	t.Run("JSON --fields for top-level keys filters top-level fields", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatJSON)
		p.Fields = []string{"healthy"}
		require.NoError(t, p.Result(sample))
		assert.JSONEq(t, `{"data":{"healthy":true}}`, out.String())
	})

	t.Run("text --fields renders projected primary list table", func(t *testing.T) {
		p, out, _ := newTestPrinter(FormatText)
		p.Fields = []string{"id", "title"}
		require.NoError(t, p.Result(sample))
		assert.Contains(t, out.String(), "ID")
		assert.Contains(t, out.String(), "TITLE")
		assert.Contains(t, out.String(), "i-1")
		assert.Contains(t, out.String(), "Alpha")
	})

	t.Run("TSV, NDJSON, and quiet project primary list", func(t *testing.T) {
		pTSV, outTSV, _ := newTestPrinter(FormatTSV)
		require.NoError(t, pTSV.Result(sample))
		assert.Equal(t, "ID\tTITLE\ni-1\tAlpha\ni-2\tBeta\n", outTSV.String())

		pND, outND, _ := newTestPrinter(FormatNDJSON)
		pND.Fields = []string{"id"}
		require.NoError(t, pND.Result(sample))
		assert.Equal(t, "{\"id\":\"i-1\"}\n{\"id\":\"i-2\"}\n", outND.String())

		pQ, outQ, _ := newTestPrinter(FormatQuiet)
		require.NoError(t, pQ.Result(sample))
		assert.Equal(t, "i-1\ni-2\n", outQ.String())
	})

	t.Run("empty primary list, missing key, and typed nil pointer", func(t *testing.T) {
		empty := multiListReport{Healthy: true, Items: []multiListItem{}, Workers: []multiListWorker{{WorkerID: "w-1"}}, key: "items"}
		pJSON, outJSON, _ := newTestPrinter(FormatJSON)
		pJSON.Fields = []string{"id"}
		require.NoError(t, pJSON.Result(empty))
		assert.JSONEq(t, `{"data":{"healthy":true,"items":[],"workers":[{"worker_id":"w-1"}]}}`, outJSON.String())

		missing := sample
		missing.key = "nonexistent"
		pMiss, outMiss, _ := newTestPrinter(FormatJSON)
		pMiss.Fields = []string{"id"}
		require.NoError(t, pMiss.Result(missing))
		assert.JSONEq(t, `{"data":{}}`, outMiss.String())

		var nilReport *multiListReport
		assert.Equal(t, "", primaryListKeyOf(nilReport))
	})
}
