package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// The results of the browser leaves. The text form of each result that
// addresses one browser tab starts with the line that browserTargetView.header
// prints, so an agent always sees the tab, the page, and the URL that it acted
// on. Text that comes from a page is untrusted, so every text form passes it
// through termsanitize.SingleLine or termsanitize.Text.

// browserTargetView is the tab and the page that a result addresses, as the
// Worker resolved them.
type browserTargetView struct {
	TabID  string `json:"tab_id"`
	PageID string `json:"page_id,omitempty"`
	URL    string `json:"url,omitempty"`
	Title  string `json:"title,omitempty"`
}

func browserTargetViewOf(info *leapmuxv1.BrowserTargetInfo) browserTargetView {
	return browserTargetView{TabID: info.GetTabId(), PageID: info.GetPageId(), URL: info.GetUrl(), Title: info.GetTitle()}
}

// header returns the first line of the text form: "[tab <tab8> page <page>
// <url>]". It leaves out the page or the URL when the result has none.
func (t browserTargetView) header() string {
	tab := cli.ShortID(t.TabID)
	if tab == "" {
		tab = "-"
	}
	parts := []string{"tab", tab}
	if t.PageID != "" {
		parts = append(parts, "page", t.PageID)
	}
	if t.URL != "" {
		parts = append(parts, t.URL)
	}
	return termsanitize.SingleLine("[" + strings.Join(parts, " ") + "]")
}

// writeBrowserLines writes each line to w, followed by a newline.
func writeBrowserLines(w io.Writer, lines ...string) error {
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

// browserDialogView is a JavaScript dialog of a page.
type browserDialogView struct {
	Kind          string `json:"kind"`
	Message       string `json:"message"`
	DefaultPrompt string `json:"default_prompt,omitempty"`
}

func browserDialogViewOf(d *leapmuxv1.BrowserDialog) *browserDialogView {
	if d == nil {
		return nil
	}
	return &browserDialogView{Kind: enumToken(d.GetKind()), Message: d.GetMessage(), DefaultPrompt: d.GetDefaultPrompt()}
}

// browserConsoleEntryView is one console message of a page.
type browserConsoleEntryView struct {
	Seq        uint64 `json:"seq"`
	Level      string `json:"level"`
	Text       string `json:"text"`
	URL        string `json:"url,omitempty"`
	Line       int32  `json:"line,omitempty"`
	TimeUnixMS int64  `json:"time_unix_ms"`
}

func browserConsoleEntriesOf(entries []*leapmuxv1.BrowserConsoleEntry) []browserConsoleEntryView {
	out := make([]browserConsoleEntryView, 0, len(entries))
	for _, e := range entries {
		out = append(out, browserConsoleEntryView{
			Seq: e.GetSeq(), Level: enumToken(e.GetLevel()), Text: e.GetText(), URL: e.GetUrl(), Line: e.GetLine(), TimeUnixMS: e.GetTimeUnixMs(),
		})
	}
	return out
}

// source returns "<url>:<line>", "<url>", or "" when the entry states no URL.
func (e browserConsoleEntryView) source() string {
	switch {
	case e.URL == "":
		return ""
	case e.Line > 0:
		return e.URL + ":" + strconv.Itoa(int(e.Line))
	default:
		return e.URL
	}
}

// browserNetworkEntryView is one request of a page.
type browserNetworkEntryView struct {
	RequestID    string `json:"request_id"`
	Method       string `json:"method"`
	URL          string `json:"url"`
	Status       int32  `json:"status,omitempty"`
	ResourceType string `json:"resource_type,omitempty"`
	Failure      string `json:"failure,omitempty"`
	StartUnixMS  int64  `json:"start_unix_ms"`
	DurationMS   int64  `json:"duration_ms"`
	EncodedBytes int64  `json:"encoded_bytes"`
}

func browserNetworkEntryViewOf(e *leapmuxv1.BrowserNetworkEntry) browserNetworkEntryView {
	return browserNetworkEntryView{
		RequestID: e.GetRequestId(), Method: e.GetMethod(), URL: e.GetUrl(), Status: e.GetStatus(), ResourceType: e.GetResourceType(),
		Failure: e.GetFailure(), StartUnixMS: e.GetStartUnixMs(), DurationMS: e.GetDurationMs(), EncodedBytes: e.GetEncodedBytes(),
	}
}

func browserNetworkEntriesOf(entries []*leapmuxv1.BrowserNetworkEntry) []browserNetworkEntryView {
	out := make([]browserNetworkEntryView, 0, len(entries))
	for _, e := range entries {
		out = append(out, browserNetworkEntryViewOf(e))
	}
	return out
}

// line returns the one-line text form of the request: its id, its method, its
// status ("-" when no response arrived), its URL, its type, its duration and
// its size, and its failure.
func (e browserNetworkEntryView) line() string {
	status := "-"
	if e.Status != 0 {
		status = strconv.Itoa(int(e.Status))
	}
	var details []string
	if e.ResourceType != "" {
		details = append(details, e.ResourceType)
	}
	details = append(details, fmt.Sprintf("%d ms", e.DurationMS), fmt.Sprintf("%d bytes", e.EncodedBytes))
	line := fmt.Sprintf("%s %s %s %s (%s)", e.RequestID, e.Method, status, e.URL, strings.Join(details, ", "))
	if e.Failure != "" {
		line += " failed: " + e.Failure
	}
	return termsanitize.SingleLine(line)
}

// browserEffectsView is what an action caused while it ran.
type browserEffectsView struct {
	Navigated      bool                      `json:"navigated"`
	OpenedPages    []string                  `json:"opened_pages,omitempty"`
	Dialog         *browserDialogView        `json:"dialog,omitempty"`
	Errors         []browserConsoleEntryView `json:"errors,omitempty"`
	FailedRequests []browserNetworkEntryView `json:"failed_requests,omitempty"`
}

func browserEffectsViewOf(e *leapmuxv1.BrowserEffects) browserEffectsView {
	out := browserEffectsView{
		Navigated:   e.GetNavigated(),
		OpenedPages: e.GetOpenedPageIds(),
		Dialog:      browserDialogViewOf(e.GetDialog()),
	}
	if len(e.GetErrors()) > 0 {
		out.Errors = browserConsoleEntriesOf(e.GetErrors())
	}
	if len(e.GetFailedRequests()) > 0 {
		out.FailedRequests = browserNetworkEntriesOf(e.GetFailedRequests())
	}
	return out
}

// lines returns one text line per effect. url is the URL of the page that the
// result reports, which a navigation reached.
func (e browserEffectsView) lines(url string) []string {
	var out []string
	switch {
	case e.Navigated && url != "":
		out = append(out, "navigated to "+url)
	case e.Navigated:
		out = append(out, "navigated")
	}
	for _, page := range e.OpenedPages {
		out = append(out, "opened page "+page)
	}
	if d := e.Dialog; d != nil {
		out = append(out, fmt.Sprintf(`dialog: %s %q (answer it with "leapmux browser dialog accept" or "leapmux browser dialog dismiss")`, d.Kind, d.Message))
	}
	for _, entry := range e.Errors {
		line := "console error: " + entry.Text
		if source := entry.source(); source != "" {
			line += " (" + source + ")"
		}
		out = append(out, line)
	}
	for _, request := range e.FailedRequests {
		line := "request failed: " + request.Method + " " + request.URL
		if request.Failure != "" {
			line += ": " + request.Failure
		}
		out = append(out, line)
	}
	for i, line := range out {
		out[i] = termsanitize.SingleLine(line)
	}
	return out
}

// browserActionResult is the result of a leaf that acts on a page.
type browserActionResult struct {
	Target  browserTargetView  `json:"target"`
	Effects browserEffectsView `json:"effects"`
	// Eval is the JSON of the result of `eval`, and absent for every other
	// action.
	Eval json.RawMessage `json:"eval,omitempty"`
}

func browserActionResultOf(resp *leapmuxv1.ActOnBrowserResponse) browserActionResult {
	out := browserActionResult{Target: browserTargetViewOf(resp.GetTarget()), Effects: browserEffectsViewOf(resp.GetEffects())}
	if raw := resp.GetEvalJson(); raw != "" {
		if json.Valid([]byte(raw)) {
			out.Eval = json.RawMessage(raw)
		} else {
			// The protocol states JSON. A value that does not parse still
			// reaches the caller, as a JSON string, instead of breaking the
			// envelope.
			quoted, _ := json.Marshal(raw)
			out.Eval = quoted
		}
	}
	return out
}

// RenderText prints the header, the JSON of an eval, and one line per effect.
func (r browserActionResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header()}
	if len(r.Eval) > 0 {
		lines = append(lines, termsanitize.Text(string(r.Eval)))
	}
	return writeBrowserLines(w, append(lines, r.Effects.lines(r.Target.URL)...)...)
}

