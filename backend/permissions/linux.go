package permissions

import (
	"os/user"
	"path/filepath"
	"strings"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/lifecycle"
)

// keyboardSteps describes the change before asking for it. A boot service keeps
// its supplementary groups when the desktop user logs out.
func keyboardSteps(boot bool) []string {
	restart := "Log out of all sessions for this account and log in again."
	if boot {
		restart = "Restart the computer so the Worker that starts at boot gets the new group."
	}
	return []string{
		"LeapMux needs keyboard access for the stop shortcut on a physical X11 desktop. Joining the `input` group lets every program under this account read the keyboards.",
		"Connect a keyboard and add the Worker account to the `input` group on the Worker machine.",
		restart,
	}
}

func startsAtBoot(dir string) bool {
	// A combined service keeps its specification one level above its Worker.
	for _, root := range []string{dir, filepath.Dir(dir)} {
		spec, err := lifecycle.ReadServiceSpecOf(lifecycle.PathsOf(root))
		if err == nil && spec.Mode != lifecycle.RoleHub && WorkerDir(spec.Mode, spec.DataDirectory) == dir {
			return spec.Startup == lifecycle.StartupBoot
		}
	}
	return false
}

// LinuxInput describes the local account, even when the viewer runs elsewhere.
// The CLI passes the arguments directly to sudo, never text from a remote peer.
func LinuxInput(dir string) (*v1.LinuxInputSetup, []string) {
	u, err := user.Current()
	account := ""
	if err == nil {
		account = u.Username
	}
	return inputSetup(startsAtBoot(dir), account)
}

func inputSetup(boot bool, account string) (*v1.LinuxInputSetup, []string) {
	guide := &v1.LinuxInputSetup{Steps: keyboardSteps(boot)}
	if account == "" || strings.HasPrefix(account, "-") || strings.ContainsAny(account, "\r\n\x00") {
		return guide, nil
	}
	args := []string{"usermod", "-aG", "input", account}
	guide.Command = shellquote.POSIX.Command("sudo", args...)
	return guide, args
}
