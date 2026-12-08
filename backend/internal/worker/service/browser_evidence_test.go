package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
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

	request := &leapmuxv1.ReadBrowserRecordingRequest{TabId: "b-rec", RecordingId: "abc123"}
	method := leapmuxv1connect.WorkerBrowserServiceReadBrowserRecordingProcedure
	requireNoRejection(t, callBrowser(t, d, browserAgentCaller("other-agent"), method, request))
	foreign := channel.NewCaller(userid.MustNew("another-user"), mustScopes("browser:read"))
	requireBrowserCode(t, callBrowser(t, d, foreign, method, request), codes.PermissionDenied, workerOwnerDenial)
	session.mu.Lock()
	assert.Equal(t, []string{"abc123", "abc123"}, session.recordingReads)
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

	for _, caller := range []channel.Caller{browserUserCaller(), browserAgentCaller("agent-tab"), browserAgentCaller("other-agent")} {
		w := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure, &leapmuxv1.ReadBrowserDownloadRequest{TabId: "b-dl", DownloadId: "dl1"})
		requireBrowserAllowed(t, w, "a read of the tab's download")
	}
	foreign := channel.NewCaller(userid.MustNew("another-user"), mustScopes("browser:read"))
	w := callBrowser(t, d, foreign, leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure, &leapmuxv1.ReadBrowserDownloadRequest{TabId: "b-dl", DownloadId: "dl1"})
	requireBrowserCode(t, w, codes.PermissionDenied, workerOwnerDenial)
	session.mu.Lock()
	assert.Equal(t, []string{"dl1", "dl1", "dl1"}, session.downloadReads)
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

func TestBrowserCloseStopsAnActiveUserRecording(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-mine"
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	session := openBrowserSession(t, d, fake, tabID)
	session.setUserRecording(true)
	agent := browserAgentCaller("agent-tab")
	check := callBrowser(t, d, agent, leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure, &leapmuxv1.CheckBrowserCloseRequest{TabIds: []string{tabID}})
	requireNoRejection(t, check)
	assert.True(t, session.UserIsRecording(), "close check leaves recording active")

	// A close carrying the wrong tab kind is refused and leaves the active
	// session and recording intact.
	wrongKind := callBrowser(t, d, agent, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_FILE))
	requireRejection(t, wrongKind, codes.FailedPrecondition)
	assert.NotNil(t, fake.session(tabID))
	assert.True(t, session.UserIsRecording())

	closed := callBrowser(t, d, agent, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
	requireNoRejection(t, closed)
	assert.Nil(t, fake.session(tabID))
	assert.False(t, session.UserIsRecording())
	_, err := svc.TabPayloads.Get(t.Context(), "user-1", tabID)
	require.ErrorIs(t, err, ErrTabPayloadNotFound)
}

