// Package devtoolstest holds test helpers for packages that give the developer
// tools a fixture account.
package devtoolstest

import "github.com/leapmux/leapmux/devtools"

// WithDefaultDataRoot returns a with the LeapMux data and state roots that a
// has without XDG_DATA_HOME / XDG_STATE_HOME: in its home directory, or in
// LocalData on Windows.
//
// A fixture that replaces the account of the developer tools gives the roots
// this way. Otherwise the host derives them from the environment of the test
// process, and the state of the developer tools then follows the XDG roots of
// the machine: it leaves the fixture's home, and parallel tests share it.
func WithDefaultDataRoot(a devtools.Account) devtools.Account {
	a.DataRoot = devtools.DataRootIn(a, func(string) string { return "" })
	a.StateRoot = devtools.StateRootIn(a, func(string) string { return "" })
	return a
}
