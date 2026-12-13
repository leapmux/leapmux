//go:build !unix && !windows

package devtools

import "errors"

func hasCommandExecuteAccess(string) bool { return true }

func installCLIBinary(string, string, string, ManagedCLIEntry, bool) (cliWriteResult, error) {
	return cliWriteResult{}, errors.New("CLI installation is not supported on this operating system")
}
