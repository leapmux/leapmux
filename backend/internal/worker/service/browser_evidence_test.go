package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// inspectBrowser runs an InspectBrowser query and decodes its answer.
func inspectBrowser(t *testing.T, d *testServiceDispatcher, caller channel.Caller, req *leapmuxv1.InspectBrowserRequest) *leapmuxv1.InspectBrowserResponse {
	t.Helper()
	w := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, req)
	require.Zero(t, browserAnswerError(w).code, browserAnswerError(w).message)
	responses := w.responsesSnapshot()
	require.Len(t, responses, 1)
	var resp leapmuxv1.InspectBrowserResponse
	require.NoError(t, proto.Unmarshal(responses[0].GetPayload(), &resp))
	return &resp
}

func TestBrowserActivityQueryAndARefusedUploadInTheLog(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	seedUploadingAgent(t, svc, "agent-tab")
	registerStoredBrowserTab(t, svc, "b-log", "agent-tab")

	// The service refuses the upload before the session runs it; the log
	// still holds it, with the refusal.
	w := callBrowser(t, d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, uploadRequest("b-log", "/etc/passwd"))
	refusal := browserAnswerError(w)
	require.Equal(t, int32(codes.FailedPrecondition), refusal.code)

	resp := inspectBrowser(t, d, browserAgentCaller("agent-tab"), &leapmuxv1.InspectBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: "b-log"},
		Query:  &leapmuxv1.InspectBrowserRequest_Activity{Activity: &leapmuxv1.BrowserActivityQuery{}},
	})
	entries := resp.GetActivity().GetEntries()
	require.Len(t, entries, 1)
	assert.Equal(t, "agent-tab", entries[0].GetAgentId())
	assert.Equal(t, refusal.message, entries[0].GetResult())
	assert.Empty(t, fake.session("b-log").actions(), "the refused upload reached no page")
	assert.Equal(t, "b-log", resp.GetTarget().GetTabId())
}

func TestBrowserRecordingsQueryAndRead(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-rec", "agent-tab")
	session := openBrowserSession(t, d, fake, "b-rec")
	session.mu.Lock()
	session.recordings = []*leapmuxv1.BrowserRecording{{RecordingId: "abc123", FrameCount: 2}}
	session.mu.Unlock()

	resp := inspectBrowser(t, d, browserAgentCaller("agent-tab"), &leapmuxv1.InspectBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: "b-rec"},
		Query:  &leapmuxv1.InspectBrowserRequest_Recordings{Recordings: &leapmuxv1.BrowserRecordingsQuery{}},
	})
	require.Len(t, resp.GetRecordings().GetRecordings(), 1)
	assert.Equal(t, "abc123", resp.GetRecordings().GetRecordings()[0].GetRecordingId())

	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceReadBrowserRecordingProcedure, &leapmuxv1.ReadBrowserRecordingRequest{TabId: "b-rec", RecordingId: "abc123"})
	requireBrowserAllowed(t, w, "a user's read")
	var read leapmuxv1.ReadBrowserRecordingResponse
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &read))
	assert.True(t, read.GetEnd())

	// Another agent's read of the tab is refused before any lookup.
	w = callBrowser(t, d, browserAgentCaller("stranger"), leapmuxv1connect.WorkerBrowserServiceReadBrowserRecordingProcedure, &leapmuxv1.ReadBrowserRecordingRequest{TabId: "b-rec", RecordingId: "abc123"})
	requireBrowserCode(t, w, codes.FailedPrecondition, "ask the user to bind it to you")
	session.mu.Lock()
	assert.Equal(t, []string{"abc123"}, session.recordingReads)
	session.mu.Unlock()
}

func TestBrowserAUsersRecordStartWhileAnAgentControls(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-ctl", "agent-tab")
	start := &leapmuxv1.ActOnBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: "b-ctl"},
		Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START}},
	}
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, start)
	requireBrowserAllowed(t, w, "a user's record start")
	session := fake.session("b-ctl")
	require.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, session.Controller())
	require.Len(t, session.actions(), 1)
	assert.NotNil(t, session.actions()[0].GetRecord())
}

