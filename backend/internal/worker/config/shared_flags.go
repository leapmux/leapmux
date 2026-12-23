package config

import (
	"fmt"

	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
)

// FlagKind identifies the value type of a FlagSpec.
type FlagKind uint8

const (
	FlagBool FlagKind = iota + 1
	FlagString
	FlagInt
	FlagDuration
)

// FlagSpec defines one configuration flag shared between the
// standalone Worker (`leapmux worker`) and the embedded Worker (`leapmux solo`
// and `leapmux dev`).
type FlagSpec struct {
	Name     string
	KoanfKey string
	Group    string
	Kind     FlagKind
	Usage    string
	Default  any
}

const (
	DefaultBrowserEnabled   = true
	DefaultBrowserDownload  = true
	DefaultBrowserNoSandbox = false
)

// SharedFlagSpecs returns every flag that a standalone Worker and the embedded
// Worker share, in help order. See BrowserFlagSpecs for embedded.
func SharedFlagSpecs(embedded bool) []FlagSpec {
	return append(ModelCatalogFlagSpecs(embedded), BrowserFlagSpecs(embedded)...)
}

// ModelCatalogFlagSpecs returns the shared flags of the model catalog.
func ModelCatalogFlagSpecs(embedded bool) []FlagSpec {
	const group = "Model catalog options"
	worker := "this Worker"
	if embedded {
		worker = "the embedded Worker"
	}
	defaults := modelcatalog.DefaultSettings()
	return []FlagSpec{
		{
			Name:     "model-catalog-refresh",
			KoanfKey: "model_catalog_refresh",
			Group:    group,
			Kind:     FlagBool,
			Usage:    "let " + worker + " download the prices and the context windows of the models once a day; without it, the ones that came with this version of LeapMux apply",
			Default:  defaults.Refresh,
		},
		{
			Name:     "model-catalog-url",
			KoanfKey: "model_catalog_url",
			Group:    group,
			Kind:     FlagString,
			Usage:    "the address that " + worker + " downloads the model catalog from",
			Default:  defaults.URL,
		},
	}
}

// BrowserFlagSpecs returns the shared browser flag definitions in help order.
// When embedded is true, usage text describes the embedded Worker in solo/dev
// mode; when false, it describes a standalone Worker.
func BrowserFlagSpecs(embedded bool) []FlagSpec {
	const group = "Browser options"
	if embedded {
		return []FlagSpec{
			{
				Name:     "browser-enabled",
				KoanfKey: "browser_enabled",
				Group:    group,
				Kind:     FlagBool,
				Usage:    "allow browser tabs on the embedded Worker",
				Default:  DefaultBrowserEnabled,
			},
			{
				Name:     "browser-executable",
				KoanfKey: "browser_executable",
				Group:    group,
				Kind:     FlagString,
				Usage:    "the browser that the embedded Worker runs for browser tabs (default: the pinned Chrome for Testing)",
				Default:  "",
			},
			{
				Name:     "browser-download",
				KoanfKey: "browser_download",
				Group:    group,
				Kind:     FlagBool,
				Usage:    "let the embedded Worker download the pinned Chrome for Testing when it is not in the LeapMux cache directory yet; a browser that you installed yourself does not count",
				Default:  DefaultBrowserDownload,
			},
			{
				Name:     "browser-idle-timeout",
				KoanfKey: "browser_idle_timeout",
				Group:    group,
				Kind:     FlagDuration,
				Usage:    "stop the embedded Worker's browser when no browser tab is used for this long",
				Default:  DefaultBrowserIdleTimeout,
			},
			{
				Name:     "browser-max-sessions",
				KoanfKey: "browser_max_sessions",
				Group:    group,
				Kind:     FlagInt,
				Usage:    fmt.Sprintf("maximum browser tabs that run at once on the embedded Worker (0 = %d)", DefaultBrowserMaxSessions),
				Default:  DefaultBrowserMaxSessions,
			},
			{
				Name:     "browser-no-sandbox",
				KoanfKey: "browser_no_sandbox",
				Group:    group,
				Kind:     FlagBool,
				Usage:    "run the embedded Worker's browser without its sandbox, which a container that runs as root needs; an exploit of a page then runs as this user",
				Default:  DefaultBrowserNoSandbox,
			},
			{
				Name:     "browser-window",
				KoanfKey: "browser_window",
				Group:    group,
				Kind:     FlagString,
				Usage:    "give each page of the embedded Worker's browser a window on this machine's display, hidden until the user opens it: auto, on, or off (auto is on)",
				Default:  string(BrowserWindowAuto),
			},
		}
	}
	return []FlagSpec{
		{
			Name:     "browser-enabled",
			KoanfKey: "browser_enabled",
			Group:    group,
			Kind:     FlagBool,
			Usage:    "allow browser tabs on this Worker",
			Default:  DefaultBrowserEnabled,
		},
		{
			Name:     "browser-executable",
			KoanfKey: "browser_executable",
			Group:    group,
			Kind:     FlagString,
			Usage:    "the browser to run for browser tabs (default: the pinned Chrome for Testing)",
			Default:  "",
		},
		{
			Name:     "browser-download",
			KoanfKey: "browser_download",
			Group:    group,
			Kind:     FlagBool,
			Usage:    "download the pinned Chrome for Testing when it is not in the LeapMux cache directory yet; a browser that you installed yourself does not count",
			Default:  DefaultBrowserDownload,
		},
		{
			Name:     "browser-idle-timeout",
			KoanfKey: "browser_idle_timeout",
			Group:    group,
			Kind:     FlagDuration,
			Usage:    "stop the browser when no browser tab is used for this long",
			Default:  DefaultBrowserIdleTimeout,
		},
		{
			Name:     "browser-max-sessions",
			KoanfKey: "browser_max_sessions",
			Group:    group,
			Kind:     FlagInt,
			Usage:    fmt.Sprintf("maximum browser tabs that run at once (0 = %d)", DefaultBrowserMaxSessions),
			Default:  DefaultBrowserMaxSessions,
		},
		{
			Name:     "browser-no-sandbox",
			KoanfKey: "browser_no_sandbox",
			Group:    group,
			Kind:     FlagBool,
			Usage:    "run the browser without its sandbox, which a container that runs the Worker as root needs; an exploit of a page then runs as the Worker's user",
			Default:  DefaultBrowserNoSandbox,
		},
		{
			Name:     "browser-window",
			KoanfKey: "browser_window",
			Group:    group,
			Kind:     FlagString,
			Usage:    "give each page of the browser a window on this machine's display, hidden until the user opens it: auto, on, or off (auto is off for a standalone Worker)",
			Default:  string(BrowserWindowAuto),
		},
	}
}
