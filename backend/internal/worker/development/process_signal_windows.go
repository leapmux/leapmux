//go:build windows

package development

import (
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/procutil"
)

func signalProcess(owner *procutil.ProcessOwner, sig pb.ProcessSignal) {
	if owner == nil {
		return
	}
	if validProcessSignal(sig) {
		_ = owner.Terminate()
	}
}
