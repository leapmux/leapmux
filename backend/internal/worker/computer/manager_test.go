package computer

import (
	"context"
	"database/sql"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/db"
	genDB "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
)

func openTestQueries(t *testing.T) *genDB.Queries {
	t.Helper()
	return genDB.New(openTestDatabase(t))
}

func openTestDatabase(t *testing.T) *sql.DB {
	t.Helper()
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "worker.db"), sqlitedb.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Migrate(context.Background(), sqlDB))
	t.Cleanup(func() { _ = sqlDB.Close() })
	return sqlDB
}

// connectFakeCompanion connects an in-process simulated companion over the real
// locallisten peer-verified Unix/Named-Pipe socket.
// It returns after the Worker published the companion.
func connectFakeCompanion(t *testing.T, m *Manager, socketURL string) (net.Conn, *computeripcv1.WorkerHelloAck) {
	t.Helper()
	dial, err := locallisten.Dialer(socketURL)
	require.NoError(t, err)
	conn, err := dial(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
		RequestId: 1,
		Body: &computeripcv1.IpcEnvelope_CompanionHello{
			CompanionHello: &computeripcv1.CompanionHello{
				Version: "test",
				Availability: &leapmuxv1.ComputerAvailability{
					Os:                     runtime.GOOS,
					CompanionInstalled:     true,
					CompanionConnected:     true,
					ScreenRecordingGranted: true,
					AccessibilityGranted:   true,
					HwEncoders:             []string{"fake-h264", "jpeg"},
				},
			},
		},
	}))
	ackEnv, err := readIPCEnvelope(conn)
	require.NoError(t, err)
	require.NotNil(t, ackEnv.GetWorkerHelloAck())
	waitForPolicyOperation(m)
	return conn, ackEnv.GetWorkerHelloAck()
}

func startFakeCompanionResponder(t *testing.T, conn net.Conn) chan *computeripcv1.IpcEnvelope {
	t.Helper()
	received := make(chan *computeripcv1.IpcEnvelope, 64)
	go func() {
		for {
			env, err := readIPCEnvelope(conn)
			if err != nil {
				return
			}
			if env.GetGetAvailability() != nil {
				// The value of the hello stays valid.
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body:      &computeripcv1.IpcEnvelope_ErrorResp{ErrorResp: &computeripcv1.IpcErrorResponse{Message: "unknown request"}},
				})
				continue
			}
			select {
			case received <- env:
			default:
			}
			if env.GetRequestId() == 0 {
				continue
			}
			switch env.GetBody().(type) {
			case *computeripcv1.IpcEnvelope_UpdatePolicy:
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body:      &computeripcv1.IpcEnvelope_UpdatePolicyResp{UpdatePolicyResp: &computeripcv1.UpdatePolicyResponse{}},
				})
			case *computeripcv1.IpcEnvelope_StartSession:
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body: &computeripcv1.IpcEnvelope_StartSessionResp{
						StartSessionResp: &computeripcv1.StartSessionResponse{
							SessionGeneration: env.GetStartSession().GetSessionGeneration(),
							ActiveDisplayId:   "fake-1",
							Displays: []*leapmuxv1.ComputerDisplay{{
								DisplayId:      "fake-1",
								Name:           "Fake Display",
								Primary:        true,
								PhysicalWidth:  1280,
								PhysicalHeight: 720,
								LogicalWidth:   1280,
								LogicalHeight:  720,
								ScaleFactor:    1,
							}},
						},
					},
				})
			case *computeripcv1.IpcEnvelope_StopSession:
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body:      &computeripcv1.IpcEnvelope_StopSessionResp{StopSessionResp: &computeripcv1.StopSessionResponse{}},
				})
			case *computeripcv1.IpcEnvelope_UpdateStreamConfig:
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body:      &computeripcv1.IpcEnvelope_UpdateStreamConfigResp{UpdateStreamConfigResp: &computeripcv1.UpdateStreamConfigResponse{}},
				})
			case *computeripcv1.IpcEnvelope_StartRecordingEncoder:
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body: &computeripcv1.IpcEnvelope_StartRecordingEncoderResp{
						StartRecordingEncoderResp: &computeripcv1.StartRecordingEncoderResponse{},
					},
				})
			case *computeripcv1.IpcEnvelope_ReleaseHeldInputs:
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body: &computeripcv1.IpcEnvelope_ReleaseHeldInputsResp{
						ReleaseHeldInputsResp: &computeripcv1.ReleaseHeldInputsResponse{HeldInputsReleased: true},
					},
				})
			case *computeripcv1.IpcEnvelope_Inspect:
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body: &computeripcv1.IpcEnvelope_InspectResp{
						InspectResp: &computeripcv1.InspectResponse{
							Resp: inspectResult(env.GetInspect()),
						},
					},
				})
			case *computeripcv1.IpcEnvelope_HitTest:
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body: &computeripcv1.IpcEnvelope_HitTestResp{
						HitTestResp: &computeripcv1.HitTestResponse{
							Pick: &leapmuxv1.ComputerPick{
								PickId:    "pick-fake-1",
								DisplayId: "fake-1",
								AppName:   "FakeApp",
								Role:      "button",
								Name:      "Submit",
								RefId:     "@c1",
							},
						},
					},
				})
			case *computeripcv1.IpcEnvelope_ExecuteAction:
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body: &computeripcv1.IpcEnvelope_ExecuteActionResp{
						ExecuteActionResp: &computeripcv1.ExecuteActionResponse{
							Effect: &leapmuxv1.ComputerActionEffect{
								Status:         leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_CONFIRMED,
								ChangedPercent: 5.0,
							},
						},
					},
				})
			case *computeripcv1.IpcEnvelope_TranscodeFrame:
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body: &computeripcv1.IpcEnvelope_TranscodeFrameResp{
						TranscodeFrameResp: &computeripcv1.TranscodeFrameResponse{
							Frame: &leapmuxv1.MediaVideoFrame{
								Codec:         leapmuxv1.MediaCodec_MEDIA_CODEC_H264,
								Keyframe:      true,
								EncodedWidth:  640,
								EncodedHeight: 360,
								Data:          []byte{0, 0, 0, 1, 0x65, 0x88},
								CodecConfig:   []byte{0, 0, 0, 1, 0x67, 0x42, 0, 0, 0, 1, 0x68, 0xce},
							},
						},
					},
				})
			}
		}
	}()
	return received
}

func TestPolicyMatrixAndReloadPolicyDoesNotEvictCompanion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q := openTestQueries(t)
	sockURL := locallistentest.UniqueListenURL(t, "comp-pol")

	mgr, err := startManager(ManagerConfig{
		DataDir:   t.TempDir(),
		SocketURL: sockURL,
		Queries:   q,
	})
	require.NoError(t, err)
	defer shutDown(mgr)

	conn, _ := connectFakeCompanion(t, mgr, sockURL)
	received := startFakeCompanionResponder(t, conn)

	// Default policy is OFF: refuses session creation.
	_, err = mgr.OpenSession(ctx, SessionOptions{TabID: "comp-1", Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, BoundAgentID: "agent-1"})
	require.Error(t, err)
	var domErr *DomainError
	require.ErrorAs(t, err, &domErr)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED, domErr.Reason)

	// Remote SetRemotePolicy cannot raise policy_mode above local_opt_in_ceiling (OFF).
	_, err = mgr.SetRemotePolicy(ctx, "user-1", &leapmuxv1.SetComputerPolicyRequest{
		PolicyMode: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
	})
	require.ErrorAs(t, err, &domErr)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED, domErr.Reason)

	// The local mode OBSERVE activates read-only mode, refuses Act/SendViewerInput.
	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE)
	eff := mgr.EffectivePolicy()
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE, eff)

	st, err := mgr.OpenSession(ctx, SessionOptions{TabID: "comp-1", Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, BoundAgentID: "agent-1"})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE, st.GetStatus())

	insp, err := mgr.Inspect(ctx, inspectQuery("comp-1", "snapshot"), "")
	require.NoError(t, err)
	assert.Equal(t, "SCREEN", insp.GetSnapshot().GetText())

	_, err = mgr.Act(ctx, leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT, "agent-1", &leapmuxv1.ActOnComputerRequest{
		TabId:             "comp-1",
		SessionGeneration: st.GetSessionGeneration(),
		Actions:           []*leapmuxv1.ComputerAction{testClick()},
	})
	require.ErrorAs(t, err, &domErr)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED, domErr.Reason)

	// Simulate host CLI lowering computer_policy in SQLite to OFF and calling SendReloadPolicy
	// over the SAME locallisten socket — must tear down session WITHOUT evicting active companion!
	_, err = q.UpsertComputerLocalOptIn(ctx, genDB.UpsertComputerLocalOptInParams{
		LocalOptInCeiling: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF,
		PolicyMode:        leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF,
		UpdatedAt:         sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)

	reloadResp, err := SendReloadPolicy(ctx, sockURL, false)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF, reloadResp.GetEffectivePolicy())
	assert.Equal(t, uint32(1), reloadResp.GetTornDownSessions())
	var stopped bool
	for len(received) > 0 {
		if request := (<-received).GetStopSession(); request != nil {
			assert.Equal(t, st.GetSessionGeneration(), request.GetSessionGeneration())
			stopped = true
		}
	}
	require.True(t, stopped, "OFF must confirm the native stop before replying")

	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE)
	eff = mgr.EffectivePolicy()
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE, eff)
	paused := mgr.SessionState("comp-1")
	require.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK, paused.GetStatus())
	_, err = mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: "comp-1", Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL,
		SessionGeneration: paused.GetSessionGeneration(), ExplicitHandback: true,
	})
	require.NoError(t, err, "a confirmed stop on the connected companion can resume with explicit handback")
	// Active companion MUST remain connected after admin ReloadPolicyRequest!
	assert.True(t, mgr.Availability(ctx).GetCompanionConnected())
	assert.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE, mgr.SessionState("comp-1").GetStatus())
}

