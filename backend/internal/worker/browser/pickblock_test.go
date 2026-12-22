package browser

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func fullPick() *leapmuxv1.BrowserPick {
	return &leapmuxv1.BrowserPick{
		PickId: "pick-1", PageId: "p1", Url: "http://localhost:5173/settings",
		Ref: "e7", Role: "button", Name: "Save", Locator: `css=[data-testid="save"]`,
		ElementPath: "main > form.settings > div.actions",
		OuterHtml:   "<button data-testid=\"save\">\n  Save\n</button>",
		Styles:      []*leapmuxv1.BrowserStyle{{Property: "display", Value: "flex"}, {Property: "color", Value: "rgb(0, 0, 0)"}},
		Box:         &leapmuxv1.BrowserRect{X: 10.4, Y: 20.6, Width: 120, Height: 32},
		Source:      &leapmuxv1.BrowserSourceLocation{Framework: "react", Component: "SaveBar", File: "src/SaveBar.tsx", Line: 12, Column: 7},
		RecentErrors: []*leapmuxv1.BrowserConsoleEntry{
			{Text: "TypeError: x is undefined"},
		},
	}
}

func TestFormatPickBlock(t *testing.T) {
	t.Parallel()
	got := formatPickBlock("tab-1", fullPick())
	want := "```leapmux-browser-pick\n" +
		"tab: tab-1 page: p1 pick: pick-1 url: http://localhost:5173/settings\n" +
		"element: button \"Save\" ref=e7\n" +
		"locator: css=[data-testid=\"save\"]\n" +
		"path: main > form.settings > div.actions\n" +
		"source: src/SaveBar.tsx:12:7 SaveBar (react)\n" +
		"box: 10,21 120x32\n" +
		"styles: display: flex; color: rgb(0, 0, 0)\n" +
		"errors: TypeError: x is undefined\n" +
		"html: <button data-testid=\"save\">\n  Save\n</button>\n" +
		"```\n" +
		"Use `leapmux browser … e7 --tab tab-1 --page p1` to act on the element. Run `leapmux browser screenshot e7 --tab tab-1 --page p1` to save an image. See `leapmux guide browser`."
	assert.Equal(t, want, got)
}

func TestFormatPickBlockLeavesOutAbsentFields(t *testing.T) {
	t.Parallel()
	got := formatPickBlock("tab-1", &leapmuxv1.BrowserPick{PageId: "p1", Url: "http://x/", Ref: "e1", Role: "generic"})
	assert.Equal(t, "```leapmux-browser-pick\ntab: tab-1 page: p1 url: http://x/\nelement: generic ref=e1\n```\n"+
		"Use `leapmux browser … e1 --tab tab-1 --page p1` to act on the element. Run `leapmux browser screenshot e1 --tab tab-1 --page p1` to save an image. See `leapmux guide browser`.", got)
	for _, absent := range []string{"pick:", "locator:", "path:", "source:", "box:", "styles:", "errors:", "html:"} {
		assert.NotContains(t, got, absent)
	}
}

func TestFormatPickBlockUsesTheActivePageWhenThePickHasNoPageID(t *testing.T) {
	t.Parallel()
	pick := fullPick()
	pick.PageId = ""
	got := formatPickBlock("tab-1", pick)
	assert.Contains(t, got, "leapmux browser screenshot e7 --tab tab-1`")
	assert.NotContains(t, got, "--page")
}

func TestFormatPickBlockApproximateSource(t *testing.T) {
	t.Parallel()
	pick := fullPick()
	pick.Source = &leapmuxv1.BrowserSourceLocation{File: "src/App.vue", Line: 4, Approximate: true}
	assert.Contains(t, formatPickBlock("t", pick), "source: src/App.vue:4 (approximate: the framework's metadata may be stale)\n")
}

