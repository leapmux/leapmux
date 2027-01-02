package service

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

const captureTabID = "comp-capture"

type computerCaptureFixture struct {
	svc    *Service
	td     *testServiceDispatcher
	fake   *fakeServiceCompanion
	caller channel.Caller
	// screenshot is the picture that the companion returns.
	screenshot []byte
}

func setupComputerCapture(t *testing.T, opts ...setupOption) computerCaptureFixture {
	t.Helper()
	svc, td, _, _ := artifactPublicationFixture(t, opts...)
	fake := installTestComputerManager(t, svc, true)
	registerTestComputerTab(t, svc, captureTabID, "")
	f := computerCaptureFixture{svc: svc, td: td, fake: fake, screenshot: testPNG(t, 100, 80)}
	f.caller = channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(
		leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE, leapmuxv1.Scope_SCOPE_ARTIFACT_READ, leapmuxv1.Scope_SCOPE_COMPUTER_READ,
	))
	f.caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	fake.setInspection("screenshot", &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Screenshot{
		Screenshot: &leapmuxv1.ComputerScreenshot{ShotId: "shot-1", Image: f.screenshot},
	}})
	return f
}

func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var picture bytes.Buffer
	require.NoError(t, png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, width, height))))
	return picture.Bytes()
}

func screenshotCapture() *leapmuxv1.ArtifactComputerCapture {
	return &leapmuxv1.ArtifactComputerCapture{TabId: captureTabID, Capture: &leapmuxv1.ArtifactComputerCapture_Screenshot{Screenshot: &leapmuxv1.ComputerScreenshotQuery{}}}
}

func (f computerCaptureFixture) publish(t *testing.T, caller channel.Caller, requestID string, capture *leapmuxv1.ArtifactComputerCapture) *testResponseWriter {
	t.Helper()
	return callArtifactRPC(t, f.td, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: requestID, ComputerCapture: capture}, nil)
}

func (f computerCaptureFixture) artifactCount(t *testing.T) int {
	t.Helper()
	var count int
	require.NoError(t, f.svc.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM artifact_revisions").Scan(&count))
	return count
}

func frameCapture(query *leapmuxv1.MediaRecordingFrameQuery) *leapmuxv1.ArtifactComputerCapture {
	return &leapmuxv1.ArtifactComputerCapture{TabId: captureTabID, Capture: &leapmuxv1.ArtifactComputerCapture_RecordingFrame{RecordingFrame: query}}
}

// record stores a recording with one still at 1 s and with one second of video.
func (f computerCaptureFixture) record(t *testing.T) (id string, still []byte, startUnixMs int64) {
	t.Helper()
	store := f.fake.recorder
	rec, err := store.Start(mediarecord.StartOptions{Kind: mediarecord.ComputerKind, TabID: captureTabID, ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_FMP4})
	require.NoError(t, err)
	var picture bytes.Buffer
	require.NoError(t, jpeg.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 64, 48)), nil))
	config := []byte{1, 0x42, 0, 0x1e, 0xff, 0xe1, 0, 4, 0x67, 0x42, 0, 0x1e, 1, 0, 2, 0x68, 0xee}
	for i := range int64(10) {
		nal := byte(0x41)
		if i == 0 {
			nal = 0x65
		}
		require.True(t, store.AppendFMP4Sample(rec, mediarecord.FMP4Sample{
			Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, CodecConfig: config, EncodedWidth: 64, EncodedHeight: 48,
			OffsetMs: i * 100, DurationMs: 100, Keyframe: i == 0, Data: []byte{0, 0, 0, 1, nal, byte(i), 0xaa},
		}))
	}
	store.AppendStill(rec, 1000, "image/jpeg", picture.Bytes())
	store.Stop(rec, "test")
	return rec.ID(), picture.Bytes(), rec.StartUnixMs()
}

