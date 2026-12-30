package providerkit

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestChangesArguments(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, before, after string
		want                bool
	}{
		{"the same arguments in another order", `{"a":1,"b":"x && y"}`, `{ "b":"x \u0026\u0026 y", "a":1 }`, false},
		{"a new argument", `{"a":1}`, `{"a":1,"b":2}`, false},
		{"a value for an empty argument", `{"a":"","b":null,"c":[],"d":{}}`, `{"a":"x","b":1,"c":[1],"d":{"e":1}}`, false},
		{"another value", `{"a":1}`, `{"a":2}`, true},
		{"another value inside of an argument", `{"a":{"b":1}}`, `{"a":{"b":2}}`, true},
		{"an argument that is gone", `{"a":1,"b":2}`, `{"a":1}`, true},
		{"no arguments any more", `{"a":1}`, ``, true},
		{"no arguments before", ``, `{"a":1}`, false},
		{"null before", `null`, `{"a":1}`, false},
		{"another text", `"ls"`, `"rm"`, true},
		{"the same text", `"ls"`, `"ls"`, false},
	} {
		assert.Equal(t, tc.want, ChangesArguments(json.RawMessage(tc.before), json.RawMessage(tc.after)), tc.name)
	}
}

func TestShellCommandOfCall_AllowlistRejectsSecuritySensitiveFields(t *testing.T) {
	t.Parallel()
	cmd, ok := ShellCommandOfCall(json.RawMessage(`{"command":"ls","description":"list files","timeout":5000}`))
	assert.True(t, ok)
	assert.Equal(t, "ls", cmd)

	for _, extra := range []struct {
		key string
		val string
	}{
		{"dangerouslyDisableSandbox", "true"},
		{"run_in_background", "true"},
		{"workdir", `"/etc"`},
		{"unknown_flag", "1"},
	} {
		raw := `{"command":"ls","` + extra.key + `":` + extra.val + `}`
		_, ok := ShellCommandOfCall(json.RawMessage(raw))
		assert.False(t, ok, "extra field %q must block auto-approval", extra.key)
	}
}
