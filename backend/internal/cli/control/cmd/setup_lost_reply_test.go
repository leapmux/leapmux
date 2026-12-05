package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/google/uuid"
	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

type setupLossIPC struct {
	*scriptedIPC
	user   func() string
	hubURL string
}

func (ipc setupLossIPC) Whoami(context.Context, *pb.WhoamiRequest) (*pb.WhoamiResponse, error) {
	return &pb.WhoamiResponse{UserId: ipc.user(), HubUrl: ipc.hubURL}, nil
}

func TestSetupCLIReadsAReceiptAfterLosingTheMutationReply(t *testing.T) {
	tests := []struct {
		name          string
		resume        bool
		refuse        bool
		unknownDetail bool
		changeOwner   bool
		preHeaderLoss bool
		wrongScope    bool
		state         pb.SetupRunState
		wantExit      int
		wantRead      bool
		wantReceipt   bool
	}{
		{name: "uses the completed Apply receipt", state: pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, wantExit: cli.ExitOK, wantRead: true, wantReceipt: true},
		{name: "recovers a reply lost before its headers", preHeaderLoss: true, state: pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, wantExit: cli.ExitOK, wantRead: true, wantReceipt: true},
		{name: "reports an active Resume as incomplete", resume: true, state: pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS, wantExit: cli.ExitFailure, wantRead: true, wantReceipt: true},
		{name: "rejects an unrelated recovery scope", wrongScope: true, state: pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, wantExit: cli.ExitFailure, wantRead: true},
		{name: "keeps an explicit refusal", refuse: true, state: pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, wantExit: cli.ExitFailure},
		{name: "ignores an unrelated detail in a peer error", unknownDetail: true, wantExit: cli.ExitFailure},
		{name: "does not read with a different account", changeOwner: true, wantExit: cli.ExitFailure},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			const origin, user = "https://fixture.example", "owner"
			const destination, scope = "fixture-destination", "fixture-recovery-scope"
			worker := id.Generate()
			local := setupFixtureAtHome(t, setupTestDir(t))
			host := developertools.New(local.config)
			authority := setupAuthority(origin, user)
			args := []string{"setup", "--path", "--worker", worker, "--yes", "--json"}
			if tc.resume {
				operation := uuid.NewString()
				require.NoError(t, host.SaveOutgoing(t.Context(), developertools.OutgoingBatch{
					BatchID: uuid.NewString(), AuthorityID: authority,
					Destinations: []developertools.OutgoingDestination{{
						WorkerID: worker, DestinationID: destination, RecoveryScopeID: scope,
						OperationID: operation, Route: origin, Admission: "unknown",
					}},
				}))
				args = []string{"setup", "resume", operation, "--worker", worker, "--yes", "--json"}
			}
			var lost atomic.Pointer[pb.GetSetupResultRequest]
			var truncate atomic.Bool
			ipc := &scriptedIPC{callInner: func(req *pb.CallInnerRequest) (*pb.InnerRpcResponse, error) {
				method := strings.TrimPrefix(req.Method, "worker.")
				require.Equal(t, worker, req.TargetWorkerId)
				switch method {
				case rpc.WorkerSystemServiceInspectSetupProcedure:
					return marshalReply(t, &pb.InspectSetupResponse{
						WorkerId: worker, DestinationId: destination, RecoveryScopeId: scope,
						Options: []*pb.SetupOption{{
							Key:        &pb.SetupKey{Option: &pb.SetupKey_CliDirectory{CliDirectory: pb.SetupDirectory_SETUP_DIRECTORY_USER}},
							Applicable: true, SelectedByDefault: true,
						}},
					}), nil
				case rpc.WorkerSystemServicePreviewSetupProcedure:
					return marshalReply(t, &pb.PreviewSetupResponse{
						DestinationId: destination, RecoveryScopeId: scope, ReviewDigest: "fixture-review",
						Changes: []*pb.SetupChange{{Id: "fixture-change", UnitId: "fixture-unit", Precondition: "fixture-precondition", Actionable: true}},
					}), nil
				case rpc.WorkerSystemServiceApplySetupProcedure, rpc.WorkerSystemServiceResumeSetupProcedure:
					var operation string
					if method == rpc.WorkerSystemServiceApplySetupProcedure {
						var request pb.ApplySetupRequest
						require.NoError(t, proto.Unmarshal(req.Payload, &request))
						operation = request.OperationId
						assert.Equal(t, destination, request.GetIntent().GetDestinationId())
						assert.Equal(t, scope, request.RecoveryScopeId)
					} else {
						var request pb.ResumeSetupRequest
						require.NoError(t, proto.Unmarshal(req.Payload, &request))
						operation = request.OperationId
						assert.Equal(t, destination, request.DestinationId)
						assert.Equal(t, scope, request.RecoveryScopeId)
					}
					require.True(t, validSetupOperation(operation))
					lost.Store(&pb.GetSetupResultRequest{DestinationId: destination, RecoveryScopeId: scope, OperationId: operation})
					if tc.refuse {
						return channelwire.NewErrorResponse(int32(codes.PermissionDenied), "setup explicitly refused the mutation"), nil
					}
					if tc.unknownDetail {
						detail, err := connectproto.NewErrorDetail(wrapperspb.String("another detail"))
						require.NoError(t, err)
						return nil, connect.NewError(connect.CodeDeadlineExceeded, "the peer refused to wait").WithDetail(detail)
					}
					truncate.Store(true)
					return marshalReply(t, &pb.ApplySetupResponse{}), nil
				case rpc.WorkerSystemServiceGetSetupResultProcedure:
					var request pb.GetSetupResultRequest
					require.NoError(t, proto.Unmarshal(req.Payload, &request))
					require.True(t, proto.Equal(lost.Load(), &request))
					receiptScope := scope
					if tc.wrongScope {
						receiptScope = "another-scope"
					}
					return marshalReply(t, &pb.GetSetupResultResponse{Receipt: &pb.SetupReceipt{
						DestinationId: destination, OperationId: request.OperationId, RecoveryScopeId: receiptScope, State: tc.state,
					}}), nil
				default:
					return nil, connect.NewError(connect.CodeUnimplemented, "unexpected setup request "+method)
				}
			}}
			isolateCLIEnv(t)
			server := connect.NewServer()
			rpc.RegisterControlIPCServiceHandler(server, setupLossIPC{
				scriptedIPC: ipc, hubURL: origin,
				user: func() string {
					if tc.changeOwner && lost.Load() != nil {
						return "another-owner"
					}
					return user
				},
			})
			mux := http.NewServeMux()
			connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw := httptest.NewRecorder()
				mux.ServeHTTP(raw, r)
				lostReply := truncate.Swap(false)
				if lostReply && tc.preHeaderLoss {
					conn, _, err := http.NewResponseController(w).Hijack()
					require.NoError(t, err)
					require.NoError(t, conn.Close())
					return
				}
				for key, values := range raw.Header() {
					w.Header()[key] = values
				}
				if lostReply {
					w.Header().Set("Content-Length", strconv.Itoa(raw.Body.Len()+1))
				}
				w.WriteHeader(raw.Code)
				_, _ = w.Write(raw.Body.Bytes())
			})
			var endpoint string
			if tc.preHeaderLoss {
				endpoint = hubtransporttest.NewHTTP1Server(t, handler).URL
			} else {
				endpoint = hubtransporttest.NewSocketServer(t, "setup-reply", handler)
			}
			t.Setenv("LEAPMUX_CONTROL_SOCK", endpoint)
			t.Setenv("LEAPMUX_CONTROL_TOKEN", "ipc-token")
			out := local.run(args...)
			require.Equal(t, tc.wantExit, out.Code, out.Stdout+out.Stderr)
			var result struct {
				Data struct {
					Destinations []struct {
						OperationID string `json:"operation_id"`
						Error       string
						Receipt     json.RawMessage
					}
				}
			}
			require.NoError(t, json.Unmarshal([]byte(out.Stdout), &result))
			require.Len(t, result.Data.Destinations, 1)
			row := result.Data.Destinations[0]
			original := lost.Load()
			require.NotNil(t, original)
			require.Equal(t, original.OperationId, row.OperationID)
			if tc.wantReceipt {
				var receipt pb.SetupReceipt
				require.NoError(t, protojson.Unmarshal(row.Receipt, &receipt))
				assert.Equal(t, tc.state, receipt.State)
				assert.Equal(t, scope, receipt.RecoveryScopeId)
				assert.Empty(t, row.Error)
			} else {
				assert.Empty(t, row.Receipt)
				assert.NotEmpty(t, row.Error)
			}
			if tc.refuse {
				assert.Contains(t, row.Error, "setup explicitly refused the mutation")
			}
			if tc.changeOwner {
				assert.Contains(t, row.Error, "the Hub or account changed before checking the setup receipt")
			}
			var mutations, reads int
			for _, req := range ipc.unaryRequests() {
				switch strings.TrimPrefix(req.Method, "worker.") {
				case rpc.WorkerSystemServiceApplySetupProcedure, rpc.WorkerSystemServiceResumeSetupProcedure:
					mutations++
				case rpc.WorkerSystemServiceGetSetupResultProcedure:
					reads++
				}
			}
			assert.Equal(t, 1, mutations)
			assert.Equal(t, tc.wantRead, reads == 1)
			assert.LessOrEqual(t, reads, 1)
			history, err := host.ListOutgoing(t.Context(), authority)
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.Len(t, history[0].Destinations, 1)
			admission := "unknown"
			if tc.wantReceipt {
				admission = "admitted"
			}
			assert.Equal(t, admission, history[0].Destinations[0].Admission)
		})
	}
}