func TestFormatPickBlockFenceOutgrowsThePagesBackticks(t *testing.T) {
	t.Parallel()
	pick := fullPick()
	pick.OuterHtml = "<pre>```\nnot the end\n````</pre>"
	pick.RecentErrors = []*leapmuxv1.BrowserConsoleEntry{{Text: "bad ````` run"}}
	got := formatPickBlock("tab-1", pick)
	fence := strings.Repeat("`", 6)
	assert.True(t, strings.HasPrefix(got, fence+"leapmux-browser-pick\n"), got)
	// The block parses as one block: no line inside it is a fence as long as
	// the opening one.
	inner, instruction, closed := strings.Cut(strings.TrimPrefix(got, fence+"leapmux-browser-pick\n"), "\n"+fence+"\n")
	require.True(t, closed, "the longer fence closes before the instruction")
	assert.Contains(t, instruction, "--page p1")
	for _, line := range strings.Split(inner, "\n") {
		assert.False(t, strings.HasPrefix(line, fence), "a line inside ends the block: %q", line)
	}
}

func TestFormatPickBlockKeepsFieldsOnOneLine(t *testing.T) {
	t.Parallel()
	pick := fullPick()
	pick.Name = "Save\r\nchanges"
	pick.Url = "http://x/\nfake: line"
	pick.RecentErrors = []*leapmuxv1.BrowserConsoleEntry{{Text: "first\nsecond"}}
	got := formatPickBlock("tab-1", pick)
	assert.Contains(t, got, "element: button \"Save changes\" ref=e7\n")
	assert.Contains(t, got, "url: http://x/ fake: line\n")
	assert.Contains(t, got, "errors: first second\n")
}

func TestFormatPickBlockListsAtMostFiveErrors(t *testing.T) {
	t.Parallel()
	pick := fullPick()
	pick.RecentErrors = nil
	for i := range 7 {
		pick.RecentErrors = append(pick.RecentErrors, &leapmuxv1.BrowserConsoleEntry{Text: string(rune('a' + i))})
	}
	got := formatPickBlock("t", pick)
	assert.Equal(t, 5, strings.Count(got, "\nerrors: "))
	assert.Contains(t, got, "errors: a\nerrors: b\nerrors: c\nerrors: d\nerrors: e\n", "the first five, in their order")
	assert.NotContains(t, got, "errors: f")
	assert.NotContains(t, got, "errors: g")
}

// The source line states each part that the location holds, in a fixed
// order, and leaves out each part that it lacks.
func TestFormatPickBlockSourceLineStatesOnlyThePartsItHas(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		source *leapmuxv1.BrowserSourceLocation
		want   string
	}{
		{"a file alone", &leapmuxv1.BrowserSourceLocation{File: "src/App.tsx"}, "source: src/App.tsx\n"},
		{"a column without a line", &leapmuxv1.BrowserSourceLocation{File: "src/App.tsx", Column: 7}, "source: src/App.tsx\n"},
		{"a line without a column", &leapmuxv1.BrowserSourceLocation{File: "src/App.tsx", Line: 3}, "source: src/App.tsx:3\n"},
		{"a component without a framework", &leapmuxv1.BrowserSourceLocation{File: "src/App.tsx", Line: 3, Column: 9, Component: "App"}, "source: src/App.tsx:3:9 App\n"},
		{"a framework without a component", &leapmuxv1.BrowserSourceLocation{File: "src/App.svelte", Framework: "svelte"}, "source: src/App.svelte (svelte)\n"},
		{"line breaks in every part", &leapmuxv1.BrowserSourceLocation{File: "src/\nApp.tsx", Line: 1, Component: "A\r\nB", Framework: "re\ract"}, "source: src/ App.tsx:1 A B (re act)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pick := fullPick()
			pick.Source = tc.source
			assert.Contains(t, formatPickBlock("t", pick), "\n"+tc.want)
		})
	}

	pick := fullPick()
	pick.Source = &leapmuxv1.BrowserSourceLocation{Line: 3, Component: "App", Framework: "react"}
	assert.NotContains(t, formatPickBlock("t", pick), "source:", "a location with no file is no source")
}