func TestPrivateEntrySingleStreamIsolationAndAutoExit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := quartz.NewMock(t)
	q := openTestQueries(t)
	sockURL := locallistentest.UniqueListenURL(t, "comp-pe")

	mgr, err := startManager(ManagerConfig{
		DataDir:              t.TempDir(),
		SocketURL:            sockURL,
		Queries:              q,
		Clock:                clk,
		PrivateEntryLeaseTTL: 10 * time.Second,
	})
	require.NoError(t, err)
	defer shutDown(mgr)

	conn, _ := connectFakeCompanion(t, mgr, sockURL)
	_ = startFakeCompanionResponder(t, conn)

	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)
	st, err := mgr.OpenSession(ctx, SessionOptions{TabID: "comp-pe", Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, BoundAgentID: "agent-1"})
	require.NoError(t, err)

	// Entering PrivateEntry without an active direct-account WatchComputer stream fails.
	_, err = mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-pe",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		PrivateEntry:      true,
		SessionGeneration: st.GetSessionGeneration(),
		ViewerId:          "viewer-A",
	})
	require.Error(t, err)

	// Open two watchers: viewer-A (direct account) and viewer-B (other watcher).
	wA, err := mgr.Watch(ctx, &leapmuxv1.WatchComputerRequest{TabId: "comp-pe", ViewerId: "viewer-A", Config: &leapmuxv1.MediaStreamConfig{MaxWidth: 640, MaxHeight: 480, EnableAudio: true, SeparateCursor: true}}, true)
	require.NoError(t, err)
	defer wA.Close()
	wB, err := mgr.Watch(ctx, &leapmuxv1.WatchComputerRequest{TabId: "comp-pe", ViewerId: "viewer-B"}, true)
	require.NoError(t, err)
	defer wB.Close()
	// Drain initial states.
	<-wA.Events()
	<-wB.Events()

	// Enter PrivateEntry bound to viewer-A's stream instance.
	peState, err := mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-pe",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		PrivateEntry:      true,
		SessionGeneration: st.GetSessionGeneration(),
		ViewerId:          "viewer-A",
	})
	require.NoError(t, err)
	assert.True(t, peState.GetPrivateEntry())
	assert.Equal(t, "viewer-A", peState.GetLeaseHolderId())

	// Non-controlling watcher B receives ClearFrame and redacted State (lease_holder_id omitted!).
	evB1 := <-wB.Events()
	assert.Equal(t, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_PRIVATE_ENTRY, evB1.GetClearFrame().GetReason())
	evB2 := <-wB.Events()
	require.NotNil(t, evB2.GetState())
	assert.Empty(t, evB2.GetState().GetLeaseHolderId())
	discardStates := func() {
		for _, w := range []*Watcher{wA, wB} {
			for len(w.events) != 0 {
				require.NotNil(t, (<-w.Events()).GetState())
			}
		}
	}
	discardStates()

	// Concurrent WatchComputer open MUST be refused during PrivateEntry — even with same viewer_id!
	_, err = mgr.Watch(ctx, &leapmuxv1.WatchComputerRequest{TabId: "comp-pe", ViewerId: "viewer-A"}, true)
	require.Error(t, err)

	// Inspect, HitTest, Act MUST be refused for ALL callers during PrivateEntry.
	_, err = mgr.Inspect(ctx, inspectQuery("comp-pe", "snapshot"), "")
	require.Error(t, err)
	_, err = mgr.HitTest(ctx, &leapmuxv1.HitTestComputerElementRequest{TabId: "comp-pe", X: 10, Y: 10})
	require.Error(t, err)

	// Only primary video can reach the binding while Private Entry is active.
	pushMedia := func(packet *leapmuxv1.MediaPacket, lowTier bool) {
		t.Helper()
		require.NoError(t, writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
			Body: &computeripcv1.IpcEnvelope_MediaPacket{MediaPacket: &computeripcv1.MediaPacketEvent{
				TabId: "comp-pe", SessionGeneration: peState.GetSessionGeneration(), Packet: packet, LowTier: lowTier,
			}},
		}))
	}
	videoPacket := &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Video{
		Video: &leapmuxv1.MediaVideoFrame{Seq: 7, Keyframe: true, Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, Data: []byte{0, 0, 0, 1, 0x65}},
	}}
	pushMedia(&leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Audio{Audio: &leapmuxv1.MediaAudioPacket{Seq: 1}}}, false)
	pushMedia(&leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Cursor{Cursor: &leapmuxv1.MediaCursorUpdate{Visible: true}}}, false)
	pushMedia(&leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_StillPatch{StillPatch: &leapmuxv1.MediaStillPatch{Seq: 8}}}, false)
	pushMedia(videoPacket, true)
	pushMedia(videoPacket, false)

	select {
	case ev := <-wA.Events():
		require.NotNil(t, ev.GetMedia().GetVideo(), "bound Private Entry stream must receive only primary video")
		assert.Equal(t, uint64(7), ev.GetMedia().GetVideo().GetSeq())
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for video frame on bound PrivateEntry stream")
	}
	select {
	case unexpected := <-wB.Events():
		t.Fatalf("non-controlling watcher received frame during PrivateEntry: %v", unexpected)
	case <-time.After(50 * time.Millisecond):
	}

	// Closing wA auto-exits PrivateEntry immediately!
	wA.Close()
	assert.False(t, mgr.SessionState("comp-pe").GetPrivateEntry())
	assert.Equal(t, leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL, mgr.SessionState("comp-pe").GetController())
	assert.Equal(t, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_PRIVATE_ENTRY, await(t, wB.Events()).GetClearFrame().GetReason(), "the private capture goes away")

	// Re-enter PrivateEntry and verify that the end of the lease ends it.
	wA2, err := mgr.Watch(ctx, &leapmuxv1.WatchComputerRequest{TabId: "comp-pe", ViewerId: "viewer-A"}, true)
	require.NoError(t, err)
	defer wA2.Close()
	_, err = mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-pe",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		PrivateEntry:      true,
		SessionGeneration: mgr.SessionState("comp-pe").GetSessionGeneration(),
		ViewerId:          "viewer-A",
	})
	require.NoError(t, err)
	assert.True(t, mgr.SessionState("comp-pe").GetPrivateEntry())

	for range 11 {
		clk.Advance(1 * time.Second).MustWait(ctx)
	}
	mgr.CheckLeaseExpirations(ctx)
	assert.False(t, mgr.SessionState("comp-pe").GetPrivateEntry())
}

func TestPauseResyncExplicitHandbackAndAuditRedaction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q := openTestQueries(t)
	sockURL := locallistentest.UniqueListenURL(t, "comp-auth")

	mgr, err := startManager(ManagerConfig{
		DataDir:   t.TempDir(),
		SocketURL: sockURL,
		Queries:   q,
	})
	require.NoError(t, err)
	defer shutDown(mgr)

	conn, _ := connectFakeCompanion(t, mgr, sockURL)
	_ = startFakeCompanionResponder(t, conn)

	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)
	st, err := mgr.OpenSession(ctx, SessionOptions{TabID: "comp-auth", Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, BoundAgentID: "agent-1"})
	require.NoError(t, err)
	gen1 := st.GetSessionGeneration()

	// Grant AGENT control and execute a type action with secret text — verify audit redacts it!
	_, err = mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-auth",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
		SessionGeneration: gen1,
	})
	require.NoError(t, err)
	_, err = mgr.Act(ctx, leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT, "agent-1", &leapmuxv1.ActOnComputerRequest{
		TabId:             "comp-auth",
		SessionGeneration: gen1,
		Actions:           []*leapmuxv1.ComputerAction{testType("SUPER_SECRET_PASSWORD_999")},
	})
	require.NoError(t, err)

	entries, err := mgr.ListAuditLog(ctx, 20, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"agent-1: type [redacted]"}, actionEntries(t, mgr))
	for _, entry := range entries {
		assert.NotContains(t, entry.GetDetail(), "SUPER_SECRET_PASSWORD_999", "raw typed text must NEVER appear in audit log")
	}

	// The local user presses the stop shortcut.
	require.NoError(t, writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
		RequestId: 0,
		Body: &computeripcv1.IpcEnvelope_SessionAuthorityEvent{
			SessionAuthorityEvent: &computeripcv1.SessionAuthorityEvent{
				TabId:              "comp-auth",
				SessionGeneration:  gen1,
				AuthorityAvailable: false,
				Reason:             leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH,
				Message:            "The local user pressed the stop shortcut.",
			},
		},
	}))

	require.Eventually(t, func() bool {
		cur := mgr.SessionState("comp-auth")
		return cur != nil && cur.GetStatus() == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK && cur.GetSessionGeneration() > gen1
	}, 2*time.Second, 20*time.Millisecond)
	gen2 := mgr.SessionState("comp-auth").GetSessionGeneration()

	// Reconnecting WatchComputer with expected_session_generation == 0 emits ClearFrame(gen2) + State(AWAITING_HANDBACK, gen2) and zero media.
	wResync, err := mgr.Watch(ctx, &leapmuxv1.WatchComputerRequest{TabId: "comp-auth", ExpectedSessionGeneration: 0}, true)
	require.NoError(t, err)
	defer wResync.Close()
	ev1 := <-wResync.Events()
	require.NotNil(t, ev1.GetClearFrame())
	assert.Equal(t, gen2, ev1.GetClearFrame().GetSessionGeneration())
	ev2 := <-wResync.Events()
	require.NotNil(t, ev2.GetState())
	assert.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK, ev2.GetState().GetStatus())
	assert.Equal(t, gen2, ev2.GetState().GetSessionGeneration())

	// Handback fails while authorityAvailable == false.
	_, err = mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-auth",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
		ExplicitHandback:  true,
		SessionGeneration: gen2,
	})
	require.Error(t, err)

	// Companion reports desktop unlocked -> explicit handback with current gen2 succeeds!
	require.NoError(t, writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
		RequestId: 0,
		Body: &computeripcv1.IpcEnvelope_SessionAuthorityEvent{
			SessionAuthorityEvent: &computeripcv1.SessionAuthorityEvent{
				TabId:              "comp-auth",
				SessionGeneration:  gen1,
				AuthorityAvailable: true,
			},
		},
	}))
	require.Eventually(t, func() bool {
		_, err := mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
			TabId:             "comp-auth",
			Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
			ExplicitHandback:  true,
			SessionGeneration: gen2,
		})
		return err == nil
	}, 2*time.Second, 20*time.Millisecond)
	assert.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE, mgr.SessionState("comp-auth").GetStatus())

	// PersistWaylandRestoreToken IPC persists single-use token into SQLite.
	require.NoError(t, writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
		RequestId: 77,
		Body: &computeripcv1.IpcEnvelope_PersistWaylandRestoreToken{
			PersistWaylandRestoreToken: &computeripcv1.PersistWaylandRestoreTokenRequest{
				RestoreToken: "rotated-wayland-token-42",
			},
		},
	}))
	require.Eventually(t, func() bool {
		row, err := q.GetComputerPolicy(ctx)
		return err == nil && row.WaylandRestoreToken == "rotated-wayland-token-42"
	}, 2*time.Second, 20*time.Millisecond)
}