// QuietLines prints the id of the browser tab.
func (r browserActionResult) QuietLines() []string { return []string{r.Target.TabID} }

// browserPageNewResult is the result of `page new`. Its quiet form prints the
// id of the new page.
type browserPageNewResult struct {
	browserActionResult
}

// QuietLines prints the id of each page that the action opened.
func (r browserPageNewResult) QuietLines() []string { return r.Effects.OpenedPages }

// browserOpenResult is the result of `open`: a navigation of an open browser
// tab, or a new browser tab.
type browserOpenResult struct {
	// Created reports a new browser tab. Its page starts when a command or a
	// viewer first uses the tab, so the result specifies no page.
	Created bool                `json:"created"`
	Target  browserTargetView   `json:"target"`
	Effects *browserEffectsView `json:"effects,omitempty"`
	// WorkspaceID, TileID and Position place a new browser tab.
	WorkspaceID string `json:"workspace_id,omitempty"`
	TileID      string `json:"tile_id,omitempty"`
	Position    string `json:"position,omitempty"`
}

// RenderText prints the header, then that a new tab opened or the effects of
// the navigation.
func (r browserOpenResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header()}
	if r.Created {
		lines = append(lines, "opened a new browser tab")
	}
	if r.Effects != nil {
		lines = append(lines, r.Effects.lines(r.Target.URL)...)
	}
	return writeBrowserLines(w, lines...)
}

// QuietLines prints the id of the browser tab.
func (r browserOpenResult) QuietLines() []string { return []string{r.Target.TabID} }

// browserPageView is one page of a browser tab.
type browserPageView struct {
	PageID       string `json:"page_id"`
	URL          string `json:"url"`
	Title        string `json:"title,omitempty"`
	Active       bool   `json:"active"`
	Loading      bool   `json:"loading"`
	CanGoBack    bool   `json:"can_go_back"`
	CanGoForward bool   `json:"can_go_forward"`
}

func browserPagesOf(tab *leapmuxv1.BrowserTabSummary) []browserPageView {
	out := make([]browserPageView, 0, len(tab.GetPages()))
	for _, p := range tab.GetPages() {
		out = append(out, browserPageView{
			PageID: p.GetPageId(), URL: p.GetUrl(), Title: p.GetTitle(), Active: p.GetPageId() == tab.GetActivePageId(),
			Loading: p.GetLoading(), CanGoBack: p.GetCanGoBack(), CanGoForward: p.GetCanGoForward(),
		})
	}
	return out
}

// browserTabRow is one browser tab of `list`.
type browserTabRow struct {
	TabID        string            `json:"tab_id" table:"TAB,short"`
	Status       string            `json:"status" table:"STATUS,state"`
	Controller   string            `json:"controller" table:"CONTROL"`
	PageCount    int               `json:"page_count" table:"PAGES"`
	URL          string            `json:"url" table:"URL"`
	Title        string            `json:"title,omitempty" table:"TITLE"`
	OwnerTabID   string            `json:"owner_tab_id,omitempty" table:"OWNER,short"`
	BoundAgentID string            `json:"bound_agent_id,omitempty" table:"BOUND,short"`
	ActivePageID string            `json:"active_page_id,omitempty"`
	Pages        []browserPageView `json:"pages"`
}