func TestProvideBrowserFilesArtifactFiles(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-art", "agent-tab")
	session := openBrowserSession(t, d, fake, "b-art")
	session.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	session.mu.Lock()
	session.state.FileChooser = &leapmuxv1.BrowserFileChooser{ChooserId: "c1", Multiple: true}
	session.mu.Unlock()

	direct := channel.NewCaller(svc.RegisteredBy(), mustScopes("browser:read browser:write artifact:read artifact:write"))
	direct.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	pubProc := leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure
	provideProc := leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure

	// Publish two PNG artifacts with identical filename and one markdown artifact with slash/colon in title.
	pngBytes := testPNGBytes(t, 8, 8)
	var a1, a2, a3 leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, d, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "p-1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
		Title: "Shot 1", FileName: "screenshot.png", Source: pngBytes,
	}, &a1)
	callArtifactRPC(t, d, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "p-2", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
		Title: "Shot 2", FileName: "screenshot.png", Source: pngBytes,
	}, &a2)
	callArtifactRPC(t, d, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "p-3", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
		Title: "Auth / Login: v1", Source: []byte("# Login notes"),
	}, &a3)

	// Happy path: direct user attaches all 3 artifacts; duplicate names deduplicated, title sanitized.
	w := callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId:     "b-art",
		ChooserId: "c1",
		ArtifactFiles: []*leapmuxv1.BrowserProvidedArtifactFile{
			{ArtifactId: a1.GetRevision().GetRef().GetArtifactId(), RevisionId: a1.GetRevision().GetRef().GetRevisionId()},
			{ArtifactId: a2.GetRevision().GetRef().GetArtifactId(), RevisionId: a2.GetRevision().GetRef().GetRevisionId()},
			{ArtifactId: a3.GetRevision().GetRef().GetArtifactId(), RevisionId: a3.GetRevision().GetRef().GetRevisionId()},
		},
	})
	requireBrowserAllowed(t, w, "direct user artifact upload")
	session.mu.Lock()
	provided := append([]*leapmuxv1.ProvideBrowserFilesRequest(nil), session.provided...)
	session.mu.Unlock()
	require.Len(t, provided, 1)
	gotFiles := provided[0].GetFiles()
	require.Len(t, gotFiles, 3)
	assert.Equal(t, "screenshot.png", gotFiles[0].GetFileName())
	assert.Equal(t, pngBytes, gotFiles[0].GetData())
	assert.Equal(t, "screenshot (1).png", gotFiles[1].GetFileName())
	assert.Equal(t, pngBytes, gotFiles[1].GetData())
	assert.Contains(t, gotFiles[2].GetFileName(), ".md")
	assert.Equal(t, []byte("# Login notes"), gotFiles[2].GetData())

	oneArt := []*leapmuxv1.BrowserProvidedArtifactFile{
		{ArtifactId: a1.GetRevision().GetRef().GetArtifactId(), RevisionId: a1.GetRevision().GetRef().GetRevisionId()},
	}

	// Negative: missing SCOPE_ARTIFACT_READ -> PermissionDenied.
	noArtRead := channel.NewCaller(svc.RegisteredBy(), mustScopes("browser:read browser:write"))
	noArtRead.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	w = callBrowser(t, d, noArtRead, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1", ArtifactFiles: oneArt,
	})
	requireRejection(t, w, codes.PermissionDenied)

	// Negative: local IPC caller -> PermissionDenied.
	localCaller := channel.LocalIPCCaller(svc.RegisteredBy())
	w = callBrowser(t, d, localCaller, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1", ArtifactFiles: oneArt,
	})
	requireRejection(t, w, codes.PermissionDenied)

	// Negative: relayed caller -> PermissionDenied.
	relayed := channel.NewCaller(svc.RegisteredBy(), mustScopes("browser:read browser:write artifact:read"))
	relayed.RelayWorkerID = "worker-other"
	relayed.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	w = callBrowser(t, d, relayed, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1", ArtifactFiles: oneArt,
	})
	requireRejection(t, w, codes.PermissionDenied)

	// Negative: agent caller -> PermissionDenied.
	w = callBrowser(t, d, browserAgentCaller("agent-tab"), provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1", ArtifactFiles: oneArt,
	})
	requireRejection(t, w, codes.PermissionDenied)

	// Negative: nonexistent artifact -> NotFound.
	w = callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1",
		ArtifactFiles: []*leapmuxv1.BrowserProvidedArtifactFile{{ArtifactId: "other-owner-art", RevisionId: "other-rev"}},
	})
	requireRejection(t, w, codes.NotFound)

	// Negative: existing artifact owned by a different user -> NotFound.
	var otherOwnerArt leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, d, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "p-other-owner", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
		Title: "Other User Secret", Source: []byte("# secret"),
	}, &otherOwnerArt)
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE artifact_families SET owner_user_id = ? WHERE id = ?", "other-user", otherOwnerArt.GetRevision().GetRef().GetArtifactId())
	require.NoError(t, err)
	w = callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1",
		ArtifactFiles: []*leapmuxv1.BrowserProvidedArtifactFile{{
			ArtifactId: otherOwnerArt.GetRevision().GetRef().GetArtifactId(),
			RevisionId: otherOwnerArt.GetRevision().GetRef().GetRevisionId(),
		}},
	})
	requireRejection(t, w, codes.NotFound)

	// Negative: artifact written by an archived agent -> PermissionDenied.
	seedUploadingAgent(t, svc, "arch-agent")
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET workspace_archived = 1 WHERE id = ?", "arch-agent")
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE artifact_families SET author_agent_id = ? WHERE id = ?", "arch-agent", a1.GetRevision().GetRef().GetArtifactId())
	require.NoError(t, err)
	w = callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1", ArtifactFiles: oneArt,
	})
	requireRejection(t, w, codes.PermissionDenied)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE artifact_families SET author_agent_id = '' WHERE id = ?", a1.GetRevision().GetRef().GetArtifactId())
	require.NoError(t, err)

	// Negative: unsafe explicit file_name override -> InvalidArgument.
	w = callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1",
		ArtifactFiles: []*leapmuxv1.BrowserProvidedArtifactFile{
			{ArtifactId: a1.GetRevision().GetRef().GetArtifactId(), RevisionId: a1.GetRevision().GetRef().GetRevisionId(), FileName: "../evil.png"},
		},
	})
	requireRejection(t, w, codes.InvalidArgument)

	// Negative: > BrowserProvidedFilesMax combined files -> InvalidArgument.
	tooMany := make([]*leapmuxv1.BrowserProvidedArtifactFile, contracts.BrowserProvidedFilesMax+1)
	for i := range tooMany {
		tooMany[i] = oneArt[0]
	}
	w = callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1", ArtifactFiles: tooMany,
	})
	requireRejection(t, w, codes.InvalidArgument)

	// Negative: > BrowserProvidedBytesMax combined bytes -> InvalidArgument before snapshot decode.
	w = callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1",
		Files:         []*leapmuxv1.BrowserProvidedFile{{FileName: "big.bin", Data: make([]byte, contracts.BrowserProvidedBytesMax)}},
		ArtifactFiles: oneArt,
	})
	requireRejection(t, w, codes.InvalidArgument)

	// Negative: BROWSER_CONTROLLER_AGENT -> FailedPrecondition.
	session.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	w = callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1", ArtifactFiles: oneArt,
	})
	requireBrowserCode(t, w, codes.FailedPrecondition, "take control first")

	// Pre-SQLite rejections: nonexistent artifact must NOT produce NotFound when
	// chooser_id, controller, chooser state, or explicit file names fail first.
	missingArt := []*leapmuxv1.BrowserProvidedArtifactFile{
		{ArtifactId: "nonexistent-before-read", RevisionId: "nonexistent-rev"},
	}
	w = callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1", ArtifactFiles: missingArt,
	})
	requireBrowserCode(t, w, codes.FailedPrecondition, "take control first")

	session.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	w = callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "", ArtifactFiles: missingArt,
	})
	requireRejection(t, w, codes.InvalidArgument)

	w = callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "wrong-chooser", ArtifactFiles: missingArt,
	})
	requireRejection(t, w, codes.InvalidArgument)

	session.mu.Lock()
	session.state.FileChooser = &leapmuxv1.BrowserFileChooser{ChooserId: "c-single", Multiple: false}
	session.mu.Unlock()
	w = callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c-single",
		Files:         []*leapmuxv1.BrowserProvidedFile{{FileName: "inline.txt", Data: []byte("a")}},
		ArtifactFiles: missingArt,
	})
	requireRejection(t, w, codes.InvalidArgument)

	session.mu.Lock()
	session.state.FileChooser = &leapmuxv1.BrowserFileChooser{ChooserId: "c1", Multiple: true}
	session.mu.Unlock()
	w = callBrowser(t, d, direct, provideProc, &leapmuxv1.ProvideBrowserFilesRequest{
		TabId: "b-art", ChooserId: "c1",
		Files: []*leapmuxv1.BrowserProvidedFile{{FileName: "dup.png", Data: []byte("a")}},
		ArtifactFiles: []*leapmuxv1.BrowserProvidedArtifactFile{
			{ArtifactId: "nonexistent-before-read", RevisionId: "nonexistent-rev", FileName: "DUP.PNG"},
		},
	})
	requireRejection(t, w, codes.InvalidArgument)
}
