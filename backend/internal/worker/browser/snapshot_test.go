package browser

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	cdpjson "github.com/chromedp/cdproto/cdp/jsonv2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite the snapshot golden files under testdata/")

// requireGolden compares got with testdata/snapshot_<name>.txt.
func requireGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "snapshot_"+name+".txt")
	if *updateGolden {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(path, []byte(got), 0o644))
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err, "run the test with -update-golden to create %s", path)
	assert.Equal(t, string(want), got)
}

// axNode builds an accessibility node for a fixture. Properties are given as
// name and JSON value pairs.
func axNode(id, parent, role, name string, backend int64, children []string, props ...string) *accessibility.Node {
	n := &accessibility.Node{
		NodeID:           accessibility.NodeID(id),
		ParentID:         accessibility.NodeID(parent),
		Role:             &accessibility.Value{Type: accessibility.ValueTypeRole, Value: jsonString(role)},
		BackendDOMNodeID: cdp.BackendNodeID(backend),
	}
	if name != "" {
		n.Name = &accessibility.Value{Type: accessibility.ValueTypeComputedString, Value: jsonString(name)}
	}
	for _, c := range children {
		n.ChildIDs = append(n.ChildIDs, accessibility.NodeID(c))
	}
	for i := 0; i+1 < len(props); i += 2 {
		n.Properties = append(n.Properties, &accessibility.Property{Name: accessibility.PropertyName(props[i]), Value: &accessibility.Value{Type: accessibility.ValueTypeString, Value: cdpjson.Value(props[i+1])}})
	}
	return n
}

func jsonString(s string) cdpjson.Value { return cdpjson.Value(strconv.Quote(s)) }

func withValue(n *accessibility.Node, value string) *accessibility.Node {
	n.Value = &accessibility.Value{Type: accessibility.ValueTypeString, Value: jsonString(value)}
	return n
}

func ignored(n *accessibility.Node) *accessibility.Node {
	n.Ignored = true
	return n
}

// fixtureReader serves fixed frames, as Chromium answered for a form page
// with a same-site and a cross-site iframe.
type fixtureReader struct {
	frames   map[cdp.FrameID]*axFrame
	main     cdp.FrameID
	describe func(sessionID string, backend cdp.BackendNodeID) (*cdp.Node, error)
}

func (r *fixtureReader) mainFrame(ctx context.Context) (*axFrame, error) { return r.frame(ctx, r.main) }

func (r *fixtureReader) frame(_ context.Context, id cdp.FrameID) (*axFrame, error) {
	f, ok := r.frames[id]
	if !ok {
		return nil, errors.New("no such frame")
	}
	return f, nil
}

func (r *fixtureReader) describeNode(sessionID string, backend cdp.BackendNodeID) (*cdp.Node, error) {
	return r.describe(sessionID, backend)
}

// formPage is the probe page of Item 13: a heading, a form with an email
// field, a password field, a disabled button, a checkbox, a select, a link,
// and a paragraph with bold text, then two iframes.
func formPage() *fixtureReader {
	main := &axFrame{base: NodeRef{PageID: "p1", SessionID: "page", FrameID: "F-main", LoaderID: "L-main"}, nodes: []*accessibility.Node{
		axNode("2", "", "RootWebArea", "Settings", 2, []string{"11"}, "url", `"http://127.0.0.1:5173/settings"`),
		ignored(axNode("11", "2", "none", "", 11, []string{"12"})),
		ignored(axNode("12", "11", "none", "", 12, []string{"13", "3", "34", "35"})),
		axNode("13", "12", "heading", "Profile", 13, []string{"14"}, "level", "1"),
		axNode("14", "13", "StaticText", "Profile", 14, []string{"-2"}),
		axNode("-2", "14", "InlineTextBox", "Profile", 0, nil),
		axNode("3", "12", "form", "", 3, []string{"15", "19", "7", "8", "6", "27", "29"}),
		axNode("15", "3", "LabelText", "", 15, []string{"16", "4"}),
		axNode("16", "15", "StaticText", "Email ", 16, nil),
		withValue(axNode("4", "15", "textbox", "Email", 4, []string{"17"}, "editable", `"plaintext"`), "ada@example.com"),
		axNode("17", "4", "generic", "", 17, []string{"18"}),
		axNode("18", "17", "StaticText", "ada@example.com", 18, nil),
		axNode("19", "3", "LabelText", "", 19, []string{"20", "5"}),
		axNode("20", "19", "StaticText", "Password ", 20, nil),
		withValue(axNode("5", "19", "textbox", "Password", 5, []string{"21"}), "•••••••"),
		axNode("21", "5", "generic", "", 21, []string{"22"}),
		axNode("22", "21", "StaticText", "•••••••", 22, nil),
		axNode("7", "3", "button", "Save", 7, []string{"23"}, "disabled", "true"),
		axNode("23", "7", "StaticText", "Save", 23, nil),
		axNode("8", "3", "checkbox", "Remember", 8, nil, "checked", `"true"`),
		withValue(axNode("6", "3", "combobox", "Color", 6, []string{"24"}, "expanded", "false"), "Blue"),
		axNode("24", "6", "MenuListPopup", "", 24, []string{"25", "26"}),
		axNode("25", "24", "option", "Red", 25, nil, "selected", "false"),
		axNode("26", "24", "option", "Blue", 26, nil, "selected", "true"),
		axNode("27", "3", "link", "Docs link", 27, []string{"28"}),
		axNode("28", "27", "StaticText", "Docs link", 28, nil),
		axNode("29", "3", "paragraph", "", 29, []string{"30", "32", "33"}),
		axNode("30", "29", "StaticText", "Some ", 30, nil),
		axNode("32", "29", "StaticText", "bold", 32, nil),
		axNode("33", "29", "StaticText", " text", 33, nil),
		axNode("34", "12", "Iframe", "same", 34, nil),
		axNode("35", "12", "Iframe", "cross", 35, nil),
	}}
	inner := func(base NodeRef, url string) *axFrame {
		return &axFrame{base: base, nodes: []*accessibility.Node{
			axNode("9", "", "RootWebArea", "Inner", 9, []string{"36"}, "url", strconv.Quote(url)),
			ignored(axNode("36", "9", "none", "", 36, []string{"37"})),
			axNode("37", "36", "generic", "", 37, []string{"38"}),
			axNode("38", "37", "button", "Inner button", 38, []string{"39"}),
			axNode("39", "38", "StaticText", "Inner button", 39, nil),
		}}
	}
	return &fixtureReader{
		main: "F-main",
		frames: map[cdp.FrameID]*axFrame{
			"F-main":  main,
			"F-same":  inner(NodeRef{PageID: "p1", SessionID: "page", FrameID: "F-same", LoaderID: "L-same"}, "http://127.0.0.1:5173/inner"),
			"F-cross": inner(NodeRef{PageID: "p1", SessionID: "oopif", FrameID: "F-cross", LoaderID: "L-cross"}, "http://localhost:5173/inner"),
		},
		describe: func(sessionID string, backend cdp.BackendNodeID) (*cdp.Node, error) {
			switch {
			case sessionID == "page" && backend == 34:
				return &cdp.Node{FrameID: "F-same"}, nil
			case sessionID == "page" && backend == 35:
				return &cdp.Node{FrameID: "F-cross"}, nil
			case backend == 5:
				return &cdp.Node{NodeName: "INPUT", Attributes: []string{"id", "pw", "type", "password"}}, nil
			case backend == 4:
				return &cdp.Node{NodeName: "INPUT", Attributes: []string{"type", "email"}}, nil
			case backend == 6:
				return &cdp.Node{NodeName: "SELECT"}, nil
			}
			return nil, errors.New("no such node")
		},
	}
}

