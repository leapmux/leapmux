package service

import (
	"os"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// The terminal tests start login shells, which read the login files under
// HOME. See testutil.RunWithEmptyHome. Parallel tests also share the default
// HTTP client. See testutil.ProtectDefaultHTTPPool.
func TestMain(m *testing.M) {
	if os.Getenv(reviewedLifecycleFixtureEnv) != "" {
		runReviewedLifecycleFixture()
	}
	testutil.ProtectDefaultHTTPPool()
	os.Exit(testutil.RunWithEmptyHome(m))
}
