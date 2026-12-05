package browser

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// answerFillCalls makes the fake browser answer a fill of any element as a
// text field does: the ref resolves, the element takes text, and the text
// goes in.
func answerFillCalls(server *fakeCDPServer) {
	server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-1"}}, nil
	})
	server.hook("Runtime.callFunctionOn", func(params json.RawMessage) (any, error) {
		var p struct {
			FunctionDeclaration string `json:"functionDeclaration"`
		}
		_ = json.Unmarshal(params, &p)
		if strings.Contains(p.FunctionDeclaration, "isContentEditable") {
			return map[string]any{"result": map[string]any{"type": "string", "value": "ok"}}, nil
		}
		return map[string]any{"result": map[string]any{"type": "undefined"}}, nil
	})
}

// assignRef issues a ref on the session's active page, as a snapshot does.
func assignRef(t *testing.T, s *Session, role, name string, backend int64) string {
	t.Helper()
	p := pageOf(t, s, "")
	s.mu.Lock()
	node := NodeRef{PageID: p.id, SessionID: p.sessionID, FrameID: p.mainFrameID, LoaderID: p.frames[p.mainFrameID], BackendNodeID: cdp.BackendNodeID(backend), Role: role, Name: name}
	s.mu.Unlock()
	return s.refs.Assign(node)
}

func fillRequest(ref, text string) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{
		Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: ref}},
		Text:    text,
	}}}
}

func activityEntries(t *testing.T, s *Session, limit int32) []*leapmuxv1.BrowserActivityEntry {
	t.Helper()
	result, err := s.Activity(&leapmuxv1.BrowserActivityQuery{Limit: limit})
	require.NoError(t, err)
	return result.GetEntries()
}

func TestActivityCapsTheExcerptOfAnApprovalOutcome(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-approval-limit", "agent-tab")
	s.mu.Lock()
	s.logApprovalLocked(&leapmuxv1.BrowserApproval{
		Kind:    leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE,
		AgentId: "agent-tab",
		Origin:  "https://" + strings.Repeat("x", activityExcerptBytes) + ".test",
	}, approvalOutcome{err: errors.New(strings.Repeat("한", activityExcerptBytes))})
	s.mu.Unlock()

	out, err := s.Activity(&leapmuxv1.BrowserActivityQuery{})
	require.NoError(t, err)
	require.Len(t, out.GetEntries(), 1)
	entry := out.GetEntries()[0]
	assert.LessOrEqual(t, len(entry.GetOrigin()), activityExcerptBytes)
	assert.LessOrEqual(t, len(entry.GetResult()), activityExcerptBytes)
	assert.True(t, strings.HasSuffix(entry.GetOrigin(), "…"))
	assert.True(t, strings.HasSuffix(entry.GetResult(), "…"))
	_, err = proto.Marshal(out)
	require.NoError(t, err)
}

func TestActivityFitsAllRetainedEntriesInOneReply(t *testing.T) {
	t.Parallel()
	fixture := newSessionFixture(t, nil)
	session := fixture.session("tab-activity", "agent-tab")
	text := strings.Repeat("🙂", 3000)
	for range maxActivityEntries + 1 {
		session.finishActivity(&leapmuxv1.BrowserActivityEntry{
			AgentId: "agent-tab",
			Verb:    "click",
			Origin:  "https://example.test/" + text,
			Ref:     text,
			Element: text,
		}, errors.New(text))
	}

	result, err := session.Activity(&leapmuxv1.BrowserActivityQuery{Limit: maxActivityEntries})
	require.NoError(t, err)
	entries := result.GetEntries()
	require.Len(t, entries, maxActivityEntries)
	assert.Equal(t, uint64(2), entries[0].GetSeq())
	assert.True(t, strings.HasSuffix(entries[0].GetElement(), "…"))
	assert.Equal(t, uint64(maxActivityEntries+1), entries[len(entries)-1].GetSeq())
	reply := &leapmuxv1.InspectBrowserResponse{Result: &leapmuxv1.InspectBrowserResponse_Activity{Activity: result}}
	_, err = proto.Marshal(reply)
	require.NoError(t, err)
	assert.Less(t, proto.Size(reply), contracts.MaxMessageSize)
}

