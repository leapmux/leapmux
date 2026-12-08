package artifact

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const reportWithCycle = `{
 "version":1,"title":"Queue",
 "tables":[{"id":"jobs","title":"Jobs","columns":[{"id":"delay","label":"Delay"}],
  "rows":[{"id":"first","cells":[{"number":0}]}]}],
 "filters":[{"id":"delay","label":"Delay","tableId":"jobs","columnId":"delay"}],
 "blocks":[{"id":"queue","title":"Queue","graph":{"selectionTableId":"jobs",
  "nodes":[{"id":"a","label":"A"},{"id":"b","label":"B"}],
  "edges":[{"id":"ab","from":"a","to":"b"},{"id":"ba","from":"b","to":"a"},{"id":"parallel","from":"a","to":"b"}],
  "steps":[{"id":"done","label":"Done","description":"The runner claims the job.","nodeIds":["a"],
   "edgeIds":["ab"],"durationMs":100,"rowId":"first"}]}}]}`

func TestValidateReportChecksStrictInputAndRelationships(t *testing.T) {
	t.Parallel()
	kind := leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT
	doc, err := ValidateSource(kind, []byte(reportWithCycle), "", "")
	require.NoError(t, err)
	assert.True(t, doc.Inline)

	for _, tc := range []struct{ before, after, reason string }{
		{`"version":1`, `"version":2`, "version"},
		{`"version":1`, `"version":1,"version":1`, "duplicate"},
		{`"version":1`, `"version":1,"outside":true`, "unknown field"},
		{`"graph":{`, `"markdown":"Notes","graph":{`, "oneof"},
		{`"columns":[{"id":"delay","label":"Delay"}]`, `"columns":[]`, "table jobs must have between"},
		{`"id":"b","label":"B"`, `"id":"a","label":"B"`, "duplicate ID"},
		{`"to":"b"`, `"to":"missing"`, "unknown node"},
		{`"rowId":"first"`, `"rowId":"second"`, "unknown row"},
		{`"columnId":"delay"`, `"columnId":"unknown"`, "unknown table"},
		{`"durationMs":100`, `"durationMs":0`, "100 to 10000"},
		{`"cells":[{"number":0}]`, `"cells":[]`, "requires 1 cells"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			source := strings.Replace(reportWithCycle, tc.before, tc.after, 1)
			require.NotEqual(t, reportWithCycle, source)
			_, err := ValidateSource(kind, []byte(source), "", "")
			require.ErrorContains(t, err, tc.reason)
		})
	}
}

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
	} {
		_, err := ValidateSource(kind, []byte(tc.source), "", "")
		if tc.reason == "" {
			assert.NoError(t, err, tc.source)
		} else {
			assert.ErrorContains(t, err, tc.reason, tc.source)
		}
	}
}