type fakeSupervisedProc struct {
	exitCh   chan error
	stopped  atomic.Bool
	attached atomic.Int32
	once     sync.Once
}

func newFakeSupervisedProc() *fakeSupervisedProc {
	return &fakeSupervisedProc{exitCh: make(chan error, 1)}
}

func (p *fakeSupervisedProc) Wait() error { return <-p.exitCh }

func (p *fakeSupervisedProc) Attach(int) { p.attached.Add(1) }

func (p *fakeSupervisedProc) Stop(_ context.Context) error {
	p.once.Do(func() {
		p.stopped.Store(true)
		p.exitCh <- nil
	})
	return nil
}

func (p *fakeSupervisedProc) crash() {
	p.once.Do(func() {
		p.exitCh <- context.Canceled
	})
}

func TestCompanionSupervisor_LaunchesOnEnableRestartsOnExitAndStopsOnDisable(t *testing.T) {
	t.Parallel()
	queries := openTestQueries(t)
	sockURL := locallistentest.UniqueListenURL(t, "comp-sup")
	wantEndpoint, err := CompanionSocketEndpoint(sockURL)
	require.NoError(t, err)

	var (
		mu       sync.Mutex
		launches []CompanionLaunchSpec
		procs    []*fakeSupervisedProc
	)
	launchedCh := make(chan CompanionLaunchSpec, 8)

	mgr, err := startManager(ManagerConfig{
		DataDir:               t.TempDir(),
		SocketURL:             sockURL,
		Queries:               queries,
		CompanionBinaryPath:   "/isolated/fake/leapmux-computer-use",
		CompanionRestartDelay: 25 * time.Millisecond,
		CompanionLauncher: func(_ context.Context, spec CompanionLaunchSpec) (CompanionProcess, error) {
			proc := newFakeSupervisedProc()
			mu.Lock()
			launches = append(launches, spec)
			procs = append(procs, proc)
			mu.Unlock()
			launchedCh <- spec
			return proc, nil
		},
	})
	require.NoError(t, err)
	defer shutDown(mgr)

	// Policy starts OFF -> supervisor must NOT launch companion.
	select {
	case spec := <-launchedCh:
		t.Fatalf("companion must not launch while policy is OFF, got %+v", spec)
	case <-time.After(60 * time.Millisecond):
	}

	// Enable -> supervisor launches companion with real normalized --socket endpoint.
	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)

	select {
	case spec := <-launchedCh:
		assert.Equal(t, "/isolated/fake/leapmux-computer-use", spec.BinaryPath)
		assert.Equal(t, wantEndpoint, spec.SocketEndpoint)
		assert.False(t, strings.HasPrefix(spec.SocketEndpoint, "unix:"))
		assert.False(t, strings.HasPrefix(spec.SocketEndpoint, "npipe:"))
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for companion launch after the policy permits it")
	}

	// Unexpected companion exit while enabled -> supervisor automatically restarts.
	mu.Lock()
	firstProc := procs[0]
	mu.Unlock()
	firstProc.crash()

	select {
	case spec := <-launchedCh:
		assert.Equal(t, wantEndpoint, spec.SocketEndpoint)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for companion restart after crash")
	}

	// Disable -> supervisor stops managed companion and does NOT restart.
	err = setLocalPolicy(t, mgr, policyOff)
	require.NoError(t, err)

	mu.Lock()
	secondProc := procs[1]
	mu.Unlock()
	require.Eventually(t, func() bool {
		return secondProc.stopped.Load()
	}, 2*time.Second, 10*time.Millisecond, "a disable must stop the managed companion")

	select {
	case spec := <-launchedCh:
		t.Fatalf("companion must not restart while policy is OFF, got %+v", spec)
	case <-time.After(80 * time.Millisecond):
	}
}

func TestCompanionShutdownOrder_IPCTeardownBeforeEOFBeforeGracefulStop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	queries := openTestQueries(t)
	sockURL := locallistentest.UniqueListenURL(t, "comp-order")

	var (
		evMu   sync.Mutex
		events []string
	)
	record := func(ev string) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	}

	proc := newFakeSupervisedProc()
	eofExited := make(chan struct{})
	launched := make(chan struct{}, 2)

	mgr, err := startManager(ManagerConfig{
		DataDir:                  t.TempDir(),
		SocketURL:                sockURL,
		Queries:                  queries,
		CompanionBinaryPath:      "/isolated/fake/leapmux-computer-use",
		CompanionRestartDelay:    25 * time.Millisecond,
		CompanionShutdownTimeout: 2 * time.Second,
		CompanionLauncher: func(_ context.Context, _ CompanionLaunchSpec) (CompanionProcess, error) {
			launched <- struct{}{}
			return &orderRecordingProc{
				inner:     proc,
				eofExited: eofExited,
				onKill: func() {
					record("proc:kill")
				},
			}, nil
		},
	})
	require.NoError(t, err)

	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)
	<-launched

	// Connect an isolated fake companion that logs every IPC teardown envelope and EOF
	// in exact chronological order, then exits cleanly on EOF.
	dial, err := locallisten.Dialer(sockURL)
	require.NoError(t, err)
	conn, err := dial(ctx)
	require.NoError(t, err)
	require.NoError(t, writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
		RequestId: 1,
		Body: &computeripcv1.IpcEnvelope_CompanionHello{
			CompanionHello: &computeripcv1.CompanionHello{
				Availability: &leapmuxv1.ComputerAvailability{
					Os:                 runtime.GOOS,
					CompanionInstalled: true,
					CompanionConnected: true,
				},
			},
		},
	}))
	_, err = readIPCEnvelope(conn)
	require.NoError(t, err)

	ipcDone := make(chan struct{})
	go func() {
		defer close(ipcDone)
		for {
			env, readErr := readIPCEnvelope(conn)
			if readErr != nil {
				record("ipc:eof")
				// Simulate Rust ShutdownGuard completing cleanup and exiting cleanly on EOF.
				record("proc:clean_exit_on_eof")
				close(eofExited)
				_ = proc.Stop(context.Background())
				return
			}
			switch env.GetBody().(type) {
			case *computeripcv1.IpcEnvelope_StartSession:
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body: &computeripcv1.IpcEnvelope_StartSessionResp{
						StartSessionResp: &computeripcv1.StartSessionResponse{
							SessionGeneration: env.GetStartSession().GetSessionGeneration(),
							ActiveDisplayId:   "main",
						},
					},
				})
			case *computeripcv1.IpcEnvelope_ReleaseHeldInputs:
				record("ipc:release_held_inputs")
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body: &computeripcv1.IpcEnvelope_ReleaseHeldInputsResp{
						ReleaseHeldInputsResp: &computeripcv1.ReleaseHeldInputsResponse{HeldInputsReleased: true},
					},
				})
			case *computeripcv1.IpcEnvelope_StopSession:
				record("ipc:stop_session")
				_ = writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
					RequestId: env.GetRequestId(),
					Body:      &computeripcv1.IpcEnvelope_StopSessionResp{StopSessionResp: &computeripcv1.StopSessionResponse{}},
				})
			}
		}
	}()

	_, err = mgr.OpenSession(ctx, SessionOptions{TabID: "comp-order-1", Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, DisplayID: "main", BoundAgentID: "agent-1"})
	require.NoError(t, err)

	// Shutdown MUST send IPC StopSession BEFORE closing IPC (EOF) BEFORE forcing proc.Stop!
	shutDown(mgr)
	<-ipcDone

	evMu.Lock()
	got := append([]string(nil), events...)
	evMu.Unlock()

	stopIdx := -1
	eofIdx := -1
	cleanExitIdx := -1
	killIdx := -1
	for i, ev := range got {
		if ev == "ipc:stop_session" && stopIdx == -1 {
			stopIdx = i
		}
		if ev == "ipc:eof" && eofIdx == -1 {
			eofIdx = i
		}
		if ev == "proc:clean_exit_on_eof" && cleanExitIdx == -1 {
			cleanExitIdx = i
		}
		if ev == "proc:kill" && killIdx == -1 {
			killIdx = i
		}
	}
	require.NotEqual(t, -1, stopIdx, "Shutdown must send IPC StopSession before closing companion; got %v", got)
	require.NotEqual(t, -1, eofIdx, "Shutdown must close companion IPC cleanly (EOF); got %v", got)
	assert.Less(t, stopIdx, eofIdx, "IPC StopSession must arrive BEFORE IPC EOF; got %v", got)
	assert.Greater(t, cleanExitIdx, eofIdx, "Companion must exit cleanly on IPC EOF; got %v", got)
	assert.Equal(t, -1, killIdx, "Last-resort kill must NOT fire when companion exits cleanly on EOF; got %v", got)
}

type orderRecordingProc struct {
	inner     *fakeSupervisedProc
	eofExited <-chan struct{}
	onKill    func()
}

func (p *orderRecordingProc) Wait() error { return p.inner.Wait() }

func (p *orderRecordingProc) Attach(int) {}

func (p *orderRecordingProc) Stop(ctx context.Context) error {
	select {
	case <-p.eofExited:
		return p.inner.Stop(ctx)
	case <-ctx.Done():
		if p.onKill != nil {
			p.onKill()
		}
		return p.inner.Stop(ctx)
	}
}

