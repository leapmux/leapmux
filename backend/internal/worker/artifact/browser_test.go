package artifact

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestClampBrowserScreenshotQuery(t *testing.T) {
	t.Parallel()

	// Nil query initializes default artifact height and pixel caps while keeping MaxWidth 0 (default screenshot width).
	fromNil := ClampBrowserScreenshotQuery(nil)
	require.NotNil(t, fromNil)
	assert.Equal(t, int32(0), fromNil.GetMaxWidth())
	assert.Equal(t, int32(contracts.MaxArtifactRasterDimension), fromNil.GetMaxHeight())
	assert.Equal(t, int64(contracts.MaxArtifactRasterPixels), fromNil.GetMaxPixels())

	// Oversized limits are clamped without mutating the input query.
	orig := &leapmuxv1.BrowserScreenshotQuery{
		FullPage:  true,
		MaxWidth:  int32(contracts.MaxArtifactRasterDimension) + 500,
		MaxHeight: int32(contracts.MaxArtifactRasterDimension) + 1000,
		MaxPixels: int64(contracts.MaxArtifactRasterPixels) + 1,
	}
	clamped := ClampBrowserScreenshotQuery(orig)
	assert.True(t, clamped.GetFullPage())
	assert.Equal(t, int32(contracts.MaxArtifactRasterDimension), clamped.GetMaxWidth())
	assert.Equal(t, int32(contracts.MaxArtifactRasterDimension), clamped.GetMaxHeight())
	assert.Equal(t, int64(contracts.MaxArtifactRasterPixels), clamped.GetMaxPixels())
	assert.Equal(t, int32(contracts.MaxArtifactRasterDimension)+500, orig.GetMaxWidth(), "input query must not be mutated")

	// Smaller explicit caps stay unchanged.
	small := &leapmuxv1.BrowserScreenshotQuery{
		MaxWidth:  800,
		MaxHeight: 600,
		MaxPixels: 480000,
	}
	kept := ClampBrowserScreenshotQuery(small)
	assert.Equal(t, int32(800), kept.GetMaxWidth())
	assert.Equal(t, int32(600), kept.GetMaxHeight())
	assert.Equal(t, int64(480000), kept.GetMaxPixels())
}
