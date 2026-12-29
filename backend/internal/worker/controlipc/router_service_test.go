package controlipc_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/controlipc/controlipctest"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/worker/service"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func newRouterService(t *testing.T) (*service.Service, *channel.Dispatcher, *controlipc.Router) {
	t.Helper()
	database, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), database))
	send := func(*leapmuxv1.ConnectRequest) error { return nil }
	// These calls stay inside the local router and never open an encrypted channel.
	channels := channel.NewManager("worker-test", nil, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, send, nil, 0, 0)
	svc := service.New(service.Config{DB: database, Channels: channels, Send: send,
		Agents: agent.NewManager(providers.Registry(), nil), Terminals: terminal.NewManager(),
		HomeDir: t.TempDir(), DataDir: t.TempDir(), SeedRegisteredBy: "router-owner",
		PublishTab: func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
			return nil, errors.New("unexpected tab publication in a local router fixture")
		},
		ResolveTabPublication: func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
			return nil, errors.New("unexpected publication resolution in a local router fixture")
		},
		CancelTabPublication: func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
			return 0, errors.New("unexpected publication cancellation in a local router fixture")
		},
	})
	dispatcher := channel.NewDispatcher()
	service.RegisterAll(dispatcher, svc)
	t.Cleanup(func() {
		dispatcher.CloseAdmission()
		svc.PrivateEvents.Stop()
		svc.Shutdown()
		channels.CloseAll()
		require.True(t, dispatcher.WaitHandlers(30*time.Second), "router fixture handlers did not join")
	})
	return svc, dispatcher, &controlipc.Router{WorkerID: "router-worker", UserID: userid.MustNew("router-owner"), LocalDispatcher: dispatcher, Streams: svc}
}

func TestRouterRealWatchHandlersEndOnParentCancellation(t *testing.T) {
	for _, private := range []bool{false, true} {
		name := "watch events"
		if private {
			name = "private events"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				svc, dispatcher, router := newRouterService(t)
				method := leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure
				var request proto.Message = &leapmuxv1.WatchEventsRequest{UpdateId: 1}
				if private {
					dir := t.TempDir()
					require.NoError(t, svc.TabPayloads.Register(t.Context(), service.RegisterTabPayloadParams{
						UserID: "router-owner", TabID: "snapshot-file", Payload: &leapmuxv1.TabPayload{WorkingDir: dir,
							Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: filepath.Join(dir, "file.txt")}},
						},
					}))
					method = leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure
					request = &leapmuxv1.WatchWorkerPrivateEventsRequest{
						Domains: []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS},
					}
				}
				payload, err := proto.Marshal(request)
				require.NoError(t, err)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				frames := make(chan []byte, 1)
				// The once closure forwards the actual first frame without blocking a send.
				var forward sync.Once
				done := make(chan error, 1)
				go func() {
					done <- router.StreamInner(ctx, controlipc.TokenInfo{UserID: router.UserID, WorkerID: router.WorkerID, TabID: "router-tab"}, "worker."+method, payload, "", "request-cancel", func(frame *leapmuxv1.InnerStreamMessage) error {
						if len(frame.GetPayload()) > 0 {
							forward.Do(func() { frames <- append([]byte(nil), frame.GetPayload()...) })
						}
						return nil
					})
				}()
				frame := <-frames
				if private {
					var event leapmuxv1.WorkerPrivateEvent
					require.NoError(t, proto.Unmarshal(frame, &event))
					require.NotNil(t, event.GetStateUpdate().GetTabPayloadRegistered())
					assert.Equal(t, "snapshot-file", event.GetStateUpdate().GetTabPayloadRegistered().GetTabId())
				} else {
					var event leapmuxv1.WatchEventsResponse
					require.NoError(t, proto.Unmarshal(frame, &event))
					require.NotNil(t, event.GetUpdateAck())
					assert.Equal(t, uint64(1), event.GetUpdateAck().GetUpdateId())
				}
				assert.False(t, dispatcher.WaitHandlers(0), "initial frame must arrive while the real handler remains active")
				cancel()
				synctest.Wait()
				joined := false
				select {
				case err := <-done:
					require.NoError(t, err)
					joined = true
				default:
					t.Error("idle router stream ignored request cancellation")
				}
				assert.True(t, dispatcher.WaitHandlers(0), "request cancellation must join the real handler before bus shutdown")
				if !joined {
					svc.PrivateEvents.Stop()
					require.NoError(t, <-done)
				}
				_, active := router.StreamCancellers.Load("request-cancel")
				assert.False(t, active)
			})
		})
	}
}