func TestCompanionShutdown_LastResortKillOnlyAfterBudgetExpires(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell trap fixture runs on Unix")
	}
	// Spawn an isolated POSIX shell script that traps SIGTERM, signals readiness,
	// and loops until killed, verifying osCompanionProcess.Stop waits for the
	// entire finite shutdown budget before resorting to Process.Kill().
	tmp := t.TempDir()
	readyFile := filepath.Join(tmp, "ready")
	scriptPath := filepath.Join(tmp, "stub-hung-companion.sh")
	script := "#!/bin/sh\ntrap '' TERM\n: > '" + readyFile + "'\nwhile true; do :; done\n"
	testutil.WriteExecutable(t, scriptPath, script)

	proc, err := startOSCompanionProcess(CompanionLaunchSpec{
		BinaryPath:     scriptPath,
		SocketEndpoint: "/tmp/unused.sock",
	}, os.Environ())
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		_, statErr := os.Stat(readyFile)
		return statErr == nil
	}, 2*time.Second, 5*time.Millisecond, "stub script must install TERM trap before Stop")

	budget := 180 * time.Millisecond
	graceCtx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	start := time.Now()
	_ = proc.Stop(graceCtx)
	elapsed := time.Since(start)
	assert.GreaterOrEqual(t, elapsed, 150*time.Millisecond, "Stop must wait for graceful budget before last-resort kill")
	assert.Less(t, elapsed, 2*time.Second, "Stop must kill hung process promptly after budget expires")
}

func TestPrivateEntry_ReleasesHeldInputsOnEnterAndRedactsKeycapsMidBatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q := openTestQueries(t)
	sockURL := locallistentest.UniqueListenURL(t, "comp-pe-input")
	mgr, err := startManager(ManagerConfig{
		DataDir:   t.TempDir(),
		SocketURL: sockURL,
		Queries:   q,
	})
	require.NoError(t, err)
	defer shutDown(mgr)

	conn, _ := connectFakeCompanion(t, mgr, sockURL)

	var releaseCount atomic.Int32
	firstActionStarted := make(chan struct{})
	releaseFirstAction := make(chan struct{})
	var executedActions atomic.Int32

	var writeMu sync.Mutex
	reply := func(env *computeripcv1.IpcEnvelope) {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = writeIPCEnvelope(conn, env)
	}

	go func() {
		for {
			env, readErr := readIPCEnvelope(conn)
			if readErr != nil {
				return
			}
			reqID := env.GetRequestId()
			switch env.GetBody().(type) {
			case *computeripcv1.IpcEnvelope_StartSession:
				reply(&computeripcv1.IpcEnvelope{
					RequestId: reqID,
					Body: &computeripcv1.IpcEnvelope_StartSessionResp{
						StartSessionResp: &computeripcv1.StartSessionResponse{SessionGeneration: env.GetStartSession().GetSessionGeneration(), ActiveDisplayId: "main"},
					},
				})
			case *computeripcv1.IpcEnvelope_ReleaseHeldInputs:
				releaseCount.Add(1)
				reply(&computeripcv1.IpcEnvelope{
					RequestId: reqID,
					Body:      &computeripcv1.IpcEnvelope_ReleaseHeldInputsResp{ReleaseHeldInputsResp: &computeripcv1.ReleaseHeldInputsResponse{HeldInputsReleased: true}},
				})
			case *computeripcv1.IpcEnvelope_ExecuteAction:
				n := executedActions.Add(1)
				go func(id uint64, seq int32) {
					if seq == 1 {
						close(firstActionStarted)
						<-releaseFirstAction
					}
					reply(&computeripcv1.IpcEnvelope{
						RequestId: id,
						Body: &computeripcv1.IpcEnvelope_ExecuteActionResp{
							ExecuteActionResp: &computeripcv1.ExecuteActionResponse{},
						},
					})
				}(reqID, n)
			case *computeripcv1.IpcEnvelope_UpdatePolicy:
				reply(&computeripcv1.IpcEnvelope{
					RequestId: reqID,
					Body:      &computeripcv1.IpcEnvelope_UpdatePolicyResp{UpdatePolicyResp: &computeripcv1.UpdatePolicyResponse{}},
				})
			case *computeripcv1.IpcEnvelope_StopSession:
				reply(&computeripcv1.IpcEnvelope{
					RequestId: reqID,
					Body:      &computeripcv1.IpcEnvelope_StopSessionResp{StopSessionResp: &computeripcv1.StopSessionResponse{}},
				})
			}
		}
	}()

	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)
	st, err := mgr.OpenSession(ctx, SessionOptions{TabID: "comp-pe-input", Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, DisplayID: "main", BoundAgentID: "agent-1"})
	require.NoError(t, err)

	w, err := mgr.Watch(ctx, &leapmuxv1.WatchComputerRequest{TabId: "comp-pe-input", ViewerId: "viewer-1"}, true)
	require.NoError(t, err)
	defer w.Close()
	<-w.Events()

	// Take normal VIEWER control first.
	st, err = mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-pe-input",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		PrivateEntry:      false,
		SessionGeneration: st.GetSessionGeneration(),
		ViewerId:          "viewer-1",
	})
	require.NoError(t, err)
	<-w.Events()
	beforeEnter := releaseCount.Load()

	// Start a 2-event batch while PrivateEntry=false. Toggle PrivateEntry=true mid-batch.
	batchDone := make(chan error, 1)
	go func() {
		_, sendErr := mgr.SendViewerInput(ctx, "user-1", &leapmuxv1.SendComputerInputRequest{
			TabId:             "comp-pe-input",
			ViewerId:          "viewer-1",
			SessionGeneration: st.GetSessionGeneration(),
			Events:            []*leapmuxv1.ComputerInput{computeraction.Press("KeyA"), computeraction.Press("KeyB")},
		})
		batchDone <- sendErr
	}()

	<-firstActionStarted
	// Enter PrivateEntry from VIEWER -> MUST release held native inputs!
	_, err = mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-pe-input",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		PrivateEntry:      true,
		SessionGeneration: st.GetSessionGeneration(),
		ViewerId:          "viewer-1",
	})
	require.NoError(t, err)
	assert.Greater(t, releaseCount.Load(), beforeEnter, "entering PrivateEntry from VIEWER must release held native inputs")

	close(releaseFirstAction)
	batchErr := <-batchDone
	// Second event in pre-PrivateEntry batch must NOT execute after PrivateEntry turned on!
	require.Error(t, batchErr, "SendViewerInput must abort remaining events when PrivateEntry changes mid-batch")
	assert.Equal(t, int32(1), executedActions.Load(), "second action must not execute after PrivateEntry transition")

	// Drain watcher events and ensure NO unredacted keycap was emitted once PrivateEntry became active.
	drainDone := time.After(150 * time.Millisecond)
	for draining := true; draining; {
		select {
		case ev := <-w.Events():
			if kc := ev.GetKeycap(); kc != nil {
				assert.True(t, kc.GetRedacted(), "keycap emitted after PrivateEntry activation must be redacted, got label=%q", kc.GetLabel())
				assert.Empty(t, kc.GetLabel(), "redacted keycap must carry empty label")
			}
		case <-drainDone:
			draining = false
		}
	}

	// Pointer move during PrivateEntry must NOT emit a spurious keycap event.
	_, err = mgr.SendViewerInput(ctx, "user-1", &leapmuxv1.SendComputerInputRequest{
		TabId:             "comp-pe-input",
		ViewerId:          "viewer-1",
		SessionGeneration: st.GetSessionGeneration(),
		Events:            []*leapmuxv1.ComputerInput{testMove()},
	})
	require.NoError(t, err)
	select {
	case ev := <-w.Events():
		if ev.GetKeycap() != nil {
			t.Fatalf("pointer move during PrivateEntry must not emit a keycap event, got %v", ev.GetKeycap())
		}
	case <-time.After(100 * time.Millisecond):
	}
}

