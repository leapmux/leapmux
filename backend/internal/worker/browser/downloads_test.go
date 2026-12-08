package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestDownloadNamesAreSanitized(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 300) + ".pdf"
	for _, tc := range []struct {
		suggested     string
		unix, windows string
	}{
		{"report.pdf", "report.pdf", "report.pdf"},
		{"../x", "x", "x"},
		{"a/b", "b", "b"},
		{`..\x`, "x", "x"},
		{`C:\Users\ada\report.pdf`, "report.pdf", "report.pdf"},
		{".env", "env", "env"},
		{"...", "", ""},
		{"", "", ""},
		{".", "", ""},
		{"..", "", ""},
		{"/", "", ""},
		{"a/", "a", "a"},
		{"a\x00b\x1fc", "a_b_c", "a_b_c"},
		{"notes 10:30.txt", "notes 10:30.txt", "notes 10_30.txt"},
		{`a<b>c"d|e?f*g`, `a<b>c"d|e?f*g`, "a_b_c_d_e_f_g"},
		{"CON", "CON", "_CON"},
		{"con.txt", "con.txt", "_con.txt"},
		{"COM1", "COM1", "_COM1"},
		{"conin$", "conin$", "_conin$"},
		{"CoNoUt$", "CoNoUt$", "_CoNoUt$"},
		{"COM10", "COM10", "COM10"},
		{"a.", "a.", "a"},
		{"a. ", "a. ", "a"},
		// The name of a download that Chromium still writes: a finished
		// download never takes it, so the start of the next Worker can tell
		// the two apart.
		{"8863382c-074f-4099-9c42-0914356ba8a4.crdownload", "_8863382c-074f-4099-9c42-0914356ba8a4.crdownload", "_8863382c-074f-4099-9c42-0914356ba8a4.crdownload"},
		{"8863382C-074F-4099-9C42-0914356BA8A4.CRDOWNLOAD", "_8863382C-074F-4099-9C42-0914356BA8A4.CRDOWNLOAD", "_8863382C-074F-4099-9C42-0914356BA8A4.CRDOWNLOAD"},
		{"report.crdownload", "report.crdownload", "report.crdownload"},
		{"8863382c-074f-4099-9c42-0914356ba8a4", "8863382c-074f-4099-9c42-0914356ba8a4", "8863382c-074f-4099-9c42-0914356ba8a4"},
	} {
		assert.Equal(t, tc.unix, sanitizeDownloadName(tc.suggested, false), "%q on Unix", tc.suggested)
		assert.Equal(t, tc.windows, sanitizeDownloadName(tc.suggested, true), "%q on Windows", tc.suggested)
	}
	cut := sanitizeDownloadName(long, false)
	assert.Len(t, cut, maxFileNameBytes)
	assert.True(t, strings.HasSuffix(cut, ".pdf"), "a cut name keeps its extension")
	cut = sanitizeDownloadName(strings.Repeat("한", 100), false)
	assert.LessOrEqual(t, len(cut), maxFileNameBytes)
	assert.True(t, strings.HasPrefix(strings.Repeat("한", 100), cut), "a cut never splits a character")
	// An extension of up to 16 bytes survives a cut; a longer one is cut
	// with the rest of the name.
	shortExt := strings.Repeat("x", 300) + "." + strings.Repeat("y", 15)
	cut = sanitizeDownloadName(shortExt, false)
	assert.Len(t, cut, maxFileNameBytes)
	assert.True(t, strings.HasSuffix(cut, "."+strings.Repeat("y", 15)), "a 16-byte extension is kept")
	longExt := strings.Repeat("x", 300) + "." + strings.Repeat("y", 16)
	assert.Equal(t, longExt[:maxFileNameBytes], sanitizeDownloadName(longExt, false), "a 17-byte extension is not kept")
	exact := strings.Repeat("x", maxFileNameBytes)
	assert.Equal(t, exact, sanitizeDownloadName(exact, false), "a name of the longest length is not cut")
}

func TestFileChooserNamesThatAreRefused(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"../x", "a/b", `a\b`, ".env", "", "a\x00b", strings.Repeat("x", maxFileNameBytes+1)} {
		for _, windows := range []bool{false, true} {
			var argErr *ArgumentError
			require.ErrorAs(t, checkProvidedFileName(name, windows), &argErr, "%q (Windows: %t)", name, windows)
		}
	}
	for _, name := range []string{"notes 10:30.txt", "CON", "con.txt", "COM1", "lpt9.log", "conin$", "CoNoUt$", "a.", "a ", "x<y", "a\x01b", `"quoted"`} {
		var argErr *ArgumentError
		require.ErrorAs(t, checkProvidedFileName(name, true), &argErr, "%q on Windows", name)
		assert.NoError(t, checkProvidedFileName(name, false), "%q on Unix", name)
	}
	for _, name := range []string{"report.pdf", "COM10", "console.txt", "a b.png", "한글.txt"} {
		assert.NoError(t, checkProvidedFileName(name, true), name)
		assert.NoError(t, checkProvidedFileName(name, false), name)
	}
}

func TestFileChooserLimits(t *testing.T) {
	t.Parallel()
	files := func(n, size int) []*leapmuxv1.BrowserProvidedFile {
		out := make([]*leapmuxv1.BrowserProvidedFile, n)
		for i := range out {
			out[i] = &leapmuxv1.BrowserProvidedFile{FileName: "f" + string(rune('a'+i)) + ".bin", Data: make([]byte, size)}
		}
		return out
	}
	require.NoError(t, checkProvidedFiles(nil, false), "no file cancels the chooser")
	require.NoError(t, checkProvidedFiles(files(contracts.BrowserProvidedFilesMax, 1), false))
	var argErr *ArgumentError
	require.ErrorAs(t, checkProvidedFiles(files(contracts.BrowserProvidedFilesMax+1, 1), false), &argErr)
	require.NoError(t, checkProvidedFiles(files(1, contracts.BrowserProvidedBytesMax), false), "15 MiB is accepted")
	require.ErrorAs(t, checkProvidedFiles(files(1, contracts.BrowserProvidedBytesMax+1), false), &argErr, "one byte more is refused")
	split := files(3, contracts.BrowserProvidedBytesMax/3)
	split[2].Data = append(split[2].Data, 0, 0, 0)
	require.ErrorAs(t, checkProvidedFiles(split, false), &argErr, "the limit holds for the files together")
	same := []*leapmuxv1.BrowserProvidedFile{{FileName: "A.txt"}, {FileName: "a.txt"}}
	require.ErrorAs(t, checkProvidedFiles(same, false), &argErr, "two names that differ only in case")
}

// downloadFixture records the download behavior that a session sets.
type downloadFixture struct {
	*sessionFixture
	mu       sync.Mutex
	behavior map[string]any
}

func newDownloadFixture(t *testing.T) *downloadFixture {
	t.Helper()
	return recordDownloadBehavior(newSessionFixture(t, nil))
}

func recordDownloadBehavior(f *sessionFixture) *downloadFixture {
	d := &downloadFixture{sessionFixture: f}
	d.server.hook("Browser.setDownloadBehavior", func(params json.RawMessage) (any, error) {
		var p map[string]any
		_ = json.Unmarshal(params, &p)
		d.mu.Lock()
		d.behavior = p
		d.mu.Unlock()
		return nil, nil
	})
	return d
}

func downloadsOf(s *Session) []*leapmuxv1.BrowserDownload { return s.Downloads().GetDownloads() }

// openWithFrames opens s and waits until its page lists the main frame of the
// fake's frame tree, frame-1. The page reads the tree after the open, and a
// download of a frame that no page lists yet finds no session: Chromium's own
// main frame shares its target's id, which the fake's does not.
func (d *downloadFixture) openWithFrames(s *Session) {
	d.t.Helper()
	d.open(s)
	eventually(d.t, "the page's frame tree", func() bool { return s.ownsFrame("frame-1") })
}

// begin starts a download of the session's page, as Chromium reports one.
func (d *downloadFixture) begin(frameID, guid, url, name string) {
	d.server.emit("", "Browser.downloadWillBegin", map[string]any{"frameId": frameID, "guid": guid, "url": url, "suggestedFilename": name})
}

func (d *downloadFixture) progress(guid, state string, received int) {
	d.server.emit("", "Browser.downloadProgress", map[string]any{"guid": guid, "totalBytes": received, "receivedBytes": received, "state": state})
}