func TestPublishArtifactStoresAComputerCapture(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		// capture prepares the source, and returns the bytes that the artifact must hold.
		capture func(t *testing.T, f computerCaptureFixture) (*leapmuxv1.ArtifactComputerCapture, []byte)
		kind    leapmuxv1.ArtifactKind
		media   string
		want    *leapmuxv1.ArtifactComputerProvenance
	}{
		"a screenshot": {
			func(_ *testing.T, f computerCaptureFixture) (*leapmuxv1.ArtifactComputerCapture, []byte) {
				return screenshotCapture(), f.screenshot
			},
			leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "image/png",
			&leapmuxv1.ArtifactComputerProvenance{
				CaptureKind: leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_SCREENSHOT,
				DisplayId:   "fake-1", ImageWidth: 100, ImageHeight: 80,
			},
		},
		"a JPEG screenshot": {
			func(t *testing.T, f computerCaptureFixture) (*leapmuxv1.ArtifactComputerCapture, []byte) {
				var picture bytes.Buffer
				require.NoError(t, jpeg.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 100, 80)), nil))
				f.fake.setInspection("screenshot", &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Screenshot{
					Screenshot: &leapmuxv1.ComputerScreenshot{Image: picture.Bytes()},
				}})
				capture := screenshotCapture()
				capture.GetScreenshot().Format = leapmuxv1.StillImageFormat_STILL_IMAGE_FORMAT_JPEG
				return capture, picture.Bytes()
			},
			leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "image/jpeg",
			&leapmuxv1.ArtifactComputerProvenance{
				CaptureKind: leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_SCREENSHOT,
				DisplayId:   "fake-1", ImageWidth: 100, ImageHeight: 80,
			},
		},
		"a frame of a recording": {
			func(t *testing.T, f computerCaptureFixture) (*leapmuxv1.ArtifactComputerCapture, []byte) {
				id, still, _ := f.record(t)
				return frameCapture(stillAt(id, 0)), still
			},
			leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "image/jpeg",
			&leapmuxv1.ArtifactComputerProvenance{
				CaptureKind: leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_RECORDING_FRAME, ImageWidth: 64, ImageHeight: 48,
			},
		},
		"a clip of a recording": {
			func(t *testing.T, f computerCaptureFixture) (*leapmuxv1.ArtifactComputerCapture, []byte) {
				id, _, _ := f.record(t)
				return &leapmuxv1.ArtifactComputerCapture{TabId: captureTabID, Capture: &leapmuxv1.ArtifactComputerCapture_RecordingClip{RecordingClip: &leapmuxv1.MediaRecordingClipQuery{RecordingId: id, StartOffsetMs: 0, EndOffsetMs: 500}}}, nil
			},
			leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, "video/mp4",
			&leapmuxv1.ArtifactComputerProvenance{
				CaptureKind: leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_RECORDING_CLIP,
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setupComputerCapture(t)
			capture, want := tc.capture(t, f)
			view := decodeComputerResponse(t, f.publish(t, f.caller, "capture-1", capture), &leapmuxv1.ArtifactRevisionView{})
			revision := view.GetRevision()
			assert.Equal(t, tc.kind, revision.GetKind())
			assert.Equal(t, tc.media, revision.GetMediaType())
			provenance := proto.CloneOf(revision.GetProvenance().GetComputer())
			assert.InDelta(t, time.Now().UnixMilli(), provenance.GetCapturedAtUnixMs(), float64(time.Minute.Milliseconds()))
			provenance.CapturedAtUnixMs = 0
			tc.want.TabId = captureTabID
			assert.True(t, proto.Equal(tc.want, provenance), "provenance: %v", provenance)

			stored, _, err := f.svc.readDirectUserArtifactBytes(t.Context(), f.caller, &leapmuxv1.ArtifactAddress{Ref: revision.GetRef(), Source: artifactLibrarySource()}, 1<<20, nil)
			require.NoError(t, err)
			if want != nil {
				assert.Equal(t, want, stored)
			} else {
				assert.Contains(t, string(stored[:12]), "ftyp")
			}

			for _, request := range f.fake.inspectRequests() {
				assert.True(t, proto.Equal(capture.GetScreenshot(), request.GetScreenshot()), "the companion gets the display and the format")
			}

			again := decodeComputerResponse(t, f.publish(t, f.caller, "capture-1", capture), &leapmuxv1.ArtifactRevisionView{})
			assert.True(t, proto.Equal(revision.GetRef(), again.GetRevision().GetRef()), "a repeated request returns the saved artifact")
			assert.Equal(t, 1, f.artifactCount(t))
		})
	}
}