func TestViewerRecordingControlAndExplicitHandbackRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	q := openTestQueries(t)
	sockURL := locallistentest.UniqueListenURL(t, "comp-rec-handback")
	mgr, err := startManager(ManagerConfig{
		DataDir:   t.TempDir(),
		SocketURL: sockURL,
		Queries:   q,
	})
	require.NoError(t, err)
	defer shutDown(mgr)

	conn, _ := connectFakeCompanion(t, mgr, sockURL)

	var startSessionGens []uint64
	var restartResponse atomic.Int32
	var startSessionMu sync.Mutex
	var writeMu sync.Mutex
	reply := func(env *computeripcv1.IpcEnvelope) {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = writeIPCEnvelope(conn, env)
	}
	go func() {
		for {
			env, readErr := readIPCEnvelope(conn)
			if readErr != nil {
				return
			}
			reqID := env.GetRequestId()
			switch body := env.GetBody().(type) {
			case *computeripcv1.IpcEnvelope_StartSession:
				startSessionMu.Lock()
				startSessionGens = append(startSessionGens, body.StartSession.GetSessionGeneration())
				startSessionMu.Unlock()
				gen := body.StartSession.GetSessionGeneration()
				switch restartResponse.Load() {
				case 1:
					reply(&computeripcv1.IpcEnvelope{
						RequestId: reqID,
						Body: &computeripcv1.IpcEnvelope_ErrorResp{
							ErrorResp: &computeripcv1.IpcErrorResponse{Message: "native restart refused"},
						},
					})
					continue
				case 2:
					gen--
				}
				reply(&computeripcv1.IpcEnvelope{
					RequestId: reqID,
					Body: &computeripcv1.IpcEnvelope_StartSessionResp{
						StartSessionResp: &computeripcv1.StartSessionResponse{SessionGeneration: gen, ActiveDisplayId: "main"},
					},
				})
			case *computeripcv1.IpcEnvelope_ReleaseHeldInputs:
				reply(&computeripcv1.IpcEnvelope{
					RequestId: reqID,
					Body:      &computeripcv1.IpcEnvelope_ReleaseHeldInputsResp{ReleaseHeldInputsResp: &computeripcv1.ReleaseHeldInputsResponse{HeldInputsReleased: true}},
				})
			case *computeripcv1.IpcEnvelope_StartRecordingEncoder:
				reply(&computeripcv1.IpcEnvelope{
					RequestId: reqID,
					Body: &computeripcv1.IpcEnvelope_StartRecordingEncoderResp{
						StartRecordingEncoderResp: &computeripcv1.StartRecordingEncoderResponse{},
					},
				})
			case *computeripcv1.IpcEnvelope_UpdatePolicy:
				reply(&computeripcv1.IpcEnvelope{
					RequestId: reqID,
					Body:      &computeripcv1.IpcEnvelope_UpdatePolicyResp{UpdatePolicyResp: &computeripcv1.UpdatePolicyResponse{}},
				})
			case *computeripcv1.IpcEnvelope_StopSession:
				reply(&computeripcv1.IpcEnvelope{
					RequestId: reqID,
					Body:      &computeripcv1.IpcEnvelope_StopSessionResp{StopSessionResp: &computeripcv1.StopSessionResponse{}},
				})
			}
		}
	}()

	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)
	st, err := mgr.OpenSession(ctx, SessionOptions{TabID: "comp-rec-handback", Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, DisplayID: "main", BoundAgentID: "agent-1"})
	require.NoError(t, err)

	// The viewer takes control, and then starts and stops the recording.
	st, err = mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-rec-handback",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		SessionGeneration: st.GetSessionGeneration(),
		ViewerId:          "viewer-1",
	})
	require.NoError(t, err)
	recorded, err := mgr.SetRecording(ctx, Actor{Kind: actorViewer, ID: "user-1"}, &leapmuxv1.SetComputerRecordingRequest{
		TabId: "comp-rec-handback", SessionGeneration: st.GetSessionGeneration(), Active: true,
	})
	require.NoError(t, err, "viewer holding VIEWER control must be able to start recording")
	require.True(t, recorded.GetRecording())
	recorded, err = mgr.SetRecording(ctx, Actor{Kind: actorViewer, ID: "user-1"}, &leapmuxv1.SetComputerRecordingRequest{
		TabId: "comp-rec-handback", SessionGeneration: st.GetSessionGeneration(),
	})
	require.NoError(t, err, "viewer holding VIEWER control must be able to stop recording")
	require.False(t, recorded.GetRecording())

	// An action of the viewer while it has control is still refused.
	_, err = mgr.Act(ctx, leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_VIEWER, "user-1", &leapmuxv1.ActOnComputerRequest{
		TabId:             "comp-rec-handback",
		SessionGeneration: st.GetSessionGeneration(),
		Actions:           []*leapmuxv1.ComputerAction{testClick()},
	})
	require.Error(t, err)

	// Pause -> authority recovery -> explicit handback must re-send StartSession on the new generation.
	reply(&computeripcv1.IpcEnvelope{
		Body: &computeripcv1.IpcEnvelope_SessionAuthorityEvent{
			SessionAuthorityEvent: &computeripcv1.SessionAuthorityEvent{
				TabId:              "comp-rec-handback",
				SessionGeneration:  st.GetSessionGeneration(),
				AuthorityAvailable: false,
				Reason:             leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH,
				Message:            "The local user pressed the stop shortcut.",
			},
		},
	})
	require.Eventually(t, func() bool {
		sessions := mgr.ListSessions()
		return len(sessions) == 1 && sessions[0].GetStatus() == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK
	}, 2*time.Second, 10*time.Millisecond)
	pausedGen := mgr.ListSessions()[0].GetSessionGeneration()
	assert.Greater(t, pausedGen, st.GetSessionGeneration())

	mgr.mu.Lock()
	comp := mgr.companion
	mgr.mu.Unlock()
	mgr.handleCompanionEvent(comp, &computeripcv1.IpcEnvelope{
		Body: &computeripcv1.IpcEnvelope_SessionAuthorityEvent{
			SessionAuthorityEvent: &computeripcv1.SessionAuthorityEvent{
				TabId: "comp-rec-handback", SessionGeneration: pausedGen, AuthorityAvailable: true,
			},
		},
	})
	_, err = mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: "comp-rec-handback", Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL,
		SessionGeneration: pausedGen, ExplicitHandback: true,
	})
	require.Error(t, err, "recovery must match the blocked native generation")

	reply(&computeripcv1.IpcEnvelope{
		Body: &computeripcv1.IpcEnvelope_SessionAuthorityEvent{
			SessionAuthorityEvent: &computeripcv1.SessionAuthorityEvent{
				TabId:              "comp-rec-handback",
				SessionGeneration:  st.GetSessionGeneration(),
				AuthorityAvailable: true,
			},
		},
	})
	require.Eventually(t, func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		return mgr.sessions["comp-rec-handback"].authorityAvailable
	}, 2*time.Second, 20*time.Millisecond)

	handback := &leapmuxv1.SetComputerControlRequest{
		TabId: "comp-rec-handback", Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		SessionGeneration: pausedGen, ExplicitHandback: true,
	}
	_, err = mgr.SetControl(ctx, "user-1", handback)
	require.Error(t, err, "a viewer must be validated before restart")
	require.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK, mgr.SessionState("comp-rec-handback").GetStatus())
	handback.ViewerId = "viewer-1"

	for _, replyMode := range []int32{1, 2} {
		restartResponse.Store(replyMode)
		_, err = mgr.SetControl(ctx, "user-1", handback)
		require.Error(t, err)
		require.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK, mgr.SessionState("comp-rec-handback").GetStatus())
	}
	restartResponse.Store(0)

	require.Eventually(t, func() bool {
		_, handbackErr := mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
			TabId:             "comp-rec-handback",
			Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
			ExplicitHandback:  true,
			SessionGeneration: pausedGen,
		})
		return handbackErr == nil
	}, 2*time.Second, 20*time.Millisecond)

	startSessionMu.Lock()
	gens := append([]uint64(nil), startSessionGens...)
	startSessionMu.Unlock()
	assert.Contains(t, gens, pausedGen, "explicit handback must restart companion session capture on the new generation")

	mgr.handleCompanionEvent(comp, &computeripcv1.IpcEnvelope{
		Body: &computeripcv1.IpcEnvelope_SessionAuthorityEvent{
			SessionAuthorityEvent: &computeripcv1.SessionAuthorityEvent{
				TabId: "comp-rec-handback", SessionGeneration: st.GetSessionGeneration(),
				Reason: leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH,
			},
		},
	})
	require.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE, mgr.SessionState("comp-rec-handback").GetStatus(),
		"a stale native authority-loss event must leave the new session active")
}

func TestSupervisorDisabledByEnv(t *testing.T) {
	t.Setenv("LEAPMUX_COMPUTER_SUPERVISOR", "off")
	mgr, err := startManager(ManagerConfig{
		DataDir:                   t.TempDir(),
		DeferListener:             true,
		EnableCompanionSupervisor: true,
	})
	require.NoError(t, err)
	defer shutDown(mgr)
	assert.False(t, mgr.supervisorEnabled, "LEAPMUX_COMPUTER_SUPERVISOR=off must disable native companion auto-launch")
}

func TestOpenSession_ActivatesPreflightSessionOnceCompanionConnects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	q := openTestQueries(t)
	sockURL := locallistentest.UniqueListenURL(t, "comp-preflight-recover")
	mgr, err := startManager(ManagerConfig{
		DataDir:   t.TempDir(),
		SocketURL: sockURL,
		Queries:   q,
	})
	require.NoError(t, err)
	defer shutDown(mgr)

	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)

	// Open session while companion is offline -> PREFLIGHT.
	st, err := mgr.OpenSession(ctx, SessionOptions{TabID: "comp-offline-first", Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_PREFLIGHT, st.GetStatus())

	// Companion connects later -> calling OpenSession again activates the session cleanly.
	conn, _ := connectFakeCompanion(t, mgr, sockURL)
	_ = startFakeCompanionResponder(t, conn)

	st2, err := mgr.OpenSession(ctx, SessionOptions{TabID: "comp-offline-first", Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE, st2.GetStatus())
	assert.Equal(t, "fake-1", st2.GetActiveDisplayId())
}

func TestBrowserTranscoderSeparatesTabsAndRecordingSessions(t *testing.T) {
	t.Parallel()
	sockURL := locallistentest.UniqueListenURL(t, "comp-transcode")
	manager, err := startManager(ManagerConfig{DataDir: t.TempDir(), SocketURL: sockURL})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(manager) })
	conn, _ := connectFakeCompanion(t, manager, sockURL)
	calls := startFakeCompanionResponder(t, conn)

	transcoder := manager.BrowserFrameTranscoder()
	jpeg := []byte{0xff, 0xd8, 0xff, 0xd9}
	codec := leapmuxv1.MediaCodec_MEDIA_CODEC_H264
	for _, tab := range []string{"left", "right", "left"} {
		_, err := transcoder.EncodeLive(t.Context(), tab, jpeg, codec, true)
		require.NoError(t, err)
	}
	rec, err := transcoder.StartRecordingEncoder()
	require.NoError(t, err)
	t.Cleanup(func() { _ = rec.Close() })
	sample, _, err := rec.Encode(jpeg, 0, true)
	require.NoError(t, err)
	assert.Equal(t, codec, sample.Codec)
	assert.Equal(t, 640, sample.EncodedWidth)
	assert.Equal(t, 360, sample.EncodedHeight)

	streams := make([]string, 0, 4)
	for range 4 {
		select {
		case call := <-calls:
			streams = append(streams, call.GetTranscodeFrame().GetStreamId())
		case <-t.Context().Done():
			t.Fatal("no transcode request reached the fake companion")
		}
	}
	assert.Equal(t, streams[0], streams[2])
	assert.NotEqual(t, streams[0], streams[1])
	assert.NotEqual(t, streams[0], streams[3])
	assert.NotEqual(t, streams[1], streams[3])
}

func TestComputerWatchDefersUnsizedStream(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sockURL := locallistentest.UniqueListenURL(t, "comp-watch-size")
	mgr, err := startManager(ManagerConfig{SocketURL: sockURL})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(mgr) })
	conn, _ := connectFakeCompanion(t, mgr, sockURL)
	received := startFakeCompanionResponder(t, conn)
	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE)
	require.NoError(t, err)

	const tabID = "comp-watch-size"
	_, err = mgr.OpenSession(ctx, SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	require.NotNil(t, (<-received).GetStartSession())
	w, err := mgr.Watch(ctx, &leapmuxv1.WatchComputerRequest{
		TabId: tabID, DisplayId: "fake-1", Config: &leapmuxv1.MediaStreamConfig{MaxWidth: 640},
	}, true)
	require.NoError(t, err)
	defer w.Close()
	require.NotNil(t, (<-w.Events()).GetState())

	require.Nil(t, w.ApplyFeedback(ctx, "fake-1", &leapmuxv1.MediaStreamConfig{MaxWidth: 640, MaxHeight: 480}, nil))
	select {
	case env := <-received:
		update := env.GetUpdateStreamConfig()
		require.NotNil(t, update)
		assert.Equal(t, int32(640), update.GetStreamConfig().GetMaxWidth())
		assert.Equal(t, int32(480), update.GetStreamConfig().GetMaxHeight())
	case <-time.After(2 * time.Second):
		t.Fatal("sized watcher did not update the companion")
	}
}