func TestDownloadsFollowTheBrowsersEvents(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	s := f.session("tab-dl", "")
	f.openWithFrames(s)
	dir := filepath.Join(f.dataDir(), "browser", "downloads", "tab-dl")
	f.mu.Lock()
	assert.Equal(t, map[string]any{"behavior": "allowAndName", "browserContextId": contextOf(s), "downloadPath": dir, "eventsEnabled": true}, f.behavior)
	f.mu.Unlock()
	require.DirExists(t, dir)

	assert.Zero(t, s.State().GetDownloadsSeq(), "a tab with no download")
	f.begin("frame-1", "guid-1", "http://localhost:5173/r.pdf", "../report.pdf")
	eventually(t, "the first download", func() bool { return len(downloadsOf(s)) == 1 })
	assert.Equal(t, uint64(1), s.State().GetDownloadsSeq(), "a download's start changes the downloads")
	first := downloadsOf(s)[0]
	assert.Equal(t, "report.pdf", first.GetFileName())
	assert.False(t, first.GetComplete())
	assert.Equal(t, filepath.Join(dir, "guid-1"), first.GetPath(), "it downloads under its GUID")
	assert.Len(t, first.GetDownloadId(), 16)
	_, err := s.ReadDownload(&leapmuxv1.ReadBrowserDownloadRequest{DownloadId: first.GetDownloadId()})
	requireActionRefused(t, err, "still in progress")

	// A second report.pdf takes a numbered name, also while the first runs.
	f.begin("frame-1", "guid-2", "http://localhost:5173/r.pdf", "report.pdf")
	eventually(t, "the second download", func() bool { return len(downloadsOf(s)) == 2 })
	assert.Equal(t, "report (1).pdf", downloadsOf(s)[1].GetFileName())
	assert.Equal(t, uint64(2), s.State().GetDownloadsSeq(), "each start")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "guid-1"), []byte("0123456789"), 0o600))
	f.progress("guid-1", "inProgress", 4)
	f.progress("guid-1", "completed", 10)
	eventually(t, "the completion", func() bool { return downloadsOf(s)[0].GetComplete() })
	assert.Equal(t, uint64(3), s.State().GetDownloadsSeq(), "the progress of a download changes nothing; its completion does")
	first = downloadsOf(s)[0]
	assert.Equal(t, filepath.Join(dir, "report.pdf"), first.GetPath())
	assert.Equal(t, int64(10), first.GetBytes())
	assert.NoFileExists(t, filepath.Join(dir, "guid-1"))

	read := func(offset int64, limit int32) *leapmuxv1.ReadBrowserDownloadResponse {
		t.Helper()
		resp, err := s.ReadDownload(&leapmuxv1.ReadBrowserDownloadRequest{DownloadId: first.GetDownloadId(), Offset: offset, Limit: limit})
		require.NoError(t, err)
		return resp
	}
	chunk := read(0, 4)
	assert.Equal(t, "0123", string(chunk.GetData()))
	assert.False(t, chunk.GetEnd())
	chunk = read(4, 0)
	assert.Equal(t, "456789", string(chunk.GetData()))
	assert.True(t, chunk.GetEnd())
	chunk = read(40, 0)
	assert.Empty(t, chunk.GetData())
	assert.True(t, chunk.GetEnd())

	for _, id := range []string{"../x", "", "guid-1", "report.pdf"} {
		_, err := s.ReadDownload(&leapmuxv1.ReadBrowserDownloadRequest{DownloadId: id})
		var notFound *NotFoundError
		require.ErrorAs(t, err, &notFound, "the id %q is no download of the list", id)
	}
	var argErr *ArgumentError
	_, err = s.ReadDownload(&leapmuxv1.ReadBrowserDownloadRequest{DownloadId: first.GetDownloadId(), Offset: -1})
	require.ErrorAs(t, err, &argErr)
	_, err = s.ReadDownload(&leapmuxv1.ReadBrowserDownloadRequest{DownloadId: first.GetDownloadId(), Limit: maxDownloadReadLimit + 1})
	require.ErrorAs(t, err, &argErr)

	// A canceled download leaves the list, and its partial file goes, under
	// either name that Chromium gives it.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "guid-2"), []byte("part"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "guid-2"+partialDownloadSuffix), []byte("part"), 0o600))
	f.progress("guid-2", "canceled", 4)
	eventually(t, "the cancel", func() bool { return len(downloadsOf(s)) == 1 })
	assert.NoFileExists(t, filepath.Join(dir, "guid-2"))
	assert.NoFileExists(t, filepath.Join(dir, "guid-2"+partialDownloadSuffix))
	assert.Equal(t, uint64(4), s.State().GetDownloadsSeq(), "a cancel")

	// A download that the browser context's end interrupts goes too; a
	// completed one stays.
	f.begin("frame-1", "guid-3", "http://localhost:5173/big.zip", "big.zip")
	eventually(t, "the third download", func() bool { return len(downloadsOf(s)) == 2 })
	require.NoError(t, os.WriteFile(filepath.Join(dir, "guid-3"+partialDownloadSuffix), []byte("part"), 0o600))
	s.suspend("")
	require.Len(t, downloadsOf(s), 1)
	assert.Equal(t, "report.pdf", downloadsOf(s)[0].GetFileName())
	assert.Equal(t, uint64(6), s.State().GetDownloadsSeq(), "a start, then the end of the context, which drops it")
	assert.NoFileExists(t, filepath.Join(dir, "guid-3"+partialDownloadSuffix))
	assert.FileExists(t, filepath.Join(dir, "report.pdf"))
}

// writeDownloadedFile writes a file into a tab's download directory, as an
// earlier Worker left it, with its modification time.
func writeDownloadedFile(t *testing.T, dir, name, content string, modified time.Time) {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	require.NoError(t, os.Chtimes(path, modified, modified))
}

// A Worker that restarts lists the files that the tab's download directory
// kept, and removes what Chromium was still writing when the earlier Worker
// stopped.
func TestDownloadsOfAnEarlierWorkerAreListedAgain(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	dir := filepath.Join(f.dataDir(), "browser", "downloads", "tab-restart")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o700))
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	writeDownloadedFile(t, dir, "report.pdf", "0123456789", at.Add(time.Minute))
	writeDownloadedFile(t, dir, "notes.txt", "abc", at)
	// Chromium finished this one, and the Worker stopped before it named it.
	const finished = "4f6b8f0e-1c2d-4e3f-8a9b-0c1d2e3f4a5b"
	writeDownloadedFile(t, dir, finished, "done", at.Add(2*time.Minute))
	// Chromium still wrote this one.
	const partial = "8863382c-074f-4099-9c42-0914356ba8a4.crdownload"
	writeDownloadedFile(t, dir, partial, "part", at.Add(3*time.Minute))

	s, err := f.m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-restart", URL: AboutBlank, Restored: true})
	require.NoError(t, err)
	downloads := downloadsOf(s)
	var names []string
	for _, d := range downloads {
		names = append(names, d.GetFileName())
		assert.True(t, d.GetComplete(), d.GetFileName())
		assert.Empty(t, d.GetUrl(), "the Worker does not know where %s came from", d.GetFileName())
		assert.Equal(t, filepath.Join(dir, d.GetFileName()), d.GetPath())
		assert.Len(t, d.GetDownloadId(), 16)
	}
	assert.Equal(t, []string{"notes.txt", "report.pdf", finished}, names, "oldest first; the partial file and the directory are no downloads")
	assert.Equal(t, int64(10), downloads[1].GetBytes())
	assert.NoFileExists(t, filepath.Join(dir, partial), "the partial file goes")
	assert.DirExists(t, filepath.Join(dir, "sub"), "a directory is not the session's to remove")
	assert.Equal(t, uint64(1), s.State().GetDownloadsSeq(), "the listed downloads changed the downloads")

	chunk, err := s.ReadDownload(&leapmuxv1.ReadBrowserDownloadRequest{DownloadId: downloads[1].GetDownloadId()})
	require.NoError(t, err)
	assert.Equal(t, "0123456789", string(chunk.GetData()))

	// A new download of the same name takes a numbered one.
	f.openWithFrames(s)
	f.begin("frame-1", "guid-new", "http://localhost:5173/r.pdf", "report.pdf")
	eventually(t, "the new download", func() bool { return len(downloadsOf(s)) == 4 })
	assert.Equal(t, "report (1).pdf", downloadsOf(s)[3].GetFileName())

	// The session lists the directory once: a suspension and an open keep the
	// list that the events built.
	s.suspend("")
	f.openWithFrames(s)
	assert.Len(t, downloadsOf(s), 3, "the unfinished download ended with its browser context")
}

func TestDownloadsOfATabWithNoFilesAreNone(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	require.NoError(t, os.MkdirAll(filepath.Join(f.dataDir(), "browser", "downloads", "tab-empty"), 0o700))
	for _, tabID := range []string{"tab-empty", "tab-no-dir"} {
		s := f.session(tabID, "")
		assert.Empty(t, downloadsOf(s), tabID)
		assert.Zero(t, s.State().GetDownloadsSeq(), "%s: an empty list is no change", tabID)
	}
}