func TestActivityRecordsAnAgentsFillThatChangesNoOtherState(t *testing.T) {
	t.Parallel()
	// The real clock: the fill's wait for its effects runs on timers.
	f := newSessionFixture(t, nil)
	answerFillCalls(f.server)
	s := f.session("tab-activity", "agent-tab")
	f.open(s)
	// An app origin: a write on any other page waits for the user's approval
	// (trust.go).
	const appURL = "http://localhost:5173/settings"
	require.NoError(t, s.Navigate(t.Context(), "", appURL))
	// The fake commits and loads the page after its answer; a ref of the
	// page before the commit would be stale, and a load that ends during the
	// fill would change the page's state.
	eventually(t, "the page to load", func() bool {
		for _, page := range s.State().GetPages() {
			if page.GetUrl() == appURL && !page.GetLoading() {
				return true
			}
		}
		return false
	})
	ref := assignRef(t, s, "textbox", "Email", 7)
	before := s.State()
	require.Zero(t, before.GetActivitySeq())

	changes, unsubscribe := s.Subscribe()
	defer unsubscribe()
	calledAt := time.Now().UnixMilli()
	_, err := s.Act(t.Context(), Actor{AgentTabID: "agent-tab"}, fillRequest(ref, "ada@example.com"), ActionOptions{})
	require.NoError(t, err)

	after := s.State()
	assert.Equal(t, uint64(1), after.GetActivitySeq(), "the entry raises activity_seq")
	assert.Equal(t, before.GetPages(), after.GetPages(), "the fill changed no page")
	assert.Equal(t, before.GetController(), after.GetController(), "the fill changed no controller")
	select {
	case <-changes:
	default:
		t.Fatal("the new entry published no state change, so no WatchBrowser stream sees the new activity_seq")
	}

	entries := activityEntries(t, s, 0)
	require.Len(t, entries, 1)
	assert.GreaterOrEqual(t, entries[0].GetTimeUnixMs(), calledAt)
	assert.Equal(t, &leapmuxv1.BrowserActivityEntry{
		Seq:        1,
		TimeUnixMs: entries[0].GetTimeUnixMs(),
		AgentId:    "agent-tab",
		Verb:       "fill",
		Origin:     "http://localhost:5173",
		Ref:        ref,
		Element:    `textbox "Email"`,
		Result:     activityOK,
	}, entries[0])
}

func TestActivityRecordsEachRefusalAndError(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-refusals", "agent-tab")
	f.open(s)
	owner := Actor{AgentTabID: "agent-tab"}

	// The controller refuses the owner.
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	_, err := s.Act(t.Context(), owner, navigate("https://example.com/x"), ActionOptions{})
	requireActionRefused(t, err, msgUserControls)
	// The ownership refuses another agent, which the log names.
	_, err = s.Act(t.Context(), Actor{AgentTabID: "stranger"}, navigate(AboutBlank), ActionOptions{})
	requireActionRefused(t, err, msgOtherAgent)
	// An argument error.
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	_, err = s.Act(t.Context(), owner, navigate("javascript:alert(1)"), ActionOptions{})
	require.Error(t, err)
	// A stale ref: an action that runs and fails.
	_, err = s.Act(t.Context(), owner, fillRequest("e999", "x"), ActionOptions{})
	require.Error(t, err)

	entries := activityEntries(t, s, 0)
	require.Len(t, entries, 4)
	assert.Equal(t, "goto", entries[0].GetVerb())
	assert.Equal(t, "https://example.com", entries[0].GetOrigin(), "a navigation logs the origin that it goes to")
	assert.Equal(t, msgUserControls, entries[0].GetResult())
	assert.Equal(t, "stranger", entries[1].GetAgentId())
	assert.Equal(t, msgOtherAgent, entries[1].GetResult())
	assert.Empty(t, entries[2].GetOrigin(), "a URL with no host has no origin")
	assert.Contains(t, entries[2].GetResult(), "javascript:")
	assert.Equal(t, "e999", entries[3].GetRef())
	assert.Empty(t, entries[3].GetElement(), "an unknown ref has no role and name")
	assert.Contains(t, entries[3].GetResult(), "unknown")
	for i, e := range entries {
		assert.Equal(t, uint64(i+1), e.GetSeq())
	}
	assert.Equal(t, uint64(4), s.State().GetActivitySeq())
}

