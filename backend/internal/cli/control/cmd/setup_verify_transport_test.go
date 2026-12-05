package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type setupRoundTripper func(*http.Request) (*http.Response, error)

func (f setupRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type verificationIPC struct {
	rpc.UnimplementedControlIPCServiceHandler
	verify func(context.Context, *pb.VerifySetupRequest) (*pb.VerifySetupResponse, error)
}

func (s verificationIPC) CallInner(ctx context.Context, req *pb.CallInnerRequest) (*pb.InnerRpcResponse, error) {
	request := new(pb.VerifySetupRequest)
	if err := proto.Unmarshal(req.Payload, request); err != nil {
		return nil, err
	}
	response, err := s.verify(ctx, request)
	if err != nil {
		return nil, err
	}
	data, err := proto.Marshal(response)
	return channelwire.NewPayloadResponse(data), err
}

func verifyOnTestWorker(t *testing.T, host *developertools.Host, verify func(context.Context, *pb.VerifySetupRequest) (*pb.VerifySetupResponse, error)) (*pb.SetupReceipt, error) {
	t.Helper()
	client, err := control.NewLocalClient("unix:///unused-fixture.sock", "test-token")
	require.NoError(t, err)
	server := connect.NewServer()
	rpc.RegisterControlIPCServiceHandler(server, verificationIPC{verify: verify})
	handler := http.NewServeMux()
	connecthttp.Mount(handler, server, connecthttp.WithReadMaxBytes(0))
	client.HTTPClient = &http.Client{Transport: setupRoundTripper(func(req *http.Request) (*http.Response, error) {
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		return out.Result(), nil
	})}
	cmd := newSetupRecovery("verify")
	const resource = "issued-profile"
	const scope = "issued-recovery-scope"
	require.NoError(t, cmd.Flags().Set("resource", resource))
	inv := &cli.Invocation{Context: t.Context(), Command: cmd}
	routes := &setupRoutes{host: host, authority: "fixture-authority", origin: "https://verify-fixture.example"}
	dest := setupDestination{session: &session{c: client, ctx: inv.Context}, worker: id.Generate()}
	row := &setupDestinationResult{
		DestinationID: "worker-destination", WorkerID: dest.worker, recoveryScopeID: scope,
		Status: &pb.InspectSetupResponse{Resources: []*pb.SetupResource{{
			Id: resource, Revision: "issued-revision", State: pb.SetupState_SETUP_STATE_UNVERIFIED,
			Key: &pb.SetupKey{Option: &pb.SetupKey_StartupProfileId{StartupProfileId: resource}},
		}}},
	}
	return verifySetup(inv, routes, dest, row, "")
}

func TestSetupVerificationAllowsTimeToPublishAfterBothProbes(t *testing.T) {
	f := newSetupFixture(t)
	host := developertools.New(f.config)
	synctest.Test(t, func(t *testing.T) {
		result, err := verifyOnTestWorker(t, host, func(ctx context.Context, req *pb.VerifySetupRequest) (*pb.VerifySetupResponse, error) {
			for _, elapsed := range []time.Duration{14 * time.Second, 14 * time.Second, 3 * time.Second} {
				select {
				case <-time.After(elapsed):
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			assert.Equal(t, "issued-recovery-scope", req.RecoveryScopeId)
			return &pb.VerifySetupResponse{Receipt: &pb.SetupReceipt{
				OperationId: req.OperationId, DestinationId: req.DestinationId, RecoveryScopeId: req.RecoveryScopeId,
				State: pb.SetupRunState_SETUP_RUN_STATE_COMPLETE,
			}}, nil
		})
		require.NoError(t, err)
		batches, err := host.ListOutgoing(t.Context(), "fixture-authority")
		require.NoError(t, err)
		require.Len(t, batches, 1)
		require.Len(t, batches[0].Destinations, 1)
		member := batches[0].Destinations[0]
		assert.Equal(t, result.GetOperationId(), member.OperationID)
		assert.Equal(t, result.GetRecoveryScopeId(), member.RecoveryScopeID)
		assert.Equal(t, "admitted", member.Admission)
	})
}

func TestSetupVerificationOnlyResolvesAProvenRejection(t *testing.T) {
	for _, test := range []struct {
		name, admission string
		response        *pb.VerifySetupResponse
		err             error
	}{
		{"definitive refusal", "rejected", &pb.VerifySetupResponse{PreAdmissionRejection: "the reviewed setup changed"}, nil},
		{"ambiguous aborted RPC", "unknown", nil, connect.NewError(connect.CodeAborted, "operation conflict")},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newSetupFixture(t)
			host := developertools.New(f.config)
			_, err := verifyOnTestWorker(t, host, func(_ context.Context, req *pb.VerifySetupRequest) (*pb.VerifySetupResponse, error) {
				assert.Equal(t, "issued-recovery-scope", req.RecoveryScopeId)
				return test.response, test.err
			})
			require.Error(t, err)
			records, err := host.ListOutgoing(t.Context(), "fixture-authority")
			require.NoError(t, err)
			require.Len(t, records, 1)
			require.Len(t, records[0].Destinations, 1)
			assert.Equal(t, test.admission, records[0].Destinations[0].Admission)
		})
	}
}
