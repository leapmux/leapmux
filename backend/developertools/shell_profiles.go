package developertools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
)

type shellTarget struct {
	shell       pb.SetupShell
	label       string
	edition     string
	profilePath string
}

// absoluteSetting refuses relative overrides. Resolving them against a service's
// working directory could select a different user's configuration.
func absoluteSetting(getenv func(string) string, key, fallback string) string {
	if value := getenv(key); value != "" {
		if !filepath.IsAbs(value) {
			return ""
		}
		return filepath.Clean(value)
	}
	return fallback
}

func joinUnder(dir string, relative ...string) string {
	if !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Join(append([]string{dir}, relative...)...)
}

func quoteSh(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'"
}

func quotePowerShell(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "''") + "'"
}

func quoteElvish(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "''") + "'"
}

func quoteNuPath(path string) string {
	return `"` + strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		"\n", `\n`,
		"\r", `\r`,
		"\t", `\t`,
	).Replace(path) + `"`
}

func configDirectories(account Account, getenv func(string) string) (config, data string) {
	config, data = joinUnder(account.Home, ".config"), joinUnder(account.Home, ".local", "share")
	if runtime.GOOS == "windows" {
		config, data = account.RoamingData, account.LocalData
	}
	return absoluteSetting(getenv, "XDG_CONFIG_HOME", config), absoluteSetting(getenv, "XDG_DATA_HOME", data)
}

func canonicalProfileKey(path string) string {
	cleaned := filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(cleaned)
	}
	return cleaned
}

func bashLoginProfile(home string) string {
	for _, name := range []string{".bash_profile", ".bash_login", ".profile"} {
		path := joinUnder(home, name)
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return path
		}
	}
	return ""
}

func bashrcSource(line string) bool {
	trimmed := strings.TrimSpace(line)
	switch trimmed {
	case `. "$HOME/.bashrc"`, `source "$HOME/.bashrc"`, `. ~/.bashrc`, `source ~/.bashrc`, `. "${HOME}/.bashrc"`, `source "${HOME}/.bashrc"`:
		return true
	}
	return strings.Contains(trimmed, ".bashrc") && (strings.HasPrefix(trimmed, ". ") || strings.HasPrefix(trimmed, "source "))
}

func loginFileSourcesBashrc(raw []byte) bool {
	text, _, err := decodeProfile(raw)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if bashrcSource(line) {
			return true
		}
	}
	return false
}

// resolveStaticShellProfile resolves one detected shell executable to its
// static OS-convention profile target(s) without spawning any shell subprocess.
func resolveStaticShellProfile(account Account, getenv func(string) string, executable string, goos string) []shellTarget {
	edition := shelldiscovery.BaseName(executable)
	family := shellFamily(edition)
	config, _ := configDirectories(account, getenv)
	switch family {
	case pb.SetupShell_SETUP_SHELL_ZSH:
		base := absoluteSetting(getenv, "ZDOTDIR", account.Home)
		return []shellTarget{{
			shell:       family,
			label:       "zsh",
			edition:     edition,
			profilePath: joinUnder(base, ".zshrc"),
		}}
	case pb.SetupShell_SETUP_SHELL_BASH:
		targets := []shellTarget{{
			shell:       family,
			label:       "bash",
			edition:     edition,
			profilePath: joinUnder(account.Home, ".bashrc"),
		}}
		if goos == "darwin" {
			loginPath := bashLoginProfile(account.Home)
			if loginPath == "" {
				loginPath = joinUnder(account.Home, ".bash_profile")
			}
			needsLogin := true
			if raw, exists, err := readProfileNoFollow(loginPath); err == nil && exists && loginFileSourcesBashrc(raw) {
				needsLogin = false
			}
			if needsLogin && loginPath != "" {
				targets = append(targets, shellTarget{
					shell:       family,
					label:       "bash (login)",
					edition:     edition,
					profilePath: loginPath,
				})
			}
		}
		return targets
	case pb.SetupShell_SETUP_SHELL_FISH:
		return []shellTarget{{
			shell:       family,
			label:       "fish",
			edition:     edition,
			profilePath: joinUnder(config, "fish", "completions"),
		}}
	case pb.SetupShell_SETUP_SHELL_NUSHELL:
		base := joinUnder(config, "nushell")
		if goos == "darwin" && getenv("XDG_CONFIG_HOME") == "" {
			base = joinUnder(account.Home, "Library", "Application Support", "nushell")
		}
		return []shellTarget{{
			shell:       family,
			label:       "Nushell",
			edition:     edition,
			profilePath: joinUnder(base, "config.nu"),
		}}
	case pb.SetupShell_SETUP_SHELL_ELVISH:
		return []shellTarget{{
			shell:       family,
			label:       "Elvish",
			edition:     edition,
			profilePath: joinUnder(config, "elvish", "rc.elv"),
		}}
	case pb.SetupShell_SETUP_SHELL_POWERSHELL:
		if goos == "windows" {
			if strings.HasPrefix(strings.ToLower(edition), "powershell") {
				return []shellTarget{{
					shell:       family,
					label:       "Windows PowerShell 5.1",
					edition:     edition,
					profilePath: joinUnder(account.Documents, "WindowsPowerShell", "profile.ps1"),
				}}
			}
			return []shellTarget{{
				shell:       family,
				label:       "PowerShell 7",
				edition:     edition,
				profilePath: joinUnder(account.Documents, "PowerShell", "profile.ps1"),
			}}
		}
		return []shellTarget{{
			shell:       family,
			label:       "PowerShell",
			edition:     edition,
			profilePath: joinUnder(config, "powershell", "profile.ps1"),
		}}
	default:
		return nil
	}
}

func resolveDetectedShellTargets(account Account, getenv func(string) string, inv shelldiscovery.Inventory) []shellTarget {
	return resolveDetectedShellTargetsForOS(account, getenv, inv, runtime.GOOS)
}

func resolveDetectedShellTargetsForOS(account Account, getenv func(string) string, inv shelldiscovery.Inventory, goos string) []shellTarget {
	seen := make(map[string]bool)
	var out []shellTarget
	for _, executable := range inv.Paths {
		for _, target := range resolveStaticShellProfile(account, getenv, executable, goos) {
			if target.profilePath == "" {
				continue
			}
			key := target.shell.String() + "|" + canonicalProfileKey(target.profilePath)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, target)
		}
	}
	return out
}