func TestDownloadsOfAnUnknownFrameOrAnUnsafeGUID(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	s := f.session("tab-route", "")
	f.openWithFrames(s)
	// A page that the session did not adopt yet: its target identifies the
	// session's browser context.
	f.server.hook("Target.getTargetInfo", func(params json.RawMessage) (any, error) {
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		if p.TargetID != "popup-frame" {
			return nil, &fakeCDPError{"No target with given id found"}
		}
		return map[string]any{"targetInfo": map[string]any{"targetId": "popup-frame", "type": "page", "title": "", "url": "about:blank", "attached": false, "canAccessOpener": false, "browserContextId": contextOf(s)}}, nil
	})
	f.begin("popup-frame", "guid-popup", "http://localhost:5173/a.txt", "")
	eventually(t, "the popup's download", func() bool { return len(downloadsOf(s)) == 1 })
	assert.Equal(t, "download-1", downloadsOf(s)[0].GetFileName(), "a download with no file name")

	// Neither a frame of no session nor a GUID that is no file name joins a
	// list.
	f.begin("frame-of-nobody", "guid-lost", "http://localhost:5173/b.txt", "b.txt")
	f.begin("frame-1", "../../escape", "http://localhost:5173/c.txt", "c.txt")
	f.begin("frame-1", "guid-last", "http://localhost:5173/d.txt", "d.txt")
	eventually(t, "the last download", func() bool { return len(downloadsOf(s)) == 2 })
	assert.Equal(t, "d.txt", downloadsOf(s)[1].GetFileName(), "the events between joined no list")
}

func TestDownloadsDenyWithNoDataDirectory(t *testing.T) {
	t.Parallel()
	f := recordDownloadBehavior(newManagerAt(t, "", nil, nil))
	s := f.session("tab-nodir", "")
	f.open(s)
	f.mu.Lock()
	assert.Equal(t, "deny", f.behavior["behavior"], "a context never keeps Chromium's default download folder")
	f.mu.Unlock()
}

// fakeCDPError is an error that the fake browser answers.
type fakeCDPError struct{ message string }

func (e *fakeCDPError) Error() string { return e.message }

// chooserFixture is a session whose page opened a file chooser.
type chooserFixture struct {
	*sessionFixture
	s *Session

	mu  sync.Mutex
	set []map[string]any
}

func newChooserFixture(t *testing.T, mode string) *chooserFixture {
	t.Helper()
	c := &chooserFixture{sessionFixture: newSessionFixture(t, nil)}
	c.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) {
		return map[string]any{"node": map[string]any{"nodeId": 0, "backendNodeId": 42, "nodeType": 1, "nodeName": "INPUT", "localName": "input", "nodeValue": "",
			"attributes": []string{"type", "file", "accept", "image/*,.pdf"}}}, nil
	})
	c.server.hook("DOM.setFileInputFiles", func(params json.RawMessage) (any, error) {
		var p map[string]any
		_ = json.Unmarshal(params, &p)
		c.mu.Lock()
		c.set = append(c.set, p)
		c.mu.Unlock()
		return nil, nil
	})
	c.s = c.session("tab-chooser", "")
	c.open(c.s)
	c.openChooser(mode)
	return c
}

// openChooser reports a file chooser of the page, as Chromium does when an
// <input type=file> opens one under interception.
func (c *chooserFixture) openChooser(mode string) *leapmuxv1.BrowserFileChooser {
	c.t.Helper()
	before := c.s.State().GetFileChooser().GetChooserId()
	p := pageOf(c.t, c.s, "")
	c.server.emit(p.sessionID, "Page.fileChooserOpened", map[string]any{"frameId": "frame-1", "mode": mode, "backendNodeId": 42})
	eventually(c.t, "the file chooser", func() bool {
		id := c.s.State().GetFileChooser().GetChooserId()
		return id != "" && id != before
	})
	return c.s.State().GetFileChooser()
}

func (c *chooserFixture) provide(id string, files ...*leapmuxv1.BrowserProvidedFile) error {
	return c.s.ProvideFiles(c.t.Context(), &leapmuxv1.ProvideBrowserFilesRequest{TabId: "tab-chooser", ChooserId: id, Files: files}, nil)
}

func TestFileChooserTakesTheUsersFiles(t *testing.T) {
	t.Parallel()
	c := newChooserFixture(t, "selectMultiple")
	assert.Positive(t, c.server.called("Page.setInterceptFileChooserDialog"), "every page intercepts its file chooser")
	chooser := c.s.State().GetFileChooser()
	assert.True(t, chooser.GetMultiple())
	assert.Equal(t, "image/*,.pdf", chooser.GetAccept())
	assert.Len(t, chooser.GetChooserId(), 16)

	var argErr *ArgumentError
	require.ErrorAs(t, c.provide("not-the-open-one", &leapmuxv1.BrowserProvidedFile{FileName: "a.png"}), &argErr)
	require.ErrorAs(t, c.provide(chooser.GetChooserId(), &leapmuxv1.BrowserProvidedFile{FileName: "../x"}), &argErr)
	c.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	requireActionRefused(t, c.provide(chooser.GetChooserId(), &leapmuxv1.BrowserProvidedFile{FileName: "a.png"}), msgTakeControl)
	c.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	c.mu.Lock()
	require.Empty(t, c.set, "a refused call gives the page nothing")
	c.mu.Unlock()

	require.NoError(t, c.provide(chooser.GetChooserId(),
		&leapmuxv1.BrowserProvidedFile{FileName: "a.png", Data: []byte("png")},
		&leapmuxv1.BrowserProvidedFile{FileName: "notes at 10.30.txt", Data: []byte("notes")},
	))
	dir := filepath.Join(c.dataDir(), "browser", "uploads", "tab-chooser", chooser.GetChooserId())
	for name, content := range map[string]string{"a.png": "png", "notes at 10.30.txt": "notes"} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		assert.Equal(t, content, string(got))
	}
	c.mu.Lock()
	require.Len(t, c.set, 1)
	assert.Equal(t, []any{filepath.Join(dir, "a.png"), filepath.Join(dir, "notes at 10.30.txt")}, c.set[0]["files"])
	assert.EqualValues(t, 42, c.set[0]["backendNodeId"])
	c.mu.Unlock()
	assert.Nil(t, c.s.State().GetFileChooser(), "the answer clears the chooser")
	require.ErrorAs(t, c.provide(chooser.GetChooserId(), &leapmuxv1.BrowserProvidedFile{FileName: "b.png"}), &argErr, "an answered chooser takes no more files")
}

func TestFileChooserOfOneFileAndACancel(t *testing.T) {
	t.Parallel()
	c := newChooserFixture(t, "selectSingle")
	chooser := c.s.State().GetFileChooser()
	assert.False(t, chooser.GetMultiple())
	var argErr *ArgumentError
	require.ErrorAs(t, c.provide(chooser.GetChooserId(), &leapmuxv1.BrowserProvidedFile{FileName: "a.png"}, &leapmuxv1.BrowserProvidedFile{FileName: "b.png"}), &argErr)

	require.NoError(t, c.provide(chooser.GetChooserId()), "no file cancels the chooser")
	assert.Nil(t, c.s.State().GetFileChooser())
	assert.NoDirExists(t, filepath.Join(c.dataDir(), "browser", "uploads", "tab-chooser", chooser.GetChooserId()))
	c.mu.Lock()
	assert.Empty(t, c.set)
	c.mu.Unlock()
}

func TestFileChooserANavigationClosesIt(t *testing.T) {
	t.Parallel()
	c := newChooserFixture(t, "selectSingle")
	p := pageOf(t, c.s, "")
	c.server.emit(p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "frame-1", "loaderId": "loader-next", "url": "http://localhost:5173/next", "securityOrigin": "", "mimeType": "text/html",
	}})
	eventually(t, "the navigation to close the chooser", func() bool { return c.s.State().GetFileChooser() == nil })
}

// A browser context whose downloads cannot go to the tab's directory never
// opens: it would run with Chromium's default, which writes to the user's own
// download folder.
func TestDownloadsAContextWhoseDirectoryCannotBeSetDoesNotOpen(t *testing.T) {
	t.Parallel()
	t.Run("the browser refuses the directory", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		f.server.hook("Browser.setDownloadBehavior", func(json.RawMessage) (any, error) {
			return nil, errors.New("Browser context management is not supported")
		})
		s := f.session("tab-dl-refused", "")
		require.ErrorContains(t, s.EnsureOpen(t.Context()), "set the tab's download directory")
		assert.Zero(t, f.server.called("Target.createTarget"), "no page opened")
		assert.Zero(t, f.server.liveContexts(), "the context was disposed")
		requirePortRefuses(t, f.lastProxy())
	})
	t.Run("the directory cannot be created", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		// A file where the downloads directory belongs.
		require.NoError(t, os.MkdirAll(filepath.Join(f.dataDir(), "browser"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(f.dataDir(), "browser", "downloads"), nil, 0o600))
		s := f.session("tab-dl-blocked", "")
		assert.Empty(t, downloadsOf(s), "a directory that cannot be listed holds no download")
		require.ErrorContains(t, s.EnsureOpen(t.Context()), "create the tab's download directory")
		assert.Zero(t, f.server.called("Browser.setDownloadBehavior"))
		assert.Zero(t, f.server.called("Target.createTarget"), "no page opened")
		assert.Zero(t, f.server.liveContexts(), "the context was disposed")
	})
}

