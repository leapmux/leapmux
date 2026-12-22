package config

import "fmt"

// BrowserFlagKind identifies the value type of a BrowserFlagSpec.
type BrowserFlagKind uint8

const (
	BrowserFlagBool BrowserFlagKind = iota + 1
	BrowserFlagString
	BrowserFlagInt
	BrowserFlagDuration
)

// BrowserFlagSpec defines one browser configuration flag shared between the
// standalone Worker (`leapmux worker`) and the embedded Worker (`leapmux solo`
// and `leapmux dev`).
type BrowserFlagSpec struct {
	Name     string
	KoanfKey string
	Group    string
	Kind     BrowserFlagKind
	Usage    string
	Default  any
}

const (
	DefaultBrowserEnabled   = true
	DefaultBrowserDownload  = true
	DefaultBrowserNoSandbox = false
)

// BrowserFlagSpecs returns the shared browser flag definitions in help order.
// When embedded is true, usage text describes the embedded Worker in solo/dev
// mode; when false, it describes a standalone Worker.
func BrowserFlagSpecs(embedded bool) []BrowserFlagSpec {
	const group = "Browser options"
	if embedded {
		return []BrowserFlagSpec{
			{
				Name:     "browser-enabled",
				KoanfKey: "browser_enabled",
				Group:    group,
				Kind:     BrowserFlagBool,
				Usage:    "allow browser tabs on the embedded Worker",
				Default:  DefaultBrowserEnabled,
			},
			{
				Name:     "browser-executable",
				KoanfKey: "browser_executable",
				Group:    group,
				Kind:     BrowserFlagString,
				Usage:    "the browser that the embedded Worker runs for browser tabs (default: the pinned Chrome for Testing)",
				Default:  "",
			},
			{
				Name:     "browser-download",
				KoanfKey: "browser_download",
				Group:    group,
				Kind:     BrowserFlagBool,
				Usage:    "let the embedded Worker download the pinned Chrome for Testing when it is not in the LeapMux cache directory yet; a browser that you installed yourself does not count",
				Default:  DefaultBrowserDownload,
			},
			{
				Name:     "browser-idle-timeout",
				KoanfKey: "browser_idle_timeout",
				Group:    group,
				Kind:     BrowserFlagDuration,
				Usage:    "stop the embedded Worker's browser when no browser tab is used for this long",
				Default:  DefaultBrowserIdleTimeout,
			},
			{
				Name:     "browser-max-sessions",
				KoanfKey: "browser_max_sessions",
				Group:    group,
				Kind:     BrowserFlagInt,
				Usage:    fmt.Sprintf("maximum browser tabs that run at once on the embedded Worker (0 = %d)", DefaultBrowserMaxSessions),
				Default:  DefaultBrowserMaxSessions,
			},
			{
				Name:     "browser-no-sandbox",
				KoanfKey: "browser_no_sandbox",
				Group:    group,
				Kind:     BrowserFlagBool,
				Usage:    "run the embedded Worker's browser without its sandbox, which a container that runs as root needs; an exploit of a page then runs as this user",
				Default:  DefaultBrowserNoSandbox,
			},
			{
				Name:     "browser-window",
				KoanfKey: "browser_window",
				Group:    group,
				Kind:     BrowserFlagString,
				Usage:    "give each page of the embedded Worker's browser a window on this machine's display, hidden until the user opens it: auto, on, or off (auto is on)",
				Default:  string(BrowserWindowAuto),
			},
		}
	}
	return []BrowserFlagSpec{
		{
			Name:     "browser-enabled",
			KoanfKey: "browser_enabled",
			Group:    group,
			Kind:     BrowserFlagBool,
			Usage:    "allow browser tabs on this Worker",
			Default:  DefaultBrowserEnabled,
		},
		{
			Name:     "browser-executable",
			KoanfKey: "browser_executable",
			Group:    group,
			Kind:     BrowserFlagString,
			Usage:    "the browser to run for browser tabs (default: the pinned Chrome for Testing)",
			Default:  "",
		},
		{
			Name:     "browser-download",
			KoanfKey: "browser_download",
			Group:    group,
			Kind:     BrowserFlagBool,
			Usage:    "download the pinned Chrome for Testing when it is not in the LeapMux cache directory yet; a browser that you installed yourself does not count",
			Default:  DefaultBrowserDownload,
		},
		{
			Name:     "browser-idle-timeout",
			KoanfKey: "browser_idle_timeout",
			Group:    group,
			Kind:     BrowserFlagDuration,
			Usage:    "stop the browser when no browser tab is used for this long",
			Default:  DefaultBrowserIdleTimeout,
		},
		{
			Name:     "browser-max-sessions",
			KoanfKey: "browser_max_sessions",
			Group:    group,
			Kind:     BrowserFlagInt,
			Usage:    fmt.Sprintf("maximum browser tabs that run at once (0 = %d)", DefaultBrowserMaxSessions),
			Default:  DefaultBrowserMaxSessions,
		},
		{
			Name:     "browser-no-sandbox",
			KoanfKey: "browser_no_sandbox",
			Group:    group,
			Kind:     BrowserFlagBool,
			Usage:    "run the browser without its sandbox, which a container that runs the Worker as root needs; an exploit of a page then runs as the Worker's user",
			Default:  DefaultBrowserNoSandbox,
		},
		{
			Name:     "browser-window",
			KoanfKey: "browser_window",
			Group:    group,
			Kind:     BrowserFlagString,
			Usage:    "give each page of the browser a window on this machine's display, hidden until the user opens it: auto, on, or off (auto is off for a standalone Worker)",
			Default:  string(BrowserWindowAuto),
		},
	}
}