// fixtureAX adapts a fixtureReader to the axReader interface.
type fixtureAX struct{ *fixtureReader }

func (f fixtureAX) describe(_ context.Context, sessionID string, backend cdp.BackendNodeID) (*cdp.Node, error) {
	return f.describeNode(sessionID, backend)
}

func buildFixture(t *testing.T, reader *fixtureReader, refs *RefTable) *snapNode {
	t.Helper()
	root, err := (&outlineBuilder{ctx: t.Context(), reader: fixtureAX{reader}}).build()
	require.NoError(t, err)
	_, _, _ = renderOutline(root, outlineOptions{maxChars: maxSnapshotChars, refs: refs})
	return root
}

func TestSnapshotOutlineOfAFormPage(t *testing.T) {
	t.Parallel()
	root := buildFixture(t, formPage(), NewRefTable())
	text, truncated, hint := renderOutline(root, outlineOptions{maxChars: defaultSnapshotChars})
	assert.False(t, truncated)
	assert.Empty(t, hint)
	requireGolden(t, "form_full", text)
	assert.NotContains(t, text, "•", "a password field shows no value, not even Chromium's mask")
}

func TestSnapshotInteractiveOnly(t *testing.T) {
	t.Parallel()
	root := buildFixture(t, formPage(), NewRefTable())
	text, _, _ := renderOutline(root, outlineOptions{interactiveOnly: true, maxChars: defaultSnapshotChars})
	requireGolden(t, "form_interactive", text)
	assert.NotContains(t, text, `- text "`, "an interactive outline keeps no text")
	assert.NotContains(t, text, "heading", "a heading with no interactive descendant goes")
}

func TestSnapshotDepth(t *testing.T) {
	t.Parallel()
	root := buildFixture(t, formPage(), NewRefTable())
	text, truncated, _ := renderOutline(root, outlineOptions{depth: 1, maxChars: defaultSnapshotChars})
	assert.False(t, truncated, "a depth limit is not a truncation")
	requireGolden(t, "form_depth1", text)
}

func TestSnapshotTruncatesWithAHint(t *testing.T) {
	t.Parallel()
	root := buildFixture(t, formPage(), NewRefTable())
	text, truncated, hint := renderOutline(root, outlineOptions{maxChars: 200})
	assert.True(t, truncated)
	requireGolden(t, "form_truncated", text)
	assert.True(t, strings.HasSuffix(text, "- … "+hint+"\n"), "the outline ends with the hint line")
	assert.Contains(t, hint, "--ref")
	body := strings.TrimSuffix(text, "- … "+hint+"\n")
	assert.LessOrEqual(t, len(body), 200, "the budget holds for the outline's own lines")
}

func TestSnapshotSubtreeOfARef(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	root := buildFixture(t, formPage(), refs)
	node, err := refs.Resolve("e11")
	require.NoError(t, err)
	iframe := findNode(root, node.key())
	require.NotNil(t, iframe, "e11 is the cross-site iframe")
	text, _, _ := renderOutline(iframe, outlineOptions{maxChars: defaultSnapshotChars})
	requireGolden(t, "form_ref", text)
}

func TestSnapshotRefsAreStableAcrossSnapshots(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	first, _, _ := renderOutline(buildFixture(t, formPage(), refs), outlineOptions{maxChars: defaultSnapshotChars})
	second, _, _ := renderOutline(buildFixture(t, formPage(), refs), outlineOptions{maxChars: defaultSnapshotChars})
	assert.Equal(t, first, second, "a node keeps its ref while its document lives")

	refs.FrameNavigated("F-cross", "L-cross-2")
	reader := formPage()
	reader.frames["F-cross"].base.LoaderID = "L-cross-2"
	third, _, _ := renderOutline(buildFixture(t, reader, refs), outlineOptions{maxChars: defaultSnapshotChars})
	assert.NotEqual(t, second, third)
	assert.Contains(t, third, `button "Inner button" [ref=e13]`, "the navigated frame's node gets the next number")
	_, err := refs.Resolve("e12")
	require.ErrorIs(t, err, ErrStaleRef, "the old document's ref is stale")
	node, err := refs.Resolve("e13")
	require.NoError(t, err)
	assert.Equal(t, "oopif", node.SessionID, "a ref of an out-of-process iframe resolves on its session")
}

func TestSnapshotRefsKeepTheRoleAndTheNameThatTheOutlineShows(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	buildFixture(t, formPage(), refs)
	for ref, want := range map[string][2]string{
		"e1":  {"textbox", "Email"},
		"e3":  {"button", "Save"},
		"e5":  {"combobox", "Color"},
		"e11": {"iframe", "cross"},
		"e12": {"button", "Inner button"},
	} {
		node, err := refs.Resolve(ref)
		require.NoError(t, err, ref)
		assert.Equal(t, want, [2]string{node.Role, node.Name}, ref)
	}
}

func TestSnapshotTreatsAFieldThatCannotBeDescribedAsAPassword(t *testing.T) {
	t.Parallel()
	reader := formPage()
	reader.describe = func(sessionID string, backend cdp.BackendNodeID) (*cdp.Node, error) {
		return nil, errors.New("the node is gone")
	}
	text, _, _ := renderOutline(buildFixture(t, reader, NewRefTable()), outlineOptions{maxChars: defaultSnapshotChars})
	assert.Contains(t, text, `textbox "Email" [ref=e1] [password]`)
	assert.NotContains(t, text, "ada@example.com")
	assert.Contains(t, text, `combobox "Color" [ref=e5] [password]`)
	assert.NotContains(t, text, "Blue", "an unreadable control's descendants can carry its value")
	assert.NotContains(t, text, "Inner", "an iframe that cannot be described shows no frame")
}

func TestSnapshotRedactsAPasswordSearchbox(t *testing.T) {
	t.Parallel()
	reader := formPage()
	for _, node := range reader.frames[reader.main].nodes {
		if node.BackendDOMNodeID == 5 {
			node.Role = &accessibility.Value{Value: json.RawMessage(`"searchbox"`)}
			withValue(node, "sample-password")
		}
	}
	describe := reader.describe
	reader.describe = func(sessionID string, backend cdp.BackendNodeID) (*cdp.Node, error) {
		if backend == 5 {
			return &cdp.Node{NodeName: "INPUT", Attributes: []string{"type", "search", "autocomplete", "new-password"}}, nil
		}
		return describe(sessionID, backend)
	}
	root := buildFixture(t, reader, NewRefTable())
	text, _, _ := renderOutline(root, outlineOptions{maxChars: defaultSnapshotChars})
	assert.Contains(t, text, `searchbox "Password" [ref=e2] [password]`)
	assert.NotContains(t, text, "sample-password")
}

