//go:build !setup_e2e

package developertools

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
)

// nativeAccount uses account records and the OS installation identifier.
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

func fixtureCommandSource(string) bool { return false }

func commandPathInScope(string) bool { return true }

func validateDestinationPath(Account, string) error { return nil }
