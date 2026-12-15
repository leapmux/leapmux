package service_test

import (
	"os"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// Parallel tests share the default HTTP client. See testutil.ProtectDefaultHTTPPool.
func TestMain(m *testing.M) {
	testutil.ProtectDefaultHTTPPool()
	os.Exit(m.Run())
}