func TestActivityLogsNoUserAction(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-user", "")
	f.open(s)
	_, err := s.Act(t.Context(), Actor{User: true}, navigate(AboutBlank), ActionOptions{})
	require.NoError(t, err)
	s.LogRefusal(Actor{User: true}, navigate(AboutBlank), errors.New("refused"))
	assert.Empty(t, activityEntries(t, s, 0))
	assert.Zero(t, s.State().GetActivitySeq())
}

func TestActivityLogRefusalRecordsAnActionThatNeverRan(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	clock.Set(time.Date(2026, 12, 4, 10, 42, 5, 0, time.UTC))
	f := newSessionFixture(t, clock)
	s := f.session("tab-upload", "agent-tab")
	upload := &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Upload{Upload: &leapmuxv1.BrowserUploadAction{
		Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "input[type=file]"}},
		Paths:   []string{"/etc/passwd"},
	}}}
	s.LogRefusal(Actor{AgentTabID: "agent-tab"}, upload, &RefusedError{Message: "/etc/passwd is outside the working directory"})
	entries := activityEntries(t, s, 0)
	require.Len(t, entries, 1)
	assert.Equal(t, "upload", entries[0].GetVerb())
	assert.Equal(t, "css=input[type=file]", entries[0].GetElement())
	assert.Equal(t, AboutBlank, entries[0].GetOrigin(), "a session with no page acts at its stored URL")
	assert.Equal(t, "/etc/passwd is outside the working directory", entries[0].GetResult())
	assert.Equal(t, clock.Now().UnixMilli(), entries[0].GetTimeUnixMs(), "the time comes from the manager's clock")
}

func TestActivityLogKeepsTheNewestEntries(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-many", "agent-tab")
	agent := Actor{AgentTabID: "agent-tab"}
	for range maxActivityEntries + 1 {
		s.LogRefusal(agent, navigate(AboutBlank), errors.New("refused"))
	}
	all := activityEntries(t, s, maxActivityLimit)
	require.Len(t, all, maxActivityEntries)
	assert.Equal(t, uint64(2), all[0].GetSeq(), "the oldest entry left")
	assert.Equal(t, uint64(maxActivityEntries+1), all[len(all)-1].GetSeq(), "the newest entry is last")
	assert.Equal(t, uint64(maxActivityEntries+1), s.State().GetActivitySeq())

	newest := activityEntries(t, s, 0)
	require.Len(t, newest, defaultActivityLimit, "0 selects 50")
	assert.Equal(t, uint64(maxActivityEntries+1), newest[len(newest)-1].GetSeq())
	assert.Equal(t, uint64(maxActivityEntries+1-defaultActivityLimit+1), newest[0].GetSeq())

	one := activityEntries(t, s, 1)
	require.Len(t, one, 1)
	assert.Equal(t, uint64(maxActivityEntries+1), one[0].GetSeq())

	for _, limit := range []int32{-1, maxActivityLimit + 1} {
		_, err := s.Activity(&leapmuxv1.BrowserActivityQuery{Limit: limit})
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "limit %d", limit)
	}
}

func TestActivityLogLastsUntilTheSessionCloses(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-lasting", "agent-tab")
	f.open(s)
	s.LogRefusal(Actor{AgentTabID: "agent-tab"}, navigate(AboutBlank), errors.New("refused"))
	s.suspend("")
	assert.Len(t, activityEntries(t, s, 0), 1, "a suspend keeps the log")

	f.m.CloseSession(s.UserID(), "tab-lasting")
	again := f.session("tab-lasting", "agent-tab")
	assert.Empty(t, activityEntries(t, again, 0), "a closed session's log goes with it")
}