// browserTabList is the result of `list`.
type browserTabList struct {
	Tabs []browserTabRow `json:"tabs"`
}

func browserTabListOf(tabs []*leapmuxv1.BrowserTabSummary) browserTabList {
	rows := make([]browserTabRow, 0, len(tabs))
	for _, tab := range tabs {
		rows = append(rows, browserTabRow{
			TabID: tab.GetTabId(), Status: enumToken(tab.GetStatus()), Controller: enumToken(tab.GetController()),
			PageCount: len(tab.GetPages()), URL: tab.GetUrl(), Title: tab.GetTitle(), OwnerTabID: tab.GetOwnerTabId(),
			BoundAgentID: tab.GetBoundAgentId(), ActivePageID: tab.GetActivePageId(), Pages: browserPagesOf(tab),
		})
	}
	return browserTabList{Tabs: rows}
}

// QuietLines prints the id of each browser tab.
func (l browserTabList) QuietLines() []string {
	out := make([]string, 0, len(l.Tabs))
	for _, tab := range l.Tabs {
		out = append(out, tab.TabID)
	}
	return out
}

// browserPageListResult is the result of `page list`.
type browserPageListResult struct {
	Target browserTargetView `json:"target"`
	Status string            `json:"status"`
	Pages  []browserPageView `json:"pages"`
}

func browserPageListOf(tab *leapmuxv1.BrowserTabSummary) browserPageListResult {
	out := browserPageListResult{
		Target: browserTargetView{TabID: tab.GetTabId(), PageID: tab.GetActivePageId(), URL: tab.GetUrl(), Title: tab.GetTitle()},
		Status: enumToken(tab.GetStatus()),
		Pages:  browserPagesOf(tab),
	}
	for _, page := range out.Pages {
		if page.Active {
			out.Target.URL, out.Target.Title = page.URL, page.Title
		}
	}
	return out
}

// RenderText prints the header and one line per page, with "*" before the
// active page.
func (r browserPageListResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header()}
	if len(r.Pages) == 0 {
		lines = append(lines, termsanitize.SingleLine("no pages: the browser tab is "+r.Status))
	}
	for _, page := range r.Pages {
		mark := " "
		if page.Active {
			mark = "*"
		}
		line := fmt.Sprintf("%s %s %s", mark, page.PageID, page.URL)
		if page.Title != "" {
			line += fmt.Sprintf(" %q", page.Title)
		}
		if page.Loading {
			line += " (loading)"
		}
		lines = append(lines, termsanitize.SingleLine(line))
	}
	return writeBrowserLines(w, lines...)
}

// QuietLines prints the id of each page.
func (r browserPageListResult) QuietLines() []string {
	out := make([]string, 0, len(r.Pages))
	for _, page := range r.Pages {
		out = append(out, page.PageID)
	}
	return out
}

// browserSnapshotResult is the result of `snapshot`.
type browserSnapshotResult struct {
	Target    browserTargetView `json:"target"`
	Snapshot  string            `json:"snapshot"`
	Truncated bool              `json:"truncated"`
	Hint      string            `json:"hint,omitempty"`
}

// RenderText prints the header, the outline, and how to narrow a truncated
// one.
func (r browserSnapshotResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header(), strings.TrimRight(termsanitize.Text(r.Snapshot), "\n")}
	if r.Truncated {
		lines = append(lines, termsanitize.SingleLine(strings.TrimSpace("truncated: "+r.Hint)))
	}
	return writeBrowserLines(w, lines...)
}

// browserFoundElementView is one element that `find` matched.
type browserFoundElementView struct {
	Ref     string `json:"ref"`
	Role    string `json:"role"`
	Name    string `json:"name"`
	Context string `json:"context,omitempty"`
}

// browserFindResult is the result of `find`.
type browserFindResult struct {
	Target    browserTargetView         `json:"target"`
	Elements  []browserFoundElementView `json:"elements"`
	Truncated bool                      `json:"truncated"`
}

func browserFindResultOf(resp *leapmuxv1.InspectBrowserResponse) browserFindResult {
	found := resp.GetFind()
	out := browserFindResult{Target: browserTargetViewOf(resp.GetTarget()), Truncated: found.GetTruncated(), Elements: []browserFoundElementView{}}
	for _, e := range found.GetElements() {
		out.Elements = append(out.Elements, browserFoundElementView{Ref: e.GetRef(), Role: e.GetRole(), Name: e.GetName(), Context: e.GetContext()})
	}
	return out
}

// RenderText prints the header and one line per element: its ref, its role
// and name, and the named element around it.
func (r browserFindResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header()}
	if len(r.Elements) == 0 {
		lines = append(lines, "no element matches")
	}
	for _, e := range r.Elements {
		line := fmt.Sprintf("%s %s %q", e.Ref, e.Role, e.Name)
		if e.Context != "" {
			line += " in: " + strings.TrimPrefix(strings.TrimSpace(e.Context), "- ")
		}
		lines = append(lines, termsanitize.SingleLine(line))
	}
	if r.Truncated {
		lines = append(lines, "more elements match; raise --limit, or give a longer text or --role")
	}
	return writeBrowserLines(w, lines...)
}

// QuietLines prints the ref of each element.
func (r browserFindResult) QuietLines() []string {
	out := make([]string, 0, len(r.Elements))
	for _, e := range r.Elements {
		out = append(out, e.Ref)
	}
	return out
}

// browserRectView is a box in CSS pixels of the viewport.
type browserRectView struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// browserRectViewOf returns the view of r, and nil when the Worker sent no
// box.
func browserRectViewOf(r *leapmuxv1.BrowserRect) *browserRectView {
	if r == nil {
		return nil
	}
	return &browserRectView{X: r.GetX(), Y: r.GetY(), Width: r.GetWidth(), Height: r.GetHeight()}
}