// The progress of a download that the session does not list, and a state
// that the session does not know, change nothing. A download that the
// session found after a restart has no GUID, so an event with an empty GUID
// never takes it.
func TestDownloadsProgressThatNoListedDownloadTakesChangesNothing(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	dir := filepath.Join(f.dataDir(), "browser", "downloads", "tab-progress")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	writeDownloadedFile(t, dir, "kept.txt", "kept", time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	s, err := f.m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-progress", URL: AboutBlank, Restored: true})
	require.NoError(t, err)
	f.openWithFrames(s)
	f.begin("frame-1", "guid-1", "http://localhost:5173/a.txt", "a.txt")
	eventually(t, "the download", func() bool { return len(downloadsOf(s)) == 2 })
	before := downloadsOf(s)
	seq := s.State().GetDownloadsSeq()

	assert.False(t, s.downloadProgress(cdpbrowser.EventDownloadProgress{GUID: "guid-unknown", State: cdpbrowser.DownloadProgressStateCompleted}))
	assert.False(t, s.downloadProgress(cdpbrowser.EventDownloadProgress{GUID: "", State: cdpbrowser.DownloadProgressStateCanceled}), "an empty GUID takes no restored download")
	assert.True(t, s.downloadProgress(cdpbrowser.EventDownloadProgress{GUID: "guid-1", State: cdpbrowser.DownloadProgressState("interrupted"), ReceivedBytes: 99}), "the session lists the download")
	assert.Equal(t, before, downloadsOf(s))
	assert.Equal(t, seq, s.State().GetDownloadsSeq())
	assert.FileExists(t, filepath.Join(dir, "kept.txt"))
}

// A download that Chromium reports complete but whose file the session cannot
// move keeps the GUID's name, under which it stays on disk.
func TestDownloadsACompletionWithNoFileKeepsItsGUID(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	s := f.session("tab-no-file", "")
	f.openWithFrames(s)
	dir := filepath.Join(f.dataDir(), "browser", "downloads", "tab-no-file")
	f.begin("frame-1", "guid-1", "http://localhost:5173/r.pdf", "report.pdf")
	eventually(t, "the download", func() bool { return len(downloadsOf(s)) == 1 })
	f.progress("guid-1", "completed", 10)
	eventually(t, "the completion", func() bool { return downloadsOf(s)[0].GetComplete() })
	d := downloadsOf(s)[0]
	assert.Equal(t, "guid-1", d.GetFileName())
	assert.Equal(t, filepath.Join(dir, "guid-1"), d.GetPath())
	assert.Equal(t, int64(10), d.GetBytes(), "the size that Chromium reported")
	_, err := s.ReadDownload(&leapmuxv1.ReadBrowserDownloadRequest{DownloadId: d.GetDownloadId()})
	require.ErrorContains(t, err, "open the download")
}

func TestDownloadsReadAtTheEdges(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	s := f.session("tab-read-edges", "")
	f.openWithFrames(s)
	dir := filepath.Join(f.dataDir(), "browser", "downloads", "tab-read-edges")
	complete := func(guid, name, content string) *leapmuxv1.BrowserDownload {
		t.Helper()
		f.begin("frame-1", guid, "http://localhost:5173/"+name, name)
		eventually(t, "the start of "+name, func() bool {
			for _, d := range downloadsOf(s) {
				if d.GetFileName() == name {
					return true
				}
			}
			return false
		})
		require.NoError(t, os.WriteFile(filepath.Join(dir, guid), []byte(content), 0o600))
		f.progress(guid, "completed", len(content))
		var done *leapmuxv1.BrowserDownload
		eventually(t, "the completion of "+name, func() bool {
			for _, d := range downloadsOf(s) {
				if d.GetFileName() == name && d.GetComplete() {
					done = d
					return true
				}
			}
			return false
		})
		return done
	}
	read := func(d *leapmuxv1.BrowserDownload, offset int64, limit int32) (*leapmuxv1.ReadBrowserDownloadResponse, error) {
		return s.ReadDownload(&leapmuxv1.ReadBrowserDownloadRequest{DownloadId: d.GetDownloadId(), Offset: offset, Limit: limit})
	}

	ten := complete("guid-ten", "ten.txt", "0123456789")
	for _, tc := range []struct {
		offset int64
		limit  int32
		data   string
		end    bool
	}{
		{offset: 10, data: "", end: true},
		{offset: 9, data: "9", end: true},
		{offset: 0, limit: 1, data: "0", end: false},
		{offset: 0, limit: 10, data: "0123456789", end: true},
		{offset: 0, limit: maxDownloadReadLimit, data: "0123456789", end: true},
	} {
		resp, err := read(ten, tc.offset, tc.limit)
		require.NoError(t, err, "offset %d, limit %d", tc.offset, tc.limit)
		assert.Equal(t, tc.data, string(resp.GetData()), "offset %d, limit %d", tc.offset, tc.limit)
		assert.Equal(t, tc.end, resp.GetEnd(), "offset %d, limit %d", tc.offset, tc.limit)
	}
	var argErr *ArgumentError
	_, err := read(ten, 0, -1)
	require.ErrorAs(t, err, &argErr, "a negative limit")

	empty := complete("guid-empty", "empty.txt", "")
	resp, err := read(empty, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, resp.GetData())
	assert.True(t, resp.GetEnd(), "an empty download ends at once")

	require.NoError(t, os.Remove(ten.GetPath()))
	_, err = read(ten, 0, 0)
	require.ErrorContains(t, err, "open the download", "a file that went away")
}

// A download that begins after its session closed, or in a session with no
// data directory, joins no list.
func TestDownloadsOfAClosedSessionOrNoDataDirectoryAreNotListed(t *testing.T) {
	t.Parallel()
	begin := cdpbrowser.EventDownloadWillBegin{FrameID: "frame-1", GUID: "guid-late", URL: "http://localhost:5173/a.txt", SuggestedFilename: "a.txt"}

	f := newDownloadFixture(t)
	s := f.session("tab-closed", "")
	f.openWithFrames(s)
	f.m.CloseSession(userid.MustNew("user-1"), "tab-closed")
	s.downloadWillBegin(begin)
	assert.Empty(t, downloadsOf(s))
	assert.Zero(t, s.State().GetDownloadsSeq())

	none := newManagerAt(t, "", nil, nil)
	noDir := none.session("tab-no-data-dir", "")
	noDir.downloadWillBegin(begin)
	assert.Empty(t, downloadsOf(noDir))
	assert.Zero(t, noDir.State().GetDownloadsSeq())
}

// The listing of an earlier Worker's downloads skips links, which the session
// never writes and which could point anywhere, sorts files of one time by
// name, and removes a partial file whose name has upper case too.
func TestDownloadsOfAnEarlierWorkerSkipLinksAndSortByName(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	dir := filepath.Join(f.dataDir(), "browser", "downloads", "tab-links")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	writeDownloadedFile(t, dir, "b.txt", "b", at)
	writeDownloadedFile(t, dir, "a.txt", "a", at)
	const partial = "8863382C-074F-4099-9C42-0914356BA8A4.CRDOWNLOAD"
	writeDownloadedFile(t, dir, partial, "part", at)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o600))
	linked := os.Symlink(outside, filepath.Join(dir, "link.txt")) == nil

	s, err := f.m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-links", URL: AboutBlank, Restored: true})
	require.NoError(t, err)
	var names []string
	for _, d := range downloadsOf(s) {
		names = append(names, d.GetFileName())
	}
	assert.Equal(t, []string{"a.txt", "b.txt"}, names)
	assert.NoFileExists(t, filepath.Join(dir, partial))
	if linked {
		assert.FileExists(t, outside, "the link's target stays")
	}

	// A file where the tab's directory belongs lists nothing.
	require.NoError(t, os.WriteFile(filepath.Join(f.dataDir(), "browser", "downloads", "tab-file"), nil, 0o600))
	blocked := f.session("tab-file", "")
	assert.Empty(t, downloadsOf(blocked))
	assert.Zero(t, blocked.State().GetDownloadsSeq())
}

