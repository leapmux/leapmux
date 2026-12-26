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
	switch sig {
	case pb.ProcessSignal_PROCESS_SIGNAL_INT,
		pb.ProcessSignal_PROCESS_SIGNAL_TERM,
		pb.ProcessSignal_PROCESS_SIGNAL_KILL,
		pb.ProcessSignal_PROCESS_SIGNAL_HUP:
		_ = owner.Terminate()
	}
}
