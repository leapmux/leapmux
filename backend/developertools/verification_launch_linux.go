package developertools

import (
	"fmt"
	"os"
	"os/exec"
)

func bindVerificationExecutable(cmd *exec.Cmd, file *os.File, _ string) {
	// Linux opens the inherited descriptor during exec instead of reopening
	// the pathname. Keep the reviewed invocation name in argv[0].
	cmd.Path = fmt.Sprintf("/proc/self/fd/%d", 3+len(cmd.ExtraFiles))
	cmd.ExtraFiles = append(cmd.ExtraFiles, file)
}
