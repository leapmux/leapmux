package providerkit

import "github.com/leapmux/leapmux/internal/worker/uploads"

// UploadFile describes one file to save inside an UploadBatch.
type UploadFile = uploads.File

// UploadBatch chooses paths under .leapmux/uploads before native input
// preparation and owns no open handles until Write runs.
type UploadBatch = uploads.Batch

// PlanUploadBatch plans a private upload batch under
// <repopaths.Dir(workingDir)>/uploads/<batch>, where <batch> is a new random
// short ID.
func PlanUploadBatch(workingDir string, files []UploadFile) (UploadBatch, error) {
	return uploads.PlanBatch(workingDir, files)
}

// BeforeUploadReturnsForTest registers change to run once an upload targeting
// dir has written its files and before Write returns. Call the returned cleanup
// function when the test finishes. Safe for parallel tests using distinct dirs.
func BeforeUploadReturnsForTest(dir string, change func()) func() {
	return uploads.BeforeUploadReturnsForTest(dir, change)
}
