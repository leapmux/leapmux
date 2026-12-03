package developertools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyRunsOneSequenceAndClearsOnlyItsParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture generator uses a POSIX shell")
	}
	h, a := fileTestHost(t)
	h.config.Getenv = func(key string) string {
		if key == "PATH" {
			return filepath.Join(a.Home, ".local", "bin")
		}
		return ""
	}
	req, _ := reviewedRequest(t, h, &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS, pb.SetupTool_SETUP_TOOL_COMPLETION}})
	applied, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	var parent *pb.SetupResultItem
	for _, it := range applied.Receipt.Items {
		if it.Action == pb.SetupAction_SETUP_ACTION_WRITE_COMPLETION {
			parent = it
		}
	}
	require.NotNil(t, parent)
	require.NotEmpty(t, parent.ExpectedRevision)
	vr := &pb.VerifySetupRequest{DestinationId: a.destinationID(), ParentOperationId: req.OperationId, OperationId: uuid.NewString(), ResourceId: parent.ResourceId, ResourceRevision: parent.ExpectedRevision}
	start, finish := make(chan struct{}), make(chan struct{})
	var count atomic.Int32
	h.verifySpelling = func(ctx context.Context, _ *Host, _ Account, v shellVerification, name string) error {
		if count.Add(1) == 1 {
			close(start)
			select {
			case <-finish:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		data, err := os.ReadFile(filepath.Join(v.profile.scriptDir, "_leapmux"))
		if err != nil {
			return err
		}
		if string(data) != "completion for zsh\n" {
			return ErrReviewChanged
		}
		_, err = os.Stat(v.winners[name])
		return err
	}
	type result struct {
		r *pb.VerifySetupResponse
		e error
	}
	done := make(chan result, 1)
	go func() { r, err := h.Verify(t.Context(), vr); done <- result{r, err} }()
	select {
	case <-start:
	case early := <-done:
		t.Fatalf("verification never launched: %v", early.e)
	}
	again, err := h.Verify(t.Context(), vr)
	close(finish)
	res := <-done
	require.NoError(t, err)
	assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS, again.Receipt.State)
	require.NoError(t, res.e)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, res.r.Receipt.Items[0].Outcome)
	require.EqualValues(t, 2, count.Load())
	_, err = New(h.config).Verify(t.Context(), vr)
	require.NoError(t, err)
	r, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: a.destinationID(), OperationId: req.OperationId})
	require.NoError(t, err)
	for _, it := range r.Receipt.Items {
		if it.ResourceId == parent.ResourceId {
			assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED, it.NextAction)
		}
	}
}
