package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	cdpdom "github.com/chromedp/cdproto/dom"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
	"github.com/leapmux/leapmux/util/validate"
)

// A session's downloads go to <DataDir>/browser/downloads/<tab_id>/. Chromium
// writes each one to <GUID>.crdownload while it runs and renames it to its
// GUID when it completes (allowAndName); the session then moves it to a
// sanitized, unique name. The files stay until the tab closes, across a
// restart of the Worker, whose list of them starts again from the directory
// (restoreDownloads). A file chooser that a page opens waits in the state
// until the user gives it files, which the Worker writes to
// <DataDir>/browser/uploads/<tab_id>/<chooser_id>/.

// contracts.BrowserProvidedFilesMax and contracts.BrowserProvidedBytesMax
// cap the files of one ProvideBrowserFiles, so that the request fits the
// default payload budget with its envelope.

const (
	// defaultDownloadReadLimit and maxDownloadReadLimit are
	// ReadBrowserDownloadRequest.limit's default and maximum.
	defaultDownloadReadLimit = 4 << 20
	maxDownloadReadLimit     = 8 << 20
	// maxFileNameBytes is the longest file name that the common file systems
	// store.
	maxFileNameBytes = 255
	// windowsForbiddenRunes cannot appear in a Windows file name.
	windowsForbiddenRunes = `:<>"|?*`
	// partialDownloadSuffix ends the name of a file that Chromium still
	// writes.
	partialDownloadSuffix = ".crdownload"
)

