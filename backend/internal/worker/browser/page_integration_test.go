package browser_test

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

// redirectServer serves /start, which redirects to /final.
func redirectServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/final", http.StatusFound)
		case "/final":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<title>Final</title><p>arrived</p>"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Chromium reports a redirect as a new request under the same id: the
// network ring keeps each hop, the first with the redirect's status.
func TestNetworkRecordsEachHopOfARealRedirect(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := redirectServer(t)
	s := h.open("tab-real-redirect", srv.URL+"/start")
	waitState(t, s, "the final page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Final"
	})
	var hops []*leapmuxv1.BrowserNetworkEntry
	eventually(t, "both hops", func() bool {
		res, _, err := s.NetworkList(t.Context(), "", browser.UserCaller, &leapmuxv1.BrowserNetworkListQuery{IncludeRead: true, UrlContains: srv.URL})
		require.NoError(t, err)
		hops = nil
		for _, e := range res.GetEntries() {
			if e.GetUrl() == srv.URL+"/start" || e.GetUrl() == srv.URL+"/final" {
				hops = append(hops, e)
			}
		}
		return len(hops) == 2 && hops[1].GetStatus() == http.StatusOK
	})
	assert.Equal(t, srv.URL+"/start", hops[0].GetUrl())
	assert.Equal(t, int32(http.StatusFound), hops[0].GetStatus(), "the redirect ends the first hop")
	assert.Equal(t, srv.URL+"/final", hops[1].GetUrl())
	assert.Equal(t, hops[0].GetRequestId(), hops[1].GetRequestId(), "both hops share the request id")

	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	got, _, err := s.NetworkGet(ctx, "", &leapmuxv1.BrowserNetworkGetQuery{RequestId: hops[0].GetRequestId(), IncludeBodies: true})
	require.NoError(t, err)
	assert.Equal(t, srv.URL+"/final", got.GetEntry().GetUrl(), "the id reads the last hop")
	assert.Contains(t, string(got.GetResponseBody()), "arrived")
}

// requireRedPNG decodes a PNG and requires that each corner and the center
// are red: the image shows the red box and nothing beside it.
func requireRedPNG(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	b := img.Bounds()
	for _, pt := range []image.Point{
		{b.Min.X, b.Min.Y}, {b.Max.X - 1, b.Min.Y}, {b.Min.X, b.Max.Y - 1}, {b.Max.X - 1, b.Max.Y - 1},
		{(b.Min.X + b.Max.X) / 2, (b.Min.Y + b.Max.Y) / 2},
	} {
		r, g, bl, _ := img.At(pt.X, pt.Y).RGBA()
		assert.True(t, r>>8 > 200 && g>>8 < 60 && bl>>8 < 60, "the pixel at %v is %d,%d,%d, not red", pt, r>>8, g>>8, bl>>8)
	}
	return img
}

// A screenshot of an element far down the page scrolls it into view and
// captures exactly its box.
func TestScreenshotOfAnElementFarDownARealPage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>Far</title><style>body{margin:0;background:#fff}</style>
<div style="height:3000px"></div>
<div role="img" aria-label="Red box" style="margin-left:37px;width:120px;height:40px;background:#f00"></div>
<div style="height:600px"></div>`})
	s := h.open("tab-real-element-shot", srv.URL+"/")
	waitState(t, s, "the page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Far"
	})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	found, _, err := s.Find(ctx, "", &leapmuxv1.BrowserFindQuery{Text: "Red box"})
	require.NoError(t, err)
	require.Len(t, found.GetElements(), 1)

	shot, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{Ref: found.GetElements()[0].GetRef()}, browser.Actor{User: true})
	require.NoError(t, err)
	assert.Equal(t, "image/png", shot.GetMimeType())
	assert.Equal(t, int32(120), shot.GetWidth())
	assert.Equal(t, int32(40), shot.GetHeight())
	img := requireRedPNG(t, shot.GetImage())
	assert.Equal(t, image.Rect(0, 0, 120, 40), img.Bounds())
}
