//go:build !setup_e2e

package developertools

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
)

// nativeAccount uses account records and the OS installation identifier. A
// shell's HOME override may affect discovery but cannot choose the journal.
func nativeAccount(ctx context.Context) (Account, error) {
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
	return account, nil
}

func systemCommandDir(a Account, _ func(string) string) string {
	if runtime.GOOS == "windows" {
		return joinUnder(a.ProgramFiles, "LeapMux", "bin")
	}
	return "/usr/local/bin"
}
func validateDestinationPath(Account, string) error { return nil }

func fixtureCommandSource(string) bool { return false }

func commandPathInScope(string) bool { return true }
