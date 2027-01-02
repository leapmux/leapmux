package worker

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/internal/worker/hub/fakehubtest"
	"github.com/leapmux/leapmux/internal/worker/service"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/drain"
)

const (
	managedTestWorkerID = "managed-worker"
	managedTestOwner    = "managed-owner"
	managedStop         = v1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_STOP
)

func TestStartManaged_LifecycleReconnectAndVerifierDrain(t *testing.T) {
	t.Parallel()

	ctx := testutil.WallClockContext(t)
	dataDir := t.TempDir()
	firstInfo := make(chan *v1.GetWorkerSystemInfoResponse, 1)
	reconnectInfo := make(chan *v1.GetWorkerSystemInfoResponse, 1)
	replacementInfo := make(chan *v1.GetWorkerSystemInfoResponse, 1)
	reviewID := make(chan string, 1)
	dropFirst := make(chan struct{})
	var streams atomic.Int32
	hubURL := fakehubtest.Start(t, func(streamCtx context.Context, stream *fakehubtest.Stream) {
		n := streams.Add(1)
		call, err := openManagedTestChannel(streamCtx, stream, fmt.Sprintf("channel-%d", n))
		if !assert.NoError(t, err) {
			return
		}
		info := new(v1.GetWorkerSystemInfoResponse)
		if !assert.NoError(t, call(rpc.WorkerSystemServiceGetWorkerSystemInfoProcedure, &v1.GetWorkerSystemInfoRequest{}, info)) {
			return
		}
		switch n {
		case 1:
			firstInfo <- info
			select {
			case <-dropFirst:
			case <-ctx.Done():
			}
			return
		case 2:
			reconnectInfo <- info
			receipt := new(v1.ReviewWorkerLifecycleResponse)
			if !assert.NoError(t, call(rpc.WorkerSystemServiceReviewWorkerLifecycleProcedure, &v1.ReviewWorkerLifecycleRequest{Action: managedStop, AttemptId: info.AttemptId}, receipt)) {
				return
			}
			reviewID <- receipt.ReviewId
		case 3:
			replacementInfo <- info
		default:
			t.Errorf("unexpected Worker connection %d", n)
			return
		}
		_ = stream.ReadUntilClosed(streamCtx)
	})

	endpoint := testHubEndpoint(t, hubURL)
	gate := new(drain.Gate)
	entered, sampleFinished, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	canceled := make(chan error, 1)
	releaseSample := sync.OnceFunc(func() { close(release) })
	var inspections atomic.Int32
	databaseClosed := make(chan struct{})
	deps := defaultManagedDeps()
	deps.register = func(_ context.Context, _ *hubtransport.Endpoint, _ hub.RegistrationOptions) (*hub.RegistrationResult, error) {
		return &hub.RegistrationResult{WorkerID: managedTestWorkerID, AuthToken: "fixture-token"}, nil
	}
	setupAccount := testWorkerSetupAccount(t)
	deps.run = func(ctx context.Context, cfg RunConfig) error {
		return run(ctx, cfg, runCleanup{
			setupAccount: setupAccount,
			inspectGate:  gate,
			configureService: func(svc *service.Service) {
				inventory := svc.LifecycleInventory
				svc.LifecycleInventory = func(ctx context.Context, owner userid.UserID, workerID string) (*service.LifecycleInventory, error) {
					if inspections.Add(1) != 2 {
						return inventory(ctx, owner, workerID)
					}
					close(entered)
					defer close(sampleFinished)
					<-ctx.Done()
					canceled <- ctx.Err()
					<-release
					return nil, ctx.Err()
				}
			},
			closeDatabase: func(database *sql.DB) error {
				select {
				case <-sampleFinished:
				default:
					t.Error("the Worker closed its database before the verifier finished sampling")
				}
				close(databaseClosed)
				return database.Close()
			},
			closeDirectory: (*lifecycle.DirectoryLease).Close,
		})
	}
	cfg := ManagedConfig{
		InstanceID: "73294f2c-4485-479c-be88-0add346938d8",
		DataDir:    dataDir, HubEndpoint: endpoint,
		MintRegistrationKey: func(context.Context) (string, error) { return "fixture-registration-key", nil },
	}
	instance, err := startManaged(ctx, cfg, deps)
	require.NoError(t, err)
	t.Cleanup(func() {
		releaseSample()
		assert.NoError(t, instance.Stop())
	})
	first := testutil.Receive(t, firstInfo, "the first live lifecycle descriptor")
	require.Equal(t, v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, first.LaunchKind)
	require.Equal(t, cfg.InstanceID, first.AttemptId)
	require.Empty(t, first.RestartOperationId)
	close(dropFirst)
	reconnected := testutil.Receive(t, reconnectInfo, "the lifecycle descriptor on a reconnected stream")
	assert.Equal(t, first.LaunchKind, reconnected.LaunchKind)
	assert.Equal(t, first.AttemptId, reconnected.AttemptId)
	assert.Equal(t, first.RestartOperationId, reconnected.RestartOperationId)

	receipt := testutil.Receive(t, reviewID, "a receipt from the reconnected Worker")
	require.NotEmpty(t, receipt)
	admission := make(chan error, 1)
	var commits atomic.Int32
	commit := func() error { commits.Add(1); return nil }
	go func() { admission <- instance.AdmitReviewedStop(ctx, receipt, commit) }()
	testutil.Receive(t, entered, "the real verifier to enter its second impact sample")
	stopped := make(chan error, 1)
	go func() { stopped <- instance.Stop() }()
	require.ErrorIs(t, testutil.Receive(t, canceled, "Stop to cancel the verifier"), context.Canceled)
	require.Eventually(t, gate.DrainPending, 3*time.Second, time.Millisecond, "Stop must wait for the admitted verifier")
	require.ErrorIs(t, instance.AdmitReviewedStop(ctx, receipt, commit), lifecycle.ErrInstanceStopping)
	select {
	case <-databaseClosed:
		t.Fatal("Stop closed the database while the verifier was still sampling")
	default:
	}
	root, err := lifecycle.CanonicalDir(dataDir)
	require.NoError(t, err)
	held, err := lifecycle.ProbeLockAt(lifecycle.PathsOf(root).DataLock)
	require.NoError(t, err)
	require.True(t, held, "Stop must keep ownership until the verifier finishes")

	releaseSample()
	require.Error(t, testutil.Receive(t, admission, "the verifier to refuse admission"))
	require.NoError(t, testutil.Receive(t, stopped, "the managed Worker to finish Stop"))
	require.Zero(t, commits.Load())
	select {
	case <-databaseClosed:
	default:
		t.Fatal("Stop returned before the database closed")
	}
	require.Nil(t, instance.verifier.Load())
	assertLeaseAvailable(t, dataDir)

	cfg.InstanceID = "ae48cebc-82a8-46ab-ba66-96fa166d4ba4"
	cfg.MintRegistrationKey = nil
	deps.register = func(context.Context, *hubtransport.Endpoint, hub.RegistrationOptions) (*hub.RegistrationResult, error) {
		return nil, fmt.Errorf("the replacement must reuse the saved registration")
	}
	deps.run = func(ctx context.Context, cfg RunConfig) error {
		cfg.SetupAccount = setupAccount
		return Run(ctx, cfg)
	}
	replacement, err := startManaged(ctx, cfg, deps)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, replacement.Stop()) })
	info := testutil.Receive(t, replacementInfo, "the replacement's live lifecycle descriptor")
	require.Equal(t, cfg.InstanceID, info.AttemptId)
	require.NotEqual(t, first.AttemptId, info.AttemptId)
	require.Equal(t, first.LaunchKind, info.LaunchKind)
	require.Equal(t, managedTestWorkerID, replacement.WorkerID())
}