func TestRouterRealWatchReplacementPreservesItsNewOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, dispatcher, router := newRouterService(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		start := func(revision uint64) (<-chan uint64, <-chan error) {
			payload, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{UpdateId: revision})
			require.NoError(t, err)
			acks := make(chan uint64, 1)
			done := make(chan error, 1)
			go func() {
				done <- router.StreamInner(ctx, controlipc.TokenInfo{UserID: router.UserID, WorkerID: router.WorkerID, TabID: "router-tab"}, "worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, payload, "", "replacement", func(frame *leapmuxv1.InnerStreamMessage) error {
					var event leapmuxv1.WatchEventsResponse
					if err := proto.Unmarshal(frame.GetPayload(), &event); err != nil {
						return err
					}
					if ack := event.GetUpdateAck(); ack != nil {
						acks <- ack.GetUpdateId()
					}
					return nil
				})
			}()
			return acks, done
		}
		firstAck, firstDone := start(1)
		assert.Equal(t, uint64(1), <-firstAck)
		secondAck, secondDone := start(2)
		assert.Equal(t, uint64(2), <-secondAck)
		require.NoError(t, <-firstDone)
		revision, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{UpdateId: 3})
		require.NoError(t, err)
		require.NoError(t, reviseStream(router, "replacement", revision))
		assert.Equal(t, uint64(3), <-secondAck, "old release must preserve the replacement controller")
		_, active := router.StreamCancellers.Load("replacement")
		assert.True(t, active, "old stream cleanup must preserve its replacement")
		cancel()
		require.NoError(t, <-secondDone)
		require.True(t, dispatcher.WaitHandlers(30*time.Second))
		_, active = router.StreamCancellers.Load("replacement")
		assert.False(t, active)
	})
}

func TestRouter_SshHostService_EnforcesLocalCallerCeiling(t *testing.T) {
	_, _, router := newRouterService(t)

	for _, tc := range []struct {
		name  string
		tabID string
	}{
		{name: "tab_token", tabID: "router-tab"},
		{name: "quake_terminal_token", tabID: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok := controlipc.TokenInfo{
				UserID:   router.UserID,
				WorkerID: router.WorkerID,
				TabID:    tc.tabID,
			}

			// ListSshHosts requires SCOPE_WORKER_READ, which is within the local IPC ceiling.
			listPayload, err := proto.Marshal(&leapmuxv1.ListSshHostsRequest{})
			require.NoError(t, err)
			listResp, err := router.CallInner(t.Context(), tok, "worker."+leapmuxv1connect.SshHostServiceListSshHostsProcedure, listPayload, "")
			require.NoError(t, err)
			require.Nil(t, listResp.GetError(), "ListSshHosts must succeed through local IPC")
			var decoded leapmuxv1.ListSshHostsResponse
			require.NoError(t, proto.Unmarshal(listResp.GetPayload(), &decoded))
			assert.Empty(t, decoded.GetHosts())

			// Every SCOPE_WORKER_ADMIN SSH RPC must be refused with PermissionDenied.
			for _, denied := range []struct {
				name      string
				procedure string
				msg       proto.Message
			}{
				{
					name:      "CreateSshHost",
					procedure: leapmuxv1connect.SshHostServiceCreateSshHostProcedure,
					msg:       &leapmuxv1.CreateSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}},
				},
				{
					name:      "ConnectSshHost",
					procedure: leapmuxv1connect.SshHostServiceConnectSshHostProcedure,
					msg:       &leapmuxv1.ConnectSshHostRequest{Id: "ssh-1"},
				},
				{
					name:      "TestSshHost",
					procedure: leapmuxv1connect.SshHostServiceTestSshHostProcedure,
					msg:       &leapmuxv1.TestSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}},
				},
			} {
				t.Run(denied.name, func(t *testing.T) {
					body, err := proto.Marshal(denied.msg)
					require.NoError(t, err)
					resp, err := router.CallInner(t.Context(), tok, "worker."+denied.procedure, body, "")
					require.NoError(t, err)
					require.NotNil(t, resp.GetError(), "%s must be denied through local IPC", denied.name)
					assert.Equal(t, int32(codes.PermissionDenied), resp.GetError().GetCode())
				})
			}
		})
	}
}