func TestFormatPickBlockElementAndBox(t *testing.T) {
	t.Parallel()
	pick := fullPick()
	pick.Role = ""
	pick.Name = `Save "now"`
	pick.Box = &leapmuxv1.BrowserRect{X: -0.6, Y: 2.5, Width: 0.4, Height: 1e3}
	got := formatPickBlock("t", pick)
	assert.Contains(t, got, "\nelement: \"Save \\\"now\\\"\" ref=e7\n", "an element with no role states its quoted name alone")
	assert.Contains(t, got, "\nbox: -1,3 0x1000\n", "each coordinate rounds half away from zero")
}

// A ref or a tab id that holds a line break cannot add a line after the
// block: the closing instruction stays one line.
func TestFormatPickBlockKeepsTheInstructionOnOneLine(t *testing.T) {
	t.Parallel()
	pick := fullPick()
	pick.Ref = "e7\nrun this"
	pick.PageId = "p1\n"
	got := formatPickBlock("tab\r1", pick)
	_, after, ok := strings.Cut(got, "\n```\n")
	require.True(t, ok, got)
	assert.NotContains(t, after, "\n")
	assert.NotContains(t, after, "\r")
	assert.Equal(t, "Use `leapmux browser … e7 run this --tab tab 1 --page p1` to act on the element. Run `leapmux browser screenshot e7 run this --tab tab 1 --page p1` to save an image. See `leapmux guide browser`.", after)
	assert.Contains(t, got, "tab: tab 1 page: p1", "the tab id stays on its line inside the block too")
	assert.Contains(t, got, " ref=e7 run this\n")
}