func TestBrowserDownloadsQueryAndRead(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-dl", "agent-tab")
	session := openBrowserSession(t, d, fake, "b-dl")
	session.mu.Lock()
	session.downloads = []*leapmuxv1.BrowserDownload{{DownloadId: "dl1", FileName: "report.pdf", Complete: true, Path: "/data/browser/downloads/b-dl/report.pdf"}}
	session.mu.Unlock()

	resp := inspectBrowser(t, d, browserAgentCaller("agent-tab"), &leapmuxv1.InspectBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: "b-dl"},
		Query:  &leapmuxv1.InspectBrowserRequest_Downloads{Downloads: &leapmuxv1.BrowserDownloadsQuery{}},
	})
	require.Len(t, resp.GetDownloads().GetDownloads(), 1)
	assert.Equal(t, "report.pdf", resp.GetDownloads().GetDownloads()[0].GetFileName())

	for _, caller := range []channel.Caller{browserUserCaller(), browserAgentCaller("agent-tab")} {
		w := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure, &leapmuxv1.ReadBrowserDownloadRequest{TabId: "b-dl", DownloadId: "dl1"})
		requireBrowserAllowed(t, w, "a read of the tab's download")
	}
	w := callBrowser(t, d, browserAgentCaller("stranger"), leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure, &leapmuxv1.ReadBrowserDownloadRequest{TabId: "b-dl", DownloadId: "dl1"})
	requireBrowserCode(t, w, codes.FailedPrecondition, "ask the user to bind it to you")
	session.mu.Lock()
	assert.Equal(t, []string{"dl1", "dl1"}, session.downloadReads, "the stranger's read reached no session")
	session.mu.Unlock()
}

func TestBrowserProvideFilesNeedsTheUsersControl(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-files", "agent-tab")
	req := &leapmuxv1.ProvideBrowserFilesRequest{TabId: "b-files", ChooserId: "chooser1", Files: []*leapmuxv1.BrowserProvidedFile{{FileName: "a.txt", Data: []byte("x")}}}

	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure, req)
	requireBrowserCode(t, w, codes.FailedPrecondition, "take control first")
	session := fake.session("b-files")
	session.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	w = callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure, req)
	requireBrowserAllowed(t, w, "the user's files")
	session.mu.Lock()
	require.Len(t, session.provided, 1)
	assert.Equal(t, "chooser1", session.provided[0].GetChooserId())
	session.mu.Unlock()
	fake.mu.Lock()
	assert.Zero(t, fake.holds, "the call released its hold")
	fake.mu.Unlock()
}

// An agent may not close its own tab while a recording that the user started
// runs in it: through the inspections, and through a direct CloseTab that
// states any kind, since the refusal reads the stored kind.
func TestBrowserCloseIsRefusedWhileTheUserRecords(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-mine", "agent-tab")
	session := openBrowserSession(t, d, fake, "b-mine")
	session.setUserRecording(true)
	agent := browserAgentCaller("agent-tab")

	w := newTestWriter()
	dispatchBrowserCaller(d, agent, leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure, &leapmuxv1.InspectLastTabCloseRequest{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: "b-mine"}}, w)
	assert.Equal(t, errUserRecordingBrowserTab, requireRejection(t, w, codes.FailedPrecondition).message)
	w = newTestWriter()
	dispatchBrowserCaller(d, agent, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: "b-mine"}}}, w)
	assert.Equal(t, errUserRecordingBrowserTab, requireRejection(t, w, codes.FailedPrecondition).message)
	for _, tabType := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_BROWSER, leapmuxv1.TabType_TAB_TYPE_FILE} {
		w = newTestWriter()
		dispatchBrowserCaller(d, agent, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-mine", tabType), w)
		assert.Equal(t, errUserRecordingBrowserTab, requireRejection(t, w, codes.FailedPrecondition).message, "a close that states %s", tabType)
	}
	_, err := svc.TabPayloads.Get(t.Context(), "user-1", "b-mine")
	require.NoError(t, err, "a refused close keeps the tab")
	closed, _ := fake.calls()
	assert.Empty(t, closed)

	// The user's own close is never refused for it.
	w = newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure, &leapmuxv1.InspectLastTabCloseRequest{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: "b-mine"}}, w)
	requireNoRejection(t, w)

	// Once the recording stops, the owner closes its tab.
	session.setUserRecording(false)
	w = newTestWriter()
	dispatchBrowserCaller(d, agent, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest("b-mine", leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	requireNoRejection(t, w)
}