// A download that an iframe starts belongs to the session whose page holds
// the frame, and to none once the frame left the page.
func TestDownloadsOfAChildFrame(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	s := f.session("tab-child-frame", "")
	f.openWithFrames(s)
	p := pageOf(t, s, "")
	f.server.emit(p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "frame-child", "parentId": "frame-1", "loaderId": "loader-child", "url": "http://localhost:5173/embed", "securityOrigin": "http://localhost:5173", "mimeType": "text/html",
	}})
	eventually(t, "the child frame", func() bool { return s.ownsFrame("frame-child") })
	f.begin("frame-child", "guid-child", "http://localhost:5173/x.csv", "x.csv")
	eventually(t, "the child frame's download", func() bool { return len(downloadsOf(s)) == 1 })
	assert.Equal(t, "x.csv", downloadsOf(s)[0].GetFileName())

	f.server.emit(p.sessionID, "Page.frameDetached", map[string]any{"frameId": "frame-child", "reason": "remove"})
	eventually(t, "the frame to leave", func() bool { return !s.ownsFrame("frame-child") })
	f.begin("frame-child", "guid-gone", "http://localhost:5173/y.csv", "y.csv")
	f.begin("frame-1", "guid-last", "http://localhost:5173/z.csv", "z.csv")
	eventually(t, "the main frame's download", func() bool { return len(downloadsOf(s)) == 2 })
	assert.Equal(t, "z.csv", downloadsOf(s)[1].GetFileName(), "the detached frame's download joined no list")
}

func TestFileChooserNodeAttribute(t *testing.T) {
	t.Parallel()
	node := &cdp.Node{Attributes: []string{"type", "file", "ACCEPT", ".pdf", "dangling"}}
	assert.Equal(t, ".pdf", nodeAttribute(node, "accept"), "names compare without case")
	assert.Equal(t, "file", nodeAttribute(node, "TYPE"))
	assert.Empty(t, nodeAttribute(node, "multiple"), "an absent attribute")
	assert.Empty(t, nodeAttribute(node, "dangling"), "a name with no value")
	assert.Empty(t, nodeAttribute(&cdp.Node{}, "accept"))
}

// A file chooser with no input element, which only a file system API opens,
// is not shown, and neither is a chooser of a document that the page left
// while the session read the chooser's input.
func TestFileChooserThatHasNoInputOrWhosePageMovedIsNotShown(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	var described atomic.Int32
	inputNode := map[string]any{"node": map[string]any{"nodeId": 0, "backendNodeId": 42, "nodeType": 1, "nodeName": "INPUT", "localName": "input", "nodeValue": "", "attributes": []string{"type", "file", "accept", ".csv"}}}
	f.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) {
		described.Add(1)
		return inputNode, nil
	})
	s := f.session("tab-chooser-edges", "")
	f.open(s)
	p := pageOf(t, s, "")
	navigations := func() uint64 {
		s.mu.Lock()
		defer s.mu.Unlock()
		return p.navigations
	}

	p.onFileChooserOpened(p.sessionID, cdppage.EventFileChooserOpened{FrameID: "frame-1", Mode: cdppage.FileChooserOpenedModeSelectSingle})
	assert.Nil(t, s.State().GetFileChooser(), "a chooser with no input element")
	assert.Zero(t, described.Load(), "nothing was read for it")

	// The main frame commits another document while the session reads the
	// chooser's input.
	f.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) {
		described.Add(1)
		before := navigations()
		f.server.emit(p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
			"id": "frame-1", "loaderId": "loader-next", "url": "http://localhost:5173/next", "securityOrigin": "", "mimeType": "text/html",
		}})
		deadline := time.Now().Add(30 * time.Second)
		for navigations() == before {
			if time.Now().After(deadline) {
				return nil, errors.New("the page never committed the navigation")
			}
			time.Sleep(5 * time.Millisecond) //nolint:forbidigo // polls the page's own event loop
		}
		return inputNode, nil
	})
	p.onFileChooserOpened(p.sessionID, cdppage.EventFileChooserOpened{FrameID: "frame-1", Mode: cdppage.FileChooserOpenedModeSelectSingle, BackendNodeID: 42})
	assert.Equal(t, int32(1), described.Load())
	assert.Nil(t, s.State().GetFileChooser(), "the chooser of a document that the page left")

	// A chooser of the document that the page shows now is shown.
	f.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) { return inputNode, nil })
	p.onFileChooserOpened(p.sessionID, cdppage.EventFileChooserOpened{FrameID: "frame-1", Mode: cdppage.FileChooserOpenedModeSelectMultiple, BackendNodeID: 42})
	chooser := s.State().GetFileChooser()
	require.NotNil(t, chooser)
	assert.True(t, chooser.GetMultiple())
	assert.Equal(t, ".csv", chooser.GetAccept())
}

// A chooser whose input the page does not take stays open, so the user can
// try again; the next try's directory holds only that try's files.
func TestFileChooserThatThePageRefusesStaysOpen(t *testing.T) {
	t.Parallel()
	c := newChooserFixture(t, "selectMultiple")
	chooser := c.s.State().GetFileChooser()
	var refuse atomic.Bool
	refuse.Store(true)
	c.server.hook("DOM.setFileInputFiles", func(params json.RawMessage) (any, error) {
		if refuse.Load() {
			return nil, errors.New("Node is not a file input element")
		}
		var p map[string]any
		_ = json.Unmarshal(params, &p)
		c.mu.Lock()
		c.set = append(c.set, p)
		c.mu.Unlock()
		return nil, nil
	})
	require.ErrorContains(t, c.provide(chooser.GetChooserId(),
		&leapmuxv1.BrowserProvidedFile{FileName: "a.png", Data: []byte("first")},
		&leapmuxv1.BrowserProvidedFile{FileName: "stale.txt", Data: []byte("stale")},
	), "give the files to the page")
	assert.Equal(t, chooser.GetChooserId(), c.s.State().GetFileChooser().GetChooserId(), "the chooser stays open")

	refuse.Store(false)
	require.NoError(t, c.provide(chooser.GetChooserId(), &leapmuxv1.BrowserProvidedFile{FileName: "a.png", Data: []byte("second")}))
	dir := filepath.Join(c.dataDir(), "browser", "uploads", "tab-chooser", chooser.GetChooserId())
	assert.Equal(t, []string{"a.png"}, dirNames(t, dir), "the failed try's files are gone")
	got, err := os.ReadFile(filepath.Join(dir, "a.png"))
	require.NoError(t, err)
	assert.Equal(t, "second", string(got))
	assert.Nil(t, c.s.State().GetFileChooser())
	c.mu.Lock()
	assert.Len(t, c.set, 1)
	c.mu.Unlock()
}

// The user answers the chooser of the active page only: a chooser on another
// page waits until the user selects that page again.
func TestFileChooserOfAPageThatIsNotActiveWaits(t *testing.T) {
	t.Parallel()
	c := newChooserFixture(t, "selectSingle")
	chooser := c.s.State().GetFileChooser()
	pageAction := func(op leapmuxv1.BrowserPageOperation, pageID string) {
		t.Helper()
		_, err := c.s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: op, PageId: pageID}}}, ActionOptions{})
		require.NoError(t, err)
	}
	pageAction(leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW, "")
	require.Equal(t, "p2", c.s.ActivePageID())
	var argErr *ArgumentError
	require.ErrorAs(t, c.provide(chooser.GetChooserId(), &leapmuxv1.BrowserProvidedFile{FileName: "a.png"}), &argErr)
	assert.Equal(t, fmt.Sprintf("the file chooser %q is not open on the active page", chooser.GetChooserId()), argErr.Message)

	pageAction(leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT, "p1")
	require.NoError(t, c.provide(chooser.GetChooserId(), &leapmuxv1.BrowserProvidedFile{FileName: "a.png"}))
	c.mu.Lock()
	assert.Len(t, c.set, 1)
	c.mu.Unlock()
}

// Two answers to one chooser at once: one gives the page its files, and the
// other finds the chooser answered.
func TestFileChooserTakesOneOfTwoConcurrentAnswers(t *testing.T) {
	t.Parallel()
	c := newChooserFixture(t, "selectSingle")
	chooser := c.s.State().GetFileChooser()
	start := make(chan struct{})
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			<-start
			errs[i] = c.provide(chooser.GetChooserId(), &leapmuxv1.BrowserProvidedFile{FileName: fmt.Sprintf("f%d.txt", i), Data: []byte("x")})
		})
	}
	close(start)
	wg.Wait()
	require.NotEqual(t, errs[0] == nil, errs[1] == nil, "exactly one answer gives the files: %v", errs)
	for _, err := range errs {
		if err != nil {
			var argErr *ArgumentError
			require.ErrorAs(t, err, &argErr)
			assert.Contains(t, argErr.Message, "is not open on the active page")
		}
	}
	c.mu.Lock()
	assert.Len(t, c.set, 1, "the page took one set of files")
	c.mu.Unlock()
	assert.Nil(t, c.s.State().GetFileChooser())
}