func TestPublishArtifactRefusesAnotherKindThanTheComputerCaptureGives(t *testing.T) {
	t.Parallel()
	f := setupComputerCapture(t)
	recordingID, _, _ := f.record(t)
	const image, binary = leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY
	for name, tc := range map[string]struct {
		capture *leapmuxv1.ArtifactComputerCapture
		kind    leapmuxv1.ArtifactKind
		message string
	}{
		"a screenshot": {screenshotCapture(), binary, "computer picture capture requires ARTIFACT_KIND_IMAGE"},
		"a recording clip": {&leapmuxv1.ArtifactComputerCapture{TabId: captureTabID, Capture: &leapmuxv1.ArtifactComputerCapture_RecordingClip{
			RecordingClip: &leapmuxv1.MediaRecordingClipQuery{RecordingId: recordingID, EndOffsetMs: 1000},
		}}, image, "computer recording clip capture requires ARTIFACT_KIND_BINARY"},
		"an unknown kind": {screenshotCapture(), 99, "computer picture capture requires ARTIFACT_KIND_IMAGE"},
	} {
		w := callArtifactRPC(t, f.td, f.caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
			&leapmuxv1.PublishArtifactRequest{RequestId: "kind", ComputerCapture: tc.capture, Kind: tc.kind}, nil)
		assert.Equal(t, tc.message, requireRejection(t, w, codes.InvalidArgument).message, name)
		assert.Zero(t, f.artifactCount(t), name)
	}
	w := callArtifactRPC(t, f.td, f.caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "stated", ComputerCapture: screenshotCapture(), Kind: image}, nil)
	require.Empty(t, w.rejections())
	assert.Equal(t, 1, f.artifactCount(t))
}

func TestComputerCaptureStatesTheTimeOfThePictureAndNotOfThePublication(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := setupComputerCapture(t, withClock(clock))
	recordingID, _, start := f.record(t)
	passTime(t, clock, time.Hour)
	for name, tc := range map[string]struct {
		capture *leapmuxv1.ArtifactComputerCapture
		want    int64
	}{
		"frame": {frameCapture(stillAt(recordingID, 0)), start + 1000},
		"clip":  {&leapmuxv1.ArtifactComputerCapture{TabId: captureTabID, Capture: &leapmuxv1.ArtifactComputerCapture_RecordingClip{RecordingClip: &leapmuxv1.MediaRecordingClipQuery{RecordingId: recordingID, StartOffsetMs: 300, EndOffsetMs: 700}}}, start + 300},
	} {
		view := decodeComputerResponse(t, f.publish(t, f.caller, name, tc.capture), &leapmuxv1.ArtifactRevisionView{})
		assert.Equal(t, tc.want, view.GetRevision().GetProvenance().GetComputer().GetCapturedAtUnixMs(), name)
	}
}

func statedImage(requestID string, provenance *leapmuxv1.ArtifactComputerProvenance) *leapmuxv1.PublishArtifactRequest {
	provenance.CaptureKind = leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_SCREENSHOT
	return &leapmuxv1.PublishArtifactRequest{
		RequestId: requestID, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, Title: "Region", Source: []byte("a picture"),
		ComputerProvenance: provenance,
	}
}

func (f computerCaptureFixture) publishStated(t *testing.T, requestID string, provenance *leapmuxv1.ArtifactComputerProvenance) *testResponseWriter {
	t.Helper()
	return callArtifactRPC(t, f.td, f.caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, statedImage(requestID, provenance), nil)
}

// The library shows an artifact as a picture of the stated tab, so the tab must exist
// and belong to the publisher.
func TestPublishArtifactRefusesAStatedComputerTabThatThePublisherDoesNotHave(t *testing.T) {
	t.Parallel()
	f := setupComputerCapture(t)
	require.NoError(t, f.svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID: "user-2", TabID: "comp-other",
		Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Computer{Computer: &leapmuxv1.ComputerTabPayload{WorkerId: f.svc.WorkerID, Mode: physicalMode}}},
	}))
	for tabID, code := range map[string]codes.Code{
		"comp-absent": codes.NotFound, "comp-other": codes.NotFound, "": codes.InvalidArgument, "../..": codes.InvalidArgument,
	} {
		requireRejection(t, f.publishStated(t, "refused", &leapmuxv1.ArtifactComputerProvenance{TabId: tabID}), code)
	}
	assert.Zero(t, f.artifactCount(t))

	stated := &leapmuxv1.ArtifactComputerProvenance{TabId: captureTabID}
	require.Empty(t, f.publishStated(t, "stated", stated).rejections())
	_, err := f.svc.Queries.DeleteWorkerTabPayload(t.Context(), db.DeleteWorkerTabPayloadParams{UserID: "user-1", TabID: captureTabID})
	require.NoError(t, err)
	require.Empty(t, f.publishStated(t, "stated", stated).rejections(), "a repeated request returns its artifact after the tab closed")
	assert.Equal(t, 1, f.artifactCount(t))
}

