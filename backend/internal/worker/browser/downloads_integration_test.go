package browser

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// A download that a real Chromium still writes: Chromium names the file by
// the download's GUID and writes <GUID>.crdownload meanwhile, the names that
// downloads.go reads as Chromium's own. The end of the tab's browser context
// ends the download, which leaves the list, and its partial file goes.
func TestDownloadInProgressOnARealPageEndsWithItsContext(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	const size = 1 << 20
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, `<title>slow download</title><a id="dl" href="/big.bin">Get the file</a>`)
		case "/big.bin":
			// The first part of the body, and then nothing until the test
			// ends or the browser goes away.
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="big.bin"`)
			w.Header().Set("Content-Length", strconv.Itoa(size))
			_, _ = w.Write(make([]byte, 64<<10))
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	// Registered after srv.Close, so it runs first: the server's close waits
	// for the handler that holds the body.
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	s := h.open("tab-slow-download", srv.URL+"/")
	waitState(t, s, "the download link", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "slow download"
	})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	selectorClick(t, ctx, s, "#dl")
	var started *leapmuxv1.BrowserDownload
	integrationEventually(t, "the download's progress", func() bool {
		downloads := s.Downloads().GetDownloads()
		if len(downloads) != 1 || downloads[0].GetBytes() == 0 {
			return false
		}
		started = downloads[0]
		return true
	})
	dir := filepath.Join(h.dataDir, "browser", "downloads", "tab-slow-download")
	assert.False(t, started.GetComplete())
	assert.Equal(t, "big.bin", started.GetFileName(), "the name that it takes when it completes")
	assert.Equal(t, srv.URL+"/big.bin", started.GetUrl())
	assert.Equal(t, dir, filepath.Dir(started.GetPath()))
	assert.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`, filepath.Base(started.GetPath()), "Chromium names the file by the download's GUID")
	partial := started.GetPath() + ".crdownload"
	// Chromium reports downloadProgress before its file thread renames the
	// temporary file to <guid>.crdownload, so wait for the partial file just
	// as we wait for its removal below.
	integrationEventually(t, "Chromium to write the GUID's partial file", func() bool {
		info, err := os.Stat(partial)
		return err == nil && !info.IsDir()
	})
	assert.Less(t, started.GetBytes(), int64(size))

	h.manager.SuspendSession("tab-slow-download")
	assert.Empty(t, s.Downloads().GetDownloads(), "the download ended with the browser context")
	integrationEventually(t, "the partial file to go", func() bool {
		_, err := os.Stat(partial)
		return errors.Is(err, os.ErrNotExist)
	})
	assert.NoFileExists(t, started.GetPath())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "nothing of the download stays")
}
