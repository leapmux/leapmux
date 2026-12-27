//go:build !windows

package development

import (
	"syscall"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/procutil"
)

func signalProcess(owner *procutil.ProcessOwner, sig pb.ProcessSignal) {
	if owner == nil {
		return
	}
	var sysSig syscall.Signal
	switch sig {
	case pb.ProcessSignal_PROCESS_SIGNAL_INT:
		sysSig = syscall.SIGINT
	case pb.ProcessSignal_PROCESS_SIGNAL_TERM:
		sysSig = syscall.SIGTERM
	case pb.ProcessSignal_PROCESS_SIGNAL_KILL:
		sysSig = syscall.SIGKILL
	case pb.ProcessSignal_PROCESS_SIGNAL_HUP:
		sysSig = syscall.SIGHUP
	default:
		return
	}
	_ = owner.CaptureBeforeStop()
	_ = owner.SignalGroup(sysSig)
}