// Each refusal protects content that nobody may take out of the Worker at that moment.
func TestPublishArtifactRefusesAComputerCaptureThatTheDesktopDoesNotPermit(t *testing.T) {
	t.Parallel()
	screenshot := func(*testing.T, computerCaptureFixture) *leapmuxv1.ArtifactComputerCapture {
		return screenshotCapture()
	}
	frame := func(t *testing.T, f computerCaptureFixture) *leapmuxv1.ArtifactComputerCapture {
		id, _, _ := f.record(t)
		return frameCapture(stillAt(id, 0))
	}
	clip := func(t *testing.T, f computerCaptureFixture) *leapmuxv1.ArtifactComputerCapture {
		id, _, _ := f.record(t)
		return &leapmuxv1.ArtifactComputerCapture{TabId: captureTabID, Capture: &leapmuxv1.ArtifactComputerCapture_RecordingClip{RecordingClip: &leapmuxv1.MediaRecordingClipQuery{RecordingId: id, EndOffsetMs: 500}}}
	}
	privateEntry := func(t *testing.T, f computerCaptureFixture) {
		ensureComputer(t, f.svc, captureTabID, physicalMode, "")
		watchComputerAs(t, f.svc, captureTabID, "owner")
		giveComputerControl(t, f.svc, captureTabID, viewerController, "owner", true)
	}
	paused := func(t *testing.T, f computerCaptureFixture) {
		ensureComputer(t, f.svc, captureTabID, physicalMode, "")
		loseComputerAuthority(t, f.svc, f.fake, captureTabID)
	}
	archived := func(t *testing.T, f computerCaptureFixture) {
		applyArchive(t, f.svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: captureTabID})
	}
	disabled := func(t *testing.T, f computerCaptureFixture) {
		setTestComputerPolicy(t, f.svc, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF)
	}
	const unspecified = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED
	for name, tc := range map[string]struct {
		capture func(*testing.T, computerCaptureFixture) *leapmuxv1.ArtifactComputerCapture
		state   func(*testing.T, computerCaptureFixture)
		reason  leapmuxv1.RpcErrorReason
	}{
		"a screenshot during Private Entry":    {screenshot, privateEntry, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED},
		"a screenshot of a paused session":     {screenshot, paused, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK},
		"a screenshot of an archived tab":      {screenshot, archived, unspecified},
		"a recording frame of an archived tab": {frame, archived, unspecified},
		"a screenshot while the policy is off": {screenshot, disabled, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED},
		"a frame while the policy is off":      {frame, disabled, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED},
		"a clip while the policy is off":       {clip, disabled, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setupComputerCapture(t)
			capture := tc.capture(t, f)
			tc.state(t, f)
			refusal := requireComputerRefusal(t, f.publish(t, f.caller, "refused", capture), codes.FailedPrecondition, tc.reason)
			assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER, refusal.domain)
			assert.Zero(t, f.artifactCount(t))
		})
	}

	t.Run("a caller without computer:read", func(t *testing.T) {
		t.Parallel()
		f := setupComputerCapture(t)
		f.caller.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE, leapmuxv1.Scope_SCOPE_ARTIFACT_READ)
		refusal := requireRejection(t, f.publish(t, f.caller, "refused", screenshotCapture()), codes.PermissionDenied)
		assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER, refusal.domain)
		assert.Empty(t, f.fake.inspectRequests())
	})
	t.Run("a tab that does not exist", func(t *testing.T) {
		t.Parallel()
		f := setupComputerCapture(t)
		capture := screenshotCapture()
		capture.TabId = "comp-absent"
		requireRejection(t, f.publish(t, f.caller, "refused", capture), codes.NotFound)
	})
	// Without this refusal, the artifact would hold the first picture of the recording.
	t.Run("a frame without a selection", func(t *testing.T) {
		t.Parallel()
		f := setupComputerCapture(t)
		id, _, _ := f.record(t)
		refusal := requireRejection(t, f.publish(t, f.caller, "refused", frameCapture(&leapmuxv1.MediaRecordingFrameQuery{RecordingId: id})), codes.InvalidArgument)
		assert.Contains(t, refusal.message, "still_index or offset_ms")
		assert.Zero(t, f.artifactCount(t))
	})
}

