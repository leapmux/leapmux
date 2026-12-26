package providerkit

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
)

// shellArguments are the arguments of a shell tool that can make the same command run something
// else: another environment, another shell, or more input. Their names stand here in lower case and
// without a separator.
var shellArguments = []string{
	"env", "envs", "environment", "envvars", "environmentvariables",
	"shell", "shellpath", "interpreter", "executable", "program",
	"args", "argv", "arguments", "stdin", "input",
}

// ShellCommandOfCall returns the command of one call of a shell tool, from the arguments of the
// call. It returns false for a call without a command, and for a call whose further arguments change
// what the command runs (shellArguments). An approval of such a call means more than the command.
func ShellCommandOfCall(arguments json.RawMessage) (string, bool) {
	fields, ok := RawObject(arguments)
	if !ok {
		return "", false
	}
	for name, value := range fields {
		plain := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(name))
		if slices.Contains(shellArguments, plain) && StatesValue(value) {
			return "", false
		}
	}
	command, ok := RawString(fields["command"])
	return command, ok && command != ""
}

// StatesValue reports whether a field states something. An absent field, null, false, and an empty
// string, list, or object state nothing.
func StatesValue(raw json.RawMessage) bool {
	switch string(bytes.TrimSpace(raw)) {
	case "", "null", "false", `""`, "[]", "{}":
		return false
	default:
		return true
	}
}