func TestActivityVerbs(t *testing.T) {
	t.Parallel()
	ref := &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: "e1"}}
	for _, tc := range []struct {
		req  *leapmuxv1.ActOnBrowserRequest
		verb string
	}{
		{navigate(AboutBlank), "goto"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_History{History: leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK}}, "back"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_History{History: leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD}}, "forward"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_History{History: leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_RELOAD}}, "reload"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: ref}}}, "click"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: ref, ClickCount: 2}}}, "dblclick"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Hover{Hover: &leapmuxv1.BrowserPointerAction{Locator: ref}}}, "hover"},
		{fillRequest("e1", "x"), "fill"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Text: "x"}}}, "type"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Keys: "Enter"}}}, "press"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Select{Select: &leapmuxv1.BrowserSelectAction{Locator: ref}}}, "select"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Check{Check: &leapmuxv1.BrowserCheckAction{Locator: ref, Checked: true}}}, "check"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Check{Check: &leapmuxv1.BrowserCheckAction{Locator: ref}}}, "uncheck"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Scroll{Scroll: &leapmuxv1.BrowserScrollAction{}}}, "scroll"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{}}}, "drag"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Upload{Upload: &leapmuxv1.BrowserUploadAction{}}}, "upload"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{Accept: true}}}, "dialog accept"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{}}}, "dialog dismiss"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "1"}}}, "eval"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW}}}, "page new"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE}}}, "page close"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{}}}, "viewport"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_SelectPopup{SelectPopup: &leapmuxv1.BrowserSelectPopupAnswer{}}}, "select popup"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Handoff{Handoff: &leapmuxv1.BrowserHandoff{Message: "sign in"}}}, "handoff"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START}}}, "record start"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP}}}, "record stop"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{Operation: leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW}}}, "window show"},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{Operation: leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_HIDE}}}, "window hide"},
		{&leapmuxv1.ActOnBrowserRequest{}, "unknown"},
	} {
		assert.Equal(t, tc.verb, ActionVerb(tc.req), "request %v", tc.req)
	}

	// Every case of the action has a verb of its own, so a new action cannot
	// reach the log as "unknown".
	action := (&leapmuxv1.ActOnBrowserRequest{}).ProtoReflect().Descriptor().Oneofs().ByName("action")
	for i := range action.Fields().Len() {
		field := action.Fields().Get(i)
		req := &leapmuxv1.ActOnBrowserRequest{}
		m := req.ProtoReflect()
		m.Set(field, m.NewField(field))
		require.NotNil(t, req.GetAction(), "the case %s is set", field.Name())
		assert.NotEqual(t, "unknown", ActionVerb(req), "the action %s has no verb", field.Name())
	}
}

// Each read of a page is named by its CLI command, which an OPEN approval
// shows the user as the waiting call.
func TestInspectVerbNamesTheCommandOfEachQuery(t *testing.T) {
	t.Parallel()
	read := func(field leapmuxv1.BrowserReadField) *leapmuxv1.InspectBrowserRequest {
		return &leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Read{Read: &leapmuxv1.BrowserReadQuery{Ref: "e5", Field: field}}}
	}
	for _, tc := range []struct {
		req  *leapmuxv1.InspectBrowserRequest
		verb string
	}{
		{&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Snapshot{Snapshot: &leapmuxv1.BrowserSnapshotQuery{}}}, "snapshot"},
		{&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Find{Find: &leapmuxv1.BrowserFindQuery{Text: "Save"}}}, "find"},
		{&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}}}, "screenshot"},
		{&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Console{Console: &leapmuxv1.BrowserConsoleQuery{}}}, "console"},
		{&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_NetworkList{NetworkList: &leapmuxv1.BrowserNetworkListQuery{}}}, "network list"},
		{&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_NetworkGet{NetworkGet: &leapmuxv1.BrowserNetworkGetQuery{}}}, "network show"},
		{read(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_TEXT), "get text"},
		{read(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE), "get value"},
		{read(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE), "get attr"},
		{read(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_BOX), "get box"},
		{read(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_SELECTION), "get selection"},
		{read(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VISIBLE), "is visible"},
		{read(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ENABLED), "is enabled"},
		{read(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_CHECKED), "is checked"},
		{read(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_UNSPECIFIED), "get"},
		{&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Picks{Picks: &leapmuxv1.BrowserPicksQuery{}}}, "picks"},
		{&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Activity{Activity: &leapmuxv1.BrowserActivityQuery{}}}, "log"},
		{&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Downloads{Downloads: &leapmuxv1.BrowserDownloadsQuery{}}}, "downloads"},
		{&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Recordings{Recordings: &leapmuxv1.BrowserRecordingsQuery{}}}, "record list"},
		{&leapmuxv1.InspectBrowserRequest{}, "read the page"},
	} {
		assert.Equal(t, tc.verb, InspectVerb(tc.req), "request %v", tc.req)
	}
	// Every case of the query names its own command, so a new query cannot
	// reach the user as the generic words.
	cases := (&leapmuxv1.InspectBrowserRequest{}).ProtoReflect().Descriptor().Oneofs().ByName("query").Fields()
	assert.Equal(t, 11, cases.Len(), "a new query needs its verb in InspectVerb and a row above")
}

