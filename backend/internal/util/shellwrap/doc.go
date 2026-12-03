// Package shellwrap builds shell-wrapped invocations, command lookup probes,
// and refreshed shell commands across seven shell dialects (POSIX, csh, fish,
// Nushell, Elvish, PowerShell, and xonsh).
//
// It owns the single dialect engine and the single process-wide Windows PATH
// refresh state shared by shell environment probing and agent process launch.
package shellwrap
