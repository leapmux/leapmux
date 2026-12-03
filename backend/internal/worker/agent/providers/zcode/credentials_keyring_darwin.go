//go:build darwin

package zcode

import (
	"context"
	"fmt"
	"strings"

	"github.com/leapmux/leapmux/util/oskeyring"
)

// probeZCodeOSKeyAccess silently checks whether /usr/bin/security can read
// (service, account) from the macOS login Keychain without prompting the user.
func probeZCodeOSKeyAccess(service, account string) zcodeOSKeyAccessState {
	return zcodeAccessStateFromOSKeyring(oskeyring.ProbeAccess(oskeyring.Key{
		Service: service,
		Account: account,
	}))
}

// readZCodeOSKey reads ZCode's encryption key from the macOS login Keychain via
// oskeyring (/usr/bin/security) so the Keychain ACL entry persists across
// LeapMux updates and requires no cgo.
func readZCodeOSKey(ctx context.Context, service, account string) (string, bool, error) {
	raw, found, err := oskeyring.Get(ctx, oskeyring.Key{
		Service: service,
		Account: account,
	})
	defer clear(raw)
	if err != nil {
		return "", false, fmt.Errorf("read macOS Keychain item for ZCode credentials: %w", err)
	}
	if !found {
		return "", false, nil
	}
	value := strings.TrimRight(string(raw), "\r\n")
	if value == "" {
		return "", false, nil
	}
	return value, true, nil
}