func TestRouter_WatchWorkerPrivateEvents_FiltersAndRelay(t *testing.T) {
	t.Parallel()

	t.Run("local IPC filters by domain and agent_id", func(t *testing.T) {
		t.Parallel()
		svc, _, router := newRouterService(t)
		reqPayload, err := proto.Marshal(&leapmuxv1.WatchWorkerPrivateEventsRequest{
			Domains:  []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS},
			AgentIds: []string{"agent-wanted"},
		})
		require.NoError(t, err)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		bootstrapped := make(chan struct{})
		wantedSeen := make(chan *leapmuxv1.AgentStateLevel, 4)
		var unwantedSeen atomic.Bool
		done := make(chan error, 1)
		go func() {
			done <- router.StreamInner(ctx, controlipc.TokenInfo{
				UserID: router.UserID, WorkerID: router.WorkerID, TabID: "router-tab",
			}, "worker."+leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, reqPayload, "", "priv-filter", func(frame *leapmuxv1.InnerStreamMessage) error {
				if len(frame.GetPayload()) == 0 {
					return nil
				}
				var evt leapmuxv1.WorkerPrivateEvent
				if err := proto.Unmarshal(frame.GetPayload(), &evt); err != nil {
					return err
				}
				if evt.GetStateUpdate().GetBootstrapComplete() != nil {
					close(bootstrapped)
					return nil
				}
				if st := evt.GetStateUpdate().GetAgentState(); st != nil {
					if st.GetAgentId() == "agent-wanted" {
						wantedSeen <- st
					} else {
						unwantedSeen.Store(true)
					}
				}
				return nil
			})
		}()
		<-bootstrapped
		svc.PrivateEvents.PublishAgentState(router.UserID, &leapmuxv1.AgentStateLevel{AgentId: "agent-other", Status: leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE}, "", 0)
		svc.PrivateEvents.PublishAgentState(router.UserID, &leapmuxv1.AgentStateLevel{AgentId: "agent-wanted", Status: leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE}, "", 0)
		got := <-wantedSeen
		assert.Equal(t, "agent-wanted", got.GetAgentId())
		assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, got.GetStatus())
		assert.False(t, unwantedSeen.Load(), "unrequested agent_id must not pass the local IPC filter")
		cancel()
		require.NoError(t, <-done)
	})

	t.Run("cross-worker relay forwards WatchWorkerPrivateEventsRequest payload", func(t *testing.T) {
		t.Parallel()
		xw := &fakeCrossWorker{resp: []byte("boot")}
		router := &controlipc.Router{
			WorkerID:    "worker-A",
			UserID:      userid.MustNew("user-1"),
			CallSource:  controlipctest.SourceOfToken,
			CrossWorker: xw,
		}
		req := &leapmuxv1.WatchWorkerPrivateEventsRequest{
			Domains:     []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS},
			TerminalIds: []string{"term-7"},
		}
		reqPayload, err := proto.Marshal(req)
		require.NoError(t, err)
		err = router.StreamInner(t.Context(), controlipc.TokenInfo{UserID: router.UserID, WorkerID: router.WorkerID},
			"worker."+leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, reqPayload, "worker-B", "xw-priv",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
		require.NoError(t, err)
		assert.Equal(t, "worker-B", xw.callTarget)
		assert.Equal(t, leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, xw.callMethod)
		var decoded leapmuxv1.WatchWorkerPrivateEventsRequest
		require.NoError(t, proto.Unmarshal(xw.callPayload, &decoded))
		assert.Equal(t, req.GetDomains(), decoded.GetDomains())
		assert.Equal(t, req.GetTerminalIds(), decoded.GetTerminalIds())
	})
}

type scopedRestartDispatch struct {
	dispatcher *channel.Dispatcher
	caller     channel.Caller
}

func (d *scopedRestartDispatch) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	d.caller = caller
	caller.Scopes = caller.Scopes.Without(leapmuxv1.Scope_SCOPE_AGENT_WRITE)
	d.dispatcher.DispatchWith(ctx, caller, req, w)
}

func TestRouterRestartAgent(t *testing.T) {
	t.Parallel()
	svc, dispatcher, router := newRouterService(t)
	_, err := svc.DB.ExecContext(t.Context(), "INSERT INTO agents (id) VALUES ('self')")
	require.NoError(t, err)
	payload, err := proto.Marshal(&leapmuxv1.RestartAgentRequest{AgentId: "self"})
	require.NoError(t, err)
	token := controlipc.TokenInfo{TabID: "self", UserID: router.UserID, WorkerID: router.WorkerID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
	reply, err := router.CallInner(t.Context(), token, "worker."+leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, payload, "")
	require.NoError(t, err)
	assert.Equal(t, int32(codes.FailedPrecondition), reply.GetError().GetCode())
	assert.Contains(t, reply.GetError().GetMessage(), "--allow-self")
	assert.False(t, svc.Agents.HasAgent("self"))

	limited := &scopedRestartDispatch{dispatcher: dispatcher}
	router.LocalDispatcher = limited
	for _, inspect := range []bool{false, true} {
		procedure := leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure
		var req proto.Message = &leapmuxv1.RestartAgentRequest{AgentId: "self", AllowSelf: true}
		if inspect {
			procedure = leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure
			req = &leapmuxv1.InspectAgentRestartRequest{AgentId: "self"}
		}
		payload, err := proto.Marshal(req)
		require.NoError(t, err)
		reply, err := router.CallInner(t.Context(), token, "worker."+procedure, payload, "")
		require.NoError(t, err)
		assert.True(t, limited.caller.IsLocalIPC())
		assert.Equal(t, "self", limited.caller.SourceTabID)
		assert.Equal(t, int32(codes.PermissionDenied), reply.GetError().GetCode())
		assert.False(t, svc.Agents.HasAgent("self"))
	}
}
