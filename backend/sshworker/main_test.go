package sshworker

import (
	"os"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/accountpaths/accountpathstest"
)

// Parallel tests share the default HTTP client, and the tests keep the state of
// their instances out of the home directory of the person who runs them. See
// testutil.ProtectDefaultHTTPPool and accountpathstest.Run.
func TestMain(m *testing.M) {
	testutil.ProtectDefaultHTTPPool()
	os.Exit(accountpathstest.Run(m))
}