func TestFindElements(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	root := buildFixture(t, formPage(), refs)

	found, truncated := findElements(root, refs, "inner BUTTON", "", 20)
	assert.False(t, truncated)
	require.Len(t, found, 2, "a match in each iframe")
	assert.Equal(t, "button", found[0].GetRole())
	assert.Equal(t, `- page "Inner" url=http://127.0.0.1:5173/inner`, found[0].GetContext())
	assert.NotEqual(t, found[0].GetRef(), found[1].GetRef())

	text, _ := findElements(root, refs, "bold", "", 20)
	require.Len(t, text, 1)
	assert.Equal(t, "paragraph", text[0].GetRole(), "a text match stands for the element that holds it")
	assert.Equal(t, "Some bold text", text[0].GetName())
	node, err := refs.Resolve(text[0].GetRef())
	require.NoError(t, err)
	assert.Equal(t, cdp.BackendNodeID(29), node.BackendNodeID)

	byValue, _ := findElements(root, refs, "ada@", "", 20)
	require.Len(t, byValue, 1, "a field's value matches")
	assert.Equal(t, "Email", byValue[0].GetName())

	links, _ := findElements(root, refs, "o", "link", 20)
	require.Len(t, links, 1)
	assert.Equal(t, "Docs link", links[0].GetName())

	limited, truncated := findElements(root, refs, "e", "", 2)
	assert.Len(t, limited, 2)
	assert.True(t, truncated)

	none, _ := findElements(root, refs, "no such text", "", 20)
	assert.Empty(t, none)
}

func TestSessionSnapshotAndFindValidateTheirArguments(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-snap", "")
	f.open(s)
	var argErr *ArgumentError
	_, _, err := s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{MaxChars: maxSnapshotChars + 1})
	require.ErrorAs(t, err, &argErr)
	_, _, err = s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{Depth: -1})
	require.ErrorAs(t, err, &argErr)
	_, _, err = s.Find(t.Context(), "", &leapmuxv1.BrowserFindQuery{Text: "  "})
	require.ErrorAs(t, err, &argErr)
	_, _, err = s.Find(t.Context(), "", &leapmuxv1.BrowserFindQuery{Text: "x", Limit: maxFindLimit + 1})
	require.ErrorAs(t, err, &argErr)
	var notFound *NotFoundError
	_, _, err = s.Snapshot(t.Context(), "p9", &leapmuxv1.BrowserSnapshotQuery{})
	require.ErrorAs(t, err, &notFound)
}

// hookNavigatingFrame makes the fake answer for a page whose main frame
// commits a new document at each frame-tree read listed in changes.
func hookNavigatingFrame(f *sessionFixture, changesAt func(read int) bool) (axReads func() int) {
	var mu sync.Mutex
	reads, loader := 0, 1
	f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		reads++
		if changesAt(reads) {
			loader++
		}
		return map[string]any{"frameTree": map[string]any{"frame": map[string]any{
			"id": "F1", "loaderId": "L" + strconv.Itoa(loader), "url": "http://example.test/", "securityOrigin": "http://example.test", "mimeType": "text/html",
		}}}, nil
	})
	var trees atomic.Int32
	f.server.hook("Accessibility.getFullAXTree", func(json.RawMessage) (any, error) {
		trees.Add(1)
		return map[string]any{"nodes": []any{
			map[string]any{"nodeId": "1", "ignored": false, "role": map[string]any{"type": "role", "value": "RootWebArea"}, "name": map[string]any{"type": "computedString", "value": "Moving"}, "childIds": []any{"2"}, "backendDOMNodeId": 1},
			map[string]any{"nodeId": "2", "parentId": "1", "ignored": false, "role": map[string]any{"type": "role", "value": "button"}, "name": map[string]any{"type": "computedString", "value": "Go"}, "backendDOMNodeId": 5},
		}}, nil
	})
	return func() int { return int(trees.Load()) }
}

func TestSnapshotRebuildsWhenAFrameNavigatesDuringTheRead(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-moving", "")
	f.open(s)
	// The second read, the check after the first build, sees a new document.
	axReads := hookNavigatingFrame(f, func(read int) bool { return read == 2 })
	res, _, err := s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{})
	require.NoError(t, err)
	assert.Equal(t, 2, axReads(), "the outline built again after the frame changed its document")
	assert.Equal(t, "- page \"Moving\"\n  - button \"Go\" [ref=e1]\n", res.GetText())
	node, err := s.refs.Resolve("e1")
	require.NoError(t, err, "the second build's ref is live")
	assert.Equal(t, cdp.LoaderID("L2"), node.LoaderID)
	_, err = s.refs.Resolve("e2")
	require.ErrorIs(t, err, ErrUnknownRef, "the abandoned build issued no ref")
}

func TestSnapshotStopsRebuildingAPageThatKeepsNavigating(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-restless", "")
	f.open(s)
	axReads := hookNavigatingFrame(f, func(int) bool { return true })
	res, _, err := s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{})
	require.ErrorContains(t, err, "the page kept changing")
	assert.Equal(t, maxOutlineAttempts, axReads())
	assert.Nil(t, res)
	assert.Zero(t, s.refs.Len(), "an unstable read issues no refs")
}

func TestSnapshotOfAnEmptyPageIsOneLine(t *testing.T) {
	t.Parallel()
	reader := &fixtureReader{
		main: "F-blank",
		frames: map[cdp.FrameID]*axFrame{"F-blank": {
			base:  NodeRef{PageID: "p1", SessionID: "page", FrameID: "F-blank", LoaderID: "L-blank"},
			nodes: []*accessibility.Node{axNode("1", "", "RootWebArea", "", 1, nil, "url", `"about:blank"`)},
		}},
		describe: func(string, cdp.BackendNodeID) (*cdp.Node, error) { return nil, errors.New("none") },
	}
	text, truncated, _ := renderOutline(buildFixture(t, reader, NewRefTable()), outlineOptions{maxChars: defaultSnapshotChars})
	assert.False(t, truncated)
	requireGolden(t, "empty", text)
	assert.Equal(t, 1, strings.Count(text, "\n"))
}

func TestFindByRoleWithALimit(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	root := buildFixture(t, formPage(), refs)
	all, truncated := findElements(root, refs, "E", "button", 20)
	assert.False(t, truncated)
	require.Len(t, all, 3, "Save and the two inner buttons")
	for _, element := range all {
		assert.Equal(t, "button", element.GetRole())
	}
	one, truncated := findElements(root, refs, "E", "BUTTON", 1)
	require.Len(t, one, 1)
	assert.True(t, truncated, "three matches with a limit of one")
	assert.Equal(t, "Save", one[0].GetName())
}

