package developertools

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"google.golang.org/protobuf/proto"
)

type shellProfile struct {
	existingLoaders  []string
	contextRevision  string
	confirmedProfile *leapmuxv1.SetupInteractiveProfile
	usesBashAutoload bool
	installation     *leapmuxv1.SetupShellInstallation
	scriptDir        string
	loginFile        string
	loader           string
	reason           string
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

func configDirectories(account Account, getenv func(string) string) (config, data string) {
	config, data = joinUnder(account.Home, ".config"), joinUnder(account.Home, ".local", "share")
	if runtime.GOOS == "windows" {
		config, data = account.RoamingData, account.LocalData
	}
	return absoluteSetting(getenv, "XDG_CONFIG_HOME", config), absoluteSetting(getenv, "XDG_DATA_HOME", data)
}

func resolveShellProfile(account Account, getenv func(string) string, executable, preferred string) shellProfile {
	edition := shelldiscovery.BaseName(executable)
	family := shellFamily(edition)
	scope := "interactive"
	if family == leapmuxv1.SetupShell_SETUP_SHELL_POWERSHELL {
		scope = "CurrentUserAllHosts"
	}
	inst := &leapmuxv1.SetupShellInstallation{
		Shell: family, Executable: executable, Edition: edition, IsDefault: executable == preferred,
		ProfileScope: scope, ProfileId: digestParts("profile-v1", account.destinationID(), executable, edition, scope),
	}
	p := shellProfile{installation: inst}
	config, data := configDirectories(account, getenv)
	switch family {
	case leapmuxv1.SetupShell_SETUP_SHELL_UNSPECIFIED:
		return p
	case leapmuxv1.SetupShell_SETUP_SHELL_ZSH:
		base := absoluteSetting(getenv, "ZDOTDIR", account.Home)
		p.scriptDir = joinUnder(base, ".zsh", "completions")
		inst.InteractiveProfile = joinUnder(base, ".zshrc")
		p.loader = "fpath=(" + quoteSh(p.scriptDir) + " $fpath)"
		if rel, e := filepath.Rel(account.Home, p.scriptDir); e == nil && filepath.IsLocal(rel) {
			suffix := filepath.ToSlash(rel)
			// Match only literal suffixes: a shell expansion inside the path
			// might resolve differently under the user's interactive settings.
			if !strings.ContainsAny(suffix, "$\\`\"!") {
				for _, prefix := range []string{"$HOME/", "${HOME}/"} {
					for _, tail := range []string{"$fpath", `"${fpath[@]}"`} {
						p.existingLoaders = append(p.existingLoaders, `fpath=("`+prefix+suffix+`" `+tail+")")
					}
				}
				if !strings.ContainsAny(suffix, " \t'") {
					p.existingLoaders = append(p.existingLoaders, "fpath=(~/"+suffix+" $fpath)")
				}
			}
		}
	case leapmuxv1.SetupShell_SETUP_SHELL_BASH:
		base := joinUnder(data, "bash-completion")
		if override := getenv("BASH_COMPLETION_USER_DIR"); override != "" {
			base = ""
			for _, dir := range filepath.SplitList(override) {
				if filepath.IsAbs(dir) {
					base = dir
					break
				}
			}
		}
		p.scriptDir = joinUnder(base, "completions")
		inst.InteractiveProfile = joinUnder(account.Home, ".bashrc")
		p.loader = "source " + quoteSh(joinUnder(p.scriptDir, "leapmux"))
	case leapmuxv1.SetupShell_SETUP_SHELL_FISH:
		p.scriptDir = joinUnder(config, "fish", "completions")
		p.reason = "fish loads completion files from its completions directory."
	case leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL:
		base := joinUnder(config, "nushell")
		if runtime.GOOS == "darwin" && getenv("XDG_CONFIG_HOME") == "" {
			base = joinUnder(account.Home, "Library", "Application Support", "nushell")
		}
		p.scriptDir = base
		p.reason = "Confirm the configuration file in Nushell with $nu.config-path."
		p.loader = "use " + quoteNuPath(joinUnder(base, "leapmux-completion.nu")) + " *"
	case leapmuxv1.SetupShell_SETUP_SHELL_ELVISH:
		p.scriptDir = joinUnder(config, "elvish", "lib")
		inst.InteractiveProfile = joinUnder(config, "elvish", "rc.elv")
		p.loader = "use leapmux-completion"
	case leapmuxv1.SetupShell_SETUP_SHELL_POWERSHELL:
		base := joinUnder(config, "powershell")
		if runtime.GOOS == "windows" {
			dir := "PowerShell"
			if strings.HasPrefix(edition, "powershell") {
				dir = "WindowsPowerShell"
			}
			base = joinUnder(account.Documents, dir)
		}
		p.scriptDir = joinUnder(base, "Completions")
		p.reason = "Confirm the profile in the intended PowerShell host with $PROFILE.CurrentUserAllHosts."
		p.loader = ". " + quotePowerShell(joinUnder(p.scriptDir, "leapmux-completion.ps1"))
	}
	inst.ProfileResolved = inst.InteractiveProfile != ""
	return p
}

func (p *shellProfile) useConfirmedProfile(binding *leapmuxv1.SetupInteractiveProfile) {
	inst := p.installation
	inst.InteractiveProfile = binding.GetAbsolutePath()
	p.confirmedProfile = binding
	inst.ProfileResolved = true
	p.reason = ""
	if inst.Shell == leapmuxv1.SetupShell_SETUP_SHELL_NUSHELL {
		p.scriptDir = filepath.Dir(inst.InteractiveProfile)
		p.loader = "use " + quoteNuPath(joinUnder(p.scriptDir, "leapmux-completion.nu")) + " *"
	}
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

const bashLoginProfileScope = "login"

var simpleBashStartupAssignment = regexp.MustCompile(`^(?:export[ 	]+)?([a-zA-Z_][a-zA-Z0-9_]*)=[a-zA-Z0-9_./:+,-]*$`)

func bashrcSource(line string) bool {
	switch line {
	case `. "$HOME/.bashrc"`, `source "$HOME/.bashrc"`, `. ~/.bashrc`, `source ~/.bashrc`, `. "${HOME}/.bashrc"`, `source "${HOME}/.bashrc"`:
		return true
	}
	return false
}

// bashStartupAssignment recognizes a comment, a blank line or a literal
// assignment that lets startup continue. The returned variable identifies
// assignments a caller needs to track when resolving a later source command.
func bashStartupAssignment(line string) (name string, safe bool) {
	if line == "" || strings.HasPrefix(line, "#") {
		return "", true
	}
	if bashLiteralPathAssignment.MatchString(line) {
		return "PATH", true
	}
	assignment := simpleBashStartupAssignment.FindStringSubmatch(line)
	if len(assignment) != 2 {
		return "", false
	}
	name = assignment[1]
	switch name {
	case "BASHOPTS", "BASH_VERSINFO", "EUID", "PPID", "SHELLOPTS", "UID":
		// Assigning a readonly variable can stop startup under errexit.
		return "", false
	case "BASH_COMPAT", "BASH_XTRACEFD", "POSIXLY_CORRECT":
		// These assignments can fail or change how Bash interprets later commands.
		return "", false
	default:
		return name, true
	}
}

// guardedBashrcSource recognizes the standard .profile forwarding block.
// Commands after the block do not affect whether Bash reaches the source.
func guardedBashrcSource(text string) bool {
	lines := bashStartupCodeLines(text)
	return len(lines) >= 5 &&
		lines[0] == `if [ -n "$BASH_VERSION" ]; then` &&
		lines[1] == `if [ -f "$HOME/.bashrc" ]; then` &&
		bashrcSource(lines[2]) &&
		lines[3] == "fi" && lines[4] == "fi"
}

// A login Bash reads the first available login profile. An unconditional
// source of .bashrc makes the two invocation modes share one reviewed edit.
func bashLoginScope(a Account, base shellProfile) (shellProfile, bool) {
	path := bashLoginProfile(a.Home)
	if path == "" {
		if !base.installation.IsDefault {
			return shellProfile{}, false
		}
		path = filepath.Join(a.Home, ".bash_profile")
	}
	p := base
	p.loginFile = path
	i := proto.CloneOf(base.installation)
	i.ProfileScope = bashLoginProfileScope
	i.ProfileId = digestParts("profile-v1", a.destinationID(), i.Executable, i.Edition, i.ProfileScope)
	i.InteractiveProfile = path
	p.installation = i
	// A POSIX login shell can also read .profile. Keep Bash completion out of
	// that shell even when both shells use the same file.
	if filepath.Base(path) == ".profile" {
		p.loader = "if [ -n \"${BASH_VERSION-}\" ]; then\n    . " + quoteSh(filepath.Join(p.scriptDir, "leapmux")) + "\nfi"
	}
	before, err := observeRegular(context.Background(), path, true)
	if err != nil {
		p.reason = "Confirm the Bash login profile before editing it."
		i.ProfileResolved = false
		return p, true
	}
	if existingBashAutoload(context.Background(), before.content) {
		return p, true
	}
	text, _, err := decodeProfile(before.content)
	text = bashInteractiveBody(strings.ReplaceAll(text, "\r\n", "\n"))
	blockLines := strings.Split(profileBegin+"\n"+p.loader+"\n"+profileEnd, "\n")
	reachable := err == nil
	rc := base.installation.InteractiveProfile
	if reachable && rc == joinUnder(a.Home, ".bashrc") && guardedBashrcSource(text) {
		entry, err := observeRegular(context.Background(), rc, true)
		if err == nil && entry.missing == "" {
			i.InteractiveProfile = rc
			p.loader = base.loader
			return p, true
		}
	}
	homeUnchanged := true
	lines := strings.Split(text, "\n")
	for index := 0; index < len(lines); index++ {
		raw := lines[index]
		if raw == profileBegin && len(lines)-index >= len(blockLines) && slices.Equal(lines[index:index+len(blockLines)], blockLines) {
			// The loader sources a completion script. It cannot establish the
			// reachability of a later source of .bashrc.
			homeUnchanged = false
			index += len(blockLines) - 1
			continue
		}
		line := strings.TrimSpace(raw)
		if bashrcSource(line) && reachable && homeUnchanged {
			i.InteractiveProfile = base.installation.InteractiveProfile
			p.loader = base.loader
			return p, true
		}
		// Do not execute the login file to prove that the source runs.
		name, safe := bashStartupAssignment(line)
		reachable = reachable && safe
		homeUnchanged = homeUnchanged && name != "HOME"
	}
	if !reachable {
		p.reason = "Confirm how the Bash login profile loads .bashrc before editing it."
		i.ProfileResolved = false
		return p, true
	}
	return p, true
}
