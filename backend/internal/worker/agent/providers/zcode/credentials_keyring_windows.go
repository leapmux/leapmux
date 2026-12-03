//go:build windows

package zcode

import (
	"context"
	"fmt"

	"github.com/leapmux/leapmux/util/oskeyring"
)

// readZCodeOSKey reads ZCode's encryption key from Windows Credential Manager
// using the "{account}.{service}" target name convention of @napi-rs/keyring.
func readZCodeOSKey(ctx context.Context, service, account string) (string, bool, error) {
	raw, found, err := oskeyring.Get(ctx, oskeyring.Key{
		Service:           service,
		Account:           account,
		WindowsTargetName: account + "." + service,
	})
	defer clear(raw)
	if err != nil {
		return "", false, fmt.Errorf("read Windows Credential Manager item for ZCode credentials: %w", err)
	}
	if !found || len(raw) == 0 {
		return "", false, nil
	}
	return zcodeDecodeWindowsCredentialBlob(raw), true, nil
}

func probeZCodeOSKeyAccess(service, account string) zcodeOSKeyAccessState {
	return zcodeAccessStateFromOSKeyring(oskeyring.ProbeAccess(oskeyring.Key{
		Service:           service,
		Account:           account,
		WindowsTargetName: account + "." + service,
	}))
}