// outlineOf renders the whole outline of a fixture.
func outlineOf(t *testing.T, reader *fixtureReader) string {
	t.Helper()
	text, _, _ := renderOutline(buildFixture(t, reader, NewRefTable()), outlineOptions{maxChars: defaultSnapshotChars})
	return text
}

// oneFrame is a fixture of a page with one frame of nodes, where no node
// can be described.
func oneFrame(nodes ...*accessibility.Node) *fixtureReader {
	return &fixtureReader{
		main:     "F",
		frames:   map[cdp.FrameID]*axFrame{"F": {base: NodeRef{PageID: "p1", SessionID: "page", FrameID: "F", LoaderID: "L"}, nodes: nodes}},
		describe: func(string, cdp.BackendNodeID) (*cdp.Node, error) { return nil, errors.New("no such node") },
	}
}

func TestSnapshotLineCutsALongNameAndEscapesIt(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", maxNameRunes+50)
	assert.Equal(t, `- button "`+strings.Repeat("é", maxNameRunes)+`…" [ref=e4] [disabled] [level=2]`,
		(&snapNode{role: "button", name: "  " + long + "\n", ref: "e4", states: []string{"disabled", "level=2"}}).line(),
		"a name is cut at 200 characters, not bytes")
	assert.Equal(t, `- link "say \"hi\" \\ now" url=https://example.com/a`,
		(&snapNode{role: "link", name: "say \"hi\"\t\\  now", url: "https://example.com/a"}).line(),
		"quotes and backslashes are escaped, and white space collapses")
	assert.Equal(t, `- text ""`, (&snapNode{role: "text", text: true}).line(), "a text line always quotes its text")
	assert.Equal(t, `- generic`, (&snapNode{role: "generic"}).line(), "a node with no name shows its role alone")
	value := "line one\n\n  line two " + strings.Repeat("x", maxNameRunes)
	assert.Equal(t, `- textbox "Bio": `+cutRunes("line one line two "+strings.Repeat("x", maxNameRunes), maxNameRunes),
		(&snapNode{role: "textbox", name: "Bio", value: value}).line())
	assert.Equal(t, "abc", cutRunes("abc", 3), "a text of exactly the limit stays whole")
	assert.Equal(t, "ab…", cutRunes("abc", 2))
	assert.Empty(t, cutRunes("", 2))
}

func TestJSONTextReadsEachKindOfValue(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		`"Save"`:  "Save",
		`""`:      "",
		`3`:       "3",
		`-0.25`:   "-0.25",
		`1e21`:    "1000000000000000000000",
		`true`:    "true",
		`false`:   "false",
		`null`:    "",
		`{"a":1}`: `{"a":1}`,
		`[1,2]`:   `[1,2]`,
		`bare`:    "bare",
	} {
		assert.Equal(t, want, jsonText([]byte(raw)), raw)
	}
	assert.Empty(t, axText(nil))
	assert.Empty(t, axText(&accessibility.Value{Type: accessibility.ValueTypeString}), "a value with no JSON is empty")
}

func TestOutlineOfAFrameWithNoRootFails(t *testing.T) {
	t.Parallel()
	for name, reader := range map[string]*fixtureReader{
		"no node":                  oneFrame(),
		"every node has a parent":  oneFrame(axNode("1", "9", "button", "Orphan", 1, nil)),
		"the main frame is absent": {main: "gone", frames: map[cdp.FrameID]*axFrame{}},
	} {
		_, err := (&outlineBuilder{ctx: t.Context(), reader: fixtureAX{reader}}).build()
		require.Error(t, err, name)
	}
	_, err := (&outlineBuilder{ctx: t.Context(), reader: fixtureAX{oneFrame()}}).build()
	require.EqualError(t, err, "the page has no accessibility tree")
}

// A root that is no document still forms one outline: a hoisted root's
// children go under a page line, and a root that renders a line is the
// outline's root.
func TestOutlineOfARootThatIsNotADocument(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "- page\n  - button \"One\" [ref=e1]\n  - button \"Two\" [ref=e2]\n", outlineOf(t, oneFrame(
		axNode("1", "", "generic", "", 1, []string{"2", "3"}),
		axNode("2", "1", "button", "One", 2, nil),
		axNode("3", "1", "button", "Two", 3, nil),
	)))
	assert.Equal(t, "- main \"Content\" [ref=e1]\n  - button \"One\" [ref=e2]\n", outlineOf(t, oneFrame(
		axNode("1", "", "main", "Content", 1, []string{"2"}),
		axNode("2", "1", "button", "One", 2, nil),
	)))
	assert.Equal(t, "- page\n", outlineOf(t, oneFrame(axNode("1", "", "InlineTextBox", "skipped", 1, nil))), "a root that renders nothing is an empty page")
}

func TestOutlineShowsTheStatesOfAnElement(t *testing.T) {
	t.Parallel()
	reader := oneFrame(
		axNode("1", "", "RootWebArea", "States", 1, []string{"2", "3", "4", "5", "6", "7", "8", "9"}),
		axNode("2", "1", "checkbox", "Partial", 2, nil, "checked", `"mixed"`),
		axNode("3", "1", "treeitem", "Folder", 3, nil, "expanded", "true"),
		axNode("4", "1", "treeitem", "Closed", 4, nil, "expanded", "false"),
		axNode("5", "1", "heading", "Title", 5, nil, "level", "2"),
		withValue(axNode("6", "1", "textbox", "Secret", 6, nil), "hunter2"),
		withValue(axNode("7", "1", "searchbox", "Search", 7, nil), "cats"),
		axNode("8", "1", "button", "Detached", 0, nil),
		axNode("9", "1", "checkbox", "Off", 9, nil, "checked", `"false"`, "disabled", "true"),
	)
	reader.describe = func(_ string, backend cdp.BackendNodeID) (*cdp.Node, error) {
		if backend == 6 {
			// A text field that the page marks as a password.
			return &cdp.Node{NodeName: "INPUT", Attributes: []string{"type", "text", "autocomplete", "username current-password"}}, nil
		}
		if backend == 7 {
			return &cdp.Node{NodeName: "INPUT", Attributes: []string{"type", "search"}}, nil
		}
		return nil, errors.New("no such node")
	}
	assert.Equal(t, `- page "States"
  - checkbox "Partial" [ref=e1] [checked=mixed]
  - treeitem "Folder" [ref=e2] [expanded]
  - treeitem "Closed" [ref=e3]
  - heading "Title" [level=2]
  - textbox "Secret" [ref=e4] [password]
  - searchbox "Search" [ref=e5]: cats
  - button "Detached"
  - checkbox "Off" [ref=e6] [disabled]
`, outlineOf(t, reader), "a node with no DOM node gets no ref, and a field that autocomplete marks shows no value")
}

