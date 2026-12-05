package hub

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

type artifactProofConnector struct {
	leapmuxv1connect.UnimplementedWorkerConnectorServiceHandler
	check func(context.Context, *leapmuxv1.CheckArtifactViewerRevocationsRequest) (*leapmuxv1.CheckArtifactViewerRevocationsResponse, error)
}

func (c artifactProofConnector) CheckArtifactViewerRevocations(ctx context.Context, req *leapmuxv1.CheckArtifactViewerRevocationsRequest) (*leapmuxv1.CheckArtifactViewerRevocationsResponse, error) {
	return c.check(ctx, req)
}

func TestArtifactViewerProofFencesADelayedReplyAcrossReconnect(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"bearer replacement", "identity replacement"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.DeadlineContext(t)
			client := newBareClient()
			disconnected := errors.New("the transport is disconnected")
			client.dialStream = func(context.Context, string) (hubStream, error) { return nil, disconnected }
			require.ErrorIs(t, client.Connect(ctx, "old-token"), disconnected)

			type request struct {
				bearer string
				tabIDs []string
			}
			requests := make(chan request, 2)
			release := make(chan struct{})
			client.connector = artifactProofConnector{check: func(ctx context.Context, req *leapmuxv1.CheckArtifactViewerRevocationsRequest) (*leapmuxv1.CheckArtifactViewerRevocationsResponse, error) {
				info, _ := connect.CallInfoForClientContext(ctx)
				requests <- request{bearer: info.RequestHeader().Get("Authorization"), tabIDs: req.GetTabIds()}
				select {
				case <-release:
					return &leapmuxv1.CheckArtifactViewerRevocationsResponse{
						WorkerId: "worker", OwnerUserId: "owner", ConfirmedTabIds: req.GetTabIds(),
					}, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}}

			finished, applied := make(chan error, 1), make(chan *leapmuxv1.CheckArtifactViewerRevocationsResponse, 2)
			check := func() error {
				return client.WithArtifactViewerRevocations(ctx, []string{"viewer"}, func(proof *leapmuxv1.CheckArtifactViewerRevocationsResponse) error {
					applied <- proof
					return nil
				})
			}
			go func() { finished <- check() }()
			select {
			case got := <-requests:
				require.Equal(t, request{bearer: "Bearer old-token", tabIDs: []string{"viewer"}}, got)
			case <-ctx.Done():
				t.Fatal("the proof request did not reach the connector")
			}

			var newBearer string
			switch change {
			case "bearer replacement":
				require.ErrorIs(t, client.Connect(ctx, "new-token"), disconnected)
				newBearer = "Bearer new-token"
			case "identity replacement":
				client.handleMessage(&leapmuxv1.ConnectResponse{Payload: &leapmuxv1.ConnectResponse_WorkerIdentity{
					WorkerIdentity: &leapmuxv1.WorkerIdentity{RegisteredBy: "new-owner"},
				}})
				newBearer = "Bearer old-token"
			}
			close(release)
			select {
			case err := <-finished:
				require.ErrorContains(t, err, "registration changed")
			case <-ctx.Done():
				t.Fatal("the delayed proof reply did not return")
			}
			require.Empty(t, applied)
			require.NoError(t, check())
			require.Equal(t, request{bearer: newBearer, tabIDs: []string{"viewer"}}, <-requests)
			require.Equal(t, []string{"viewer"}, (<-applied).GetConfirmedTabIds())
		})
	}
}

func TestArtifactViewerProofHoldsRegistrationThroughApply(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	client := newBareClient()
	disconnected := errors.New("the transport is disconnected")
	client.dialStream = func(context.Context, string) (hubStream, error) { return nil, disconnected }
	require.ErrorIs(t, client.Connect(ctx, "old-token"), disconnected)
	client.connector = artifactProofConnector{check: func(_ context.Context, req *leapmuxv1.CheckArtifactViewerRevocationsRequest) (*leapmuxv1.CheckArtifactViewerRevocationsResponse, error) {
		return &leapmuxv1.CheckArtifactViewerRevocationsResponse{
			WorkerId: "worker", OwnerUserId: "old-owner", ConfirmedTabIds: req.GetTabIds(),
		}, nil
	}}

	applying, finishApply, committed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	proofResult := make(chan error, 1)
	go func() {
		proofResult <- client.WithArtifactViewerRevocations(ctx, []string{"viewer"}, func(reply *leapmuxv1.CheckArtifactViewerRevocationsResponse) error {
			if reply.GetOwnerUserId() != "old-owner" || reply.GetWorkerId() != "worker" || len(reply.GetConfirmedTabIds()) != 1 || reply.GetConfirmedTabIds()[0] != "viewer" {
				return errors.New("the proof does not match the captured registration")
			}
			close(applying)
			select {
			case <-finishApply:
				close(committed)
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-applying:
	case err := <-proofResult:
		t.Fatalf("the proof failed before applying: %v", err)
	case <-ctx.Done():
		t.Fatal("the proof did not reach its apply callback")
	}

	replacementMustWait, appliedAtReplacement := make(chan bool, 1), make(chan bool, 1)
	client.OnWorkerIdentity = func(identity *leapmuxv1.WorkerIdentity) bool {
		select {
		case <-committed:
			appliedAtReplacement <- true
		default:
			appliedAtReplacement <- false
		}
		return identity.GetRegisteredBy() == "new-owner"
	}
	go func() {
		// TryLock observes contention while the callback is paused, even if
		// the scheduler delays the blocking identity handler below.
		acquired := client.registrationMu.TryLock()
		if acquired {
			client.registrationMu.Unlock()
		}
		replacementMustWait <- !acquired
		client.handleMessage(&leapmuxv1.ConnectResponse{Payload: &leapmuxv1.ConnectResponse_WorkerIdentity{
			WorkerIdentity: &leapmuxv1.WorkerIdentity{RegisteredBy: "new-owner"},
		}})
	}()
	select {
	case blocked := <-replacementMustWait:
		close(finishApply)
		require.True(t, blocked, "registration replacement must contend with proof application")
	case <-ctx.Done():
		t.Fatal("registration replacement did not reach the commit fence")
	}
	select {
	case err := <-proofResult:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("the proof application did not finish")
	}
	select {
	case applied := <-appliedAtReplacement:
		require.True(t, applied, "the identity changed before the proof commit")
	case <-ctx.Done():
		t.Fatal("the replacement registration did not finish")
	}
}