func TestValidateReportImageBlock(t *testing.T) {
	t.Parallel()
	var pngBuf, jpegBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	require.NoError(t, png.Encode(&pngBuf, img))
	require.NoError(t, jpeg.Encode(&jpegBuf, img, nil))
	validPNG := pngBuf.Bytes()
	validJPEG := jpegBuf.Bytes()

	var oversizedDimBuf bytes.Buffer
	require.NoError(t, png.Encode(&oversizedDimBuf, image.NewRGBA(image.Rect(0, 0, contracts.MaxArtifactRasterDimension+1, 1))))
	oversizedDimPNG := oversizedDimBuf.Bytes()

	// Patch a copy of validPNG's IHDR chunk to declare 5000x5000 pixels (within
	// MaxArtifactRasterDimension per side, exceeding MaxArtifactRasterPixels)
	// with a valid CRC so png.DecodeConfig parses the dimensions without
	// allocating a 25M-pixel image buffer.
	oversizedPixelsPNG := append([]byte(nil), validPNG...)
	binary.BigEndian.PutUint32(oversizedPixelsPNG[16:20], 5000)
	binary.BigEndian.PutUint32(oversizedPixelsPNG[20:24], 5000)
	binary.BigEndian.PutUint32(oversizedPixelsPNG[29:33], crc32.ChecksumIEEE(oversizedPixelsPNG[12:29]))

	makeReportProto := func(imageBlock *leapmuxv1.ArtifactReportImage) *leapmuxv1.ArtifactReport {
		return &leapmuxv1.ArtifactReport{
			Version: SchemaVersion,
			Title:   "Visual QA",
			Blocks: []*leapmuxv1.ArtifactReportBlock{{
				Id:    "shot",
				Title: "Screenshot",
				Body:  &leapmuxv1.ArtifactReportBlock_Image{Image: imageBlock},
			}},
		}
	}
	makeReport := func(imageBlock *leapmuxv1.ArtifactReportImage) []byte {
		raw, err := protojson.Marshal(makeReportProto(imageBlock))
		require.NoError(t, err)
		return raw
	}

	// Valid PNG and valid JPEG both pass.
	_, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT, makeReport(&leapmuxv1.ArtifactReportImage{
		Data:    validPNG,
		Alt:     "Settings screenshot",
		Caption: "Captured at 1440x900",
	}), "", "")
	require.NoError(t, err)

	_, err = ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT, makeReport(&leapmuxv1.ArtifactReportImage{
		Data:    validJPEG,
		Alt:     "Settings screenshot JPEG",
		Caption: "Captured at 1440x900 as JPEG",
	}), "", "")
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		img    *leapmuxv1.ArtifactReportImage
		reason string
	}{
		{"empty data", &leapmuxv1.ArtifactReportImage{}, "requires raster data"},
		{"invalid magic", &leapmuxv1.ArtifactReportImage{Data: []byte("not an image")}, "image"},
		{"oversized dimension", &leapmuxv1.ArtifactReportImage{Data: oversizedDimPNG}, "image dimensions"},
		{"oversized pixels", &leapmuxv1.ArtifactReportImage{Data: oversizedPixelsPNG}, "image dimensions"},
		{"alt too long", &leapmuxv1.ArtifactReportImage{Data: validPNG, Alt: strings.Repeat("a", 257)}, "alt exceeds"},
		{"caption too long", &leapmuxv1.ArtifactReportImage{Data: validPNG, Caption: strings.Repeat("c", 501)}, "caption exceeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT, makeReport(tc.img), "", "")
			var inputErr *InputError
			require.ErrorAs(t, err, &inputErr)
			require.ErrorContains(t, err, tc.reason)
		})
	}

	t.Run("total report exceeds MaxArtifactMarkupBytes", func(t *testing.T) {
		// Base64 expansion pushes a ~7.5 MiB + 1 KiB payload over MaxArtifactMarkupBytes.
		overJSONPayload := make([]byte, contracts.MaxArtifactMarkupBytes*3/4+1024)
		copy(overJSONPayload, validPNG)
		raw := makeReport(&leapmuxv1.ArtifactReportImage{Data: overJSONPayload})
		require.Greater(t, len(raw), contracts.MaxArtifactMarkupBytes)

		_, err := ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT, raw, "", "")
		var inputErr *InputError
		require.ErrorAs(t, err, &inputErr)

		// Also verify ValidateReport enforces decoded proto size <= MaxArtifactMarkupBytes.
		overDecodedPayload := make([]byte, contracts.MaxArtifactMarkupBytes+1)
		copy(overDecodedPayload, validPNG)
		report := makeReportProto(&leapmuxv1.ArtifactReportImage{Data: overDecodedPayload})
		require.Greater(t, proto.Size(report), contracts.MaxArtifactMarkupBytes)
		err = ValidateReport(report)
		require.ErrorAs(t, err, &inputErr)
		require.ErrorContains(t, err, "decoded report exceeds")
	})
}