// Each iframe nests its frame's outline, down to the maximum nesting of
// frames.
func TestOutlineStopsAtTheMaximumFrameNesting(t *testing.T) {
	t.Parallel()
	frames := map[cdp.FrameID]*axFrame{}
	frameID := func(level int) cdp.FrameID { return cdp.FrameID("F" + strconv.Itoa(level)) }
	for level := range maxFrameNesting + 2 {
		frames[frameID(level)] = &axFrame{base: NodeRef{PageID: "p1", SessionID: "page", FrameID: frameID(level), LoaderID: "L"}, nodes: []*accessibility.Node{
			axNode("1", "", "RootWebArea", "Level "+strconv.Itoa(level), 1, []string{"2"}),
			axNode("2", "1", "Iframe", "next", int64(100+level), nil),
		}}
	}
	reader := &fixtureReader{main: frameID(0), frames: frames, describe: func(_ string, backend cdp.BackendNodeID) (*cdp.Node, error) {
		return &cdp.Node{FrameID: frameID(int(backend) - 100 + 1)}, nil
	}}
	text := outlineOf(t, reader)
	assert.Equal(t, maxFrameNesting, strings.Count(text, `- page "Level `))
	assert.Contains(t, text, `page "Level `+strconv.Itoa(maxFrameNesting-1)+`"`)
	assert.NotContains(t, text, `page "Level `+strconv.Itoa(maxFrameNesting)+`"`)
	assert.Equal(t, maxFrameNesting, strings.Count(text, `iframe "next"`), "the deepest iframe shows no frame")
}

// An iframe whose frame cannot be read is a leaf of the outline.
func TestOutlineShowsAnIframeWhoseFrameItCannotReadAsALeaf(t *testing.T) {
	t.Parallel()
	reader := oneFrame(
		axNode("1", "", "RootWebArea", "Host", 1, []string{"2", "3", "4"}),
		axNode("2", "1", "Iframe", "no frame id", 2, nil),
		axNode("3", "1", "Iframe", "gone", 3, nil),
		axNode("4", "1", "Iframe", "no DOM node", 0, nil),
	)
	reader.describe = func(_ string, backend cdp.BackendNodeID) (*cdp.Node, error) {
		if backend == 3 {
			return &cdp.Node{FrameID: "F-gone"}, nil
		}
		return &cdp.Node{NodeName: "IFRAME"}, nil
	}
	assert.Equal(t, `- page "Host"
  - iframe "no frame id" [ref=e1]
  - iframe "gone" [ref=e2]
  - iframe "no DOM node"
`, outlineOf(t, reader))
}

// snapLeaf is an outline node with no children.
func snapLeaf(ref, role, name string) *snapNode {
	return &snapNode{role: role, name: name, ref: ref}
}

// hintOf renders a page whose budget holds only its own line, so each child
// is an omitted subtree, and returns the hint.
func hintOf(t *testing.T, children ...*snapNode) string {
	t.Helper()
	_, truncated, hint := renderOutline(&snapNode{role: "page", children: children}, outlineOptions{maxChars: len("- page\n")})
	require.True(t, truncated)
	return hint
}

func TestRenderOutlineHintListsAtMostThreeSubtrees(t *testing.T) {
	t.Parallel()
	const advice = ". Narrow the snapshot with --ref <ref>, --depth, or --interactive, or raise --max-chars."
	assert.Equal(t, "2 more lines omitted, in 2 subtrees"+advice,
		hintOf(t, &snapNode{role: "text", name: "a", text: true}, &snapNode{role: "heading", name: "b"}), "the hint lists no subtree that has no ref")
	assert.Equal(t, `1 more lines omitted, in 1 subtrees such as e1 (button "Save")`+advice, hintOf(t, snapLeaf("e1", "button", "Save")))
	assert.Equal(t, `2 more lines omitted, in 2 subtrees such as e1 (button "Save") and e2 (iframe)`+advice,
		hintOf(t, snapLeaf("e1", "button", "Save"), snapLeaf("e2", "iframe", "")), "two names take no comma, and an unnamed node shows its role")
	assert.Equal(t, `4 more lines omitted, in 4 subtrees such as e1 (link "A"), e2 (link "B"), and e3 (link "C")`+advice,
		hintOf(t, snapLeaf("e1", "link", "A"), snapLeaf("e2", "link", "B"), snapLeaf("e3", "link", "C"), snapLeaf("e4", "link", "D")))
}

// The count of the omitted lines stops at the depth limit, as the outline
// would.
func TestRenderOutlineCountsTheOmittedLinesWithinTheDepth(t *testing.T) {
	t.Parallel()
	list := &snapNode{role: "list", name: "Items", ref: "e1"}
	for i := range 3 {
		list.children = append(list.children, &snapNode{role: "listitem", name: strconv.Itoa(i), children: []*snapNode{snapLeaf("", "button", "Open")}})
	}
	root := &snapNode{role: "page", children: []*snapNode{list}}
	_, _, deep := renderOutline(root, outlineOptions{maxChars: len("- page\n")})
	assert.True(t, strings.HasPrefix(deep, "7 more lines omitted, in 1 subtrees"), deep)
	_, _, shallow := renderOutline(root, outlineOptions{maxChars: len("- page\n"), depth: 2})
	assert.True(t, strings.HasPrefix(shallow, "4 more lines omitted, in 1 subtrees"), shallow)
}

func TestRenderOutlineWithABudgetBelowTheFirstLine(t *testing.T) {
	t.Parallel()
	text, truncated, hint := renderOutline(buildFixture(t, formPage(), NewRefTable()), outlineOptions{maxChars: 1})
	assert.True(t, truncated)
	assert.Equal(t, "- … "+hint+"\n", text, "the outline holds only the hint")
	assert.True(t, strings.HasPrefix(hint, "17 more lines omitted, in 1 subtrees"), hint)
}

// An interactive outline keeps each interactive node, and a container only
// when it has a name; an unnamed container's nodes take its place.
func TestPruneToInteractiveHoistsAnUnnamedContainer(t *testing.T) {
	t.Parallel()
	button := &snapNode{role: "button", name: "A", interactive: true}
	link := &snapNode{role: "link", name: "Home", interactive: true}
	checkbox := &snapNode{role: "checkbox", name: "C", interactive: true}
	root := &snapNode{role: "page", children: []*snapNode{
		{role: "list", children: []*snapNode{button}},
		{role: "navigation", name: "Main", children: []*snapNode{link, {role: "text", name: "x", text: true}}},
		{role: "heading", name: "Title", children: []*snapNode{{role: "text", name: "Title", text: true}}},
		{role: "group", children: []*snapNode{{role: "generic", children: []*snapNode{checkbox}}}},
	}}
	text, truncated, _ := renderOutline(root, outlineOptions{interactiveOnly: true, maxChars: defaultSnapshotChars})
	assert.False(t, truncated)
	assert.Equal(t, `- page
  - button "A"
  - navigation "Main"
    - link "Home"
  - checkbox "C"
`, text)
	assert.Len(t, root.children, 4, "the prune copies; the outline keeps its nodes")
}