func TestFileChooserNeedsAChooserIDAndADataDirectory(t *testing.T) {
	t.Parallel()
	c := newChooserFixture(t, "selectSingle")
	var argErr *ArgumentError
	require.ErrorAs(t, c.provide(""), &argErr)
	assert.Equal(t, "chooser_id is required", argErr.Message)
	assert.NotNil(t, c.s.State().GetFileChooser(), "the open chooser stays")

	f := newManagerAt(t, "", nil, nil)
	f.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) {
		return map[string]any{"node": map[string]any{"nodeId": 0, "backendNodeId": 42, "nodeType": 1, "nodeName": "INPUT", "localName": "input", "nodeValue": ""}}, nil
	})
	s := f.session("tab-chooser-no-dir", "")
	f.open(s)
	p := pageOf(t, s, "")
	f.server.emit(p.sessionID, "Page.fileChooserOpened", map[string]any{"frameId": "frame-1", "mode": "selectSingle", "backendNodeId": 42})
	eventually(t, "the file chooser", func() bool { return s.State().GetFileChooser() != nil })
	chooser := s.State().GetFileChooser()
	assert.Empty(t, chooser.GetAccept(), "an input with no accept attribute")
	err := s.ProvideFiles(t.Context(), &leapmuxv1.ProvideBrowserFilesRequest{ChooserId: chooser.GetChooserId(), Files: []*leapmuxv1.BrowserProvidedFile{{FileName: "a.png"}}}, nil)
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Equal(t, "this Worker has no data directory to keep uploads in", unavailable.Reason)
	assert.Equal(t, chooser.GetChooserId(), s.State().GetFileChooser().GetChooserId(), "the chooser stays open")
	require.NoError(t, s.ProvideFiles(t.Context(), &leapmuxv1.ProvideBrowserFilesRequest{ChooserId: chooser.GetChooserId()}, nil), "a cancel needs no directory")
	assert.Nil(t, s.State().GetFileChooser())
}

func TestFileChooserWritesTheFilesAnew(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "uploads", "chooser-1")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "old.txt"), []byte("old"), 0o600))

	paths, err := writeProvidedFiles(dir, []*leapmuxv1.BrowserProvidedFile{{FileName: "a.txt", Data: []byte("A")}, {FileName: "empty.bin"}})
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(dir, "a.txt"), filepath.Join(dir, "empty.bin")}, paths)
	assert.Equal(t, []string{"a.txt", "empty.bin"}, dirNames(t, dir), "an earlier try's file is gone")
	info, err := os.Stat(filepath.Join(dir, "empty.bin"))
	require.NoError(t, err)
	assert.Zero(t, info.Size())
	if goruntime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "only the Worker's user reads an upload")
	}

	// A write that fails removes the directory, so no part of the files stays.
	_, err = writeProvidedFiles(dir, []*leapmuxv1.BrowserProvidedFile{{FileName: "c.txt", Data: []byte("C")}, {FileName: "c.txt", Data: []byte("again")}})
	require.ErrorContains(t, err, "write c.txt")
	assert.NoDirExists(t, dir)

	// A directory that cannot be made: depending on the OS, its clear or its
	// creation fails.
	blocker := filepath.Join(root, "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	_, err = writeProvidedFiles(filepath.Join(blocker, "chooser-2"), []*leapmuxv1.BrowserProvidedFile{{FileName: "a.txt"}})
	require.ErrorContains(t, err, "the upload directory")
}

// Files that the Worker cannot write leave the chooser open, and the page
// receives nothing.
func TestFileChooserWhoseFilesCannotBeWrittenStaysOpen(t *testing.T) {
	t.Parallel()
	c := newChooserFixture(t, "selectSingle")
	chooser := c.s.State().GetFileChooser()
	// A file where the uploads directory belongs.
	require.NoError(t, os.WriteFile(filepath.Join(c.dataDir(), "browser", "uploads"), nil, 0o600))
	err := c.provide(chooser.GetChooserId(), &leapmuxv1.BrowserProvidedFile{FileName: "a.png", Data: []byte("png")})
	require.ErrorContains(t, err, "the upload directory")
	assert.Equal(t, chooser.GetChooserId(), c.s.State().GetFileChooser().GetChooserId(), "the chooser stays open")
	c.mu.Lock()
	assert.Empty(t, c.set, "the page received nothing")
	c.mu.Unlock()
}

func TestReadDownloadAll(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	s := f.session("tab-dl-all", "")
	// Seed completed, empty, oversized, and in-progress downloads without opening Chromium.
	dir, err := s.downloadDir()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	okPath := filepath.Join(dir, "report.pdf")
	require.NoError(t, os.WriteFile(okPath, []byte("%PDF-1.4\nhello"), 0o600))
	emptyPath := filepath.Join(dir, "empty.txt")
	require.NoError(t, os.WriteFile(emptyPath, nil, 0o600))
	bigPath := filepath.Join(dir, "big.bin")
	require.NoError(t, os.WriteFile(bigPath, make([]byte, 32), 0o600))

	s.mu.Lock()
	s.downloads = []*download{
		{id: "dl-ok", fileName: "report.pdf", url: "https://example.test/report.pdf?sig=secret", bytes: 14, complete: true, path: okPath},
		{id: "dl-empty", fileName: "empty.txt", bytes: 0, complete: true, path: emptyPath},
		{id: "dl-big", fileName: "big.bin", bytes: 32, complete: true, path: bigPath},
		{id: "dl-pending", fileName: "part.zip", bytes: 5, complete: false, path: okPath},
	}
	s.mu.Unlock()

	data, info, err := s.ReadDownloadAll("dl-ok", 64)
	require.NoError(t, err)
	assert.Equal(t, []byte("%PDF-1.4\nhello"), data)
	assert.Equal(t, "report.pdf", info.GetFileName())
	assert.Zero(t, f.server.called("Target.createBrowserContext"), "ReadDownloadAll must not call EnsureOpen")

	var notFound *NotFoundError
	_, _, err = s.ReadDownloadAll("dl-missing", 64)
	require.ErrorAs(t, err, &notFound)

	var refused *RefusedError
	_, _, err = s.ReadDownloadAll("dl-pending", 64)
	require.ErrorAs(t, err, &refused)

	var limitErr *LimitError
	_, _, err = s.ReadDownloadAll("dl-empty", 64)
	require.ErrorAs(t, err, &limitErr)
	_, _, err = s.ReadDownloadAll("dl-big", 16)
	require.ErrorAs(t, err, &limitErr)
}

