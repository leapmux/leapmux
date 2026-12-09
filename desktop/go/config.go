package main

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// Window display modes persisted in DesktopConfig.WindowMode. The states are
// mutually exclusive; WindowWidth/Height always hold the last *windowed*
// geometry so exiting maximized/fullscreen returns to a sensible size.
//
// From the CONTRACT, not literals here: the Rust shell matches these tokens at
// launch and the webview reads and writes them, so all three languages must
// agree. They were three hand-written mirrors before, and the Rust copy's own
// comment admitted it.
const (
	WindowModeNormal     = contracts.WindowModeNormal
	WindowModeMaximized  = contracts.WindowModeMaximized
	WindowModeFullscreen = contracts.WindowModeFullscreen
)

// DesktopConfig persists the user's last connection mode, hub URL, window size,
// and a cache of the Desktop window-behaviour preferences.
//
// The behaviour fields are a ONE-WAY cache of an account setting, not a setting
// of their own: the webview pushes the resolved values down, and the shell
// reads them at launch because it must decide tray creation and the initial
// window state before the webview -- and therefore before any preference -- can
// be read. Nothing here is ever read back into a preference. See
// SetDesktopBehaviorRequest in proto/leapmux/desktop/v1/frame.proto for why
// start_on_login is not among them, and for the per-OS-user limit.
//
// An absent behaviour field means the built-in default, which is why every one
// of them is `omitempty` and why the zero value of each is the default: tray
// off, close to the tray, minimize to the taskbar, start with a window.
type DesktopConfig struct {
	Mode                       string                 `json:"mode"`                                       // "solo" or "distributed"
	HubURL                     string                 `json:"hub_url"`                                    // Only for distributed
	WindowWidth                int                    `json:"window_width,omitempty"`                     // Saved windowed width
	WindowHeight               int                    `json:"window_height,omitempty"`                    // Saved windowed height
	WindowMode                 string                 `json:"window_mode,omitempty"`                      // "normal" | "maximized" | "fullscreen"
	TrayEnabled                bool                   `json:"tray_enabled,omitempty"`                     // Show a tray / menu-bar icon
	TrayOnClose                TrayOnClose            `json:"tray_on_close,omitempty"`                    // "tray" | "quit"
	TrayOnMinimize             TrayOnMinimize         `json:"tray_on_minimize,omitempty"`                 // "tray" | "taskbar"
	StartMinimized             StartMinimized         `json:"start_minimized,omitempty"`                  // "window" | "minimized"
	SshInteractiveAuthMode     SshInteractiveAuthMode `json:"ssh_interactive_auth_mode,omitempty"`        // "" (default enabled) | "enabled" | "disabled"
	SshKeyIdleTimeout          SshKeyIdleTimeout      `json:"ssh_key_idle_timeout,omitempty"`             // "" (default "4h") | "15m" | "1h" | "4h" | "until-quit"
	SshKeyMaxLifetime          SshKeyMaxLifetime      `json:"ssh_key_max_lifetime,omitempty"`             // "" (default "12h") | "4h" | "8h" | "12h" | "until-quit"
	SshLockOnSleepOrScreenLock bool                   `json:"ssh_lock_on_sleep_or_screen_lock,omitempty"` // default false
}

// One DEFINED type per window-behaviour and SSH auth setting, rather than bare
// strings, keeping DesktopConfig comparable (`==`) while preventing swapped
// fields at compile time.
type (
	TrayOnClose            string
	TrayOnMinimize         string
	StartMinimized         string
	SshInteractiveAuthMode string
	SshKeyIdleTimeout      string
	SshKeyMaxLifetime      string
)

const (
	SshInteractiveAuthModeEnabled  SshInteractiveAuthMode = "enabled"
	SshInteractiveAuthModeDisabled SshInteractiveAuthMode = "disabled"

	SshKeyIdleTimeout15m       SshKeyIdleTimeout = contracts.SshKeyIdleTimeout15m
	SshKeyIdleTimeout1h        SshKeyIdleTimeout = contracts.SshKeyIdleTimeout1h
	SshKeyIdleTimeout4h        SshKeyIdleTimeout = contracts.SshKeyIdleTimeout4h
	SshKeyIdleTimeoutUntilQuit SshKeyIdleTimeout = contracts.SshKeyIdleTimeoutUntilQuit

	SshKeyMaxLifetime4h        SshKeyMaxLifetime = contracts.SshKeyMaxLifetime4h
	SshKeyMaxLifetime8h        SshKeyMaxLifetime = contracts.SshKeyMaxLifetime8h
	SshKeyMaxLifetime12h       SshKeyMaxLifetime = contracts.SshKeyMaxLifetime12h
	SshKeyMaxLifetimeUntilQuit SshKeyMaxLifetime = contracts.SshKeyMaxLifetimeUntilQuit
)

// DesktopBehavior is the window-behaviour cache as one value.
//
// A parameter object, not four positional arguments: it puts a field name
// beside each value at the one call site, which is the second half of what
// makes a swap impossible to write.
type DesktopBehavior struct {
	TrayEnabled    bool
	TrayOnClose    TrayOnClose
	TrayOnMinimize TrayOnMinimize
	StartMinimized StartMinimized
}

// configPath is the desktop configuration file, in the configuration root of
// the account.
func configPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(accountpaths.ConfigRootIn(os.Getenv, home), "desktop", "desktop.json"), nil
}

// desktopStateDir is the desktop state directory, in the state root of the
// account (XDG_STATE_HOME/leapmux/desktop).
func desktopStateDir() (string, error) {
	if root := accountpaths.StateRoot(os.Getenv); filepath.IsAbs(root) {
		return filepath.Join(root, "desktop"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(accountpaths.StateRootIn(os.Getenv, home), "desktop"), nil
}

func sshKeyringIndexPath() string {
	dir, err := desktopStateDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "ssh-keyring-index.json")
}

// LoadConfig reads the saved desktop config. Returns a zero-value config if the file does not exist.
func LoadConfig() (*DesktopConfig, error) {
	p, err := configPath()
	if err != nil {
		slog.Warn("desktop config: could not resolve config path; using defaults", "error", err)
		return &DesktopConfig{}, nil
	}

	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &DesktopConfig{}, nil
		}
		return nil, err
	}

	var cfg DesktopConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		slog.Warn("desktop config: corrupt desktop.json; falling back to defaults", "path", p, "error", err)
		return &DesktopConfig{}, nil
	}
	return &cfg, nil
}

// SaveConfig writes the desktop config atomically to disk with private permissions.
func SaveConfig(cfg *DesktopConfig) error {
	p, err := configPath()
	if err != nil {
		return err
	}

	if err := atomicfile.MkdirAllPrivate(filepath.Dir(p)); err != nil {
		return err
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFileDurable(p, data, 0o600)
}