func TestComputerClearFrameDiscardsPendingWatcherMedia(t *testing.T) {
	t.Parallel()
	for _, private := range []bool{false, true} {
		name := "authority-loss"
		if private {
			name = "private-entry"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mgr, err := startManager(ManagerConfig{})
			require.NoError(t, err)
			t.Cleanup(func() { shutDown(mgr) })
			err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
			require.NoError(t, err)
			const tabID = "comp-pending-media"
			st, err := mgr.OpenSession(t.Context(), SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
			require.NoError(t, err)
			w, err := mgr.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: tabID, ViewerId: "observer"}, true)
			require.NoError(t, err)
			defer w.Close()
			require.NotNil(t, (<-w.Events()).GetState())
			for range 4 {
				w.tryEnqueue(&leapmuxv1.ComputerEvent{Event: &leapmuxv1.ComputerEvent_Media{Media: &leapmuxv1.MediaPacket{}}})
			}
			if private {
				owner, err := mgr.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: tabID, ViewerId: "owner"}, true)
				require.NoError(t, err)
				defer owner.Close()
				_, err = mgr.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
					TabId: tabID, SessionGeneration: st.GetSessionGeneration(), Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
					ViewerId: "owner", PrivateEntry: true,
				})
				require.NoError(t, err)
			} else {
				mgr.atomicTeardownSession(tabID, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH, "The local user pressed the stop shortcut.", nil, 0)
			}
			require.NotNil(t, (<-w.Events()).GetClearFrame())
			require.NotNil(t, (<-w.Events()).GetState())
			assert.Empty(t, w.events)
		})
	}
}

func TestComputerWatcherDisconnectsWhenItsQueueOverflows(t *testing.T) {
	t.Parallel()
	mgr, err := startManager(ManagerConfig{})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(mgr) })
	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)
	const tabID = "comp-slow-watch"
	_, err = mgr.OpenSession(t.Context(), SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	w, err := mgr.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: tabID}, true)
	require.NoError(t, err)
	defer w.Close()

	mgr.mu.Lock()
	for range cap(w.events) {
		w.tryEnqueue(&leapmuxv1.ComputerEvent{Event: &leapmuxv1.ComputerEvent_Media{Media: &leapmuxv1.MediaPacket{}}})
	}
	mgr.mu.Unlock()
	select {
	case _, open := <-w.Events():
		require.False(t, open, "a saturated watcher should reconnect instead of decoding a stream with missing dependencies")
	default:
		t.Fatal("the saturated watcher remained open")
	}
}

func TestComputerCloseReportsUnconfirmedNativeStop(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sockURL := locallistentest.UniqueListenURL(t, "comp-stop-refused")
	mgr, err := startManager(ManagerConfig{SocketURL: sockURL})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(mgr) })
	conn, _ := connectFakeCompanion(t, mgr, sockURL)
	go func() {
		for {
			env, err := readIPCEnvelope(conn)
			if err != nil {
				return
			}
			reply := &computeripcv1.IpcEnvelope{RequestId: env.GetRequestId()}
			switch {
			case env.GetStartSession() != nil:
				reply.Body = &computeripcv1.IpcEnvelope_StartSessionResp{
					StartSessionResp: &computeripcv1.StartSessionResponse{SessionGeneration: env.GetStartSession().GetSessionGeneration()},
				}
			case env.GetReleaseHeldInputs() != nil:
				reply.Body = &computeripcv1.IpcEnvelope_ReleaseHeldInputsResp{ReleaseHeldInputsResp: &computeripcv1.ReleaseHeldInputsResponse{HeldInputsReleased: true}}
			case env.GetStopSession() != nil:
				reply.Body = &computeripcv1.IpcEnvelope_ErrorResp{ErrorResp: &computeripcv1.IpcErrorResponse{Message: "simulated refusal"}}
			default:
				continue
			}
			_ = writeIPCEnvelope(conn, reply)
		}
	}()

	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)
	const tabID = "comp-stop-refused"
	_, err = mgr.OpenSession(ctx, SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	mgr.mu.Lock()
	comp := mgr.companion
	mgr.mu.Unlock()
	require.ErrorContains(t, mgr.CloseSession(ctx, tabID, Actor{}), "companion did not confirm")
	select {
	case <-comp.closed:
	default:
		t.Fatal("a companion that did not confirm teardown remained connected")
	}
}

func TestPrivateEntryExitDiscardsQueuedMediaAndRejectsOldGeneration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sockURL := locallistentest.UniqueListenURL(t, "comp-private-exit")
	mgr, err := startManager(ManagerConfig{SocketURL: sockURL})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(mgr) })
	conn, _ := connectFakeCompanion(t, mgr, sockURL)
	_ = startFakeCompanionResponder(t, conn)
	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)
	const tabID, viewerID = "comp-private-exit", "viewer-1"
	state, err := mgr.OpenSession(ctx, SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	cfg := &leapmuxv1.MediaStreamConfig{MaxWidth: 640, MaxHeight: 480}
	w, err := mgr.Watch(ctx, &leapmuxv1.WatchComputerRequest{TabId: tabID, ViewerId: viewerID, Config: cfg}, true)
	require.NoError(t, err)
	defer w.Close()
	observer, err := mgr.Watch(ctx, &leapmuxv1.WatchComputerRequest{TabId: tabID, Config: cfg}, true)
	require.NoError(t, err)
	defer observer.Close()
	state, err = mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: state.GetSessionGeneration(), ViewerId: viewerID, PrivateEntry: true,
	})
	require.NoError(t, err)
	for _, watcher := range []*Watcher{w, observer} {
		for len(watcher.events) != 0 {
			<-watcher.Events()
		}
	}
	mgr.mu.Lock()
	comp := mgr.companion
	mgr.mu.Unlock()
	privateMedia := &computeripcv1.IpcEnvelope{
		Body: &computeripcv1.IpcEnvelope_MediaPacket{MediaPacket: &computeripcv1.MediaPacketEvent{
			TabId: tabID, SessionGeneration: state.GetSessionGeneration(),
			Packet: &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Video{
				Video: &leapmuxv1.MediaVideoFrame{Seq: 1, Keyframe: true},
			}},
		}},
	}
	mgr.handleCompanionEvent(comp, privateMedia)
	require.Len(t, w.events, 1)
	require.Empty(t, observer.events)
	publicState, err := mgr.SetControl(ctx, "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: state.GetSessionGeneration(),
		Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL,
	})
	require.NoError(t, err)
	require.Greater(t, publicState.GetSessionGeneration(), state.GetSessionGeneration())
	mgr.handleCompanionEvent(comp, privateMedia)
	for _, watcher := range []*Watcher{w, observer} {
		require.NotNil(t, (<-watcher.Events()).GetClearFrame())
		require.NotNil(t, (<-watcher.Events()).GetState())
		require.Empty(t, watcher.events)
	}
}

func TestComputerWatchRoutesMediaAndFeedbackByTier(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sockURL := locallistentest.UniqueListenURL(t, "comp-watch-tiers")
	mgr, err := startManager(ManagerConfig{SocketURL: sockURL})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(mgr) })
	conn, _ := connectFakeCompanion(t, mgr, sockURL)
	received := startFakeCompanionResponder(t, conn)
	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE)
	require.NoError(t, err)
	const tabID = "comp-watch-tiers"
	state, err := mgr.OpenSession(ctx, SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	<-received
	open := func(config *leapmuxv1.MediaStreamConfig) *Watcher {
		w, err := mgr.Watch(ctx, &leapmuxv1.WatchComputerRequest{TabId: tabID, Config: config}, true)
		require.NoError(t, err)
		t.Cleanup(w.Close)
		require.NotNil(t, (<-w.Events()).GetState())
		return w
	}
	low := open(&leapmuxv1.MediaStreamConfig{MaxWidth: 1280, MaxHeight: 720, MaxFps: 15, EnableAudio: true, SeparateCursor: true})
	require.Nil(t, (<-received).GetUpdateStreamConfig().GetLowTierConfig())
	feedback := (<-received).GetMediaFeedback()
	require.True(t, feedback.GetFeedback().GetRequestKeyframe())
	require.False(t, feedback.GetLowTier())
	high := open(&leapmuxv1.MediaStreamConfig{MaxWidth: 1920, MaxHeight: 1080, MaxFps: 30})
	update := (<-received).GetUpdateStreamConfig()
	require.EqualValues(t, 1920, update.GetStreamConfig().GetMaxWidth())
	require.True(t, update.GetStreamConfig().GetEnableAudio())
	require.True(t, update.GetStreamConfig().GetSeparateCursor())
	require.EqualValues(t, 1280, update.GetLowTierConfig().GetMaxWidth())
	feedback = (<-received).GetMediaFeedback()
	require.True(t, feedback.GetFeedback().GetRequestKeyframe())
	require.False(t, feedback.GetLowTier())
	feedback = (<-received).GetMediaFeedback()
	require.True(t, feedback.GetFeedback().GetRequestKeyframe())
	require.True(t, feedback.GetLowTier())

	mgr.mu.Lock()
	comp := mgr.companion
	mgr.mu.Unlock()
	for i, lowTier := range []bool{false, true} {
		mgr.handleCompanionEvent(comp, &computeripcv1.IpcEnvelope{
			Body: &computeripcv1.IpcEnvelope_MediaPacket{MediaPacket: &computeripcv1.MediaPacketEvent{
				TabId: tabID, SessionGeneration: state.GetSessionGeneration(), LowTier: lowTier,
				Packet: &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Video{
					Video: &leapmuxv1.MediaVideoFrame{Seq: uint64(i + 1), Keyframe: true},
				}},
			}},
		})
	}
	require.EqualValues(t, 1, (<-high.Events()).GetMedia().GetVideo().GetSeq())
	require.EqualValues(t, 2, (<-low.Events()).GetMedia().GetVideo().GetSeq())
	require.Nil(t, low.ApplyFeedback(ctx, "", nil, &leapmuxv1.MediaFeedback{LastDecodedSeq: 2}))
	require.Nil(t, high.ApplyFeedback(ctx, "", nil, &leapmuxv1.MediaFeedback{LastDecodedSeq: 1}))
	firstFeedback := (<-received).GetMediaFeedback()
	secondFeedback := (<-received).GetMediaFeedback()
	require.True(t, firstFeedback.GetLowTier())
	require.EqualValues(t, 2, firstFeedback.GetFeedback().GetLastDecodedSeq())
	require.False(t, secondFeedback.GetLowTier())
	require.EqualValues(t, 1, secondFeedback.GetFeedback().GetLastDecodedSeq())
	require.Empty(t, high.events)
	require.Empty(t, low.events)
	mgr.handleCompanionEvent(comp, &computeripcv1.IpcEnvelope{
		Body: &computeripcv1.IpcEnvelope_MediaPacket{MediaPacket: &computeripcv1.MediaPacketEvent{
			TabId: tabID, SessionGeneration: state.GetSessionGeneration(),
			Packet: &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Audio{Audio: &leapmuxv1.MediaAudioPacket{}}},
		}},
	})
	require.NotNil(t, (<-low.Events()).GetMedia().GetAudio())
	require.Empty(t, high.events)

	high.Close()
	update = (<-received).GetUpdateStreamConfig()
	require.EqualValues(t, 1280, update.GetStreamConfig().GetMaxWidth())
	require.Nil(t, update.GetLowTierConfig())
}