type managedTestRPC func(method string, request, response proto.Message) error

func openManagedTestChannel(ctx context.Context, stream *fakehubtest.Stream, channelID string) (managedTestRPC, error) {
	msg, err := stream.Receive(ctx)
	if err != nil {
		return nil, err
	}
	hello := msg.GetHello()
	if hello == nil {
		return nil, fmt.Errorf("the first Worker frame did not contain a hello")
	}
	if err := stream.Greet(ctx, managedTestOwner); err != nil {
		return nil, err
	}

	keys := hello.GetKeys()
	handshake, offer, err := noiseutil.InitiatorHandshake1(managedTestWorkerID, hello.GetEncryptionMode(), keys.GetP521(), keys.GetMlkem(), keys.GetSlhdsa())
	if err != nil {
		return nil, err
	}
	if err := stream.Send(ctx, &v1.ConnectResponse{RequestId: "open", Payload: &v1.ConnectResponse_ChannelOpen{ChannelOpen: &v1.ChannelOpenRequest{
		ChannelClass: v1.ChannelClass_CHANNEL_CLASS_CONTROL,
		ChannelId:    channelID, UserId: managedTestOwner, HandshakePayload: offer,
		MaxMessageSize: uint64(contracts.MaxMessageSize), GrantedScopes: []v1.Scope{v1.Scope_SCOPE_ALL},
	}}}); err != nil {
		return nil, err
	}
	for {
		msg, err = stream.Receive(ctx)
		if err != nil {
			return nil, err
		}
		if opened := msg.GetChannelOpenResp(); opened != nil {
			if opened.GetError() != "" || opened.GetChannelId() != channelID {
				return nil, fmt.Errorf("opening the test channel failed: %v", opened)
			}
			session, err := handshake.Finish(opened.GetHandshakePayload())
			if err != nil {
				return nil, err
			}
			var seq uint64
			return func(method string, request, response proto.Message) error {
				seq++
				return callManagedTestRPC(ctx, stream, session, channelID, seq, method, request, response)
			}, nil
		}
	}
}

func callManagedTestRPC(ctx context.Context, stream *fakehubtest.Stream, session *noiseutil.Session, channelID string, seq uint64, method string, request, response proto.Message) error {
	payload, err := proto.Marshal(request)
	if err != nil {
		return err
	}
	inner, err := proto.Marshal(&v1.InnerMessage{Kind: &v1.InnerMessage_Request{Request: &v1.InnerRpcRequest{Method: method, Payload: payload}}})
	if err != nil {
		return err
	}
	frame, err := channelwire.SealChannelMessage(session, channelID, seq, v1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, inner)
	if err != nil {
		return err
	}
	if err := stream.Send(ctx, &v1.ConnectResponse{Payload: &v1.ConnectResponse_ChannelMessage{ChannelMessage: frame}}); err != nil {
		return err
	}
	for {
		msg, err := stream.Receive(ctx)
		if err != nil {
			return err
		}
		frame := msg.GetChannelMessageResp()
		if frame == nil {
			continue
		}
		correlationID, plaintext, err := channelwire.OpenChannelMessage(session, frame)
		if err != nil {
			return err
		}
		if frame.GetChannelId() != channelID || correlationID != seq {
			return fmt.Errorf("unexpected test channel reply")
		}
		var message v1.InnerMessage
		if err := proto.Unmarshal(plaintext, &message); err != nil {
			return err
		}
		reply := message.GetResponse()
		if reply == nil {
			return fmt.Errorf("missing test RPC response for %s", method)
		}
		if err := channelwire.ErrorOf(reply.GetError()); err != nil {
			return err
		}
		return proto.Unmarshal(reply.GetPayload(), response)
	}
}