func TestActivityDescribesTheTarget(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-describe", "agent-tab")
	f.open(s)
	save := assignRef(t, s, "button", `Save "now"`, 3)
	trash := assignRef(t, s, "listitem", "Trash", 4)
	unnamed := assignRef(t, s, "textbox", "", 5)
	refLoc := func(ref string) *leapmuxv1.BrowserLocator {
		return &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: ref}}
	}

	for _, tc := range []struct {
		loc     *leapmuxv1.BrowserLocator
		ref     string
		element string
	}{
		{refLoc(save), save, `button "Save \"now\""`},
		{refLoc("@" + save), save, `button "Save \"now\""`},
		{refLoc(unnamed), unnamed, "textbox"},
		{refLoc("e999"), "e999", ""},
		{&leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "button.save"}}, "", "css=button.save"},
		{&leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 10, Y: 20.5}}}, "", "10,20.5"},
		{nil, "", ""},
	} {
		ref, element := s.describeLocator(tc.loc)
		assert.Equal(t, tc.ref, ref, "locator %v", tc.loc)
		assert.Equal(t, tc.element, element, "locator %v", tc.loc)
	}

	ref, element := s.describeTarget(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{From: refLoc(save), To: refLoc(trash)}}})
	assert.Equal(t, save, ref)
	assert.Equal(t, `button "Save \"now\"" → listitem "Trash"`, element)
	ref, element = s.describeTarget(navigate(AboutBlank))
	assert.Empty(t, ref)
	assert.Empty(t, element, "a navigation targets no element")
}

func TestActivityURLOrigin(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"https://GitHub.com/leapmux/leapmux?q=1": "https://github.com",
		"http://localhost:5173/settings":         "http://localhost:5173",
		AboutBlank:                               AboutBlank,
		"javascript:alert(1)":                    "",
		"":                                       "",
		"://bad":                                 "",
	} {
		assert.Equal(t, want, urlOrigin(raw), "URL %q", raw)
	}
}