func TestComputerWatchRebasesCreditWhenEncoderTierChanges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sockURL := locallistentest.UniqueListenURL(t, "comp-watch-tier-credit")
	mgr, err := startManager(ManagerConfig{SocketURL: sockURL})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(mgr) })
	conn, _ := connectFakeCompanion(t, mgr, sockURL)
	received := startFakeCompanionResponder(t, conn)
	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE)
	require.NoError(t, err)
	const tabID = "comp-watch-tier-credit"
	state, err := mgr.OpenSession(ctx, SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	generation := state.GetSessionGeneration()
	<-received
	open := func(width int32) *Watcher {
		w, err := mgr.Watch(ctx, &leapmuxv1.WatchComputerRequest{
			TabId: tabID, Config: &leapmuxv1.MediaStreamConfig{MaxWidth: width, MaxHeight: 720},
		}, true)
		require.NoError(t, err)
		t.Cleanup(w.Close)
		require.NotNil(t, (<-w.Events()).GetState())
		return w
	}
	mgr.mu.Lock()
	comp := mgr.companion
	mgr.mu.Unlock()
	frame := func(lowTier bool, seq uint64, keyframe bool) {
		mgr.handleCompanionEvent(comp, &computeripcv1.IpcEnvelope{
			Body: &computeripcv1.IpcEnvelope_MediaPacket{MediaPacket: &computeripcv1.MediaPacketEvent{
				TabId: tabID, SessionGeneration: generation, LowTier: lowTier,
				Packet: &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Video{
					Video: &leapmuxv1.MediaVideoFrame{Seq: seq, Keyframe: keyframe, Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264},
				}},
			}},
		})
	}
	feedback := func(w *Watcher, seq uint64) {
		t.Helper()
		require.Nil(t, w.ApplyFeedback(ctx, "", nil, &leapmuxv1.MediaFeedback{LastDecodedSeq: seq}))
	}
	nextVideo := func(w *Watcher) uint64 {
		t.Helper()
		for len(w.events) > 0 {
			if video := (<-w.Events()).GetMedia().GetVideo(); video != nil {
				return video.GetSeq()
			}
		}
		t.Fatal("watcher received no video")
		return 0
	}
	low := open(640)
	require.NotNil(t, (<-received).GetUpdateStreamConfig())
	require.NotNil(t, (<-received).GetMediaFeedback())

	frame(false, 100, true)
	previousPrimarySeq := nextVideo(low)
	high := open(1280)
	require.NotNil(t, (<-received).GetUpdateStreamConfig())
	require.True(t, (<-received).GetMediaFeedback().GetFeedback().GetRequestKeyframe())

	frame(true, 1, false)
	require.Empty(t, low.events, "a moved watcher must wait for a keyframe")
	frame(true, 2, true)
	lowSeq := nextVideo(low)
	require.Greater(t, lowSeq, previousPrimarySeq, "the decoder must see increasing sequence numbers across tiers")
	frame(false, 101, true)
	highSeq := nextVideo(high)

	// Acknowledgements from the previous encoder may arrive after the first
	// frame of the new encoder. Reject those and acknowledgements for unsent frames.
	feedback(low, previousPrimarySeq)
	feedback(low, lowSeq+1)
	feedback(low, lowSeq)
	feedback(high, highSeq)
	for {
		fb := (<-received).GetMediaFeedback()
		if fb.GetFeedback().GetLastDecodedSeq() == 0 {
			continue
		}
		require.True(t, fb.GetLowTier())
		require.EqualValues(t, 2, fb.GetFeedback().GetLastDecodedSeq())
		break
	}
	fb := (<-received).GetMediaFeedback()
	require.False(t, fb.GetLowTier())
	require.EqualValues(t, 101, fb.GetFeedback().GetLastDecodedSeq())

	high.Close()
	require.NotNil(t, (<-received).GetUpdateStreamConfig())
	require.True(t, (<-received).GetMediaFeedback().GetFeedback().GetRequestKeyframe())
	frame(false, 102, true)
	primarySeq := nextVideo(low)
	require.Greater(t, primarySeq, lowSeq)
	feedback(low, lowSeq)
	feedback(low, primarySeq)
	fb = (<-received).GetMediaFeedback()
	require.False(t, fb.GetLowTier())
	require.EqualValues(t, 102, fb.GetFeedback().GetLastDecodedSeq())
}

func TestReplacingCompanionRequiresFreshExplicitHandback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sockURL := locallistentest.UniqueListenURL(t, "comp-reconnect-boundary")
	mgr, err := startManager(ManagerConfig{SocketURL: sockURL})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(mgr) })
	first, _ := connectFakeCompanion(t, mgr, sockURL)
	_ = startFakeCompanionResponder(t, first)
	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)
	const tabID = "comp-reconnect-boundary"
	state, err := mgr.OpenSession(ctx, SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, BoundAgentID: "agent-1"})
	require.NoError(t, err)
	control := &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: state.GetSessionGeneration(),
		Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
	}
	_, err = mgr.SetControl(ctx, "user-1", control)
	require.NoError(t, err)
	second, _ := connectFakeCompanion(t, mgr, sockURL)
	_ = startFakeCompanionResponder(t, second)
	paused := mgr.SessionState(tabID)
	require.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK, paused.GetStatus())
	require.Greater(t, paused.GetSessionGeneration(), state.GetSessionGeneration())
	_, err = mgr.SetControl(ctx, "user-1", control)
	require.ErrorContains(t, err, "stale")
	control.SessionGeneration = paused.GetSessionGeneration()
	_, err = mgr.SetControl(ctx, "user-1", control)
	require.ErrorContains(t, err, "explicit handback")
	control.ExplicitHandback = true
	resumed, err := mgr.SetControl(ctx, "user-1", control)
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE, resumed.GetStatus())
}

func TestComputerWatchUsesCommonCodecsWithinTier(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sockURL := locallistentest.UniqueListenURL(t, "comp-watch-codecs")
	mgr, err := startManager(ManagerConfig{SocketURL: sockURL})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(mgr) })
	conn, _ := connectFakeCompanion(t, mgr, sockURL)
	received := startFakeCompanionResponder(t, conn)
	err = setLocalPolicy(t, mgr, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE)
	require.NoError(t, err)
	const tabID = "comp-watch-codecs"
	state, err := mgr.OpenSession(ctx, SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	<-received
	const jpeg = leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG
	const h264 = leapmuxv1.MediaCodec_MEDIA_CODEC_H264
	watch := func(codecs ...leapmuxv1.MediaCodec) (*Watcher, error) {
		return mgr.Watch(ctx, &leapmuxv1.WatchComputerRequest{
			TabId: tabID, Config: &leapmuxv1.MediaStreamConfig{MaxWidth: 640, MaxHeight: 480, SupportedCodecs: codecs},
		}, true)
	}
	jpegViewer, err := watch(jpeg)
	require.NoError(t, err)
	defer jpegViewer.Close()
	require.Equal(t, []leapmuxv1.MediaCodec{jpeg}, (<-received).GetUpdateStreamConfig().GetStreamConfig().GetSupportedCodecs())
	require.True(t, (<-received).GetMediaFeedback().GetFeedback().GetRequestKeyframe())
	multiViewer, err := watch(h264, jpeg)
	require.NoError(t, err)
	defer multiViewer.Close()
	require.Equal(t, []leapmuxv1.MediaCodec{jpeg}, (<-received).GetUpdateStreamConfig().GetStreamConfig().GetSupportedCodecs())
	require.True(t, (<-received).GetMediaFeedback().GetFeedback().GetRequestKeyframe())

	require.NotNil(t, (<-jpegViewer.Events()).GetState())
	require.NotNil(t, (<-multiViewer.Events()).GetState())
	mgr.mu.Lock()
	comp := mgr.companion
	mgr.mu.Unlock()
	for i, codec := range []leapmuxv1.MediaCodec{h264, jpeg} {
		mgr.handleCompanionEvent(comp, &computeripcv1.IpcEnvelope{
			Body: &computeripcv1.IpcEnvelope_MediaPacket{MediaPacket: &computeripcv1.MediaPacketEvent{
				TabId: tabID, SessionGeneration: state.GetSessionGeneration(),
				Packet: &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Video{
					Video: &leapmuxv1.MediaVideoFrame{Seq: uint64(i + 1), Codec: codec, Keyframe: true},
				}},
			}},
		})
	}
	require.Len(t, jpegViewer.events, 1)
	require.Equal(t, jpeg, (<-jpegViewer.Events()).GetMedia().GetVideo().GetCodec())
	require.Equal(t, h264, (<-multiViewer.Events()).GetMedia().GetVideo().GetCodec())
	require.Equal(t, jpeg, (<-multiViewer.Events()).GetMedia().GetVideo().GetCodec())

	_, err = watch(h264)
	require.ErrorContains(t, err, "common video codec")
	require.Empty(t, received)

	jpegViewer.Close()
	require.Equal(t, []leapmuxv1.MediaCodec{h264, jpeg}, (<-received).GetUpdateStreamConfig().GetStreamConfig().GetSupportedCodecs())
	require.True(t, (<-received).GetMediaFeedback().GetFeedback().GetRequestKeyframe())
}

