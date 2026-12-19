package worker

import (
	"io"

	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/sshworker/sshauth"
)

// RunAgentHelper handles SSH askpass and environment probes before logging starts.
func RunAgentHelper(args []string, stdout, stderr io.Writer) (int, bool) {
	if code, ok := sshauth.RunAskpassHelper(args, stdout, stderr); ok {
		return code, true
	}
	if code, probe := envprobe.Run(args, stdout, stderr); probe {
		return code, true
	}
	sshauth.UnsetAskpassHelperEnv()
	return 0, false
}
