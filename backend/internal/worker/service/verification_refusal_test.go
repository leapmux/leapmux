package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestDevelopmentVerificationSafetyRefusals(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"stale at reserve", "active snapshot"} {
		t.Run(scenario, func(t *testing.T) {
			svc, dispatcher, writer := setupTestService(t)
			repo, err := filepath.EvalSymlinks(testutil.NewGitRepo(t))
			require.NoError(t, err)
			commitTrackedFile(t, repo, "original")
			preview := &pb.PreviewIntegrationRequest{Inputs: &pb.WorktreeInputs{
				Dir: repo, Base: "main", Selectors: []string{"branch:main"}, Working: true,
			}}
			dispatch(dispatcher, rpc.WorkerDevelopmentServicePreviewIntegrationProcedure, preview, writer)
			requireOK(t, writer)
			var snapshot pb.PreviewIntegrationResponse
			require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &snapshot))
			require.NotEmpty(t, snapshot.Id)
			run := &pb.VerificationRun{
				Source: svc.WorkerID, Targets: []string{svc.WorkerID}, SnapshotId: snapshot.Id, SnapshotSelector: snapshot.Id,
				RequestId: "verify-refusal", RequireCurrent: true, Command: &pb.VerifyCommand{Argv: []string{"git", "--version"}},
			}
			reserve := &pb.VerifyIntegrationRequest{Action: "reserve", Run: run}
			writer = newTestWriter()
			if scenario == "stale at reserve" {
				require.NoError(t, os.WriteFile(filepath.Join(repo, "new-file"), []byte("source changed"), 0600))
				dispatch(dispatcher, rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure, reserve, writer)
			} else {
				dispatch(dispatcher, rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure, reserve, writer)
				requireOK(t, writer)
				writer = newTestWriter()
				dispatch(dispatcher, rpc.WorkerDevelopmentServiceInspectIntegrationProcedure, &pb.InspectIntegrationRequest{Id: snapshot.Id, Forget: true}, writer)
			}
			require.Len(t, writer.errors, 1)
			require.EqualValues(t, codes.FailedPrecondition, writer.errors[0].code)
			require.Equal(t, pb.RpcErrorReason_RPC_ERROR_REASON_INTEGRATION_REFUSED, writer.errors[0].reason)
		})
	}
}