// browserReadResult is the result of a leaf of `get` or `is`.
type browserReadResult struct {
	Target    browserTargetView `json:"target"`
	Field     string            `json:"field"`
	Ref       string            `json:"ref,omitempty"`
	Attribute string            `json:"attribute,omitempty"`
	Value     string            `json:"value"`
	// Present is false for an attribute that the element does not have.
	Present bool             `json:"present"`
	Box     *browserRectView `json:"box,omitempty"`
}

func browserReadResultOf(query *leapmuxv1.BrowserReadQuery, resp *leapmuxv1.InspectBrowserResponse) browserReadResult {
	read := resp.GetRead()
	return browserReadResult{
		Target: browserTargetViewOf(resp.GetTarget()), Field: enumToken(query.GetField()), Ref: query.GetRef(),
		Attribute: query.GetAttribute(), Value: read.GetValue(), Present: read.GetPresent(), Box: browserRectViewOf(read.GetBox()),
	}
}

// RenderText prints the header and the value: the box as four numbers, an
// attribute that the element lacks as a note, and every other value as it is.
func (r browserReadResult) RenderText(w io.Writer) error {
	value := termsanitize.Text(r.Value)
	switch {
	case r.Box != nil:
		value = fmt.Sprintf("x=%g y=%g width=%g height=%g", r.Box.X, r.Box.Y, r.Box.Width, r.Box.Height)
	case r.Field == enumToken(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE) && !r.Present:
		value = termsanitize.SingleLine(fmt.Sprintf("(the element has no attribute %q)", r.Attribute))
	}
	return writeBrowserLines(w, r.Target.header(), strings.TrimRight(value, "\n"))
}

// browserScreenshotResult is the result of `screenshot`.
type browserScreenshotResult struct {
	Target   browserTargetView   `json:"target"`
	Path     string              `json:"path,omitempty"`
	MimeType string              `json:"mime_type"`
	Width    int32               `json:"width,omitempty"`
	Height   int32               `json:"height,omitempty"`
	Bytes    int                 `json:"bytes"`
	Artifact *artifactCLIReceipt `json:"artifact,omitempty"`
}

// RenderText prints the header and the file and/or artifact receipt.
func (r browserScreenshotResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header()}
	if r.Path != "" {
		if r.Width > 0 && r.Height > 0 {
			lines = append(lines, termsanitize.SingleLine(fmt.Sprintf("saved %s (%dx%d %s, %d bytes)", r.Path, r.Width, r.Height, r.MimeType, r.Bytes)))
		} else {
			lines = append(lines, termsanitize.SingleLine(fmt.Sprintf("saved %s (%s, %d bytes)", r.Path, r.MimeType, r.Bytes)))
		}
	}
	if r.Artifact != nil {
		lines = append(lines, formatArtifactReceiptLine(*r.Artifact))
	}
	return writeBrowserLines(w, lines...)
}

// browserReportResult is the result of `browser report --publish` or
// `browser screenshot --viewports --publish`.
type browserReportResult struct {
	Target   browserTargetView  `json:"target"`
	Artifact artifactCLIReceipt `json:"artifact"`
}

// RenderText prints the header and artifact receipt.
func (r browserReportResult) RenderText(w io.Writer) error {
	return writeBrowserLines(w, r.Target.header(), formatArtifactReceiptLine(r.Artifact))
}

// QuietLines prints the published artifact ID.
func (r browserReportResult) QuietLines() []string { return []string{r.Artifact.ArtifactID} }

// QuietLines prints the path of the image, or the artifact ID when published without --out.
func (r browserScreenshotResult) QuietLines() []string {
	return quietPathOrArtifact(r.Path, r.Artifact)
}

func quietPathOrArtifact(path string, art *artifactCLIReceipt) []string {
	if path == "" && art != nil {
		return []string{art.ArtifactID}
	}
	return []string{path}
}

func formatArtifactReceiptLine(r artifactCLIReceipt) string {
	return termsanitize.SingleLine("published artifact " + r.summary())
}

// browserConsoleResult is the result of `console`.
type browserConsoleResult struct {
	Target    browserTargetView         `json:"target"`
	Entries   []browserConsoleEntryView `json:"entries"`
	Truncated bool                      `json:"truncated"`
}

func browserConsoleResultOf(resp *leapmuxv1.InspectBrowserResponse) browserConsoleResult {
	return browserConsoleResult{
		Target:    browserTargetViewOf(resp.GetTarget()),
		Entries:   browserConsoleEntriesOf(resp.GetConsole().GetEntries()),
		Truncated: resp.GetConsole().GetTruncated(),
	}
}

// RenderText prints the header and one line per message: its level, its text,
// and where the page logged it.
func (r browserConsoleResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header()}
	if len(r.Entries) == 0 {
		lines = append(lines, "no console messages")
	}
	for _, e := range r.Entries {
		line := "[" + e.Level + "] " + e.Text
		if source := e.source(); source != "" {
			line += " (" + source + ")"
		}
		lines = append(lines, termsanitize.SingleLine(line))
	}
	if r.Truncated {
		lines = append(lines, "more messages remain; run the command again, or raise --limit")
	}
	return writeBrowserLines(w, lines...)
}

// browserNetworkListResult is the result of `browser network`.
type browserNetworkListResult struct {
	Target    browserTargetView         `json:"target"`
	Requests  []browserNetworkEntryView `json:"requests"`
	Truncated bool                      `json:"truncated"`
}

func browserNetworkListResultOf(resp *leapmuxv1.InspectBrowserResponse) browserNetworkListResult {
	return browserNetworkListResult{
		Target:    browserTargetViewOf(resp.GetTarget()),
		Requests:  browserNetworkEntriesOf(resp.GetNetworkList().GetEntries()),
		Truncated: resp.GetNetworkList().GetTruncated(),
	}
}