func TestSanitizeDerivedProvidedFileName(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		fileName     string
		title        string
		fallbackExt  string
		fallbackBase string
		windows      bool
		check        func(t *testing.T, got string)
	}{
		{
			name:         "fileName extracts path basename",
			fileName:     "dir/sub/report.pdf",
			title:        "Ignored Title",
			fallbackExt:  ".png",
			fallbackBase: "artifact-0",
			windows:      false,
			check: func(t *testing.T, got string) {
				assert.Equal(t, "report.pdf", got)
			},
		},
		{
			name:         "title with slash and colon on POSIX",
			title:        "Auth / Login: v1",
			fallbackExt:  ".png",
			fallbackBase: "artifact-1",
			windows:      false,
			check: func(t *testing.T, got string) {
				assert.Equal(t, "Auth _ Login: v1.png", got)
			},
		},
		{
			name:         "unspaced title with slash preserves both halves",
			title:        "Auth/Login",
			fallbackExt:  ".png",
			fallbackBase: "artifact-1b",
			windows:      false,
			check: func(t *testing.T, got string) {
				assert.Equal(t, "Auth_Login.png", got)
			},
		},
		{
			name:         "unspaced title with backslash preserves both halves",
			title:        `Auth\Login`,
			fallbackExt:  ".png",
			fallbackBase: "artifact-1c",
			windows:      true,
			check: func(t *testing.T, got string) {
				assert.Equal(t, "Auth_Login.png", got)
			},
		},
		{
			name:         "title with slash and colon on Windows",
			title:        "Auth / Login: v1",
			fallbackExt:  ".png",
			fallbackBase: "artifact-1",
			windows:      true,
			check: func(t *testing.T, got string) {
				assert.Equal(t, "Auth _ Login_ v1.png", got)
			},
		},
		{
			name:         "unusable fileName falls back to title",
			fileName:     "...",
			title:        "Auth/Login",
			fallbackExt:  ".md",
			fallbackBase: "artifact-1d",
			windows:      false,
			check: func(t *testing.T, got string) {
				assert.Equal(t, "Auth_Login.md", got)
			},
		},
		{
			name:         "near 255-byte name with long dot suffix appends fallbackExt and stays within cap",
			fileName:     strings.Repeat("a", 240) + "." + strings.Repeat("z", 25),
			fallbackExt:  ".pdf",
			fallbackBase: "artifact-2",
			windows:      false,
			check: func(t *testing.T, got string) {
				assert.LessOrEqual(t, len(got), maxFileNameBytes)
				assert.True(t, strings.HasSuffix(got, ".pdf"), got)
			},
		},
		{
			name:         "Windows cutFileName leaves trailing space trimmed cleanly",
			title:        strings.Repeat("a", 250) + "      tail",
			fallbackExt:  "",
			fallbackBase: "artifact-3",
			windows:      true,
			check: func(t *testing.T, got string) {
				assert.LessOrEqual(t, len(got), maxFileNameBytes)
				assert.Equal(t, strings.Repeat("a", 250), got)
				assert.False(t, strings.HasSuffix(got, " "))
				assert.False(t, strings.HasSuffix(got, "."))
			},
		},
		{
			name:         "Windows cutFileName trimming exposes reserved device name",
			title:        "CON" + strings.Repeat(" ", 253) + "x",
			fallbackExt:  "",
			fallbackBase: "artifact-3b",
			windows:      true,
			check: func(t *testing.T, got string) {
				assert.Equal(t, "_CON", got)
			},
		},
		{
			name:         "Windows reserved device name prefixed",
			fileName:     "CON",
			fallbackExt:  ".txt",
			fallbackBase: "artifact-4",
			windows:      true,
			check: func(t *testing.T, got string) {
				assert.Equal(t, "_CON.txt", got)
			},
		},
		{
			name:         "empty fileName and title falls back to fallbackBase + ext",
			fileName:     "...",
			fallbackExt:  ".png",
			fallbackBase: "artifact-5",
			windows:      false,
			check: func(t *testing.T, got string) {
				assert.Equal(t, "artifact-5.png", got)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := sanitizeDerivedProvidedFileName(tc.fileName, tc.title, tc.fallbackExt, tc.fallbackBase, tc.windows)
			require.NoError(t, checkProvidedFileName(got, tc.windows), "sanitized name %q must pass checkProvidedFileName", got)
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}

func TestDeduplicateProvidedFileNames(t *testing.T) {
	t.Parallel()
	longStem := strings.Repeat("x", maxFileNameBytes-4) + ".png"
	derived := []*leapmuxv1.BrowserProvidedFile{
		{FileName: "screenshot.png"},
		{FileName: "SCREENSHOT.PNG"},
		{FileName: "screenshot.png"},
		{FileName: "explicit.pdf"},
		{FileName: longStem},
		{FileName: longStem},
	}
	existing := map[string]struct{}{
		"explicit.pdf": {},
	}
	DeduplicateProvidedFileNames(derived, existing)

	assert.Equal(t, "screenshot.png", derived[0].GetFileName())
	assert.Equal(t, "SCREENSHOT (1).PNG", derived[1].GetFileName())
	assert.Equal(t, "screenshot (2).png", derived[2].GetFileName())
	assert.Equal(t, "explicit (1).pdf", derived[3].GetFileName())
	assert.Equal(t, longStem, derived[4].GetFileName())
	assert.LessOrEqual(t, len(derived[5].GetFileName()), maxFileNameBytes)
	assert.True(t, strings.HasSuffix(derived[5].GetFileName(), " (1).png"))
	assert.NoError(t, checkProvidedFiles(derived, false))
}

// Colliding on a 255-byte download name must cap the numbered candidate to
// maxFileNameBytes, and sanitizeDownloadName must enforce Windows trailing-dot
// and reserved-name rules after cutting to 255 bytes.
func TestDownloadSanitizationAndCollisionPreserve255ByteAndWindowsInvariants(t *testing.T) {
	t.Parallel()
	// Windows post-cut invariants (SCAN-64 / TRAPS-23).
	trailingSpace := sanitizeDownloadName(strings.Repeat("a", 254)+" b", true)
	assert.LessOrEqual(t, len(trailingSpace), maxFileNameBytes)
	assert.False(t, strings.HasSuffix(trailingSpace, " "), "cut name must not end with space on Windows: %q", trailingSpace)
	assert.NoError(t, checkProvidedFileName(trailingSpace, true))

	reservedAfterCut := sanitizeDownloadName("CON"+strings.Repeat(" ", 252)+"x", true)
	assert.LessOrEqual(t, len(reservedAfterCut), maxFileNameBytes)
	assert.Equal(t, "_CON", reservedAfterCut)
	assert.NoError(t, checkProvidedFileName(reservedAfterCut, true))

	// Collision on a 255-byte filename must stay <= 255 bytes and rename cleanly (SCAN-63 / TRAPS-22 / RIPPLE-8).
	f := newDownloadFixture(t)
	s := f.session("tab-dl-255", "")
	f.openWithFrames(s)
	dir := filepath.Join(f.dataDir(), "browser", "downloads", "tab-dl-255")
	maxName := strings.Repeat("a", maxFileNameBytes-4) + ".pdf"
	require.Len(t, maxName, maxFileNameBytes)

	f.begin("frame-1", "guid-a", "http://localhost:5173/a", maxName)
	f.begin("frame-1", "guid-b", "http://localhost:5173/b", maxName)
	eventually(t, "both 255-byte downloads", func() bool { return len(downloadsOf(s)) == 2 })
	secondName := downloadsOf(s)[1].GetFileName()
	assert.LessOrEqual(t, len(secondName), maxFileNameBytes, "collided download name must not exceed 255 bytes")
	assert.True(t, strings.HasSuffix(secondName, " (1).pdf"), "collided download name keeps its extension: %q", secondName)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "guid-b"), []byte("%PDF-1.4"), 0o600))
	f.progress("guid-b", "completed", 8)
	eventually(t, "second 255-byte download completion", func() bool { return downloadsOf(s)[1].GetComplete() })
	assert.Equal(t, secondName, downloadsOf(s)[1].GetFileName(), "rename must succeed instead of falling back to extensionless GUID")
}

// Late Canceled/InProgress/Completed events after a download completes must
// leave the completed download and its file untouched.
func TestDownloadProgressIgnoresLateEventsAfterCompletion(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	s := f.session("tab-dl-late", "")
	f.openWithFrames(s)
	dir := filepath.Join(f.dataDir(), "browser", "downloads", "tab-dl-late")

	f.begin("frame-1", "guid-done", "http://localhost:5173/doc.pdf", "doc.pdf")
	eventually(t, "download begin", func() bool { return len(downloadsOf(s)) == 1 })
	require.NoError(t, os.WriteFile(filepath.Join(dir, "guid-done"), []byte("pdf-bytes"), 0o600))
	f.progress("guid-done", "completed", 9)
	eventually(t, "download completion", func() bool { return downloadsOf(s)[0].GetComplete() })
	seqAfterComplete := s.State().GetDownloadsSeq()

	// Late Canceled must NOT delete the completed download or its file.
	assert.True(t, s.downloadProgress(cdpbrowser.EventDownloadProgress{GUID: "guid-done", State: cdpbrowser.DownloadProgressStateCanceled}))
	// Late duplicate Completed must NOT overwrite fileName with GUID.
	assert.True(t, s.downloadProgress(cdpbrowser.EventDownloadProgress{GUID: "guid-done", State: cdpbrowser.DownloadProgressStateCompleted, ReceivedBytes: 9}))
	// Late InProgress must NOT overwrite bytes.
	assert.True(t, s.downloadProgress(cdpbrowser.EventDownloadProgress{GUID: "guid-done", State: cdpbrowser.DownloadProgressStateInProgress, ReceivedBytes: 1}))

	require.Len(t, downloadsOf(s), 1)
	assert.Equal(t, "doc.pdf", downloadsOf(s)[0].GetFileName())
	assert.Equal(t, int64(9), downloadsOf(s)[0].GetBytes())
	assert.Equal(t, seqAfterComplete, s.State().GetDownloadsSeq())
	assert.FileExists(t, filepath.Join(dir, "doc.pdf"))
}

// ReadDownload and ReadDownloadAll must fail with errSessionClosed once the
// session is closed.
func TestReadDownloadRejectsClosedSession(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	s := f.session("tab-dl-closed-read", "")
	dir, err := s.downloadDir()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	p := filepath.Join(dir, "ok.txt")
	require.NoError(t, os.WriteFile(p, []byte("hello"), 0o600))
	s.mu.Lock()
	s.downloads = []*download{{id: "dl-1", fileName: "ok.txt", bytes: 5, complete: true, path: p}}
	s.mu.Unlock()

	f.m.CloseSession(userid.MustNew("user-1"), "tab-dl-closed-read")
	_, err = s.ReadDownload(&leapmuxv1.ReadBrowserDownloadRequest{DownloadId: "dl-1"})
	require.ErrorIs(t, err, errSessionClosed)
	_, _, err = s.ReadDownloadAll("dl-1", 64)
	require.ErrorIs(t, err, errSessionClosed)
}