// A match stands for its element once, the root is no match, and a node with
// no DOM node cannot take an action, so it is no match either.
func TestFindElementsSkipsTheRootAndANodeWithoutADOMNode(t *testing.T) {
	t.Parallel()
	refs := NewRefTable()
	root := buildFixture(t, oneFrame(
		axNode("1", "", "RootWebArea", "Docs home", 1, []string{"2", "4"}),
		axNode("2", "1", "link", "Docs", 2, []string{"3"}),
		axNode("3", "2", "StaticText", "Docs guide", 3, nil),
		axNode("4", "1", "button", "Docs button", 0, nil),
	), refs)
	found, truncated := findElements(root, refs, "DOCS", "", 20)
	assert.False(t, truncated)
	require.Len(t, found, 1, "the link and its text are one element")
	assert.Equal(t, "e1", found[0].GetRef())
	assert.Equal(t, "link", found[0].GetRole())
	assert.Equal(t, "Docs", found[0].GetName())
	assert.Equal(t, `- page "Docs home"`, found[0].GetContext())
}

// liveAXNode is one node of Chromium's answer to Accessibility.getFullAXTree.
func liveAXNode(id, parent, role, name string, backend int, children ...string) map[string]any {
	n := map[string]any{"nodeId": id, "ignored": false, "role": map[string]any{"type": "role", "value": role}, "backendDOMNodeId": backend}
	if parent != "" {
		n["parentId"] = parent
	}
	if name != "" {
		n["name"] = map[string]any{"type": "computedString", "value": name}
	}
	if len(children) > 0 {
		n["childIds"] = children
	}
	return n
}

func TestSessionSnapshotNarrowsToARefOfItsPage(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-snap-ref", "")
	f.open(s)
	var mu sync.Mutex
	withDialog := true
	f.server.hook("Accessibility.getFullAXTree", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if !withDialog {
			return map[string]any{"nodes": []any{liveAXNode("1", "", "RootWebArea", "Shop", 1, "4"), liveAXNode("4", "1", "button", "Buy", 4)}}, nil
		}
		return map[string]any{"nodes": []any{
			liveAXNode("1", "", "RootWebArea", "Shop", 1, "2", "4"),
			liveAXNode("2", "1", "dialog", "Confirm", 2, "3"),
			liveAXNode("3", "2", "button", "OK", 3),
			liveAXNode("4", "1", "button", "Buy", 4),
		}}, nil
	})
	snapshot := func(pageID string, q *leapmuxv1.BrowserSnapshotQuery) (string, error) {
		res, _, err := s.Snapshot(t.Context(), pageID, q)
		return res.GetText(), err
	}
	full, err := snapshot("", &leapmuxv1.BrowserSnapshotQuery{})
	require.NoError(t, err)
	assert.Equal(t, "- page \"Shop\"\n  - dialog \"Confirm\" [ref=e1]\n    - button \"OK\" [ref=e2]\n  - button \"Buy\" [ref=e3]\n", full)
	sub, err := snapshot("", &leapmuxv1.BrowserSnapshotQuery{Ref: "@e1"})
	require.NoError(t, err)
	assert.Equal(t, "- dialog \"Confirm\" [ref=e1]\n  - button \"OK\" [ref=e2]\n", sub, "a ref narrows the outline to its subtree")

	_, err = s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW}}}, ActionOptions{})
	require.NoError(t, err)
	p2 := pageOf(t, s, "p2")
	f.server.emit(p2.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "frame-p2", "loaderId": "loader-p2", "url": "about:blank", "securityOrigin": "", "mimeType": "text/html",
	}})
	eventually(t, "the second page's frame", func() bool { return p2.mainFrame() == "frame-p2" })
	var notFound *NotFoundError
	_, err = snapshot("p2", &leapmuxv1.BrowserSnapshotQuery{Ref: "e1"})
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, "e1 is on page p1, not on page p2", notFound.Message)

	mu.Lock()
	withDialog = false
	mu.Unlock()
	_, err = snapshot("p1", &leapmuxv1.BrowserSnapshotQuery{Ref: "@e2"})
	require.ErrorAs(t, err, &notFound, "the dialog closed, and its document stays")
	assert.Equal(t, "e2 is no longer in the page's accessibility tree; run `leapmux browser snapshot` again", notFound.Message)
	_, err = snapshot("p1", &leapmuxv1.BrowserSnapshotQuery{Ref: "e99"})
	require.ErrorIs(t, err, ErrUnknownRef)
	_, _, err = s.Find(t.Context(), "p9", &leapmuxv1.BrowserFindQuery{Text: "Buy"})
	require.ErrorAs(t, err, &notFound)
}

// A frame that detaches between the read of the frame tree and the check
// after the build makes the outline build again without it, and its refs
// stale.
func TestSnapshotRebuildsWhenAFrameDetachesDuringTheRead(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-detaching", "")
	f.open(s)
	var mu sync.Mutex
	reads := 0
	var axFrames []string
	frame := func(id, parent, loader string) map[string]any {
		out := map[string]any{"id": id, "loaderId": loader, "url": "https://shop.test/" + id, "securityOrigin": "https://shop.test", "mimeType": "text/html"}
		if parent != "" {
			out["parentId"] = parent
		}
		return out
	}
	f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) {
		mu.Lock()
		reads++
		first := reads == 1
		mu.Unlock()
		tree := map[string]any{"frame": frame("frame-1", "", "loader-1")}
		if first {
			tree["childFrames"] = []any{map[string]any{"frame": frame("ad-frame", "frame-1", "loader-ad")}}
		}
		return map[string]any{"frameTree": tree}, nil
	})
	f.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) {
		return map[string]any{"node": map[string]any{"nodeId": 0, "backendNodeId": 20, "nodeType": 1, "nodeName": "IFRAME", "localName": "iframe", "nodeValue": "", "frameId": "ad-frame"}}, nil
	})
	f.server.hook("Accessibility.getFullAXTree", func(params json.RawMessage) (any, error) {
		var p struct {
			FrameID string `json:"frameId"`
		}
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		axFrames = append(axFrames, p.FrameID)
		mu.Unlock()
		if p.FrameID == "ad-frame" {
			return map[string]any{"nodes": []any{liveAXNode("1", "", "RootWebArea", "Ad", 30, "2"), liveAXNode("2", "1", "button", "Buy", 31)}}, nil
		}
		return map[string]any{"nodes": []any{liveAXNode("1", "", "RootWebArea", "Shop", 1, "2"), liveAXNode("2", "1", "Iframe", "ad", 20)}}, nil
	})

	res, _, err := s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{})
	require.NoError(t, err)
	assert.Equal(t, "- page \"Shop\"\n  - iframe \"ad\" [ref=e1]\n", res.GetText(), "the second build has no frame for the iframe")
	mu.Lock()
	assert.Equal(t, []string{"frame-1", "ad-frame", "frame-1"}, axFrames, "the first build read the frame; the second did not find it")
	mu.Unlock()
	_, err = s.refs.Resolve("e2")
	require.ErrorIs(t, err, ErrUnknownRef, "the abandoned read did not issue a ref for the detached frame")
}