// RenderText prints the header and one line per request.
func (r browserNetworkListResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header()}
	if len(r.Requests) == 0 {
		lines = append(lines, "no requests")
	}
	for _, request := range r.Requests {
		lines = append(lines, request.line())
	}
	if r.Truncated {
		lines = append(lines, "more requests remain; run the command again, or raise --limit")
	}
	return writeBrowserLines(w, lines...)
}

// QuietLines prints the id of each request.
func (r browserNetworkListResult) QuietLines() []string {
	out := make([]string, 0, len(r.Requests))
	for _, request := range r.Requests {
		out = append(out, request.RequestID)
	}
	return out
}

// browserHeaderView is one HTTP header of a request or a response.
type browserHeaderView struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func browserHeadersOf(headers []*leapmuxv1.BrowserHeader) []browserHeaderView {
	out := make([]browserHeaderView, 0, len(headers))
	for _, h := range headers {
		out = append(out, browserHeaderView{Name: h.GetName(), Value: h.GetValue()})
	}
	return out
}

// browserNetworkShowResult is the result of `network show`.
type browserNetworkShowResult struct {
	Target          browserTargetView       `json:"target"`
	Request         browserNetworkEntryView `json:"request"`
	RequestHeaders  []browserHeaderView     `json:"request_headers"`
	ResponseHeaders []browserHeaderView     `json:"response_headers"`
	// RequestBodyPath and ResponseBodyPath are the files that hold the
	// bodies, with --bodies; empty for a body that is empty or not read.
	RequestBodyPath  string `json:"request_body_path,omitempty"`
	ResponseBodyPath string `json:"response_body_path,omitempty"`
	BodyTruncated    bool   `json:"body_truncated"`
}

func browserNetworkShowResultOf(resp *leapmuxv1.InspectBrowserResponse) browserNetworkShowResult {
	got := resp.GetNetworkGet()
	return browserNetworkShowResult{
		Target:          browserTargetViewOf(resp.GetTarget()),
		Request:         browserNetworkEntryViewOf(got.GetEntry()),
		RequestHeaders:  browserHeadersOf(got.GetRequestHeaders()),
		ResponseHeaders: browserHeadersOf(got.GetResponseHeaders()),
		BodyTruncated:   got.GetBodyTruncated(),
	}
}

// RenderText prints the header, the request, its headers, and the files of
// its bodies.
func (r browserNetworkShowResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header(), r.Request.line()}
	for _, group := range []struct {
		title   string
		headers []browserHeaderView
	}{{"request headers:", r.RequestHeaders}, {"response headers:", r.ResponseHeaders}} {
		if len(group.headers) == 0 {
			continue
		}
		lines = append(lines, group.title)
		for _, h := range group.headers {
			lines = append(lines, termsanitize.SingleLine("  "+h.Name+": "+h.Value))
		}
	}
	truncated := ""
	if r.BodyTruncated {
		truncated = " (truncated)"
	}
	if r.RequestBodyPath != "" {
		lines = append(lines, termsanitize.SingleLine("request body: "+r.RequestBodyPath+truncated))
	}
	if r.ResponseBodyPath != "" {
		lines = append(lines, termsanitize.SingleLine("response body: "+r.ResponseBodyPath+truncated))
	}
	return writeBrowserLines(w, lines...)
}

// browserWaitResult is the result of a `wait` whose condition held.
type browserWaitResult struct {
	Target    browserTargetView `json:"target"`
	Met       bool              `json:"met"`
	ElapsedMS int64             `json:"elapsed_ms"`
}

// RenderText prints the header and how long the wait took.
func (r browserWaitResult) RenderText(w io.Writer) error {
	return writeBrowserLines(w, r.Target.header(), fmt.Sprintf("met after %d ms", r.ElapsedMS))
}

// browserStyleView is one computed style of a picked element.
type browserStyleView struct {
	Property string `json:"property"`
	Value    string `json:"value"`
}

// browserSourceView is the place in the source code that writes a picked
// element, as the framework of the page reports it.
type browserSourceView struct {
	Framework string `json:"framework,omitempty"`
	Component string `json:"component,omitempty"`
	// File is relative to the working directory of the browser tab.
	File   string `json:"file"`
	Line   int32  `json:"line,omitempty"`
	Column int32  `json:"column,omitempty"`
	// Approximate reports that the file on disk does not open the element at
	// Line, so the line is a hint only.
	Approximate bool `json:"approximate"`
}

func browserSourceViewOf(s *leapmuxv1.BrowserSourceLocation) *browserSourceView {
	if s == nil {
		return nil
	}
	return &browserSourceView{
		Framework: s.GetFramework(), Component: s.GetComponent(), File: s.GetFile(), Line: s.GetLine(), Column: s.GetColumn(), Approximate: s.GetApproximate(),
	}
}

// browserPickView is one element that the user picked in a browser tab.
type browserPickView struct {
	PickID       string                    `json:"pick_id"`
	PageID       string                    `json:"page_id,omitempty"`
	URL          string                    `json:"url,omitempty"`
	Ref          string                    `json:"ref"`
	Role         string                    `json:"role,omitempty"`
	Name         string                    `json:"name,omitempty"`
	Locator      string                    `json:"locator,omitempty"`
	ElementPath  string                    `json:"element_path,omitempty"`
	OuterHTML    string                    `json:"outer_html,omitempty"`
	Styles       []browserStyleView        `json:"styles,omitempty"`
	Box          *browserRectView          `json:"box,omitempty"`
	Source       *browserSourceView        `json:"source,omitempty"`
	RecentErrors []browserConsoleEntryView `json:"recent_errors,omitempty"`
	TimeUnixMS   int64                     `json:"time_unix_ms"`
	// Block is the pick as the message to the agent holds it: the fenced text
	// block that the Worker formats from the fields above.
	Block string `json:"block"`
	// CropPath is the file that holds the image of the element. It is empty
	// without --save-crops, and for a pick that has no image.
	CropPath string `json:"crop_path,omitempty"`
}

