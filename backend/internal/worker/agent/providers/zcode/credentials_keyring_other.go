//go:build !darwin && !windows && !linux

package zcode

import (
	"context"

	"github.com/leapmux/leapmux/util/oskeyring"
)

func readZCodeOSKey(ctx context.Context, service, account string) (string, bool, error) {
	_, _, err := oskeyring.Get(ctx, oskeyring.Key{
		Service: service,
		Account: account,
	})
	return "", false, err
}

func probeZCodeOSKeyAccess(service, account string) zcodeOSKeyAccessState {
	return zcodeAccessStateFromOSKeyring(oskeyring.ProbeAccess(oskeyring.Key{
		Service: service,
		Account: account,
	}))
}
