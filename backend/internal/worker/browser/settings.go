package browser

import "time"

// Settings are the Worker's browser flags: --browser-enabled,
// --browser-executable, --browser-download, --browser-idle-timeout,
// --browser-max-sessions, --browser-no-sandbox, and --browser-window. Every
// Worker builds them: a standalone Worker from its configuration, the Solo and
// Dev Worker from the Hub's extras, and the Desktop's local Worker from
// DefaultSettings.
type Settings struct {
	Enabled     bool
	Executable  string
	Download    bool
	IdleTimeout time.Duration
	MaxSessions int
	NoSandbox   bool
	// Window gives each page a window on this machine's display, hidden until
	// the user shows it: --browser-window, with auto resolved for the kind of
	// Worker (config.BrowserWindow). The browser runs headless anyway on an OS
	// where the window mode is not verified yet, and with no display
	// (window.go).
	Window bool
}

// DefaultSettings are the flags' defaults. A Settings that Go code builds
// field by field gets false for Enabled and Download, so every builder starts
// from these. Window is false: auto means a window only for a Worker on the
// user's own machine, whose builder turns it on.
func DefaultSettings() Settings {
	return Settings{
		Enabled:     true,
		Download:    true,
		IdleTimeout: DefaultIdleTimeout,
		MaxSessions: DefaultMaxSessions,
	}
}
