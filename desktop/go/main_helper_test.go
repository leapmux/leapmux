package main

import (
	"net/http"
	"os"
	"testing"

	"github.com/leapmux/leapmux/util/accountpaths/accountpathstest"
)

// runMainEnv makes this test binary run main in place of the tests, so a test
// can start the real entry point as a child process.
const runMainEnv = "LEAPMUX_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		// main ends the process with its own exit code.
		main()
	}
	// Parallel tests share the default HTTP client, and the Close of one
	// httptest.Server can fail the request of another test. This module cannot
	// import testutil.ProtectDefaultHTTPPool, which explains the failure, so it
	// repeats the two statements.
	shared := http.DefaultTransport.(*http.Transport)
	shared.RegisterProtocol("http", shared.Clone())
	os.Exit(accountpathstest.Run(m))
}
