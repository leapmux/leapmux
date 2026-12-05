package browser_test

import (
	"testing"
)

// A React 19 module whose source map is a file of its own: the Worker reads
// the map's URL from the script that Chromium loaded, fetches the map through
// the session's egress proxy, and maps the stack frame through it.
func TestPickMapsAReact19StackFrameThroughASourceMapFile(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv, dir := pickFixtures(t)
	p := openPickPage(t, h, srv, dir, "pick-react19-external", "react19-external.html", "react19 external ready")
	pick := p.pick("#save")
	requireSource(t, pick, "src/SaveBar.tsx", 8, "SaveBar", "react")
	if source := pick.GetSource(); source != nil && source.GetColumn() != 7 {
		t.Errorf("the mapped column is %d, want 7", source.GetColumn())
	}
}
