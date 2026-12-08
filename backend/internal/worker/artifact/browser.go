package artifact

import (
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// MaxBrowserViewportMatrixCount caps how many viewports one browser viewport
// matrix capture may request.
const MaxBrowserViewportMatrixCount = 8

// ClampBrowserScreenshotQuery returns a copy of q whose width, height, and
// total-pixel caps fit within the artifact raster limits.
func ClampBrowserScreenshotQuery(q *leapmuxv1.BrowserScreenshotQuery) *leapmuxv1.BrowserScreenshotQuery {
	clamped := proto.CloneOf(q)
	if clamped == nil {
		clamped = &leapmuxv1.BrowserScreenshotQuery{}
	}
	if clamped.MaxWidth > int32(contracts.MaxArtifactRasterDimension) {
		clamped.MaxWidth = int32(contracts.MaxArtifactRasterDimension)
	}
	if clamped.MaxHeight == 0 || clamped.MaxHeight > int32(contracts.MaxArtifactRasterDimension) {
		clamped.MaxHeight = int32(contracts.MaxArtifactRasterDimension)
	}
	if clamped.MaxPixels == 0 || clamped.MaxPixels > int64(contracts.MaxArtifactRasterPixels) {
		clamped.MaxPixels = int64(contracts.MaxArtifactRasterPixels)
	}
	return clamped
}
