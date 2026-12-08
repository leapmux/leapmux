package browser_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

func TestOfflineDocumentRendersCanvasAndBlocksFetchAndTopLevelNavigation(t *testing.T) {
	t.Parallel()
	var probeHits atomic.Int64
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		probeHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("should-never-be-reached"))
	}))
	t.Cleanup(probeSrv.Close)

	h := newHarness(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*integrationTimeout)
	t.Cleanup(cancel)
	require.NoError(t, h.manager.WaitReady(ctx))

	const tabID = "tab-offline-doc"
	const docID = "doc-canvas-1"
	tabDir, err := browser.TabDir(h.dataDir, browser.TabDirDocuments, tabID)
	require.NoError(t, err)
	docDir, err := browser.ChildDir(tabDir, docID)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(docDir, 0o700))

	html := fmt.Sprintf(`<!doctype html>
<html>
<head><title>Offline Canvas</title></head>
<body>
  <canvas id="c" width="64" height="64"></canvas>
  <div id="canvas-status">pending</div>
  <div id="fetch-status">pending</div>
  <a id="escape-link" href="%s/nav">Escape</a>
  <script>
    const ctx = document.getElementById('c').getContext('2d');
    ctx.fillStyle = '#00aa55';
    ctx.fillRect(0, 0, 64, 64);
    const px = ctx.getImageData(10, 10, 1, 1).data;
    document.getElementById('canvas-status').textContent = px[0] + ',' + px[1] + ',' + px[2];
    fetch('%s/probe')
      .then(() => { document.getElementById('fetch-status').textContent = 'reached'; })
      .catch(() => { document.getElementById('fetch-status').textContent = 'blocked'; });
  </script>
</body>
</html>`, probeSrv.URL, probeSrv.URL)
	require.NoError(t, browser.StageDocument(docDir, "text/html; charset=utf-8", []byte(html)))

	store, err := browser.NewDocumentStore(h.dataDir, tabID)
	require.NoError(t, err)
	s, err := h.manager.Session(ctx, browser.SessionKey{
		UserID:    userid.MustNew("user-1"),
		TabID:     tabID,
		URL:       browser.DocumentURL(docID),
		Offline:   true,
		Documents: store,
	})
	require.NoError(t, err)
	require.NoError(t, s.EnsureOpen(ctx))
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)

	waitState(t, s, "offline document title", func(st *leapmuxv1.BrowserState) bool {
		p := activePage(st)
		return p != nil && p.GetTitle() == "Offline Canvas"
	})

	// 1. Verify <canvas> rendered and CSP blocked fetch().
	blockedResp, err := s.Wait(ctx, &leapmuxv1.WaitForBrowserRequest{
		Target:    &leapmuxv1.BrowserTarget{TabId: tabID},
		TimeoutMs: 10_000,
		Condition: &leapmuxv1.WaitForBrowserRequest_Text{Text: "blocked"},
	})
	require.NoError(t, err)
	assert.True(t, blockedResp.GetMet(), "CSP must block fetch() to loopback probe server")

	canvasResp, err := s.Wait(ctx, &leapmuxv1.WaitForBrowserRequest{
		Target:    &leapmuxv1.BrowserTarget{TabId: tabID},
		TimeoutMs: 10_000,
		Condition: &leapmuxv1.WaitForBrowserRequest_Text{Text: "0,170,85"},
	})
	require.NoError(t, err)
	assert.True(t, canvasResp.GetMet(), "canvas must draw inside offline document tab")

	// 2. Attempt a top-level navigation to the local httptest probe server on 127.0.0.1
	// (connect-src 'none' does NOT block top-level navigation; offline EgressProxy MUST block it).
	_, navErr := s.Act(ctx, browser.Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: tabID},
		Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{
			NavigateUrl: probeSrv.URL + "/nav",
		},
	}, browser.ActionOptions{})
	require.Error(t, navErr, "top-level navigation to loopback must fail at offline EgressProxy")
	assert.Zero(t, probeHits.Load(), "probe server must receive zero HTTP requests from offline tab")
}