func browserPickViewOf(p *leapmuxv1.BrowserPick) browserPickView {
	out := browserPickView{
		PickID: p.GetPickId(), PageID: p.GetPageId(), URL: p.GetUrl(), Ref: p.GetRef(), Role: p.GetRole(), Name: p.GetName(),
		Locator: p.GetLocator(), ElementPath: p.GetElementPath(), OuterHTML: p.GetOuterHtml(), Box: browserRectViewOf(p.GetBox()),
		Source: browserSourceViewOf(p.GetSource()), TimeUnixMS: p.GetTimeUnixMs(), Block: p.GetBlock(),
	}
	for _, style := range p.GetStyles() {
		out.Styles = append(out.Styles, browserStyleView{Property: style.GetProperty(), Value: style.GetValue()})
	}
	if len(p.GetRecentErrors()) > 0 {
		out.RecentErrors = browserConsoleEntriesOf(p.GetRecentErrors())
	}
	return out
}

// browserPicksResult is the result of `picks`.
type browserPicksResult struct {
	Target    browserTargetView   `json:"target"`
	Picks     []browserPickView   `json:"picks"`
	Truncated bool                `json:"truncated"`
	Artifact  *artifactCLIReceipt `json:"artifact,omitempty"`
	// includeRead reports --all, which changes what an empty or a truncated
	// result tells the caller to do.
	includeRead bool
}

func browserPicksResultOf(resp *leapmuxv1.InspectBrowserResponse, includeRead bool) browserPicksResult {
	got := resp.GetPicks()
	out := browserPicksResult{
		Target:      browserTargetViewOf(resp.GetTarget()),
		Picks:       make([]browserPickView, 0, len(got.GetPicks())),
		Truncated:   got.GetTruncated(),
		includeRead: includeRead,
	}
	for _, p := range got.GetPicks() {
		out.Picks = append(out.Picks, browserPickViewOf(p))
	}
	return out
}

// RenderText prints the header, then the block of each pick and the file of
// its image, with an empty line between two picks. The block is the text that
// the pick's message holds, so an agent reads one form in both places.
func (r browserPicksResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header()}
	if r.Artifact != nil {
		lines = append(lines, formatArtifactReceiptLine(*r.Artifact))
		return writeBrowserLines(w, lines...)
	}
	switch {
	case len(r.Picks) > 0:
	case r.includeRead:
		lines = append(lines, "no picks in this browser tab")
	default:
		lines = append(lines, "no new picks; --all prints the picks already read too")
	}
	for i, pick := range r.Picks {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, strings.TrimRight(termsanitize.Text(pick.Block), "\n"))
		if pick.CropPath != "" {
			lines = append(lines, termsanitize.SingleLine("crop: "+pick.CropPath))
		}
	}
	switch {
	case !r.Truncated:
	case r.includeRead:
		lines = append(lines, "more picks remain; raise --limit to print more")
	default:
		lines = append(lines, "more picks remain; run the command again to read them")
	}
	return writeBrowserLines(w, lines...)
}

// QuietLines prints the ref of each picked element, or the artifact ID when --publish-crop ran.
func (r browserPicksResult) QuietLines() []string {
	if r.Artifact != nil {
		return []string{r.Artifact.ArtifactID}
	}
	out := make([]string, 0, len(r.Picks))
	for _, pick := range r.Picks {
		out = append(out, pick.Ref)
	}
	return out
}

// browserDevServerRow is one local server of `devservers`.
type browserDevServerRow struct {
	Port int32  `json:"port" table:"PORT"`
	URL  string `json:"url" table:"URL"`
	// AgentID and TerminalID are the tab whose processes listen on the port;
	// both are empty when no tab's process tree holds the listener.
	AgentID     string `json:"agent_id,omitempty" table:"AGENT,short"`
	TerminalID  string `json:"terminal_id,omitempty" table:"TERMINAL,short"`
	ProcessName string `json:"process_name,omitempty" table:"PROCESS"`
	Address     string `json:"address" table:"ADDRESS"`
}

// browserDevServerList is the result of `devservers`.
type browserDevServerList struct {
	Servers []browserDevServerRow `json:"servers"`
}

func browserDevServerListOf(servers []*leapmuxv1.BrowserDevServer) browserDevServerList {
	rows := make([]browserDevServerRow, 0, len(servers))
	for _, s := range servers {
		rows = append(rows, browserDevServerRow{
			Port: s.GetPort(), URL: s.GetUrl(), AgentID: s.GetAgentId(), TerminalID: s.GetTerminalId(),
			ProcessName: s.GetProcessName(), Address: s.GetAddress(),
		})
	}
	return browserDevServerList{Servers: rows}
}

// QuietLines prints the URL of each server, which `leapmux browser open`
// takes.
func (l browserDevServerList) QuietLines() []string {
	out := make([]string, 0, len(l.Servers))
	for _, s := range l.Servers {
		out = append(out, s.URL)
	}
	return out
}

// browserClockTime returns the local time of day of a time in Unix
// milliseconds, as the text forms print it, such as "14:03:27".
func browserClockTime(unixMS int64) string {
	return time.UnixMilli(unixMS).Format("15:04:05")
}

// browserHandoffResult is the result of `handoff`.
type browserHandoffResult struct {
	Target  browserTargetView `json:"target"`
	Message string            `json:"message"`
	// Waited reports --wait: the user handed the browser tab back after
	// ElapsedMS. A --wait that timed out fails instead.
	Waited    bool  `json:"waited"`
	ElapsedMS int64 `json:"elapsed_ms,omitempty"`
}