// ProvideFiles must reject an open dialog before writing uploads, clear
// p.chooser when DOM.setFileInputFiles triggers a dialog, and map CDP protocol
// errors to *ActionError.
func TestProvideFilesDialogHandlingAndCDPActionError(t *testing.T) {
	t.Parallel()
	// 1. Pre-existing open dialog is rejected before writing upload files.
	c1 := newChooserFixture(t, "selectSingle")
	chooser1 := c1.s.State().GetFileChooser()
	p1 := pageOf(t, c1.s, "")
	c1.s.mu.Lock()
	p1.setDialogLocked(&leapmuxv1.BrowserDialog{Kind: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_ALERT, Message: "open"})
	c1.s.mu.Unlock()
	err := c1.provide(chooser1.GetChooserId(), &leapmuxv1.BrowserProvidedFile{FileName: "a.txt", Data: []byte("hi")})
	require.ErrorIs(t, err, errDialogOpen)
	assert.NoDirExists(t, filepath.Join(c1.dataDir(), "browser", "uploads", "tab-chooser", chooser1.GetChooserId()), "must not write uploads while dialog is open")

	// 2. Dialog opened during DOM.setFileInputFiles clears p.chooser and succeeds.
	c2 := newChooserFixture(t, "selectSingle")
	chooser2 := c2.s.State().GetFileChooser()
	p2 := pageOf(t, c2.s, "")
	c2.server.hook("DOM.setFileInputFiles", func(json.RawMessage) (any, error) {
		c2.server.emit(p2.sessionID, "Page.javascriptDialogOpening", map[string]any{"url": "http://localhost/", "message": "uploaded!", "type": "alert"})
		// Block until the page sees the dialog and aborts the call with errDialogOpen.
		eventually(t, "dialog to open", func() bool {
			c2.s.mu.Lock()
			defer c2.s.mu.Unlock()
			return p2.dialog != nil
		})
		return nil, nil
	})
	require.NoError(t, c2.provide(chooser2.GetChooserId(), &leapmuxv1.BrowserProvidedFile{FileName: "a.txt", Data: []byte("hi")}))
	assert.Nil(t, c2.s.State().GetFileChooser(), "chooser must be cleared when setFileInputFiles triggers a dialog")

	// 3. CDP protocol error from DOM.setFileInputFiles maps to *ActionError.
	c3 := newChooserFixture(t, "selectSingle")
	chooser3 := c3.s.State().GetFileChooser()
	c3.server.hook("DOM.setFileInputFiles", func(json.RawMessage) (any, error) {
		return nil, errors.New("Could not find node with given id")
	})
	err = c3.provide(chooser3.GetChooserId(), &leapmuxv1.BrowserProvidedFile{FileName: "a.txt", Data: []byte("hi")})
	var actionErr *ActionError
	require.ErrorAs(t, err, &actionErr, "CDP error from setFileInputFiles must be *ActionError for codes.Aborted")
}

// Concurrent dropUnfinishedDownloadsLocked while downloadProgress runs
// os.Rename outside s.mu must not leave an orphaned renamed file or re-mutate
// the dropped download.
func TestDownloadProgressCleansOrphanRenameOnConcurrentDrop(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	s := f.session("tab-dl-race", "")
	f.openWithFrames(s)
	dir := filepath.Join(f.dataDir(), "browser", "downloads", "tab-dl-race")

	f.begin("frame-1", "guid-race", "http://localhost:5173/race.pdf", "race.pdf")
	eventually(t, "download begin", func() bool { return len(downloadsOf(s)) == 1 })
	require.NoError(t, os.WriteFile(filepath.Join(dir, "guid-race"), []byte("data"), 0o600))

	inRename := make(chan struct{})
	proceedRename := make(chan struct{})
	f.m.onBeforeDownloadRename = func() {
		close(inRename)
		<-proceedRename
	}
	done := make(chan bool, 1)
	go func() {
		done <- s.downloadProgress(cdpbrowser.EventDownloadProgress{GUID: "guid-race", State: cdpbrowser.DownloadProgressStateCompleted, ReceivedBytes: 4})
	}()
	<-inRename
	// Drop unfinished downloads while os.Rename is about to run; keep the GUID
	// file on disk so os.Rename succeeds and must then clean up the orphan.
	s.mu.Lock()
	s.downloads = nil
	s.mu.Unlock()
	close(proceedRename)
	assert.True(t, <-done)
	assert.Empty(t, downloadsOf(s))
	assert.NoFileExists(t, filepath.Join(dir, "race.pdf"), "orphaned renamed file must be removed when dropped concurrently")
}

func TestProvideFilesLazyResolverValidationAndErrorUnwrapping(t *testing.T) {
	t.Parallel()
	c := newChooserFixture(t, "selectSingle")
	chooser := c.s.State().GetFileChooser()

	// Multiplicity and controller checks run before the resolver is invoked.
	called := false
	req := &leapmuxv1.ProvideBrowserFilesRequest{
		TabId:     "tab-chooser",
		ChooserId: chooser.GetChooserId(),
		Files:     []*leapmuxv1.BrowserProvidedFile{{FileName: "a.txt", Data: []byte("a")}},
		ArtifactFiles: []*leapmuxv1.BrowserProvidedArtifactFile{
			{ArtifactId: "art-1", FileName: "b.txt"},
		},
	}
	err := c.s.ProvideFiles(t.Context(), req, func(context.Context, int64, map[string]struct{}) ([]*leapmuxv1.BrowserProvidedFile, error) {
		called = true
		return nil, nil
	})
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr)
	assert.False(t, called, "resolver must not run when single-file chooser rejects multiple files")

	// Resolver errors return unwrapped so service error classification works.
	sentinel := errors.New("artifact access denied")
	c2 := newChooserFixture(t, "selectMultiple")
	chooser2 := c2.s.State().GetFileChooser()
	var gotInlineBytes int64
	var gotReserved map[string]struct{}
	err = c2.s.ProvideFiles(t.Context(), &leapmuxv1.ProvideBrowserFilesRequest{
		TabId:     "tab-chooser",
		ChooserId: chooser2.GetChooserId(),
		Files:     []*leapmuxv1.BrowserProvidedFile{{FileName: "Inline.txt", Data: []byte("hello")}},
		ArtifactFiles: []*leapmuxv1.BrowserProvidedArtifactFile{
			{ArtifactId: "art-1", FileName: "Override.pdf"},
		},
	}, func(_ context.Context, inlineBytes int64, reserved map[string]struct{}) ([]*leapmuxv1.BrowserProvidedFile, error) {
		gotInlineBytes = inlineBytes
		gotReserved = reserved
		return nil, sentinel
	})
	require.ErrorIs(t, err, sentinel, "resolver error must be returned unwrapped")
	assert.Equal(t, int64(5), gotInlineBytes)
	assert.Contains(t, gotReserved, "inline.txt")
	assert.Contains(t, gotReserved, "override.pdf")
	assert.NotNil(t, c2.s.State().GetFileChooser(), "chooser remains open after resolver error")

	// Happy path: inline + resolved files are written and passed to Chromium.
	err = c2.s.ProvideFiles(t.Context(), &leapmuxv1.ProvideBrowserFilesRequest{
		TabId:     "tab-chooser",
		ChooserId: chooser2.GetChooserId(),
		Files:     []*leapmuxv1.BrowserProvidedFile{{FileName: "Inline.txt", Data: []byte("hello")}},
		ArtifactFiles: []*leapmuxv1.BrowserProvidedArtifactFile{
			{ArtifactId: "art-1", FileName: "Override.pdf"},
		},
	}, func(_ context.Context, _ int64, _ map[string]struct{}) ([]*leapmuxv1.BrowserProvidedFile, error) {
		return []*leapmuxv1.BrowserProvidedFile{{FileName: "Override.pdf", Data: []byte("%PDF")}}, nil
	})
	require.NoError(t, err)
	assert.Nil(t, c2.s.State().GetFileChooser())
	c2.mu.Lock()
	require.Len(t, c2.set, 1)
	files, _ := c2.set[0]["files"].([]any)
	require.Len(t, files, 2)
	c2.mu.Unlock()
}

// CloseSession must wait for active ReadDownload/ReadDownloadAll readers to
// release their file handles before returning.
func TestCloseSessionWaitsForActiveDownloadReaders(t *testing.T) {
	t.Parallel()
	f := newDownloadFixture(t)
	s := f.session("tab-dl-active-read", "")
	dir, err := s.downloadDir()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	p := filepath.Join(dir, "ok.txt")
	require.NoError(t, os.WriteFile(p, []byte("hello"), 0o600))
	s.mu.Lock()
	s.downloads = []*download{{id: "dl-active", fileName: "ok.txt", bytes: 5, complete: true, path: p}}
	s.mu.Unlock()

	readEntered := make(chan struct{})
	releaseRead := make(chan struct{})
	f.m.onDownloadRead = func() {
		close(readEntered)
		<-releaseRead
	}
	readDone := make(chan error, 1)
	go func() {
		_, rerr := s.ReadDownload(&leapmuxv1.ReadBrowserDownloadRequest{DownloadId: "dl-active"})
		readDone <- rerr
	}()
	<-readEntered

	closeDone := make(chan struct{})
	go func() {
		f.m.CloseSession(userid.MustNew("user-1"), "tab-dl-active-read")
		close(closeDone)
	}()
	eventually(t, "session to become closed while reader is active", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.closed
	})
	select {
	case <-closeDone:
		t.Fatal("CloseSession returned while a download reader was still active")
	default:
	}
	close(releaseRead)
	require.NoError(t, <-readDone)
	select {
	case <-closeDone:
	case <-time.After(5 * time.Second):
		t.Fatal("CloseSession did not finish after download reader released")
	}
}
