package providerkit

import "github.com/leapmux/leapmux/internal/worker/uploads"

// BeforeUploadReturnsForTest registers change to run once an upload targeting
// dir has written its files and before Write returns. Call the returned cleanup
// function when the test finishes. Safe for parallel tests using distinct dirs.
func BeforeUploadReturnsForTest(dir string, change func()) func() {
	return uploads.BeforeUploadReturnsForTest(dir, change)
}