// The log states the origin that an action acts at: the destination of a
// navigation or of a new page, else the page that the action targets, else
// the active page, and the session's stored URL while it has no page.
func TestActivityLogsTheOriginThatAnActionActsAt(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, err := f.m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-origin", URL: "https://stored.example/x?token=1", OwnerTabID: "agent-tab"})
	require.NoError(t, err)
	agent := Actor{AgentTabID: "agent-tab"}
	refused := errors.New("refused")
	newPage := func(url string) *leapmuxv1.ActOnBrowserRequest {
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW, Url: url}}}
	}
	clickOn := func(pageID string) *leapmuxv1.ActOnBrowserRequest {
		return &leapmuxv1.ActOnBrowserRequest{
			Target: &leapmuxv1.BrowserTarget{PageId: pageID},
			Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "#save"}}}},
		}
	}
	lastOrigin := func() string {
		t.Helper()
		entries := activityEntries(t, s, 1)
		require.Len(t, entries, 1)
		return entries[0].GetOrigin()
	}

	s.LogRefusal(agent, clickOn(""), refused)
	assert.Equal(t, "https://stored.example", lastOrigin(), "a session with no page acts at its stored URL")
	s.LogRefusal(agent, newPage(""), refused)
	assert.Equal(t, AboutBlank, lastOrigin(), "a new page with no URL opens about:blank")
	s.LogRefusal(agent, newPage("https://Docs.Example.com/a?token=1"), refused)
	assert.Equal(t, "https://docs.example.com", lastOrigin(), "a new page acts at its own URL")
	s.LogRefusal(agent, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE}}}, refused)
	assert.Equal(t, "https://stored.example", lastOrigin(), "a page close acts at the page that it closes")

	f.open(s)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	_, err = s.Act(t.Context(), Actor{User: true}, navigate("http://localhost:5173/first"), ActionOptions{})
	require.NoError(t, err)
	_, err = s.Act(t.Context(), Actor{User: true}, newPage("http://localhost:4000/second"), ActionOptions{})
	require.NoError(t, err)
	require.Equal(t, "p2", s.ActivePageID())
	eventually(t, "both pages to commit", func() bool {
		return pageOf(t, s, "p1").URL() == "http://localhost:5173/first" && pageOf(t, s, "p2").URL() == "http://localhost:4000/second"
	})
	s.LogRefusal(agent, clickOn("p1"), refused)
	assert.Equal(t, "http://localhost:5173", lastOrigin(), "an action acts at the page that it targets")
	s.LogRefusal(agent, clickOn(""), refused)
	assert.Equal(t, "http://localhost:4000", lastOrigin(), "an action with no page acts at the active page")
}

// Each action that takes a locator states its element in the log.
func TestActivityRecordsDragOriginsInTargetOrder(t *testing.T) {
	t.Parallel()
	entry := &leapmuxv1.BrowserActivityEntry{Origin: "https://top.test"}
	recordActivityFrameOrigins(entry, []reachedFrame{
		{origin: "https://source.test"},
		{origin: "https://source.test"},
		{origin: "https://destination.test"},
	})
	assert.Equal(t, "https://source.test, https://destination.test", entry.GetOrigin())
}

func TestActivityDescribesTheTargetOfEachActionWithALocator(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-targets", "agent-tab")
	css := &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "#x"}}
	for name, req := range map[string]*leapmuxv1.ActOnBrowserRequest{
		"click":  {Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: css}}},
		"hover":  {Action: &leapmuxv1.ActOnBrowserRequest_Hover{Hover: &leapmuxv1.BrowserPointerAction{Locator: css}}},
		"fill":   {Action: &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: css}}},
		"type":   {Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Locator: css}}},
		"press":  {Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Locator: css}}},
		"select": {Action: &leapmuxv1.ActOnBrowserRequest_Select{Select: &leapmuxv1.BrowserSelectAction{Locator: css}}},
		"check":  {Action: &leapmuxv1.ActOnBrowserRequest_Check{Check: &leapmuxv1.BrowserCheckAction{Locator: css}}},
		"scroll": {Action: &leapmuxv1.ActOnBrowserRequest_Scroll{Scroll: &leapmuxv1.BrowserScrollAction{Locator: css}}},
		"upload": {Action: &leapmuxv1.ActOnBrowserRequest_Upload{Upload: &leapmuxv1.BrowserUploadAction{Locator: css}}},
		"eval":   {Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Element: css}}},
	} {
		ref, element := s.describeTarget(req)
		assert.Empty(t, ref, name)
		assert.Equal(t, "css=#x", element, name)
	}

	// A drag whose elements have no role and name keeps the ref, and states
	// no element.
	drag := func(from, to *leapmuxv1.BrowserLocator) *leapmuxv1.ActOnBrowserRequest {
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{From: from, To: to}}}
	}
	ref, element := s.describeTarget(drag(&leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: "e8"}}, nil))
	assert.Equal(t, "e8", ref)
	assert.Empty(t, element)
	ref, element = s.describeTarget(drag(nil, nil))
	assert.Empty(t, ref)
	assert.Empty(t, element)
	ref, element = s.describeTarget(drag(css, &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 1, Y: 2}}}))
	assert.Empty(t, ref)
	assert.Equal(t, "css=#x → 1,2", element)
}
