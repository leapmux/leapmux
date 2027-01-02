package browser

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// The Debian package ships this exact file. The CLI uses the same name,
// so a later package install owns the profile until removal.
//
//go:embed leapmux-browser.apparmor
var defaultProfile string

const profileName = "leapmux-browser"
const cachePattern = "@{HOME}/.cache/leapmux/browser/chrome"

var standardCache = regexp.MustCompile(`^/(home/[^/]+|root)/\.cache/leapmux/browser/chrome$`)

// BrowserProfile is the policy for the browser's real installation directory.
type BrowserProfile struct {
	Path   string
	Policy string
}

func managedChromePath(exe string) bool {
	platform := strings.TrimPrefix(filepath.Base(filepath.Dir(exe)), "chrome-")
	version := filepath.Base(filepath.Dir(filepath.Dir(exe)))
	return filepath.Base(exe) == "chrome" && (platform == "linux64" || platform == "linux-arm64") && versionDirName.MatchString(version) && strings.HasSuffix(version, "-"+platform)
}

func profileFor(dir string) (BrowserProfile, error) {
	const base = "/etc/apparmor.d"
	if !filepath.IsAbs(dir) || dir != filepath.Clean(dir) || dir == "/" || strings.ContainsAny(dir, "\x00\r\n") {
		return BrowserProfile{}, fmt.Errorf("choose an absolute browser directory without line breaks")
	}
	if standardCache.MatchString(dir) {
		return BrowserProfile{Path: filepath.Join(base, profileName), Policy: defaultProfile}, nil
	}
	// A custom path must be literal in the AppArmor attachment. Reject policy
	// syntax instead of expanding user-controlled glob or variable expressions.
	if strings.ContainsAny(dir, "\\\"*?[]{}^") {
		return BrowserProfile{}, fmt.Errorf("choose a browser directory without AppArmor pattern characters")
	}
	name := fmt.Sprintf("%s-%x", profileName, sha256.Sum256([]byte(dir)))
	policy := strings.Replace(defaultProfile, "profile "+profileName+" ", "profile "+name+" ", 1)
	policy = strings.Replace(policy, cachePattern, dir, 1)
	return BrowserProfile{Path: filepath.Join(base, name), Policy: policy}, nil
}

// RequiredProfile reports a policy only for the managed sandbox on a host
// with user namespace restrictions. Never attach it to a configured browser.
func RequiredProfile(ctx context.Context, dir string, exe Executable) (BrowserProfile, error) {
	if !exe.Managed || !hostSandboxProbe.apparmorRestricts() || hostSandboxProbe.inContainer() {
		return BrowserProfile{}, nil
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return BrowserProfile{}, nil
	}
	if exec.CommandContext(ctx, "systemd-detect-virt", "--quiet", "--container").Run() == nil {
		return BrowserProfile{}, nil
	}
	feature, err := os.ReadFile("/sys/kernel/security/apparmor/features/namespaces/mask")
	if err != nil || !strings.Contains(string(feature), "userns_create") {
		return BrowserProfile{}, nil
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return BrowserProfile{}, err
	}
	chrome, err := filepath.EvalSymlinks(exe.Path)
	if err != nil {
		return BrowserProfile{}, err
	}
	if !managedChromePath(chrome) || filepath.Dir(filepath.Dir(filepath.Dir(chrome))) != real {
		return BrowserProfile{}, fmt.Errorf("the browser executable is outside the expected Chrome for Testing layout")
	}
	profile, err := profileFor(real)
	if err != nil {
		return BrowserProfile{}, err
	}
	// Test the installed parser without loading a policy or touching its cache.
	cmd := exec.CommandContext(ctx, "/usr/sbin/apparmor_parser", "-Q", "-K")
	cmd.Stdin = strings.NewReader(profile.Policy)
	if out, err := cmd.CombinedOutput(); err != nil {
		return BrowserProfile{}, fmt.Errorf("cannot validate the AppArmor profile with apparmor_parser: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return profile, nil
}
