package cmd

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

// The header leaves out what the result lacks, marks a result without a tab
// with "-", and keeps a URL from a page on its one line.
func TestBrowserTargetViewHeader(t *testing.T) {
	for _, tc := range []struct {
		name string
		view browserTargetView
		want string
	}{
		{"no tab", browserTargetView{}, "[tab -]"},
		{"a tab alone", browserTargetView{TabID: testBrowserTabID}, "[tab browser0]"},
		{"a tab and a URL", browserTargetView{TabID: testBrowserTabID, URL: "about:blank"}, "[tab browser0 about:blank]"},
		{"a tab and a page", browserTargetView{TabID: testBrowserTabID, PageID: "p2"}, "[tab browser0 page p2]"},
		{"a title is not in the header", browserTargetView{TabID: testBrowserTabID, PageID: "p1", URL: "http://x/", Title: "X"}, "[tab browser0 page p1 http://x/]"},
	} {
		assert.Equal(t, tc.want, tc.view.header(), tc.name)
	}
	header := browserTargetView{TabID: testBrowserTabID, URL: "http://x/\n\x1b[2Jevil"}.header()
	assert.NotContains(t, header, "\n", "a URL from a page cannot break the header")
	assert.NotContains(t, header, "\x1b")
}

// Each effect without its optional part still prints one line: a navigation
// without a URL, a console error without a source, and a failed request
// without a failure.
func TestBrowserEffectsViewLines_LeaveOutWhatAnEffectLacks(t *testing.T) {
	effects := browserEffectsView{
		Navigated:      true,
		Errors:         []browserConsoleEntryView{{Level: "error", Text: "boom"}, {Level: "error", Text: "bad", URL: "http://x/a.js"}},
		FailedRequests: []browserNetworkEntryView{{Method: "GET", URL: "http://x/api"}},
	}
	assert.Equal(t, []string{
		"navigated",
		"console error: boom",
		"console error: bad (http://x/a.js)",
		"request failed: GET http://x/api",
	}, effects.lines(""))
	assert.Empty(t, browserEffectsView{}.lines("http://x/"), "an action without effects prints no line, even with a URL")
}

// A Worker's eval result that is not JSON still reaches the caller, as a JSON
// string, so the envelope stays valid JSON. An action without an eval states
// none.
func TestBrowserActionResultOf_KeepsAnEvalThatIsNotJSON(t *testing.T) {
	for raw, want := range map[string]string{
		"undefined":      `"undefined"`,
		`{"a":`:          `"{\"a\":"`,
		"42":             "42",
		`"text"`:         `"text"`,
		`[1,{"b":null}]`: `[1,{"b":null}]`,
	} {
		got := browserActionResultOf(&leapmuxv1.ActOnBrowserResponse{EvalJson: raw})
		assert.JSONEq(t, want, string(got.Eval), raw)
		encoded, err := json.Marshal(got)
		require.NoError(t, err, raw)
		assert.True(t, json.Valid(encoded), raw)
	}
	none := browserActionResultOf(&leapmuxv1.ActOnBrowserResponse{})
	assert.Nil(t, none.Eval)
	encoded, err := json.Marshal(none)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), `"eval"`)
}

// `eval` prints a result that is not JSON as a JSON string, in the text form
// and in the envelope.
func TestBrowserEval_PrintsAResultThatIsNotJSONAsAString(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ActOnBrowserResponse{Target: testBrowserTarget(), Effects: &leapmuxv1.BrowserEffects{}, EvalJson: "undefined"}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "eval", "void 0")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\n\"undefined\"\n", o.Stdout)
	assert.Equal(t, "undefined", runControl(t, "browser", "eval", "void 0").Data(t)["eval"])
	runControl(t, "browser", "eval", "void 0", "-q").requireFailure(t, cli.CodeUsage)
}

// A download that the Worker found after a restart has no URL, and its line
// leaves out "from"; a download that runs says so.
func TestBrowserDownloadViewLine(t *testing.T) {
	assert.Equal(t, "d1 report.pdf (12 bytes, complete)", browserDownloadView{DownloadID: "d1", FileName: "report.pdf", Bytes: 12, Complete: true}.line())
	assert.Equal(t, "d2 big.zip (0 bytes, in progress) from http://x/big.zip", browserDownloadView{DownloadID: "d2", FileName: "big.zip", URL: "http://x/big.zip"}.line())
	line := browserDownloadView{DownloadID: "d3", FileName: "a\nb.txt", Complete: true}.line()
	assert.NotContains(t, line, "\n", "a file name from a page stays on its line")
}

func TestBrowserRecordingViewLine_ClampsNegativeDuration(t *testing.T) {
	t.Parallel()
	line := browserRecordingView{
		RecordingID: "rec-1",
		StartUnixMS: 2000,
		EndUnixMS:   1000,
		FrameCount:  4,
		Bytes:       512,
	}.line()
	assert.Contains(t, line, "lasted 0s")
	assert.NotContains(t, line, "lasted -")
}
