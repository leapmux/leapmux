//go:build !setup_e2e

package devtools

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/util/accountpaths"
)

// errNativeAccountInTest reports that a test did not supply an account.
var errNativeAccountInTest = errors.New("a test must supply the account of the developer tools (devtools.Config.Account)")

// nativeAccount uses account records and the OS installation identifier.
//
// It refuses in a test binary, also when a test starts that binary again as a
// child process. The account record holds the real home directory whatever HOME
// says, and a Worker refreshes the skills and the shell files of its account
// when it starts. So a test that starts a Worker would otherwise change the
// tools of the developer who runs it.
func nativeAccount(ctx context.Context) (Account, error) {
	if accountpaths.InTestBinary() {
		return Account{}, errNativeAccountInTest
	}
	account, machine, err := accountIdentity(ctx)
	if err != nil {
		return account, err
	}
	machineID, err := uuid.Parse(machine)
	if err != nil || machineID == uuid.Nil || account.ID == "" || !filepath.IsAbs(account.Home) {
		return account, errors.New("the OS account or installation could not be identified")
	}
	if account.LoginShell == "" {
		account.LoginShell = shelldiscovery.PlatformDefault()
	}
	account.InstallationID = digestParts("installation-v1", machineID.String())
	// An absent HOME leaves processHome empty, and the account decides alone.
	processHome, _ := os.UserHomeDir()
	account.ProcessHome = foreignHome(processHome, account.Home)
	return account, nil
}

func fixtureCommandSource(string) bool { return false }

func commandPathInScope(string) bool { return true }

func validateDestinationPath(Account, string) error { return nil }