func TestComputerPolicyReachesIdleCompanion(t *testing.T) {
	t.Parallel()
	addr := locallistentest.UniqueListenURL(t, "policy-update")
	m, err := startManager(ManagerConfig{SocketURL: addr, Queries: openTestQueries(t)})
	require.NoError(t, err)
	defer shutDown(m)
	conn, _ := connectFakeCompanion(t, m, addr)
	calls := startFakeCompanionResponder(t, conn)
	err = setLocalPolicy(t, m, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)
	for _, hotkey := range []string{"Ctrl+Shift+Escape", DefaultPanicHotkey, "Ctrl+Shift+Escape"} {
		_, err = m.SetRemotePolicy(t.Context(), "user", &leapmuxv1.SetComputerPolicyRequest{PanicHotkey: hotkey})
		require.NoError(t, err)
		select {
		case env := <-calls:
			policy := env.GetUpdatePolicy()
			require.NotNil(t, policy)
			assert.Equal(t, hotkey, policy.GetPanicHotkey())
		default:
			t.Error("Worker acknowledged the policy without confirming it with the companion")
		}
	}
	_, err = m.SetRemotePolicy(t.Context(), "user", &leapmuxv1.SetComputerPolicyRequest{PanicHotkey: "Ctrl+Bogus"})
	require.Error(t, err)
	row, err := m.cfg.Queries.GetComputerPolicy(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "Ctrl+Shift+Escape", row.PanicHotkey)
}

func TestComputerRecordingCaptureTimeAndEviction(t *testing.T) {
	t.Parallel()
	clk := quartz.NewMock(t)
	addr := locallistentest.UniqueListenURL(t, "recording-eviction")
	// The two stills fit the quota, but not with the frame of the user too.
	store := mediarecord.NewRecorder(mediarecord.Config{RootDir: t.TempDir(), Quota: 5_000, Clock: clk})
	m, err := startManager(ManagerConfig{SocketURL: addr, DataDir: t.TempDir(), Recorder: store, Clock: clk})
	require.NoError(t, err)
	defer shutDown(m)
	conn, _ := connectFakeCompanion(t, m, addr)
	calls := startFakeCompanionResponder(t, conn)
	ctx := t.Context()
	err = setLocalPolicy(t, m, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)
	const tab = "recording"
	state, err := m.OpenSession(ctx, SessionOptions{TabID: tab, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, BoundAgentID: "agent"})
	require.NoError(t, err)
	id, err := startTestRecording(m, tab, false, "agent")
	require.NoError(t, err)
	m.mu.Lock()
	comp := m.companion
	start := m.sessions[tab].recording.StartUnixMs()
	m.mu.Unlock()
	clk.Advance(500 * time.Millisecond).MustWait(ctx)
	for i, offset := range []int64{0, 80} {
		chunk := &computeripcv1.RecordingMediaChunkEvent{TabId: tab, RecordingId: id, SessionGeneration: state.GetSessionGeneration(), StillImage: make([]byte, 2048)}
		if i == 0 {
			chunk.Packet = &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Video{Video: &leapmuxv1.MediaVideoFrame{CapturedUnixUs: (start + offset) * 1000}}}
		} else {
			chunk.CapturedUnixUs = (start + offset) * 1000
		}
		m.handleCompanionEvent(comp, &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_RecordingMediaChunk{RecordingMediaChunk: chunk}})
	}
	waitForRecordingWrites(t, m, tab)
	result, err := m.ReadRecording(ctx, readStills(tab, id))
	require.NoError(t, err)
	assert.Equal(t, []int64{0, 80}, result.GetStillOffsetsMs())
	other, err := store.Start(mediarecord.StartOptions{Kind: mediarecord.BrowserKind, TabID: "other", ByUser: true})
	require.NoError(t, err)
	defer store.Stop(other, "")
	store.AppendMJPEGFrame(other, make([]byte, 2048), clk.Now().UnixMilli())
	require.Empty(t, store.List(mediarecord.ComputerKind, tab))
	require.Eventually(t, func() bool { return !m.SessionState(tab).GetRecording() }, 2*time.Second, 10*time.Millisecond)
	assert.Contains(t, m.SessionState(tab).GetRecordingStatus(), "make room")
	require.Eventually(t, func() bool {
		select {
		case call := <-calls:
			return call.GetStopRecordingEncoder().GetRecordingId() == id
		default:
			return false
		}
	}, 2*time.Second, 10*time.Millisecond)
	replacement, err := startTestRecording(m, tab, true, "")
	require.NoError(t, err)
	assert.NotEqual(t, id, replacement)
	assert.Empty(t, m.SessionState(tab).GetRecordingStatus())
}

func TestComputerPolicyDisconnectsOnUnconfirmedChange(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	addr := locallistentest.UniqueListenURL(t, "policy-refusal")
	m, err := startManager(ManagerConfig{SocketURL: addr})
	require.NoError(t, err)
	defer shutDown(m)
	conn, _ := connectFakeCompanion(t, m, addr)
	err = setLocalPolicy(t, m, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)
	require.NoError(t, err)
	finished := make(chan error, 1)
	go func() {
		_, err := m.SetRemotePolicy(ctx, "user", &leapmuxv1.SetComputerPolicyRequest{PanicHotkey: "Ctrl+Shift+Escape"})
		finished <- err
	}()
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	update, err := readIPCEnvelope(conn)
	require.NoError(t, err)
	require.NotNil(t, update.GetUpdatePolicy())
	require.NoError(t, writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{
		RequestId: update.GetRequestId(),
		Body:      &computeripcv1.IpcEnvelope_ErrorResp{ErrorResp: &computeripcv1.IpcErrorResponse{Message: "cannot apply the policy"}},
	}))
	require.ErrorContains(t, <-finished, "cannot apply the policy")
	_, err = readIPCEnvelope(conn)
	require.ErrorIs(t, err, io.EOF)
}

// No t.Parallel, because the default directory comes from the environment.
func TestAvailabilityGivesTheEnableCommandOfThisWorker(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_DATA_HOME", root)
	const command = "leapmux daemon worker computer enable"
	standard := filepath.Join(root, "leapmux", "worker")
	other := filepath.Join(root, "second worker")
	alias := filepath.Join(root, "alias")
	require.NoError(t, os.MkdirAll(standard, 0o700))
	for _, tc := range []struct{ name, dataDir, want string }{
		{"default directory", standard, command},
		{"another directory", other, command + " --data-dir " + shellquote.ForOS(runtime.GOOS).Quote(other)},
		{"another name of the default directory", alias, command},
		{"no directory", "", command},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.dataDir == alias {
				if err := os.Symlink(standard, alias); err != nil {
					t.Skipf("this account cannot create a symbolic link: %v", err)
				}
			}
			m, err := startManager(ManagerConfig{DataDir: tc.dataDir, DeferListener: true})
			require.NoError(t, err)
			t.Cleanup(func() { shutDown(m) })
			assert.Equal(t, tc.want, m.Availability(t.Context()).GetEnableCommand())
			connectTestCompanion(t, m)
			assert.Equal(t, tc.want, m.Availability(t.Context()).GetEnableCommand(), "the companion does not know the directory")
		})
	}
}

type observedWriteConn struct {
	net.Conn
	firstWrite chan struct{}
	once       sync.Once
}

func (c *observedWriteConn) Write(p []byte) (int, error) {
	c.once.Do(func() { close(c.firstWrite) })
	return c.Conn.Write(p)
}

func TestCompanionPendingHello(t *testing.T) {
	t.Parallel()
	m, err := startManager(ManagerConfig{DeferListener: true})
	require.NoError(t, err)
	defer shutDown(m)
	local, peer := net.Pipe()
	defer func() { _ = peer.Close() }()
	conn := &observedWriteConn{Conn: local, firstWrite: make(chan struct{})}
	m.wg.Go(func() {
		m.runCompanionStream(conn, 7, &computeripcv1.CompanionHello{
			Availability: &leapmuxv1.ComputerAvailability{Os: "linux"},
		})
	})
	<-conn.firstWrite
	assert.False(t, m.Availability(t.Context()).GetCompanionConnected(), "unacknowledged companion received authority")
	hello, err := readIPCEnvelope(peer)
	require.NoError(t, err)
	require.NotNil(t, hello.GetWorkerHelloAck())
	require.Equal(t, uint64(7), hello.GetRequestId())
	go func() { _, _ = io.Copy(io.Discard, peer) }()
	require.Eventually(t, func() bool { return m.Availability(t.Context()).GetCompanionConnected() }, testWait, time.Millisecond)
}

func TestRecordingPermissionIsRequestedOnlyOnEnable(t *testing.T) {
	t.Parallel()
	for _, before := range []bool{false, true} {
		for _, disable := range []bool{false, true} {
			m := newTestManager(t, ManagerConfig{})
			ask := func(e *computeripcv1.IpcEnvelope) bool { return e.GetGetAvailability().GetRequestScreenRecording() }
			if before {
				m.requestScreenRecording()
			}
			if disable {
				require.NoError(t, setLocalPolicy(t, m, policyOff))
			}
			c := connectTestCompanion(t, m)
			settle(t, m)
			expected := 0
			if before && !disable {
				expected = 1
			}
			assert.Len(t, c.requestsWhere(ask), expected)
			m.requestScreenRecording()
			settle(t, m)
			if !disable {
				expected++
			}
			assert.Len(t, c.requestsWhere(ask), expected)
			replacement := connectTestCompanion(t, m)
			settle(t, m)
			assert.Empty(t, replacement.requestsWhere(ask))
		}
	}
}

func TestDisableCancelsPendingPermissionBeforePolicyCleanup(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	m.requestScreenRecording()
	// A companion can connect after publication but before applyPolicy gets policyMu.
	m.publishReduction(defaultPolicy(), m.newLocalPolicyUpdate(policyOff))
	c := connectTestCompanion(t, m)
	settle(t, m)
	assert.Empty(t, c.requestsWhere(func(e *computeripcv1.IpcEnvelope) bool {
		return e.GetGetAvailability().GetRequestScreenRecording()
	}))
}

func TestManagerUsesIsolatedHostAvailability(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	first := m.Availability(t.Context())
	assert.Equal(t, "fixture", first.GetOs())
	first.Os = "changed"
	second := m.Availability(t.Context())
	assert.Equal(t, "fixture", second.GetOs())
	assert.False(t, second.GetCompanionConnected())
	connectTestCompanion(t, m, testHello{&leapmuxv1.ComputerAvailability{Os: "linux"}})
	assert.Equal(t, "linux", m.Availability(t.Context()).GetOs())
}
