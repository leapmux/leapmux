package devtools

import (
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveStaticShellProfiles_AllSixShells(t *testing.T) {
	home := t.TempDir()
	account := Account{
		ID:             "u1",
		Name:           "alice",
		Home:           home,
		InstallationID: "inst",
		LocalData:      filepath.Join(home, "AppData", "Local"),
		RoamingData:    filepath.Join(home, "AppData", "Roaming"),
		Documents:      filepath.Join(home, "Documents"),
	}
	emptyEnv := func(string) string { return "" }

	t.Run("darwin static paths", func(t *testing.T) {
		inv := shelldiscovery.Inventory{Paths: []string{
			"/bin/zsh", "/bin/bash", "/opt/homebrew/bin/fish",
			"/opt/homebrew/bin/nu", "/opt/homebrew/bin/elvish", "/usr/local/bin/pwsh",
		}}
		targets := resolveDetectedShellTargetsForOS(account, emptyEnv, inv, "darwin")
		byLabel := map[string]shellTarget{}
		for _, tgt := range targets {
			byLabel[tgt.label] = tgt
		}
		assert.Equal(t, filepath.Join(home, ".zshrc"), byLabel["zsh"].profilePath)
		assert.Equal(t, filepath.Join(home, ".bashrc"), byLabel["bash"].profilePath)
		assert.Equal(t, filepath.Join(home, ".bash_profile"), byLabel["bash (login)"].profilePath)
		assert.Equal(t, filepath.Join(home, ".config", "fish", "completions"), byLabel["fish"].profilePath)
		assert.Equal(t, filepath.Join(home, "Library", "Application Support", "nushell", "config.nu"), byLabel["Nushell"].profilePath)
		assert.Equal(t, filepath.Join(home, ".config", "elvish", "rc.elv"), byLabel["Elvish"].profilePath)
		assert.Equal(t, filepath.Join(home, ".config", "powershell", "profile.ps1"), byLabel["PowerShell"].profilePath)
	})

	t.Run("windows dual PowerShell editions", func(t *testing.T) {
		inv := shelldiscovery.Inventory{Paths: []string{
			`C:\Program Files\PowerShell\7\pwsh.exe`,
			`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
		}}
		targets := resolveDetectedShellTargetsForOS(account, emptyEnv, inv, "windows")
		require.Len(t, targets, 2)
		assert.Equal(t, "PowerShell 7", targets[0].label)
		assert.Equal(t, filepath.Join(account.Documents, "PowerShell", "profile.ps1"), targets[0].profilePath)
		assert.Equal(t, "Windows PowerShell 5.1", targets[1].label)
		assert.Equal(t, filepath.Join(account.Documents, "WindowsPowerShell", "profile.ps1"), targets[1].profilePath)
	})

	t.Run("ZDOTDIR and XDG_CONFIG_HOME overrides respected when absolute", func(t *testing.T) {
		customZdot := filepath.Join(home, "zdot")
		customXDG := filepath.Join(home, "xdg")
		env := func(k string) string {
			return map[string]string{"ZDOTDIR": customZdot, "XDG_CONFIG_HOME": customXDG}[k]
		}
		targets := resolveDetectedShellTargetsForOS(account, env, shelldiscovery.Inventory{
			Paths: []string{"/bin/zsh", "/usr/bin/nu"},
		}, "darwin")
		require.Len(t, targets, 2)
		assert.Equal(t, filepath.Join(customZdot, ".zshrc"), targets[0].profilePath)
		assert.Equal(t, filepath.Join(customXDG, "nushell", "config.nu"), targets[1].profilePath)
	})

	t.Run("macOS bash login lookup prefers existing .profile over creating .bash_profile", func(t *testing.T) {
		h2 := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(h2, ".profile"), []byte("# custom\n"), 0o644))
		a2 := Account{ID: "u", Name: "u", Home: h2, InstallationID: "i"}
		targets := resolveDetectedShellTargetsForOS(a2, emptyEnv, shelldiscovery.Inventory{Paths: []string{"/bin/bash"}}, "darwin")
		require.Len(t, targets, 2)
		assert.Equal(t, filepath.Join(h2, ".profile"), targets[1].profilePath)
	})
}

func TestQuoteNuPath_EscapesSpecialAndUnicode(t *testing.T) {
	assert.Equal(t, `"/Users/O'Brien/init.nu"`, quoteNuPath(`/Users/O'Brien/init.nu`))
	assert.Equal(t, `"C:\\Users\\Alice \"A\"\\init.nu"`, quoteNuPath(`C:\Users\Alice "A"\init.nu`))
	assert.Equal(t, `"/Users/한글/init.nu"`, quoteNuPath(`/Users/한글/init.nu`))
	assert.Equal(t, `source "/Users/O'Brien/init.nu"`, includeLineFor(pb.SetupShell_SETUP_SHELL_NUSHELL, `/Users/O'Brien`, `/Users/O'Brien/init.nu`))
}