// RenderText prints the header, the message, and either that the user
// handed the tab back or how to wait for it.
func (r browserHandoffResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header(), termsanitize.SingleLine(fmt.Sprintf("handed the browser tab to the user: %q", r.Message))}
	if r.Waited {
		lines = append(lines, fmt.Sprintf("the user handed the browser tab back after %d ms", r.ElapsedMS))
	} else {
		lines = append(lines, `wait until the user hands it back with "leapmux browser wait --agent-control --timeout 2m"`)
	}
	return writeBrowserLines(w, lines...)
}

// QuietLines prints the id of the browser tab.
func (r browserHandoffResult) QuietLines() []string { return []string{r.Target.TabID} }

// browserRecordResult is the result of `record start` and `record stop`.
type browserRecordResult struct {
	browserActionResult
	// Recording is "started" or "stopped".
	Recording string `json:"recording"`
}

// RenderText prints the header and what happened to the recording.
func (r browserRecordResult) RenderText(w io.Writer) error {
	line := "stopped the recording"
	if r.Recording == "started" {
		line = `started a recording; stop it with "leapmux browser record stop"`
	}
	return writeBrowserLines(w, r.Target.header(), line)
}

// browserWindowResult is the result of `window show` and `window hide`.
type browserWindowResult struct {
	browserActionResult
	// Window is "shown" or "hidden".
	Window string `json:"window"`
}

// RenderText prints the header and what happened to the window.
func (r browserWindowResult) RenderText(w io.Writer) error {
	line := "hid the window of the active page"
	if r.Window == "shown" {
		line = `showed the window of the active page; hide it with "leapmux browser window hide"`
	}
	return writeBrowserLines(w, r.Target.header(), line)
}

// browserRecordingView is one recording of a browser tab.
type browserRecordingView struct {
	RecordingID string `json:"recording_id"`
	StartUnixMS int64  `json:"start_unix_ms"`
	// EndUnixMS is absent while the recording runs.
	EndUnixMS  int64 `json:"end_unix_ms,omitempty"`
	InProgress bool  `json:"in_progress"`
	// FrameCount counts the pictures of the video, or the stills when there is no video.
	FrameCount int32 `json:"frame_count"`
	StillCount int32 `json:"still_count"`
	Bytes      int64 `json:"bytes"`
}

// line returns the text form of the recording: its id, its start, its length
// or that it still runs, its frames, and its size.
func (r browserRecordingView) line() string {
	length := "recording now"
	if !r.InProgress {
		elapsed := max(int64(0), r.EndUnixMS-r.StartUnixMS)
		length = "lasted " + (time.Duration(elapsed) * time.Millisecond).Round(100*time.Millisecond).String()
	}
	return termsanitize.SingleLine(fmt.Sprintf("%s started %s, %s, %d frames, %d bytes", r.RecordingID, browserClockTime(r.StartUnixMS), length, r.FrameCount, r.Bytes))
}

// browserRecordingListResult is the result of `record list`.
type browserRecordingListResult struct {
	Target     browserTargetView      `json:"target"`
	Recordings []browserRecordingView `json:"recordings"`
}

func browserRecordingListOf(resp *leapmuxv1.InspectBrowserResponse) browserRecordingListResult {
	recordings := resp.GetRecordings().GetRecordings()
	out := browserRecordingListResult{Target: browserTargetViewOf(resp.GetTarget()), Recordings: make([]browserRecordingView, 0, len(recordings))}
	for _, r := range recordings {
		out.Recordings = append(out.Recordings, browserRecordingView{
			RecordingID: r.GetRecordingId(), StartUnixMS: r.GetStartUnixMs(), EndUnixMS: r.GetEndUnixMs(),
			InProgress: r.GetEndUnixMs() == 0, FrameCount: r.GetFrameCount(), StillCount: r.GetStillCount(), Bytes: r.GetBytes(),
		})
	}
	return out
}

// RenderText prints the header and one line per recording.
func (r browserRecordingListResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header()}
	if len(r.Recordings) == 0 {
		lines = append(lines, "no recordings")
	}
	for _, recording := range r.Recordings {
		lines = append(lines, recording.line())
	}
	return writeBrowserLines(w, lines...)
}

// QuietLines prints the id of each recording.
func (r browserRecordingListResult) QuietLines() []string {
	out := make([]string, 0, len(r.Recordings))
	for _, recording := range r.Recordings {
		out = append(out, recording.RecordingID)
	}
	return out
}

// browserActivityEntryView is one entry of the activity log of a browser tab.
type browserActivityEntryView struct {
	Seq        uint64 `json:"seq"`
	TimeUnixMS int64  `json:"time_unix_ms"`
	// AgentID is the agent tab that acted; empty for a user.
	AgentID string `json:"agent_id,omitempty"`
	Verb    string `json:"verb"`
	Origin  string `json:"origin,omitempty"`
	Ref     string `json:"ref,omitempty"`
	// Element is the role and the name of the element, such as
	// `button "Save"`.
	Element string `json:"element,omitempty"`
	// Result is "ok", or the refusal or the error.
	Result string `json:"result"`
}

// line returns the text form of the entry: its time, the agent, the verb, the
// element, the site, and the result.
func (e browserActivityEntryView) line() string {
	who := "user"
	if e.AgentID != "" {
		who = "agent " + cli.ShortID(e.AgentID)
	}
	parts := []string{browserClockTime(e.TimeUnixMS), who, e.Verb}
	for _, part := range []string{e.Ref, e.Element} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if e.Origin != "" {
		parts = append(parts, "on", e.Origin)
	}
	return termsanitize.SingleLine(strings.Join(parts, " ") + ": " + e.Result)
}

// browserActivityResult is the result of `log`.
type browserActivityResult struct {
	Target  browserTargetView          `json:"target"`
	Entries []browserActivityEntryView `json:"entries"`
}