func TestSnapshotOfAPageWhoseTreeCannotBeReadFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-no-tree", "")
	f.open(s)
	var mu sync.Mutex
	var answer any
	var answerErr error
	f.server.hook("Accessibility.getFullAXTree", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return answer, answerErr
	})
	set := func(a any, err error) {
		mu.Lock()
		answer, answerErr = a, err
		mu.Unlock()
	}

	set(nil, errors.New("Accessibility domain is disabled"))
	_, _, err := s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{})
	require.ErrorContains(t, err, "read the accessibility tree")
	require.ErrorContains(t, err, "Accessibility domain is disabled")
	_, _, err = s.Find(t.Context(), "", &leapmuxv1.BrowserFindQuery{Text: "Buy"})
	require.ErrorContains(t, err, "read the accessibility tree")

	set(map[string]any{"nodes": []any{}}, nil)
	_, _, err = s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{})
	require.EqualError(t, err, "the page has no accessibility tree")
}

func TestSnapshotNarrowsToAHeadingFoundByFind(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-found-heading", "")
	f.open(s)
	f.server.hook("Accessibility.getFullAXTree", func(json.RawMessage) (any, error) {
		return map[string]any{"nodes": []any{
			liveAXNode("1", "", "RootWebArea", "Shop", 1, "2", "3"),
			liveAXNode("2", "1", "heading", "Your orders", 2),
			liveAXNode("3", "1", "button", "Buy", 3),
		}}, nil
	})
	result, _, err := s.Find(t.Context(), "", &leapmuxv1.BrowserFindQuery{Text: "Your orders"})
	require.NoError(t, err)
	require.Len(t, result.GetElements(), 1)
	ref := result.GetElements()[0].GetRef()
	snapshot, _, err := s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{Ref: ref})
	require.NoError(t, err)
	assert.Contains(t, snapshot.GetText(), "Your orders")
	assert.NotContains(t, snapshot.GetText(), "Buy")
}

func TestSnapshotKeepsRefsItReturnsOnALargePage(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-large-snapshot", "")
	f.open(s)
	nodes := make([]any, 1, maxLiveRefs+2)
	children := make([]string, 0, maxLiveRefs+1)
	for i := 2; i <= maxLiveRefs+2; i++ {
		id := strconv.Itoa(i)
		children = append(children, id)
		nodes = append(nodes, liveAXNode(id, "1", "button", "Buy", i))
	}
	nodes[0] = liveAXNode("1", "", "RootWebArea", "Shop", 1, children...)
	f.server.hook("Accessibility.getFullAXTree", func(json.RawMessage) (any, error) {
		return map[string]any{"nodes": nodes}, nil
	})
	snapshot, _, err := s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{MaxChars: 100})
	require.NoError(t, err)
	assert.True(t, snapshot.GetTruncated())
	_, after, ok := strings.Cut(snapshot.GetText(), "[ref=")
	require.True(t, ok)
	ref, _, _ := strings.Cut(after, "]")
	node, err := s.refs.Resolve(ref)
	require.NoError(t, err)
	assert.Equal(t, cdp.BackendNodeID(2), node.BackendNodeID)
}
func TestSnapshotUsesARefIssuedForAnIgnoredTextContainer(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-ignored-heading", "")
	f.open(s)
	f.server.hook("Accessibility.getFullAXTree", func(json.RawMessage) (any, error) {
		wrapper := liveAXNode("2", "1", "generic", "", 2, "3")
		wrapper["ignored"] = true
		return map[string]any{"nodes": []any{
			liveAXNode("1", "", "RootWebArea", "Shop", 1, "2", "4"),
			wrapper,
			liveAXNode("3", "2", "StaticText", "Your orders", 3),
			liveAXNode("4", "1", "button", "Buy", 4),
		}}, nil
	})
	result, _, err := s.Find(t.Context(), "", &leapmuxv1.BrowserFindQuery{Text: "Your orders"})
	require.NoError(t, err)
	require.Len(t, result.GetElements(), 1)
	ref := result.GetElements()[0].GetRef()
	snapshot, _, err := s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{Ref: ref})
	require.NoError(t, err)
	assert.Contains(t, snapshot.GetText(), "Your orders")
	assert.NotContains(t, snapshot.GetText(), "Buy")
}

func TestOlderSnapshotCannotInvalidateRefsFromANewerRead(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-snapshot-order", "")
	f.open(s)
	var reads atomic.Int32
	held, proceed := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) {
		read := reads.Add(1)
		loader := "new-loader"
		if read <= 2 {
			loader = "old-loader"
		}
		if read == 2 {
			close(held)
			<-proceed
		}
		return map[string]any{"frameTree": map[string]any{"frame": map[string]any{
			"id": "frame-with-no-event", "loaderId": loader, "url": "https://example.test/", "mimeType": "text/html",
		}}}, nil
	})
	f.server.hook("Accessibility.getFullAXTree", func(json.RawMessage) (any, error) {
		return map[string]any{"nodes": []any{
			liveAXNode("1", "", "RootWebArea", "Shop", 1, "2"),
			liveAXNode("2", "1", "button", "Buy", 2),
		}}, nil
	})
	ctx := testutil.DeadlineContext(t)
	earlier := make(chan error, 1)
	go func() {
		_, _, err := s.Snapshot(ctx, "", nil)
		earlier <- err
	}()
	testutil.Receive(t, held, "the earlier frame-tree verification")
	newer, _, err := s.Snapshot(ctx, "", nil)
	require.NoError(t, err)
	_, after, ok := strings.Cut(newer.GetText(), "[ref=")
	require.True(t, ok)
	ref, _, _ := strings.Cut(after, "]")
	release()
	require.NoError(t, testutil.Receive(t, earlier, "the earlier snapshot"))
	node, err := s.refs.Resolve(ref)
	require.NoError(t, err)
	assert.Equal(t, cdp.LoaderID("new-loader"), node.LoaderID)
}

func TestSnapshotAndFindMaskContenteditablePasswordFields(t *testing.T) {
	t.Parallel()
	reader := oneFrame(
		axNode("1", "", "RootWebArea", "Login", 1, []string{"2"}),
		axNode("2", "1", "generic", "", 2, []string{"3"}, "editable", `"richtext"`),
		axNode("3", "2", "StaticText", "top-secret-pw", 3, nil),
	)
	reader.describe = func(_ string, backend cdp.BackendNodeID) (*cdp.Node, error) {
		if backend == 2 {
			return &cdp.Node{NodeName: "DIV", Attributes: []string{"contenteditable", "true", "autocomplete", "current-password"}}, nil
		}
		return nil, errors.New("no such node")
	}
	refs := NewRefTable()
	root := buildFixture(t, reader, refs)
	text, _, _ := renderOutline(root, outlineOptions{maxChars: defaultSnapshotChars})
	assert.NotContains(t, text, "top-secret-pw", "contenteditable password text must be masked")
	assert.Contains(t, text, "[password]")
	found, _ := findElements(root, refs, "top-secret", "", 20)
	assert.Empty(t, found, "Find must not expose contenteditable password text")
}