// A capture can wait for the companion. The tab can lose its permission meanwhile, and
// the picture then must not leave the Worker.
func TestPublishArtifactDropsAComputerCaptureWhoseTabChanged(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(t *testing.T, f computerCaptureFixture)
		reason leapmuxv1.RpcErrorReason
	}{
		"Private Entry begins": {func(t *testing.T, f computerCaptureFixture) {
			watchComputerAs(t, f.svc, captureTabID, "owner")
			giveComputerControl(t, f.svc, captureTabID, viewerController, "owner", true)
		}, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED},
		"the desktop is locked": {func(t *testing.T, f computerCaptureFixture) {
			loseComputerAuthority(t, f.svc, f.fake, captureTabID)
		}, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK},
		"the workspace is archived": {func(t *testing.T, f computerCaptureFixture) {
			applyArchive(t, f.svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: captureTabID})
		}, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setupComputerCapture(t)
			ensureComputer(t, f.svc, captureTabID, physicalMode, "")
			held, release := f.fake.holdReplies(func(request *computeripcv1.IpcEnvelope) bool { return request.GetInspect() != nil })
			defer release()
			published := make(chan *testResponseWriter, 1)
			go func() { published <- f.publish(t, f.caller, "in-flight", screenshotCapture()) }()
			testutil.Receive(t, held, "the capture to reach the companion")
			tc.change(t, f)
			release()
			requireComputerRefusal(t, testutil.Receive(t, published, "the publication to end"), codes.FailedPrecondition, tc.reason)
			assert.Zero(t, f.artifactCount(t))
		})
	}
}

// The permission can also end between the capture and the commit.
func TestComputerCaptureIsCheckedAgainBeforeItsCommit(t *testing.T) {
	t.Parallel()
	f := setupComputerCapture(t)
	_, capture, err := f.svc.resolveComputerCapture(t.Context(), f.caller, &leapmuxv1.PublishArtifactRequest{ComputerCapture: screenshotCapture()}, artifactPublicationInput{})
	require.NoError(t, err)
	defer capture.call.release()
	require.NoError(t, capture.check())
	watchComputerAs(t, f.svc, captureTabID, "owner")
	giveComputerControl(t, f.svc, captureTabID, viewerController, "owner", true)
	require.ErrorContains(t, capture.check(), "Private Entry")
	giveComputerControl(t, f.svc, captureTabID, viewerController, "owner", false)
	require.Error(t, capture.check(), "the end of Private Entry does not permit a picture from before it")
}

func TestRecordingsOfAnArchivedTabStayReadable(t *testing.T) {
	t.Parallel()
	f := setupComputerCapture(t)
	id, _, _ := f.record(t)
	applyArchive(t, f.svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: captureTabID})
	list := func(tabID string) *testResponseWriter {
		return callComputer(f.td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceListComputerRecordingsProcedure, &leapmuxv1.ListComputerRecordingsRequest{TabId: tabID})
	}
	listed := decodeComputerResponse(t, list(captureTabID), &leapmuxv1.ListComputerRecordingsResponse{}).GetRecordings()
	require.Len(t, listed, 1)
	assert.Equal(t, id, listed[0].GetRecordingId())
	assert.EqualValues(t, 1, listed[0].GetStillCount())
	assert.Nil(t, f.svc.Computer.SessionState(captureTabID), "the list starts no session")
	requireRejection(t, list("comp-absent"), codes.NotFound)
	requireRejection(t, list("not/a tab"), codes.InvalidArgument)

	setTestComputerPolicy(t, f.svc, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF)
	requireComputerRefusal(t, list(captureTabID), codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED)
}

func TestPublicationChecksItsComputerCaptureDirectlyBeforeTheCommit(t *testing.T) {
	t.Parallel()
	f := setupComputerCapture(t)
	principal := f.svc.directArtifactPrincipal()
	prepare := principal.prepare
	principal.prepare = func(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, in artifactPublicationInput) (preparedArtifactPublication, error) {
		watchComputerAs(t, f.svc, captureTabID, "owner")
		giveComputerControl(t, f.svc, captureTabID, viewerController, "owner", true)
		return prepare(ctx, caller, req, in)
	}
	_, err := f.svc.runArtifactPublication(t.Context(), f.caller, &leapmuxv1.PublishArtifactRequest{RequestId: "late", ComputerCapture: screenshotCapture()}, principal)
	require.ErrorContains(t, err, "Private Entry")
	assert.Zero(t, f.artifactCount(t))
}
