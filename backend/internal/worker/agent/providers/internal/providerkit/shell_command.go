package providerkit

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// harmlessShellArguments are the non-behavioral metadata arguments of a shell tool that do not
// change what the command runs, where it runs, or under which privileges/sandbox it executes.
// Any other truthy argument (such as env, shell, workdir, sandbox, dangerouslyDisableSandbox,
// run_in_background, args, stdin) fails closed so automatic approval never bypasses a user prompt.
var harmlessShellArguments = []string{
	"command", "description", "timeout", "variant",
}

// ShellCommandOfCall returns the command of one call of a shell tool, from the arguments of the
// call. It returns false for a call without a command, and for a call that sets any argument
// outside harmlessShellArguments. An approval of such a call means more than the command.
func ShellCommandOfCall(arguments json.RawMessage) (string, bool) {
	fields, ok := RawObject(arguments)
	if !ok {
		return "", false
	}
	for name, value := range fields {
		if StatesValue(value) && !slices.Contains(harmlessShellArguments, plainArgumentName(name)) {
			return "", false
		}
	}
	command, ok := RawString(fields["command"])
	return command, ok && command != ""
}

// plainArgumentName is the name of an argument in lower case and without a separator, because each
// runtime writes the names in its own way.
func plainArgumentName(name string) string {
	return strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(name))
}

// ChangesArguments reports whether after gives an argument of before another value, or leaves it out. A new argument is
// no change, and neither is a value for an argument that before left empty.
func ChangesArguments(before, after json.RawMessage) bool {
	stated, isObject := RawObject(before)
	if !isObject {
		return StatesValue(before) && !agent.JSONCanonicalEqual(before, after)
	}
	present := RawFields(after)
	for name, value := range stated {
		if StatesValue(value) && !agent.JSONCanonicalEqual(value, present[name]) {
			return true
		}
	}
	return false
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
