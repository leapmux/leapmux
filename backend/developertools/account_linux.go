package developertools

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/util/useronly"
)

func accountIdentity(ctx context.Context) (Account, string, error) {
	login, err := shelldiscovery.LookupLinuxLogin(ctx)
	if err != nil {
		return Account{}, "", err
	}
	account := Account{ID: login.UID, Name: login.Name, Home: login.Home, LoginShell: login.Shell}
	machine, err := installationIdentity(ctx)
	return account, machine, err
}

func installationIdentity(_ context.Context) (string, error) {
	if _, err := os.Stat("/etc/leapmux/container-installation"); err == nil {
		data := os.Getenv("LEAPMUX_DATA_DIR")
		if data == "" {
			data = "/data"
		}
		if !filepath.IsAbs(data) {
			return "", errors.New("the container data directory must be absolute")
		}
		identity, err := useronly.OpenFile(filepath.Join(data, ".setup-installation-id"))
		if err != nil {
			return "", err
		}
		defer func() { _ = identity.Close() }()
		raw, err := io.ReadAll(io.LimitReader(identity, 128))
		if err != nil {
			return "", err
		}
		if id, ok := validLinuxInstallationIdentity(raw); ok {
			return id, nil
		}
		return "", errors.New("the private container installation identifier is invalid")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return readLinuxInstallationIdentity("/etc/machine-id", "/var/lib/dbus/machine-id")
}

func readLinuxInstallationIdentity(paths ...string) (string, error) {
	for _, path := range paths {
		if data, err := os.ReadFile(path); err == nil {
			if id, ok := validLinuxInstallationIdentity(data); ok {
				return id, nil
			}
		}
	}
	return "", errors.New("no valid OS installation identifier was found")
}

func validLinuxInstallationIdentity(data []byte) (string, bool) {
	id, err := uuid.Parse(strings.TrimSpace(string(data)))
	if err != nil || id == uuid.Nil {
		return "", false
	}
	return id.String(), true
}