func browserActivityResultOf(resp *leapmuxv1.InspectBrowserResponse) browserActivityResult {
	entries := resp.GetActivity().GetEntries()
	out := browserActivityResult{Target: browserTargetViewOf(resp.GetTarget()), Entries: make([]browserActivityEntryView, 0, len(entries))}
	for _, e := range entries {
		out.Entries = append(out.Entries, browserActivityEntryView{
			Seq: e.GetSeq(), TimeUnixMS: e.GetTimeUnixMs(), AgentID: e.GetAgentId(), Verb: e.GetVerb(),
			Origin: e.GetOrigin(), Ref: e.GetRef(), Element: e.GetElement(), Result: e.GetResult(),
		})
	}
	return out
}

// RenderText prints the header and one line per entry, oldest first.
func (r browserActivityResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header()}
	if len(r.Entries) == 0 {
		lines = append(lines, "no activity")
	}
	for _, e := range r.Entries {
		lines = append(lines, e.line())
	}
	return writeBrowserLines(w, lines...)
}

// browserDownloadView is one file that a page of a browser tab downloaded.
type browserDownloadView struct {
	DownloadID string `json:"download_id"`
	FileName   string `json:"file_name"`
	URL        string `json:"url,omitempty"`
	Bytes      int64  `json:"bytes"`
	Complete   bool   `json:"complete"`
	// Path is the file on the Worker that hosts the browser tab.
	Path string `json:"path,omitempty"`
}

// line returns the text form of the download: its id, its name, its size and
// state, and the URL that it came from, which a download that the Worker found
// after a restart does not have.
func (d browserDownloadView) line() string {
	state := "complete"
	if !d.Complete {
		state = "in progress"
	}
	line := fmt.Sprintf("%s %s (%d bytes, %s)", d.DownloadID, d.FileName, d.Bytes, state)
	if d.URL != "" {
		line += " from " + d.URL
	}
	return termsanitize.SingleLine(line)
}

// browserDownloadListResult is the result of `downloads`.
type browserDownloadListResult struct {
	Target    browserTargetView     `json:"target"`
	Downloads []browserDownloadView `json:"downloads"`
}

func browserDownloadListOf(resp *leapmuxv1.InspectBrowserResponse) browserDownloadListResult {
	downloads := resp.GetDownloads().GetDownloads()
	out := browserDownloadListResult{Target: browserTargetViewOf(resp.GetTarget()), Downloads: make([]browserDownloadView, 0, len(downloads))}
	for _, d := range downloads {
		out.Downloads = append(out.Downloads, browserDownloadView{
			DownloadID: d.GetDownloadId(), FileName: d.GetFileName(), URL: d.GetUrl(), Bytes: d.GetBytes(), Complete: d.GetComplete(), Path: d.GetPath(),
		})
	}
	return out
}

// find returns the download whose id is downloadID.
func (r browserDownloadListResult) find(downloadID string) (browserDownloadView, bool) {
	for _, d := range r.Downloads {
		if d.DownloadID == downloadID {
			return d, true
		}
	}
	return browserDownloadView{}, false
}

// RenderText prints the header, one line per download, and how to save one.
func (r browserDownloadListResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header()}
	if len(r.Downloads) == 0 {
		lines = append(lines, "no downloads")
	}
	for _, d := range r.Downloads {
		lines = append(lines, d.line())
	}
	if len(r.Downloads) > 0 {
		lines = append(lines, `save one with "leapmux browser downloads --save <download-id>"`)
	}
	return writeBrowserLines(w, lines...)
}

// QuietLines prints the id of each download, which --save takes.
func (r browserDownloadListResult) QuietLines() []string {
	out := make([]string, 0, len(r.Downloads))
	for _, d := range r.Downloads {
		out = append(out, d.DownloadID)
	}
	return out
}

// browserDownloadSaveResult is the result of `downloads --save`.
type browserDownloadSaveResult struct {
	Target   browserTargetView   `json:"target"`
	Download browserDownloadView `json:"download"`
	// Path is the file that the command wrote, and Bytes is its size.
	Path     string              `json:"path,omitempty"`
	Bytes    int64               `json:"bytes"`
	Artifact *artifactCLIReceipt `json:"artifact,omitempty"`
}

// RenderText prints the header and the file and/or artifact receipt.
func (r browserDownloadSaveResult) RenderText(w io.Writer) error {
	lines := []string{r.Target.header()}
	if r.Path != "" {
		lines = append(lines, termsanitize.SingleLine(fmt.Sprintf("saved %s (%d bytes) to %s", r.Download.FileName, r.Bytes, r.Path)))
	}
	if r.Artifact != nil {
		lines = append(lines, formatArtifactReceiptLine(*r.Artifact))
	}
	return writeBrowserLines(w, lines...)
}

// QuietLines prints the path of the file, or the artifact ID when published without --out.
func (r browserDownloadSaveResult) QuietLines() []string {
	return quietPathOrArtifact(r.Path, r.Artifact)
}

// browserCDPResult is the result of `cdp`: the URL of the browser tab's CDP
// endpoint, and when it stops admitting a new client.
type browserCDPResult struct {
	Target        browserTargetView `json:"target"`
	URL           string            `json:"ws_url"`
	ExpiresUnixMS int64             `json:"expires_unix_ms"`
}

func browserCDPResultOf(resp *leapmuxv1.OpenBrowserCdpEndpointResponse) browserCDPResult {
	return browserCDPResult{Target: browserTargetViewOf(resp.GetTarget()), URL: resp.GetWsUrl(), ExpiresUnixMS: resp.GetExpiresUnixMs()}
}

// RenderText prints the header, the URL on a line of its own, and when the
// URL stops admitting a client.
func (r browserCDPResult) RenderText(w io.Writer) error {
	expires := time.UnixMilli(r.ExpiresUnixMS).UTC().Format(time.RFC3339)
	return writeBrowserLines(w, r.Target.header(), termsanitize.SingleLine(r.URL),
		"The URL admits a new client until "+expires+". The endpoint closes when the user takes control.")
}

// QuietLines prints the URL alone, for a test runner to read.
func (r browserCDPResult) QuietLines() []string { return []string{r.URL} }
