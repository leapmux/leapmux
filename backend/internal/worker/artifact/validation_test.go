package artifact

import (
	"encoding/binary"
	"hash/crc32"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestValidateChartPreservesShapesAndMagnitudeBoundary(t *testing.T) {
	t.Parallel()
	kind := leapmuxv1.ArtifactKind_ARTIFACT_KIND_CHART
	for _, tc := range []struct {
		source, reason string
	}{
		{`{"shape":"ARTIFACT_CHART_SHAPE_BAR","series":[{"id":"zero","values":{"values":[-1e150,0,1e150]}}]}`, ""},
		{`{"shape":"ARTIFACT_CHART_SHAPE_BAR","series":[{"id":"line","shape":"ARTIFACT_CHART_SHAPE_LINE","values":{}}]}`, ""},
		{`{"shape":"ARTIFACT_CHART_SHAPE_BAR","error":"Input was truncated","truncated":true}`, ""},
		{`{"shape":"ARTIFACT_CHART_SHAPE_BUBBLE","series":[{"id":"b","points":{"points":[{"x":0,"y":-1e150,"radius":0}]}}]}`, ""},
		{`{"shape":"ARTIFACT_CHART_SHAPE_SCATTER","series":[{"id":"s","points":{"points":[{"x":0,"y":1e150}]}}]}`, ""},
		{`{"shape":99}`, "supported shape"},
		{`{"shape":1,"series":[{"id":"s","shape":99,"values":{}}]}`, "incompatible shape"},
		{`{"shape":1,"series":[{"id":"s","shape":6,"points":{}}]}`, "incompatible shape"},
		{`{"shape":1,"series":[{"id":"s","values":{"values":[1.1e150]}}]}`, "finite"},
		{`{"shape":1,"series":[{"id":"s","values":{"values":["NaN"]}}]}`, "finite"},
		{`{"shape":7,"series":[{"id":"s","points":{"points":[{"radius":-1}]}}]}`, "radius"},
		// Strict ID and protojson validation.
		{`{"shape":"ARTIFACT_CHART_SHAPE_BAR","series":[{"id":"bad id!","values":{}}]}`, "chart series ID must have"},
		{`{"shape":"ARTIFACT_CHART_SHAPE_BAR","series":[{"id":"","values":{}}]}`, "chart series ID must have"},
		{`{"shape":"ARTIFACT_CHART_SHAPE_BAR","series":[{"id":"dup","values":{}},{"id":"dup","values":{}}]}`, `duplicate ID "dup"`},
		{`{"shape":"ARTIFACT_CHART_SHAPE_BAR","unknownField":true}`, "invalid chart:"},
		{`{"shape":"ARTIFACT_CHART_SHAPE_BAR","series":[{"id":"s","values":{},"points":{}}]}`, "invalid chart:"},
		{`{"shape":"ARTIFACT_CHART_SHAPE_BAR","shape":"ARTIFACT_CHART_SHAPE_LINE"}`, "invalid chart:"},
	} {
		_, err := ValidateSource(kind, []byte(tc.source), "", "")
		if tc.reason == "" {
			assert.NoError(t, err, tc.source)
		} else {
			assert.ErrorContains(t, err, tc.reason, tc.source)
		}
	}
}

func TestInspectRasterRejectsExcessTotalPixels(t *testing.T) {
	t.Parallel()
	// Minimal PNG signature + IHDR chunk declaring 5000x5000 (25M pixels > MaxArtifactRasterPixels = 16,777,216)
	// while each axis stays under MaxArtifactRasterDimension (8192).
	header := make([]byte, 33)
	copy(header, []byte("\x89PNG\r\n\x1a\n"))
	binary.BigEndian.PutUint32(header[8:12], 13)
	copy(header[12:16], []byte("IHDR"))
	binary.BigEndian.PutUint32(header[16:20], 5000)
	binary.BigEndian.PutUint32(header[20:24], 5000)
	header[24] = 8 // bit depth
	header[25] = 6 // RGBA color type
	binary.BigEndian.PutUint32(header[29:33], crc32.ChecksumIEEE(header[12:29]))

	_, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, header, "image/png", "huge.png")
	var inputErr *InputError
	require.ErrorAs(t, err, &inputErr)
	assert.ErrorContains(t, err, "image dimensions")
}
