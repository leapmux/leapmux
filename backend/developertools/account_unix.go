//go:build darwin || linux

package developertools

import (
	"context"
	"os"
	"os/user"
	"strconv"
)

func accountIdentity(ctx context.Context) (Account, string, error) {
	login, err := user.LookupId(strconv.Itoa(os.Geteuid()))
	if err != nil {
		return Account{}, "", err
	}
	account := Account{ID: login.Uid, Name: login.Username, Home: login.HomeDir}
	machine, err := installationIdentity(ctx)
	return account, machine, err
}
