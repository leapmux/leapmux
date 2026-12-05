package artifact

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