// partialDownloadName matches the name of a download that Chromium still
// writes: its GUID, a lowercase UUID, and partialDownloadSuffix. The session
// gives no finished download such a name (sanitizeDownloadName), so the start
// of a Worker tells the two apart by the name alone. It matches without case,
// as the file systems of macOS and Windows compare names.
var partialDownloadName = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.crdownload$`)

// downloadState holds a session's download list and change sequence. Guarded by
// Session.mu.
type downloadState struct {
	downloads    []*download
	nextDownload int
	downloadsSeq uint64
}

// download is one download of a session. Guarded by the session's mu.
type download struct {
	id   string
	guid string
	// fileName is the name that the download takes when it completes; the
	// session reserves it when the download begins.
	fileName string
	// url is where the download came from; empty for a file that the session
	// found in its directory after the Worker restarted, since the Worker
	// keeps no record of it.
	url      string
	bytes    int64
	complete bool
	// finishing is true while a completed or canceled progress event runs disk
	// I/O outside s.mu, so duplicate or late events do not race it.
	finishing bool
	// path is the file on the Worker: the GUID's name until it completes,
	// while Chromium writes partialDownloadSuffix after it, and fileName's
	// once it completes.
	path string
}

func (d *download) info() *leapmuxv1.BrowserDownload {
	return &leapmuxv1.BrowserDownload{DownloadId: d.id, FileName: d.fileName, Url: d.url, Bytes: d.bytes, Complete: d.complete, Path: d.path}
}

// fileChooser is a file chooser that a page opened: the input element in the
// CDP session of its frame. Guarded by the session's mu.
type fileChooser struct {
	id        string
	sessionID string
	backend   cdp.BackendNodeID
	multiple  bool
	accept    string
	origin    string
}

func (c *fileChooser) state() *leapmuxv1.BrowserFileChooser {
	return &leapmuxv1.BrowserFileChooser{ChooserId: c.id, Multiple: c.multiple, Accept: c.accept, Origin: c.origin}
}

// ---- Downloads ---------------------------------------------------------------

// downloadDir is the session's download directory; a Worker with no data
// directory has none.
func (s *Session) downloadDir() (string, error) {
	if s.m.cfg.Locate.DataDir == "" {
		return "", errors.New("this Worker has no data directory to keep downloads in")
	}
	return TabDir(s.m.cfg.Locate.DataDir, TabDirDownloads, s.tabID)
}

// setDownloadBehavior sends a new browser context's downloads to the
// session's directory, with events, so the session lists them. A Worker with
// no data directory denies downloads. A context never runs with Chromium's
// default behavior, which would write to the user's own download folder.
func (s *Session) setDownloadBehavior(ctx context.Context, proc *browserProcess, contextID cdp.BrowserContextID) error {
	params := &cdpbrowser.SetDownloadBehaviorParams{Behavior: cdpbrowser.SetDownloadBehaviorBehaviorDeny, BrowserContextID: contextID}
	if dir, err := s.downloadDir(); err == nil {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create the tab's download directory: %w", err)
		}
		params.Behavior, params.DownloadPath, params.EventsEnabled = cdpbrowser.SetDownloadBehaviorBehaviorAllowAndName, dir, ptrconv.Ptr(true)
	}
	if err := proc.conn.Call(ctx, "", cdpbrowser.CommandSetDownloadBehavior, params, nil); err != nil {
		return fmt.Errorf("set the tab's download directory: %w", err)
	}
	return nil
}

// downloadWillBegin hands a download that begins in the browser proc to the
// session whose page holds its frame. A page that the session has not adopted
// yet, such as a popup that opened only to download, is found through its
// target: a main frame's id is its target's, and sessionOf finds the session
// of its browser context.
func (m *Manager) downloadWillBegin(proc *browserProcess, ev cdpbrowser.EventDownloadWillBegin, sessionOf func(cdp.BrowserContextID) *Session) {
	s := m.sessionOfFrame(ev.FrameID)
	if s == nil {
		ctx, cancel := context.WithTimeout(m.ctx, pageCallTimeout)
		var info target.GetTargetInfoResult
		if err := proc.conn.Call(ctx, "", target.CommandGetTargetInfo, &target.GetTargetInfoParams{TargetID: target.ID(ev.FrameID)}, &info); err == nil && info.TargetInfo != nil {
			s = sessionOf(info.TargetInfo.BrowserContextID)
		}
		cancel()
	}
	if s == nil {
		slog.Debug("browser: a download of no known tab", "frame_id", ev.FrameID)
		return
	}
	s.downloadWillBegin(ev)
}

// downloadProgress hands a download's progress to the session that lists it.
func (m *Manager) downloadProgress(ev cdpbrowser.EventDownloadProgress) {
	for _, s := range m.allSessions() {
		if s.downloadProgress(ev) {
			return
		}
	}
}

func (m *Manager) sessionOfFrame(frameID cdp.FrameID) *Session {
	for _, s := range m.allSessions() {
		if s.ownsFrame(frameID) {
			return s
		}
	}
	return nil
}

// ownsFrame reports whether a page of the session holds a frame.
func (s *Session) ownsFrame(frameID cdp.FrameID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if owner, ok := s.refs.FramePage(frameID); ok && s.pages[owner] != nil {
		return true
	}
	for _, p := range s.pages {
		if p.targetID == target.ID(frameID) {
			return true
		}
	}
	return false
}

// downloadWillBegin lists a download that begins, under the name that it
// takes when it completes.
func (s *Session) downloadWillBegin(ev cdpbrowser.EventDownloadWillBegin) {
	// Chromium names the file by the GUID; a GUID that is no base name would
	// place it elsewhere, so it is not listed.
	if !tabcreation.ValidTabID(ev.GUID) {
		slog.Warn("browser: a download whose GUID is no file name", "guid", ev.GUID)
		return
	}
	dir, err := s.downloadDir()
	if err != nil {
		return
	}
	// List existing files outside s.mu so name disambiguation never does disk
	// I/O while holding the session lock.
	diskNames := readLowerDirNames(dir)
	windows := goruntime.GOOS == "windows"
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.nextDownload++
	name := sanitizeDownloadName(ev.SuggestedFilename, windows)
	if name == "" {
		name = "download-" + strconv.Itoa(s.nextDownload)
	}
	s.downloads = append(s.downloads, &download{
		id:       randomID(),
		guid:     ev.GUID,
		fileName: s.unusedDownloadNameLocked(diskNames, name),
		url:      ev.URL,
		path:     filepath.Join(dir, ev.GUID),
	})
	s.downloadsSeq++
	s.mu.Unlock()
	s.changed()
}

func readLowerDirNames(dir string) map[string]struct{} {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		out[strings.ToLower(entry.Name())] = struct{}{}
	}
	return out
}

// unusedDownloadNameLocked returns name, or with a numbered suffix such as
// "report (1).pdf" when another download of the session or a file of the
// directory has it. Names compare without case, as on macOS and Windows.
func (s *Session) unusedDownloadNameLocked(diskNames map[string]struct{}, name string) string {
	used := make(map[string]struct{}, len(diskNames)+len(s.downloads)*2)
	for n := range diskNames {
		used[n] = struct{}{}
	}
	for _, d := range s.downloads {
		used[strings.ToLower(d.fileName)] = struct{}{}
		if d.guid != "" {
			used[strings.ToLower(d.guid)] = struct{}{}
		}
	}
	return deduplicateFileName(name, func(candidate string) bool {
		_, taken := used[strings.ToLower(candidate)]
		return taken
	})
}

// downloadProgress records a download's progress, and reports whether the
// session lists the download. A completed download moves to its name; a
// canceled one leaves the list, and its partial file goes.
func (s *Session) downloadProgress(ev cdpbrowser.EventDownloadProgress) bool {
	s.mu.Lock()
	var d *download
	for _, candidate := range s.downloads {
		// A download that the session found after a restart has no GUID, and
		// no event identifies it.
		if candidate.guid != "" && candidate.guid == ev.GUID {
			d = candidate
			break
		}
	}
	if d == nil {
		s.mu.Unlock()
		return false
	}
	if d.complete || d.finishing {
		s.mu.Unlock()
		return true
	}
	switch ev.State {
	case cdpbrowser.DownloadProgressStateInProgress:
		d.bytes = int64(ev.ReceivedBytes)
		s.mu.Unlock()
		return true
	case cdpbrowser.DownloadProgressStateCanceled:
		d.finishing = true
		partial := d.path
		s.mu.Unlock()
		// The partial file goes before the entry, outside the lock: a reader
		// that no longer lists the download then finds no file of it either.
		removeUnfinishedDownload(partial)
		s.mu.Lock()
		s.removeDownloadLocked(d)
		s.mu.Unlock()
	case cdpbrowser.DownloadProgressStateCompleted:
		d.finishing = true
		from := d.path
		to := filepath.Join(filepath.Dir(from), d.fileName)
		beforeRename := s.m.onBeforeDownloadRename
		s.mu.Unlock()
		if beforeRename != nil {
			beforeRename()
		}
		// The name was reserved when the download began, and only this
		// session writes to the directory.
		renamed := os.Rename(from, to)
		var size int64
		if info, err := os.Stat(to); renamed == nil && err == nil {
			size = info.Size()
		}
		s.mu.Lock()
		if s.closed || !slices.Contains(s.downloads, d) {
			s.mu.Unlock()
			if renamed == nil {
				_ = os.Remove(to)
			}
			return true
		}
		d.complete = true
		s.downloadsSeq++
		d.bytes = max(size, int64(ev.ReceivedBytes))
		if renamed == nil {
			d.path = to
		} else {
			slog.Warn("browser: assign file name to a completed download; it keeps its GUID", "path", from, "error", renamed)
			d.fileName = filepath.Base(from)
		}
		s.mu.Unlock()
	default:
		s.mu.Unlock()
		return true
	}
	s.changed()
	return true
}

func (s *Session) removeDownloadLocked(d *download) {
	kept := s.downloads[:0]
	for _, candidate := range s.downloads {
		if candidate != d {
			kept = append(kept, candidate)
		}
	}
	if len(kept) < len(s.downloads) {
		s.downloadsSeq++
	}
	clear(s.downloads[len(kept):])
	s.downloads = kept
}

// dropUnfinishedDownloadsLocked forgets the downloads in progress of a
// session whose browser context goes away, which ends them, and returns their
// file paths for the caller to remove outside the session lock.
func (s *Session) dropUnfinishedDownloadsLocked() []string {
	var paths []string
	kept := s.downloads[:0]
	for _, d := range s.downloads {
		if d.complete {
			kept = append(kept, d)
			continue
		}
		paths = append(paths, d.path)
	}
	if len(kept) < len(s.downloads) {
		s.downloadsSeq++
	}
	clear(s.downloads[len(kept):])
	s.downloads = kept
	return paths
}

// removeUnfinishedDownload removes the files of a download that did not
// complete, whose path is its GUID's name: Chromium's partial file, and the
// GUID's own file, which Chromium writes when the download completes at the
// last moment. Chromium removes its partial file itself when it cancels a
// download or loses its browser context, so a file that is gone already is
// no error.
func removeUnfinishedDownload(path string) {
	for _, file := range []string{path + partialDownloadSuffix, path} {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("browser: remove an unfinished download", "path", file, "error", err)
		}
	}
}

// restoreDownloads lists the files that the session's download directory
// kept from an earlier Worker, oldest first, as completed downloads: the
// Worker keeps no list across a restart, so each entry has the file's name
// and size, and no URL. A file that Chromium still wrote when that Worker
// stopped is removed. The manager calls it once, when it registers the
// session: no browser runs the session before then, so no download of its
// own is in flight, and the event that starts the next one finds the list
// complete.
func (s *Session) restoreDownloads() {
	dir, err := s.downloadDir()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("browser: list the downloads of a tab", "tab_id", s.tabID, "error", err)
		}
		return
	}
	type kept struct {
		name     string
		size     int64
		modified time.Time
	}
	var files []kept
	for _, entry := range entries {
		// A directory or a link is nothing that the session wrote.
		if !entry.Type().IsRegular() {
			continue
		}
		if partialDownloadName.MatchString(entry.Name()) {
			partial := filepath.Join(dir, entry.Name())
			if err := os.Remove(partial); err != nil && !errors.Is(err, os.ErrNotExist) {
				slog.Warn("browser: remove an unfinished download", "path", partial, "error", err)
			}
			continue
		}
		info, err := entry.Info()
		if err != nil {
			// The file went after the listing.
			continue
		}
		files = append(files, kept{name: entry.Name(), size: info.Size(), modified: info.ModTime()})
	}
	if len(files) == 0 {
		return
	}
	slices.SortFunc(files, func(a, b kept) int {
		if c := a.modified.Compare(b.modified); c != 0 {
			return c
		}
		return strings.Compare(a.name, b.name)
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range files {
		s.downloads = append(s.downloads, &download{id: randomID(), fileName: f.name, bytes: f.size, complete: true, path: filepath.Join(dir, f.name)})
	}
	s.downloadsSeq++
}

// Downloads lists the session's downloads, oldest first.
func (s *Session) Downloads() *leapmuxv1.BrowserDownloadsResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := &leapmuxv1.BrowserDownloadsResult{Downloads: make([]*leapmuxv1.BrowserDownload, 0, len(s.downloads))}
	for _, d := range s.downloads {
		out.Downloads = append(out.Downloads, d.info())
	}
	return out
}

// openCompletedDownload looks up a completed download on an open session, pins
// an active download reader against CloseSession, opens its file, and stats it.
// The caller must run release when done reading.
func (s *Session) openCompletedDownload(downloadID string) (*os.File, os.FileInfo, *leapmuxv1.BrowserDownload, func(), error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, nil, nil, nil, errSessionClosed
	}
	var found *download
	for _, d := range s.downloads {
		if d.id == downloadID {
			found = d
			break
		}
	}
	if found == nil {
		s.mu.Unlock()
		return nil, nil, nil, nil, &NotFoundError{Message: fmt.Sprintf("this browser tab has no download %q; list them with `leapmux browser downloads`", downloadID)}
	}
	if !found.complete {
		s.mu.Unlock()
		return nil, nil, nil, nil, &RefusedError{Message: "the download is still in progress"}
	}
	dlPath, info := found.path, found.info()
	s.m.dlReads.begin(s.tabID)
	onRead := s.m.onDownloadRead
	s.mu.Unlock()

	if onRead != nil {
		onRead()
	}
	f, err := os.Open(dlPath) // #nosec G304 -- the path comes from the session's own list
	if err != nil {
		s.m.dlReads.end(s.tabID)
		return nil, nil, nil, nil, fmt.Errorf("open the download: %w", err)
	}
	stat, err := f.Stat()
	if err != nil {
		_ = f.Close()
		s.m.dlReads.end(s.tabID)
		return nil, nil, nil, nil, err
	}
	release := func() {
		_ = f.Close()
		s.m.dlReads.end(s.tabID)
	}
	return f, stat, info, release, nil
}

// ReadDownload reads a completed download in chunks. The download is looked
// up only in the session's list, by the id that the Worker generated; the id
// never reaches a path.
func (s *Session) ReadDownload(req *leapmuxv1.ReadBrowserDownloadRequest) (*leapmuxv1.ReadBrowserDownloadResponse, error) {
	if req.GetOffset() < 0 {
		return nil, &ArgumentError{Message: "offset must not be negative"}
	}
	limit, err := limitOf(req.GetLimit(), defaultDownloadReadLimit, maxDownloadReadLimit, "the read limit")
	if err != nil {
		return nil, err
	}
	f, info, _, release, err := s.openCompletedDownload(req.GetDownloadId())
	if err != nil {
		return nil, err
	}
	defer release()
	if req.GetOffset() >= info.Size() {
		return &leapmuxv1.ReadBrowserDownloadResponse{End: true}, nil
	}
	data := make([]byte, min(int64(limit), info.Size()-req.GetOffset()))
	n, err := f.ReadAt(data, req.GetOffset())
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read the download: %w", err)
	}
	return &leapmuxv1.ReadBrowserDownloadResponse{Data: data[:n], End: req.GetOffset()+int64(n) >= info.Size()}, nil
}

// ReadDownloadAll reads an entire completed download into memory up to maxBytes
// without opening or resuming Chromium. Returns *NotFoundError if absent,
// *RefusedError if still in progress, or *LimitError if empty or larger than
// maxBytes.
func (s *Session) ReadDownloadAll(downloadID string, maxBytes int) ([]byte, *leapmuxv1.BrowserDownload, error) {
	if downloadID == "" {
		return nil, nil, &ArgumentError{Message: "download_id is required"}
	}
	if maxBytes <= 0 {
		return nil, nil, &ArgumentError{Message: "maxBytes must be positive"}
	}
	f, stat, info, release, err := s.openCompletedDownload(downloadID)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	if stat.Size() == 0 {
		return nil, nil, &LimitError{Message: "the download is empty"}
	}
	if stat.Size() > int64(maxBytes) {
		return nil, nil, &LimitError{Message: fmt.Sprintf("the download exceeds the %d-byte limit", maxBytes)}
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read the download: %w", err)
	}
	if len(data) == 0 {
		return nil, nil, &LimitError{Message: "the download is empty"}
	}
	if len(data) > maxBytes {
		return nil, nil, &LimitError{Message: fmt.Sprintf("the download exceeds the %d-byte limit", maxBytes)}
	}
	info.Bytes = int64(len(data))
	return data, info, nil
}

// sanitizeDownloadName turns a file name that a page suggests into a base
// name: the last element of a path in either separator, with no leading dot
// and no control character. On a Windows Worker it also drops what Windows
// cannot store. A name in the form that Chromium gives a download that it
// still writes takes a leading underscore, so that the next Worker never
// takes a finished download for a partial file (restoreDownloads). An empty
// result means the page gave no usable name.
func sanitizeDownloadName(suggested string, windows bool) string {
	name := sanitizeDownloadNameUncut(suggested, windows)
	name = finalizeFileName(name, windows)
	if partialDownloadName.MatchString(name) {
		name = "_" + name
	}
	return name
}

func sanitizeDownloadNameUncut(suggested string, windows bool) string {
	name := path.Base(strings.ReplaceAll(suggested, `\`, "/"))
	if name == "." || name == "/" {
		return ""
	}
	name = strings.TrimLeft(name, ".")
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (windows && strings.ContainsRune(windowsForbiddenRunes, r)) {
			return '_'
		}
		return r
	}, name)
	if windows {
		name = strings.TrimRight(name, ". ")
		if validate.IsReservedDeviceName(name) {
			name = "_" + name
		}
	}
	return name
}

// finalizeFileName caps name to maxFileNameBytes and re-enforces Windows
// trailing-dot/space and reserved-device rules plus no leading dot after cutting.
func finalizeFileName(name string, windows bool) string {
	name = cutFileName(name)
	if windows {
		name = strings.TrimRight(name, ". ")
		if validate.IsReservedDeviceName(name) {
			name = "_" + name
			if len(name) > maxFileNameBytes {
				name = strings.TrimRight(cutFileName(name), ". ")
			}
		}
	}
	return strings.TrimLeft(name, ".")
}

func splitShortExt(name string) (stem, ext string) {
	ext = filepath.Ext(name)
	if len(ext) > 16 {
		ext = ""
	}
	return name[:len(name)-len(ext)], ext
}

func appendFallbackExt(name, fallbackExt string) string {
	if fallbackExt == "" {
		return name
	}
	if !strings.HasPrefix(fallbackExt, ".") {
		fallbackExt = "." + fallbackExt
	}
	if len(fallbackExt) > 16 {
		return name
	}
	return name + fallbackExt
}

// deduplicateFileName returns name or appends " (N)" before any short
// extension while keeping the total byte length within maxFileNameBytes.
func deduplicateFileName(name string, isTaken func(candidate string) bool) string {
	if !isTaken(name) {
		return name
	}
	stem, ext := splitShortExt(name)
	for n := 1; ; n++ {
		suffix := fmt.Sprintf(" (%d)", n)
		trimmedStem := stem
		for len(trimmedStem)+len(suffix)+len(ext) > maxFileNameBytes && len(trimmedStem) > 0 {
			_, size := utf8.DecodeLastRuneInString(trimmedStem)
			trimmedStem = trimmedStem[:len(trimmedStem)-size]
		}
		candidate := trimmedStem + suffix + ext
		if !isTaken(candidate) {
			return candidate
		}
	}
}

// cutFileName shortens a name to maxFileNameBytes, and keeps its extension
// when the extension is short.
func cutFileName(name string) string {
	if len(name) <= maxFileNameBytes {
		return name
	}
	stem, ext := splitShortExt(name)
	for len(stem)+len(ext) > maxFileNameBytes {
		_, size := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-size]
	}
	return stem + ext
}

// ---- The file chooser ------------------------------------------------------------

// interceptFileChooserStep makes a page and each of its iframes report a file
// chooser (Page.fileChooserOpened) instead of opening one: a headless browser
// shows no chooser, so the page would wait for it for good.
var interceptFileChooserStep = cdpStep{cdppage.CommandSetInterceptFileChooserDialog, &cdppage.SetInterceptFileChooserDialogParams{Enabled: true}}

// onFileChooserOpened records a file chooser that an <input type=file>
// opened, with its accept attribute, as the page's open chooser. A chooser
// with no input element, which only a file system API opens, is not shown.
func (p *Page) onFileChooserOpened(sessionID string, ev cdppage.EventFileChooserOpened) {
	if ev.BackendNodeID == 0 {
		slog.Debug("browser: a file chooser with no input element", "page_id", p.id)
		return
	}
	p.s.mu.Lock()
	navigations := p.navigations
	p.s.mu.Unlock()
	accept := ""
	ctx, cancel := context.WithTimeout(p.ctx, pageCallTimeout)
	var desc cdpdom.DescribeNodeResult
	if err := p.callOn(ctx, sessionID, cdpdom.CommandDescribeNode, &cdpdom.DescribeNodeParams{BackendNodeID: ev.BackendNodeID}, &desc); err == nil && desc.Node != nil {
		accept = nodeAttribute(desc.Node, "accept")
	}
	var origin string
	if ev.FrameID != "" {
		// Use the chooser's effective origin. Its URL alone could identify
		// a site even when a sandbox gives the document an opaque origin.
		effective, _ := p.readEffectiveFrameOrigin(ctx, NodeRef{SessionID: sessionID, FrameID: ev.FrameID})
		if strings.HasPrefix(effective, "https://") || strings.HasPrefix(effective, "http://") {
			origin = effective
		}
	}
	cancel()
	chooser := &fileChooser{
		id:        randomID(),
		sessionID: sessionID,
		backend:   ev.BackendNodeID,
		multiple:  ev.Mode == cdppage.FileChooserOpenedModeSelectMultiple,
		accept:    accept,
		origin:    origin,
	}
	p.s.mu.Lock()
	if p.stopped || p.navigations != navigations {
		// The page left the document that opened the chooser.
		p.s.mu.Unlock()
		return
	}
	p.chooser = chooser
	p.s.mu.Unlock()
	p.s.changed()
}

func nodeAttribute(node *cdp.Node, name string) string {
	for i := 0; i+1 < len(node.Attributes); i += 2 {
		if strings.EqualFold(node.Attributes[i], name) {
			return node.Attributes[i+1]
		}
	}
	return ""
}

// ProvidedFilesResolver resolves additional files (such as Worker-local
// artifacts) lazily inside Session.ProvideFiles under s.actionMu, after
// controller, chooser, dialog, multiplicity, and metadata validation and
// before writing upload files to disk.
//
// inlineBytes is the combined byte size of req.GetFiles(), and reservedNames
// holds the lowercased names of all inline files and explicit artifact
// file_name overrides so derived names can deduplicate against them.
//
// Any error returned by resolve is returned unwrapped by ProvideFiles so the
// caller can preserve domain-specific error classification.
type ProvidedFilesResolver func(ctx context.Context, inlineBytes int64, reservedNames map[string]struct{}) ([]*leapmuxv1.BrowserProvidedFile, error)

// ProvideFiles gives the user's files to the open file chooser of the active
// page: it writes them under the chooser's own upload directory, sets them on
// the chooser's input, and clears the chooser. No file cancels the chooser.
// Only the user calls it, and only while the user controls.
//
// When resolve is non-nil, ProvideFiles invokes it under s.actionMu after
// verifying the controller, open chooser, dialog state, multiplicity, and
// metadata limits, appends the returned files to req.GetFiles(), validates the
// combined batch, and writes them to disk. Any error from resolve is returned
// unwrapped.
func (s *Session) ProvideFiles(ctx context.Context, req *leapmuxv1.ProvideBrowserFilesRequest, resolve ProvidedFilesResolver) error {
	if req.GetChooserId() == "" {
		return &ArgumentError{Message: "chooser_id is required"}
	}
	windows := goruntime.GOOS == "windows"
	inlineFiles := req.GetFiles()
	artifactFiles := req.GetArtifactFiles()
	if len(artifactFiles) > 0 && resolve == nil {
		return &ArgumentError{Message: "artifact_files require a resolver"}
	}
	explicitOverrides := make([]string, len(artifactFiles))
	for i, af := range artifactFiles {
		explicitOverrides[i] = af.GetFileName()
	}
	totalCount := len(inlineFiles) + len(artifactFiles)
	inlineBytes, reservedNames, err := checkProvidedFilesMeta(inlineFiles, explicitOverrides, totalCount, windows)
	if err != nil {
		return err
	}
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	s.mu.Lock()
	if s.controller != leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		s.mu.Unlock()
		return &RefusedError{Message: msgTakeControl}
	}
	p := s.readyPageLocked(s.active)
	var chooser *fileChooser
	if p != nil {
		chooser = p.chooser
	}
	if chooser == nil || chooser.id != req.GetChooserId() {
		s.mu.Unlock()
		return &ArgumentError{Message: fmt.Sprintf("the file chooser %q is not open on the active page", req.GetChooserId())}
	}
	if totalCount == 0 && resolve == nil {
		p.chooser = nil
		s.mu.Unlock()
		s.changed()
		return nil
	}
	if p.dialog != nil {
		s.mu.Unlock()
		return errDialogOpen
	}
	if !chooser.multiple && totalCount > 1 {
		s.mu.Unlock()
		return &ArgumentError{Message: "the page's file input takes one file"}
	}
	s.mu.Unlock()
	if s.m.cfg.Locate.DataDir == "" {
		return &UnavailableError{Reason: "this Worker has no data directory to keep uploads in"}
	}
	uploads, err := TabDir(s.m.cfg.Locate.DataDir, TabDirUploads, s.tabID)
	if err != nil {
		return err
	}
	dir, err := ChildDir(uploads, chooser.id)
	if err != nil {
		return err
	}
	files := inlineFiles
	if resolve != nil {
		extra, resolveErr := resolve(ctx, inlineBytes, reservedNames)
		if resolveErr != nil {
			return resolveErr
		}
		files = make([]*leapmuxv1.BrowserProvidedFile, 0, len(inlineFiles)+len(extra))
		files = append(files, inlineFiles...)
		files = append(files, extra...)
		if len(files) == 0 {
			s.mu.Lock()
			if p.chooser == chooser {
				p.chooser = nil
			}
			s.mu.Unlock()
			s.changed()
			return nil
		}
		if !chooser.multiple && len(files) > 1 {
			return &ArgumentError{Message: "the page's file input takes one file"}
		}
		if err := checkProvidedFiles(files, windows); err != nil {
			return err
		}
		// Re-check that the chooser survived while resolve read external bytes.
		s.mu.Lock()
		if s.controller != leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
			s.mu.Unlock()
			return &RefusedError{Message: msgTakeControl}
		}
		if p.stopped || p.chooser != chooser {
			s.mu.Unlock()
			return &ArgumentError{Message: fmt.Sprintf("the file chooser %q is not open on the active page", req.GetChooserId())}
		}
		if p.dialog != nil {
			s.mu.Unlock()
			return errDialogOpen
		}
		s.mu.Unlock()
	}
	paths, err := writeProvidedFiles(dir, files)
	if err != nil {
		return err
	}
	if err := p.callOn(ctx, chooser.sessionID, cdpdom.CommandSetFileInputFiles, &cdpdom.SetFileInputFilesParams{Files: paths, BackendNodeID: chooser.backend}, nil); err != nil {
		if errors.Is(err, errDialogOpen) {
			// The files reached the input and its change handler opened a dialog.
			s.mu.Lock()
			if p.chooser == chooser {
				p.chooser = nil
			}
			s.mu.Unlock()
			s.changed()
			return nil
		}
		var cdpErr *cdpconn.Error
		if errors.As(err, &cdpErr) {
			return &ActionError{Message: fmt.Sprintf("give the files to the page: %v", cdpErr)}
		}
		return fmt.Errorf("give the files to the page: %w", err)
	}
	s.mu.Lock()
	if p.chooser == chooser {
		p.chooser = nil
	}
	s.mu.Unlock()
	s.changed()
	return nil
}

// checkProvidedFiles applies the limits and the name rule to the files of a
// ProvideBrowserFiles. Two names that differ only in case count as one, as
// on macOS and Windows.
func checkProvidedFiles(files []*leapmuxv1.BrowserProvidedFile, windows bool) error {
	_, _, err := checkProvidedFilesMeta(files, nil, len(files), windows)
	return err
}

func checkProvidedFilesMeta(inlineFiles []*leapmuxv1.BrowserProvidedFile, explicitOverrides []string, totalCount int, windows bool) (int64, map[string]struct{}, error) {
	if totalCount > contracts.BrowserProvidedFilesMax {
		return 0, nil, &ArgumentError{Message: fmt.Sprintf("a file chooser takes at most %d files", contracts.BrowserProvidedFilesMax)}
	}
	var total int64
	seen := make(map[string]struct{}, len(inlineFiles)+len(explicitOverrides))
	registerName := func(name string) error {
		if err := checkProvidedFileName(name, windows); err != nil {
			return err
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			return &ArgumentError{Message: fmt.Sprintf("two files have the name %q", name)}
		}
		seen[key] = struct{}{}
		return nil
	}
	for _, f := range inlineFiles {
		if err := registerName(f.GetFileName()); err != nil {
			return 0, nil, err
		}
		total += int64(len(f.GetData()))
		if total > int64(contracts.BrowserProvidedBytesMax) {
			return 0, nil, &ArgumentError{Message: fmt.Sprintf("the files take more than %d MiB together", contracts.BrowserProvidedBytesMax>>20)}
		}
	}
	for _, override := range explicitOverrides {
		if override == "" {
			continue
		}
		if err := registerName(override); err != nil {
			return 0, nil, err
		}
	}
	return total, seen, nil
}

// SanitizeDerivedProvidedFileName turns an artifact's file_name or title into
// a valid base name for ProvideBrowserFiles. When fileName is non-empty, its
// path basename is extracted; otherwise title is sanitized with path separators
// replaced by underscores so titles such as "Auth/Login" keep both parts. When
// the sanitized name has no short extension (<= 16 bytes), fallbackExt is
// appended before capping the total length to maxFileNameBytes.
func SanitizeDerivedProvidedFileName(fileName, title, fallbackExt, fallbackBase string) string {
	return sanitizeDerivedProvidedFileName(fileName, title, fallbackExt, fallbackBase, goruntime.GOOS == "windows")
}

func sanitizeDerivedProvidedFileName(fileName, title, fallbackExt, fallbackBase string, windows bool) string {
	cleanFallback := sanitizeDownloadName(fallbackBase, windows)
	if cleanFallback == "" {
		cleanFallback = "artifact"
	}
	var name string
	if trimmed := strings.TrimSpace(fileName); trimmed != "" {
		name = strings.TrimSpace(sanitizeDownloadNameUncut(trimmed, windows))
	}
	if name == "" {
		if trimmed := strings.TrimSpace(title); trimmed != "" {
			// Replace path separators with underscores instead of discarding
			// prefixes via path.Base when deriving a file name from a title
			// (e.g. "Auth/Login" or "Auth / Login: v1").
			replaced := strings.NewReplacer("/", "_", `\`, "_").Replace(trimmed)
			name = strings.TrimSpace(sanitizeDownloadNameUncut(replaced, windows))
		}
	}
	if name == "" {
		name = cleanFallback
	}
	if _, ext := splitShortExt(name); ext == "" {
		name = appendFallbackExt(name, fallbackExt)
	}
	name = finalizeFileName(name, windows)
	if name == "" {
		name = cleanFallback
		if _, ext := splitShortExt(name); ext == "" {
			name = appendFallbackExt(name, fallbackExt)
		}
		name = finalizeFileName(name, windows)
	}
	if name == "" {
		name = cleanFallback
	}
	return name
}

// DeduplicateProvidedFileNames disambiguates case-insensitive collisions among
// derived artifact file names against existingNames (seeded with lowercase
// names from explicit files and explicit file_name overrides) and earlier
// derived files, preserving maxFileNameBytes.
func DeduplicateProvidedFileNames(derived []*leapmuxv1.BrowserProvidedFile, existingNames map[string]struct{}) {
	used := make(map[string]struct{}, len(existingNames)+len(derived))
	for k := range existingNames {
		used[strings.ToLower(k)] = struct{}{}
	}
	for _, f := range derived {
		if f == nil {
			continue
		}
		cand := deduplicateFileName(f.GetFileName(), func(candidate string) bool {
			_, exists := used[strings.ToLower(candidate)]
			return exists
		})
		used[strings.ToLower(cand)] = struct{}{}
		f.FileName = cand
	}
}

// checkProvidedFileName refuses a name that is not a base name: empty, with
// a separator, with a leading dot, with a NUL, or too long. On a Windows
// Worker it also refuses a name that Windows cannot store.
func checkProvidedFileName(name string, windows bool) error {
	problem := ""
	switch {
	case name == "":
		problem = "is empty"
	case strings.ContainsAny(name, `/\`):
		problem = "holds a path separator"
	case strings.HasPrefix(name, "."):
		problem = "starts with a dot"
	case strings.ContainsRune(name, 0):
		problem = "holds a NUL character"
	case len(name) > maxFileNameBytes:
		problem = fmt.Sprintf("is longer than %d bytes", maxFileNameBytes)
	case windows:
		problem = windowsNameProblem(name)
	}
	if problem != "" {
		return &ArgumentError{Message: fmt.Sprintf("the file name %q %s; give a base name", name, problem)}
	}
	return nil
}

// windowsNameProblem says why Windows cannot store a name, or "".
func windowsNameProblem(name string) string {
	for _, r := range name {
		switch {
		case r < 0x20:
			return "holds a control character"
		case strings.ContainsRune(windowsForbiddenRunes, r):
			return fmt.Sprintf("holds %q, which Windows does not allow", r)
		}
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return "ends with a dot or a space, which Windows drops"
	}
	if validate.IsReservedDeviceName(name) {
		return "is a device name that Windows reserves"
	}
	return ""
}

// writeProvidedFiles writes the files into dir, which it creates anew, and
// returns their paths. A failed write removes dir.
func writeProvidedFiles(dir string, files []*leapmuxv1.BrowserProvidedFile) (paths []string, err error) {
	// A chooser whose earlier provide failed may have left files.
	if err := os.RemoveAll(dir); err != nil {
		return nil, fmt.Errorf("clear the upload directory: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the upload directory: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	for _, f := range files {
		target := filepath.Join(dir, f.GetFileName())
		if err := writeNewFile(target, f.GetData()); err != nil {
			return nil, fmt.Errorf("write %s: %w", f.GetFileName(), err)
		}
		paths = append(paths, target)
	}
	return paths, nil
}

// writeNewFile writes data to a file that must not exist yet.
func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- the caller checked the base name
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	return errors.Join(writeErr, closeErr)
}
