package artifact

import (
	"testing"

	"github.com/stretchr/testify/assert"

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
	} {
		_, err := ValidateSource(kind, []byte(tc.source), "", "")
		if tc.reason == "" {
			assert.NoError(t, err, tc.source)
		} else {
			assert.ErrorContains(t, err, tc.reason, tc.source)
		}
	}
}
