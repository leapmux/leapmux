//go:build linux

package zcode

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/leapmux/leapmux/util/oskeyring"
)

// readZCodeOSKey reads ZCode's encryption key from the Linux Freedesktop Secret
// Service using the "service" and "username" attributes written by @napi-rs/keyring.
func readZCodeOSKey(ctx context.Context, service, account string) (string, bool, error) {
	raw, found, err := oskeyring.Get(ctx, oskeyring.Key{
		Service:          service,
		Account:          account,
		LinuxAccountAttr: "username",
	})
	defer clear(raw)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", false, errors.New("secret-tool is not installed; install libsecret-tools or configure ZCODE_CREDENTIAL_SECRET_FILE")
		}
		return "", false, fmt.Errorf("read Linux Secret Service item for ZCode credentials: %w", err)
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

func probeZCodeOSKeyAccess(service, account string) zcodeOSKeyAccessState {
	return zcodeAccessStateFromOSKeyring(oskeyring.ProbeAccess(oskeyring.Key{
		Service:          service,
		Account:          account,
		LinuxAccountAttr: "username",
	}))
}
