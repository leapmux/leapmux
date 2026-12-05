//go:build !linux

package developertools

import (
	"os"
	"os/exec"
)

func bindVerificationExecutable(cmd *exec.Cmd, _ *os.File, resolved string) {
	cmd.Path = resolved
}
