//go:build !windows

package testutil

import (
	"strings"
	"testing"
)

func writeCompletionGeneratorPayload(t testing.TB, path string, payload []byte) {
	t.Helper()
	WriteExecutable(t, path, "#!/bin/sh\nprintf '%s\\n' '"+strings.ReplaceAll(string(payload), "'", "'\\''")+"'\n")
}
