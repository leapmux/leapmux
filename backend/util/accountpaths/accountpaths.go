// Package accountpaths gives the directories where LeapMux keeps the files of
// an account: the configuration root, the data root, and the default
// configuration file and data directory of each mode.
//
// As the XDG Base Directory specification separates configuration from data,
// each mode reads its configuration file from <config root>/<mode>/<mode>.yaml
// and keeps its databases, keys, and state in <data root>/<mode>. The
// configuration root is leapmux in XDG_CONFIG_HOME, and the data root is
// leapmux in XDG_DATA_HOME. The specification ignores a relative path in either
// variable, so a variable that does not hold an absolute path selects the
// default in the home directory instead.
package accountpaths

import (
	"path/filepath"

	"github.com/leapmux/leapmux/util/pathutil"
)

// The default roots, before ~ expansion, which apply when XDG_CONFIG_HOME and
// XDG_DATA_HOME give no root.
const (
	DefaultConfigRoot = "~/.config/leapmux"
	DefaultDataRoot   = "~/.local/share/leapmux"
)

// ConfigRoot returns the configuration root that getenv selects. The default
// starts with ~, so that a help text can print it without the home directory
// of the machine.
func ConfigRoot(getenv func(string) string) string {
	return root(getenv, "XDG_CONFIG_HOME", DefaultConfigRoot)
}

// DataRoot returns the data root that getenv selects. The default starts with
// ~, as ConfigRoot's does.
func DataRoot(getenv func(string) string) string {
	return root(getenv, "XDG_DATA_HOME", DefaultDataRoot)
}

// ConfigFile returns the default configuration file of mode:
// <config root>/<mode>/<mode>.yaml.
func ConfigFile(getenv func(string) string, mode string) string {
	return join(ConfigRoot(getenv), mode, mode+".yaml")
}

// DataDir returns the default data directory of mode: <data root>/<mode>.
func DataDir(getenv func(string) string, mode string) string {
	return join(DataRoot(getenv), mode)
}

// ConfigRootIn returns the configuration root with ~ expanded against home,
// which must be absolute.
func ConfigRootIn(getenv func(string) string, home string) string {
	return pathutil.ExpandHome(ConfigRoot(getenv), home)
}

// DataRootIn returns the data root with ~ expanded against home, which must be
// absolute.
func DataRootIn(getenv func(string) string, home string) string {
	return pathutil.ExpandHome(DataRoot(getenv), home)
}

func root(getenv func(string) string, variable, fallback string) string {
	if base := getenv(variable); filepath.IsAbs(base) {
		return filepath.Join(base, "leapmux")
	}
	return fallback
}

// join joins the elements to a root. A root that starts with ~ keeps the
// slashes of its default, so that the help text and pathutil.ExpandHome read
// it the same way on every platform.
func join(root string, elem ...string) string {
	if filepath.IsAbs(root) {
		return filepath.Join(append([]string{root}, elem...)...)
	}
	for _, e := range elem {
		root += "/" + e
	}
	return root
}
