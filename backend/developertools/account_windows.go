package developertools

import (
	"context"
	"os/user"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func accountIdentity(_ context.Context) (Account, string, error) {
	login, err := user.Current()
	if err != nil {
		return Account{}, "", err
	}
	a := Account{ID: login.Uid, Name: login.Username}
	for _, folder := range []struct {
		id   *windows.KNOWNFOLDERID
		path *string
	}{
		{windows.FOLDERID_Profile, &a.Home},
		{windows.FOLDERID_LocalAppData, &a.LocalData},
		{windows.FOLDERID_RoamingAppData, &a.RoamingData},
		{windows.FOLDERID_Documents, &a.Documents},
		{windows.FOLDERID_ProgramFiles, &a.ProgramFiles},
	} {
		*folder.path, err = windows.KnownFolderPath(folder.id, windows.KF_FLAG_DONT_VERIFY)
		if err != nil && (folder.path == &a.Home || folder.path == &a.LocalData) {
			return a, "", err
		}
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return a, "", err
	}
	defer func() { _ = key.Close() }()
	machine, _, err := key.GetStringValue("MachineGuid")
	return a, machine, err
}
