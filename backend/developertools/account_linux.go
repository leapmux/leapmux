package developertools

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/useronly"
)

// containerInstallation marks the LeapMux container image. A new container
// gets a new machine ID, so the image keeps its identity in a volume instead.
const containerInstallation = "/etc/leapmux/container-installation"

func accountIdentity(ctx context.Context) (Account, string, error) {
	login, err := shelldiscovery.LookupLinuxLogin(ctx)
	if err != nil {
		return Account{}, "", err
	}
	account := Account{ID: login.UID, Name: login.Name, Home: login.Home, LoginShell: login.Shell}
	machine, err := installationIdentity(account.Home)
	return account, machine, err
}

func installationIdentity(home string) (string, error) {
	if _, err := os.Stat(containerInstallation); err == nil {
		return readContainerInstallationIdentity(home)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return readLinuxInstallationIdentity("/etc/machine-id", "/var/lib/dbus/machine-id")
}

// readContainerInstallationIdentity reads the identifier that the image's
// leapmux-start keeps in the data root of the account, so that the identity
// survives the replacement of the container along with its volumes.
func readContainerInstallationIdentity(home string) (string, error) {
	if !filepath.IsAbs(home) {
		return "", errors.New("the container account has no absolute home directory")
	}
	identity, err := useronly.OpenFile(filepath.Join(pathutil.ExpandHome(internalconfig.DefaultDataRoot, home), ".setup-installation-id"))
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
