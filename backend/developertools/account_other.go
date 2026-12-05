//go:build !darwin && !linux && !windows

package developertools

import (
	"context"
	"errors"
)

func accountIdentity(context.Context) (Account, string, error) {
	return Account{}, "", errors.New("developer tools setup cannot identify the account on this operating system")
}
