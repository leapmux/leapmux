package cli

import (
	"errors"
	"fmt"

	"connectrpc.com/connect/v2"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// removeOnlyCopyFlag accepts the loss that lastAccountCopy describes.
const removeOnlyCopyFlag = "remove-only-copy"

// BindRemoveOnlyCopy adds --remove-only-copy to a command that removes a Worker.
func BindRemoveOnlyCopy(fs *pflag.FlagSet) *bool {
	return fs.Bool(removeOnlyCopyFlag, false, "remove the Worker although no other machine holds the workspace titles and the shared memory; both are then lost")
}

// ExplainOnlyCopy adds the flag to the refusal of the Hub to remove the only machine with the
// titles and the shared memory. The Hub knows no command line, so its text has no flag. Every
// other error stays as it is.
func ExplainOnlyCopy(err error) error {
	if !isLastAccountCopy(err) {
		return err
	}
	return FromError(err).WithHint("start another of your machines and wait until it has a copy, or repeat the command with --%s", removeOnlyCopyFlag)
}

func isLastAccountCopy(err error) bool {
	connectErr, ok := errors.AsType[*connect.Error](err)
	if !ok {
		return false
	}
	name := string((*leapmuxv1.RpcError)(nil).ProtoReflect().Descriptor().FullName())
	for _, detail := range connectErr.Details() {
		reason := &leapmuxv1.RpcError{}
		if detail.Type == name && proto.Unmarshal(detail.Value, reason) == nil && reason.GetReason() == leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_LAST_ACCOUNT_COPY {
			return true
		}
	}
	return false
}

// UnsentChanges says what the other machines lose with a Worker that has changes that did not
// reach the Hub. It is empty for a Worker without one.
func UnsentChanges(count uint32) string {
	switch count {
	case 0:
		return ""
	case 1:
		return "1 change on this machine did not reach your other machines. It is lost for them."
	default:
		return fmt.Sprintf("%d changes on this machine did not reach your other machines. They are lost for them.", count)
	}
}