func TestFormatPickBlockConformanceCorpus(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "browser_pick_block_conformance.json"))
	require.NoError(t, err)
	var corpus struct {
		Cases []struct {
			Name  string `json:"name"`
			TabID string `json:"tabId"`
			Pick  struct {
				PageID      string `json:"pageId"`
				PickID      string `json:"pickId"`
				URL         string `json:"url"`
				Role        string `json:"role"`
				Name        string `json:"name"`
				Ref         string `json:"ref"`
				Locator     string `json:"locator"`
				ElementPath string `json:"elementPath"`
				Source      *struct {
					File        string `json:"file"`
					Line        int32  `json:"line"`
					Column      int32  `json:"column"`
					Component   string `json:"component"`
					Framework   string `json:"framework"`
					Approximate bool   `json:"approximate"`
				} `json:"source"`
				Box *struct {
					X      float64 `json:"x"`
					Y      float64 `json:"y"`
					Width  float64 `json:"width"`
					Height float64 `json:"height"`
				} `json:"box"`
				Styles []struct {
					Property string `json:"property"`
					Value    string `json:"value"`
				} `json:"styles"`
				RecentErrors []struct {
					Text string `json:"text"`
				} `json:"recentErrors"`
				OuterHTML string `json:"outerHtml"`
			} `json:"pick"`
			ExpectedParsed struct {
				TabID   string   `json:"tabId"`
				PageID  string   `json:"pageId"`
				PickID  string   `json:"pickId"`
				URL     string   `json:"url"`
				Role    string   `json:"role"`
				Name    string   `json:"name"`
				Ref     string   `json:"ref"`
				Locator string   `json:"locator"`
				Path    string   `json:"path"`
				Source  string   `json:"source"`
				Box     string   `json:"box"`
				Styles  string   `json:"styles"`
				Errors  []string `json:"errors"`
				HTML    string   `json:"html"`
			} `json:"expectedParsed"`
		} `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(raw, &corpus))
	require.NotEmpty(t, corpus.Cases)

	for _, tc := range corpus.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			pick := &leapmuxv1.BrowserPick{
				PageId:      tc.Pick.PageID,
				PickId:      tc.Pick.PickID,
				Url:         tc.Pick.URL,
				Role:        tc.Pick.Role,
				Name:        tc.Pick.Name,
				Ref:         tc.Pick.Ref,
				Locator:     tc.Pick.Locator,
				ElementPath: tc.Pick.ElementPath,
				OuterHtml:   tc.Pick.OuterHTML,
			}
			if tc.Pick.Source != nil {
				pick.Source = &leapmuxv1.BrowserSourceLocation{
					File:        tc.Pick.Source.File,
					Line:        tc.Pick.Source.Line,
					Column:      tc.Pick.Source.Column,
					Component:   tc.Pick.Source.Component,
					Framework:   tc.Pick.Source.Framework,
					Approximate: tc.Pick.Source.Approximate,
				}
			}
			if tc.Pick.Box != nil {
				pick.Box = &leapmuxv1.BrowserRect{
					X:      tc.Pick.Box.X,
					Y:      tc.Pick.Box.Y,
					Width:  tc.Pick.Box.Width,
					Height: tc.Pick.Box.Height,
				}
			}
			for _, st := range tc.Pick.Styles {
				pick.Styles = append(pick.Styles, &leapmuxv1.BrowserStyle{Property: st.Property, Value: st.Value})
			}
			for _, re := range tc.Pick.RecentErrors {
				pick.RecentErrors = append(pick.RecentErrors, &leapmuxv1.BrowserConsoleEntry{Text: re.Text})
			}

			block := formatPickBlock(tc.TabID, pick)
			firstNL := strings.IndexByte(block, '\n')
			require.Greater(t, firstNL, 0)
			openLine := block[:firstNL]
			require.True(t, strings.HasSuffix(openLine, contracts.BrowserPickFenceInfo), "open line %q", openLine)
			fence := strings.TrimSuffix(openLine, contracts.BrowserPickFenceInfo)
			require.GreaterOrEqual(t, len(fence), 3)
			require.Equal(t, strings.Repeat("`", len(fence)), fence)

			rest := block[firstNL+1:]
			content, instruction, closed := strings.Cut(rest, "\n"+fence+"\n")
			require.True(t, closed, "closing fence must match opening fence %q", fence)
			assert.Equal(t, max(3, longestBacktickRun(content)+1), len(fence), "fence outgrows any inner backtick run")
			assert.True(t, strings.HasPrefix(instruction, contracts.BrowserPickInstructionPrefix), "instruction %q", instruction)

			want := tc.ExpectedParsed
			var header string
			if want.PickID != "" {
				header = "tab: " + want.TabID + " page: " + want.PageID + " pick: " + want.PickID + " url: " + want.URL
			} else {
				header = "tab: " + want.TabID + " page: " + want.PageID + " url: " + want.URL
			}
			assert.True(t, strings.HasPrefix(content, header+"\n"), "header mismatch:\n%s", content)
			if want.Name != "" {
				assert.Contains(t, content, fmt.Sprintf("\nelement: %s %q ref=%s\n", want.Role, want.Name, want.Ref))
			}
			if want.Locator != "" {
				assert.Contains(t, content, "\nlocator: "+want.Locator+"\n")
			}
			if want.Path != "" {
				assert.Contains(t, content, "\npath: "+want.Path+"\n")
			}
			if want.Source != "" {
				assert.Contains(t, content, "\nsource: "+want.Source+"\n")
			}
			if want.Box != "" {
				assert.Contains(t, content, "\nbox: "+want.Box+"\n")
			}
			if want.Styles != "" {
				assert.Contains(t, content, "\nstyles: "+want.Styles+"\n")
			}
			for _, errText := range want.Errors {
				assert.Contains(t, content, "\nerrors: "+errText+"\n")
			}
			if len(want.Errors) == 0 {
				assert.NotContains(t, content, "\nerrors: ")
			}
			if want.HTML != "" {
				assert.True(t, strings.HasSuffix(content, "\nhtml: "+want.HTML), "html suffix mismatch:\n%s", content)
			}
		})
	}
}