func TestSnapshotPropagatesDialogOpenAndRetriesFailedLiveIframe(t *testing.T) {
	t.Parallel()
	t.Run("dialog during password describe fails with errDialogOpen", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-snap-dialog-describe", "")
		f.open(s)
		p1 := pageOf(t, s, "p1")
		f.server.hook("Accessibility.getFullAXTree", func(json.RawMessage) (any, error) {
			return map[string]any{"nodes": []any{
				liveAXNode("1", "", "RootWebArea", "Form", 1, "2"),
				liveAXNode("2", "1", "textbox", "Email", 2),
			}}, nil
		})
		hookDone := make(chan struct{})
		f.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) {
			defer close(hookDone)
			// Open and close a dialog during describeNode so describeNode fails
			// with errDialogOpen while the subsequent newAXReader sees no dialog.
			changes, unsub := s.Subscribe()
			defer unsub()
			timer := time.NewTimer(30 * time.Second)
			defer timer.Stop()
			waitFor := func(cond func() bool) {
				for !cond() {
					select {
					case <-changes:
					case <-timer.C:
						return
					}
				}
			}
			f.server.emit(p1.sessionID, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "pause"})
			waitFor(func() bool { return p1.Dialog() != nil })
			f.server.emit(p1.sessionID, "Page.javascriptDialogClosed", map[string]any{"result": true, "userInput": ""})
			waitFor(func() bool { return p1.Dialog() == nil })
			return map[string]any{"node": map[string]any{"nodeName": "INPUT"}}, nil
		})
		_, _, err := s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{})
		require.ErrorIs(t, err, errDialogOpen)
		testutil.Receive(t, hookDone, "describeNode hook completion")
	})

	t.Run("transient iframe AX failure while iframe stays attached retries", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-snap-iframe-retry", "")
		f.open(s)
		frame := func(id, parent, loader string) map[string]any {
			out := map[string]any{"id": id, "loaderId": loader, "url": "https://shop.test/" + id, "securityOrigin": "https://shop.test", "mimeType": "text/html"}
			if parent != "" {
				out["parentId"] = parent
			}
			return out
		}
		f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) {
			return map[string]any{"frameTree": map[string]any{
				"frame":       frame("frame-1", "", "loader-1"),
				"childFrames": []any{map[string]any{"frame": frame("child-1", "frame-1", "loader-child")}},
			}}, nil
		})
		f.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) {
			return map[string]any{"node": map[string]any{"nodeId": 0, "backendNodeId": 20, "nodeType": 1, "nodeName": "IFRAME", "localName": "iframe", "frameId": "child-1"}}, nil
		})
		var childCalls atomic.Int32
		f.server.hook("Accessibility.getFullAXTree", func(params json.RawMessage) (any, error) {
			var p struct {
				FrameID string `json:"frameId"`
			}
			_ = json.Unmarshal(params, &p)
			if p.FrameID == "child-1" {
				if childCalls.Add(1) == 1 {
					return nil, errors.New("temporary AX read error")
				}
				return map[string]any{"nodes": []any{
					liveAXNode("1", "", "RootWebArea", "Child", 30, "2"),
					liveAXNode("2", "1", "button", "Pay", 31),
				}}, nil
			}
			return map[string]any{"nodes": []any{
				liveAXNode("1", "", "RootWebArea", "Host", 1, "2"),
				liveAXNode("2", "1", "Iframe", "child", 20),
			}}, nil
		})
		res, _, err := s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{})
		require.NoError(t, err)
		assert.Equal(t, int32(2), childCalls.Load(), "failed live iframe read must trigger retry")
		assert.Contains(t, res.GetText(), `button "Pay"`)
	})
}

func TestRenderOutlineCountsRunesForMaxChars(t *testing.T) {
	t.Parallel()
	// 30 CJK runes = 90 UTF-8 bytes; total outline is ~48 runes (> 100 bytes).
	cjk := strings.Repeat("한", 30)
	root := &snapNode{
		role: "page",
		children: []*snapNode{
			{role: "heading", name: cjk},
		},
	}
	text, truncated, _ := renderOutline(root, outlineOptions{maxChars: 60})
	assert.False(t, truncated, "max_chars must count runes, not UTF-8 bytes")
	assert.Contains(t, text, cjk)
}

func TestSnapshotDoesNotMergeTextFromSeparateHoistedBlocks(t *testing.T) {
	t.Parallel()
	reader := oneFrame(
		axNode("1", "", "RootWebArea", "Doc", 1, []string{"2", "3"}),
		axNode("2", "1", "paragraph", "", 10, []string{"4"}),
		axNode("4", "2", "StaticText", "First", 11, nil),
		axNode("3", "1", "paragraph", "", 20, []string{"5"}),
		axNode("5", "3", "StaticText", "Second", 21, nil),
	)
	refs := NewRefTable()
	root := buildFixture(t, reader, refs)
	text, _, _ := renderOutline(root, outlineOptions{maxChars: defaultSnapshotChars})
	assert.NotContains(t, text, "FirstSecond")
	assert.Contains(t, text, `- text "First"`)
	assert.Contains(t, text, `- text "Second"`)

	found, _ := findElements(root, refs, "Second", "", 20)
	require.Len(t, found, 1)
	node, err := refs.Resolve(found[0].GetRef())
	require.NoError(t, err)
	assert.Equal(t, cdp.BackendNodeID(20), node.BackendNodeID, "Second must resolve to the second paragraph's DOM node")
}

func TestSnapshotAndFindRefreshTargetAfterRetry(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"snapshot", "find"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			s := f.session("tab-stale-target-"+op, "")
			f.open(s)
			p1 := pageOf(t, s, "p1")
			s.mu.Lock()
			p1.url = "https://before.test/"
			p1.title = "Before"
			s.mu.Unlock()

			var mu sync.Mutex
			reads := 0
			f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) {
				mu.Lock()
				reads++
				n := reads
				mu.Unlock()
				loader := "L1"
				if n >= 2 {
					loader = "L2"
					s.mu.Lock()
					p1.url = "https://after.test/"
					p1.title = "After"
					s.mu.Unlock()
				}
				return map[string]any{"frameTree": map[string]any{"frame": map[string]any{
					"id": "F1", "loaderId": loader, "url": "https://after.test/", "securityOrigin": "https://after.test", "mimeType": "text/html",
				}}}, nil
			})
			f.server.hook("Accessibility.getFullAXTree", func(json.RawMessage) (any, error) {
				return map[string]any{"nodes": []any{
					liveAXNode("1", "", "RootWebArea", "After", 1, "2"),
					liveAXNode("2", "1", "button", "Go", 5),
				}}, nil
			})

			var target *leapmuxv1.BrowserTargetInfo
			var err error
			if op == "snapshot" {
				_, target, err = s.Snapshot(t.Context(), "", &leapmuxv1.BrowserSnapshotQuery{})
			} else {
				_, target, err = s.Find(t.Context(), "", &leapmuxv1.BrowserFindQuery{Text: "Go"})
			}
			require.NoError(t, err)
			assert.Equal(t, "https://after.test/", target.GetUrl())
			assert.Equal(t, "After", target.GetTitle())
		})
	}
}
