package service

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestSendStatusError(t *testing.T) {
	t.Parallel()
	inUse := &folderInUseError{"a tab uses it"}
	for name, tc := range map[string]struct {
		err  error
		want testError
	}{
		"an error without a status": {errors.New("disk full"), testError{code: int32(codes.Internal), message: "disk full"}},
		"a status": {
			withStatus(codes.FailedPrecondition, inUse),
			testError{code: int32(codes.FailedPrecondition), message: "a tab uses it"},
		},
		"a wrapped status": {
			fmt.Errorf("remove the folder: %w", withStatus(codes.NotFound, errScratchGone)),
			testError{code: int32(codes.NotFound), message: errScratchGone.Error()},
		},
		"a need for force": {
			needsForce(errors.New("commits would go")),
			testError{code: int32(codes.FailedPrecondition), message: "commits would go", reason: leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_FORCE_REQUIRED},
		},
		"a text of its own hides the cause": {
			&rpcStatusError{code: codes.NotFound, message: "agent not found", cause: sql.ErrNoRows},
			testError{code: int32(codes.NotFound), message: "agent not found"},
		},
	} {
		writer := newTestWriter()
		sendStatusError(writer, tc.err)
		assert.Equal(t, []testError{tc.want}, writer.rejections(), name)
		assert.Empty(t, writer.responsesSnapshot(), name)
	}
	cause, ok := errors.AsType[*folderInUseError](withStatus(codes.FailedPrecondition, inUse))
	require.True(t, ok, "a caller inside the Worker reads the cause")
	assert.Same(t, inUse, cause)
}
