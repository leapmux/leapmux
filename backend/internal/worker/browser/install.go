package browser

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/process"

	"github.com/leapmux/leapmux/internal/util/execfile"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/verifieddownload"
)

// PruneMode says what Install does with the other versions in its directory.
type PruneMode int

const (
	// PruneUnused deletes every other version whose executable no running
	// process uses. The Worker installs with it.
	PruneUnused PruneMode = iota + 1
	// PruneStale deletes every other version that no process uses and that
	// no install used for 7 days. The shared test cache installs with it, so
	// a concurrent run of another pin keeps its browser.
	PruneStale
	// PruneNone deletes nothing: `install --dir` writes into a directory that
	// the user chose.
	PruneNone
)

// InstallOptions configures Install.
type InstallOptions struct {
	// Dir holds one directory per installed version, named
	// <version>-<platform>. Install creates it when it is absent.
	Dir string
	// Pin selects the archive. Nil selects the embedded pin of this platform.
	Pin *Pin
	// HTTPClient downloads the archive. Nil selects a client with a
	// 30-minute timeout.
	HTTPClient *http.Client
	// OnProgress receives the download's percentage. Nil reports nothing.
	OnProgress func(percent int32)
	// Prune says what happens to the other versions. The zero value selects
	// PruneUnused.
	Prune PruneMode

	// Test seams. Nil selects the real behavior.
	runningExecutables func(context.Context) (map[string]bool, error)
	pruneRemoveAll     func(string) error
	now                func() time.Time
	maxExtractedBytes  int64
	writeExecutable    func(path string, perm os.FileMode, fill func(io.Writer) error) error
}

const (
	// installLockName is the cross-process lock of one install directory.
	installLockName = ".install.lock"
	// lastUsedName marks the time that an install last used a version, for
	// PruneStale.
	lastUsedName = ".last-used"
	// staleAfter is the age at which PruneStale deletes a version.
	staleAfter = 7 * 24 * time.Hour
	// maxExtractedBytes caps the total size of an extracted archive. Chrome
	// for Testing takes about 410 MiB.
	maxExtractedBytes = 2 << 30
	// stagingPrefix starts the name of every staging directory. The name is
	// specific to LeapMux, so that the sweep never touches a directory that
	// another program made.
	stagingPrefix = ".leapmux-chrome-staging-"
)

// stagingName matches exactly a staging directory of Install.
var stagingName = regexp.MustCompile(`^\.leapmux-chrome-staging-[a-z0-9]{16}$`)

// versionDirName matches a directory of an installed version.
var versionDirName = regexp.MustCompile(`^(\d+\.\d+\.\d+\.\d+)-([a-z0-9-]+)$`)

// InstallError is an install that failed. Message says what failed and how to
// recover, and identifies the platform.
type InstallError struct {
	Message string
	Err     error
}

func (e *InstallError) Error() string { return e.Message }
func (e *InstallError) Unwrap() error { return e.Err }

// Install puts the pinned Chrome for Testing into opts.Dir, unless it is
// there already, and returns its executable. It runs on the context that it
// is given, so the Worker gives it its own context, never a caller's: a
// caller that leaves does not stop a download.
//
// Its steps, in this order:
//  1. Take the cross-process lock <Dir>/.install.lock, held to the end.
//  2. Check again whether <version>-<platform> exists. Return a valid
//     install without a download, and write .last-used under PruneStale.
//     Refuse a path that exists without a valid install.
//  3. Remove every leftover staging directory of an interrupted install.
//  4. Create a new staging directory.
//  5. Download the archive into the staging directory, verified. A dropped
//     connection, a server error, or a body that ends early starts another
//     attempt, which resumes where the last one stopped (verifieddownload).
//  6. Extract the zip into the staging directory.
//  7. Rename the extracted tree to <version>-<platform> if the destination
//     is still absent.
//  8. Under PruneStale, write .last-used in it.
//  9. Prune the other versions as opts.Prune says.
//
// On every failure it removes its staging directory.
func Install(ctx context.Context, opts InstallOptions) (Executable, error) {
	pin, err := opts.pin()
	if err != nil {
		return Executable{}, err
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return Executable{}, fmt.Errorf("create the browser directory %s: %w", opts.Dir, err)
	}
	lockFile, err := filelock.Open(filepath.Join(opts.Dir, installLockName), false)
	if err != nil {
		return Executable{}, fmt.Errorf("open the browser install lock: %w", err)
	}
	defer func() { _ = lockFile.Close() }()
	if err := filelock.Lock(ctx, lockFile); err != nil {
		return Executable{}, fmt.Errorf("wait for another browser install: %w", err)
	}
	defer func() { _ = filelock.Unlock(lockFile) }()

	target := filepath.Join(opts.Dir, pin.Version+"-"+pin.Platform)
	if exe, ok := executableIn(target, pin.Platform); ok {
		if opts.Prune == PruneStale {
			opts.touchLastUsed(target)
		}
		return Executable{Path: exe, Version: pin.Version, Managed: true}, nil
	}
	if _, err := os.Lstat(target); err == nil {
		return Executable{}, fmt.Errorf("install Chrome for Testing into %s: the path already exists without a browser executable: %w", target, fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Executable{}, fmt.Errorf("inspect the Chrome for Testing install at %s: %w", target, err)
	}

	removeStagingDirs(opts.Dir)

	staging, err := createStagingDir(opts.Dir)
	if err != nil {
		return Executable{}, err
	}
	// The staging directory never outlives the install: after the rename it
	// holds only the downloaded archive.
	defer func() { _ = os.RemoveAll(staging) }()

	archive, err := verifieddownload.Fetch(ctx, opts.httpClient(), verifieddownload.Spec{URL: pin.URL, Size: pin.Size, SHA256: pin.SHA256}, staging, opts.OnProgress)
	if err != nil {
		return Executable{}, &InstallError{Message: fmt.Sprintf("download Chrome for Testing %s for %s: %v", pin.Version, pin.Platform, err), Err: err}
	}
	tree := filepath.Join(staging, "tree")
	extractErr := opts.extract(ctx, archive, tree)
	_ = archive.Close()
	if extractErr != nil {
		return Executable{}, &InstallError{Message: fmt.Sprintf("extract Chrome for Testing %s for %s: %v", pin.Version, pin.Platform, extractErr), Err: extractErr}
	}
	if _, ok := executableIn(tree, pin.Platform); !ok {
		return Executable{}, &InstallError{Message: fmt.Sprintf("the Chrome for Testing %s archive for %s holds no browser executable", pin.Version, pin.Platform)}
	}
	if err := ctx.Err(); err != nil {
		return Executable{}, err
	}
	if err := atomicfile.RenameNoReplace(tree, target); err != nil {
		return Executable{}, fmt.Errorf("install Chrome for Testing into %s: %w", target, err)
	}
	exe, _ := executableIn(target, pin.Platform)
	if opts.Prune == PruneStale {
		opts.touchLastUsed(target)
	}
	opts.prune(ctx, target)
	return Executable{Path: exe, Version: pin.Version, Managed: true}, nil
}

func (opts InstallOptions) pin() (Pin, error) {
	if opts.Pin != nil {
		return *opts.Pin, nil
	}
	// Chrome for Testing links against glibc, so a musl system such as
	// Alpine refuses here with its remedy, before a download that could
	// never run.
	pin, err := hostPinOrUnavailable()
	if err != nil {
		return Pin{}, &InstallError{Message: err.Error(), Err: err}
	}
	return pin, nil
}

func (opts InstallOptions) httpClient() *http.Client {
	if opts.HTTPClient != nil {
		return opts.HTTPClient
	}
	return &http.Client{Timeout: 30 * time.Minute}
}

func (opts InstallOptions) pruneRemove() func(string) error {
	if opts.pruneRemoveAll != nil {
		return opts.pruneRemoveAll
	}
	return os.RemoveAll
}

func (opts InstallOptions) clock() time.Time {
	if opts.now != nil {
		return opts.now()
	}
	return time.Now()
}

func (opts InstallOptions) touchLastUsed(dir string) {
	path := filepath.Join(dir, lastUsedName)
	now := opts.clock()
	if err := os.WriteFile(path, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o644); err != nil {
		slog.Warn("browser install: write .last-used failed", "path", path, "error", err)
		return
	}
	_ = os.Chtimes(path, now, now)
}

// randomID returns 16 lowercase letters and digits from crypto/rand. Staging
// directories, recordings, and downloads use it, so every generated id
// matches one pattern.
func randomID() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// crypto/rand never fails on a supported platform.
		panic(fmt.Sprintf("crypto/rand: %v", err))
	}
	name := make([]byte, len(raw))
	for i, b := range raw {
		name[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(name)
}

// createStagingDir creates a staging directory whose name matches stagingName.
func createStagingDir(dir string) (string, error) {
	for range 10 {
		path := filepath.Join(dir, stagingPrefix+randomID())
		err := os.Mkdir(path, 0o700)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("create a staging directory: %w", err)
		}
	}
	return "", errors.New("create a staging directory: every name was taken")
}

// removeStagingDirs removes every directory in dir whose name matches
// stagingName exactly. Nothing else in dir is touched.
func removeStagingDirs(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() && stagingName.MatchString(entry.Name()) {
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				slog.Warn("browser install: remove a leftover staging directory failed", "dir", entry.Name(), "error", err)
			}
		}
	}
}

// executableIn returns the browser executable inside an installed or
// extracted tree, read from the tree itself.
func executableIn(dir, platform string) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		sub := filepath.Join(dir, entry.Name())
		switch {
		case strings.HasPrefix(platform, "mac-"):
			subEntries, err := os.ReadDir(sub)
			if err != nil {
				continue
			}
			for _, se := range subEntries {
				if !strings.HasSuffix(se.Name(), ".app") {
					continue
				}
				candidate := filepath.Join(sub, se.Name(), "Contents", "MacOS", "Google Chrome for Testing")
				if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
					return candidate, true
				}
			}
		case strings.HasPrefix(platform, "win"):
			candidate := filepath.Join(sub, "chrome.exe")
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
				return candidate, true
			}
		default:
			candidate := filepath.Join(sub, "chrome")
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
				return candidate, true
			}
		}
	}
	return "", false
}

// extract writes every entry of the zip in archive into dest. It refuses an
// entry whose path, or whose symbolic link, escapes dest, and a total above
// the cap. It writes each executable entry with execfile.CreateExclusive,
// because on Linux a child that a parallel fork starts can inherit an open
// write descriptor, and the first start of the browser then fails with "text
// file busy".
func (opts InstallOptions) extract(ctx context.Context, archive *os.File, dest string) error {
	info, err := archive.Stat()
	if err != nil {
		return err
	}
	reader, err := zip.NewReader(archive, info.Size())
	if err != nil {
		return fmt.Errorf("read the archive: %w", err)
	}
	limit := opts.maxExtractedBytes
	if limit <= 0 {
		limit = maxExtractedBytes
	}
	writeExecutable := opts.writeExecutable
	if writeExecutable == nil {
		writeExecutable = execfile.CreateExclusive
	}
	if err := os.Mkdir(dest, 0o755); err != nil {
		return err
	}
	var total int64
	var links []*zip.File
	for _, entry := range reader.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		path, err := entryPath(dest, entry.Name)
		if err != nil {
			return err
		}
		mode := entry.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
			continue
		case mode&fs.ModeSymlink != 0:
			links = append(links, entry)
			continue
		case !mode.IsRegular():
			return fmt.Errorf("the archive entry %q is not a file, a directory, or a link", entry.Name)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		remaining := limit - total
		written, err := writeEntry(ctx, entry, path, remaining, writeExecutable)
		if err != nil {
			return err
		}
		total += written
	}
	var createdLinks []string
	for _, entry := range links {
		if err := ctx.Err(); err != nil {
			return err
		}
		linkPath, err := extractLink(dest, entry)
		if err != nil {
			return err
		}
		createdLinks = append(createdLinks, linkPath)
	}
	if len(createdLinks) > 0 {
		if err := verifyLinksWithinRoot(dest, createdLinks); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// errTooLarge is an archive whose extracted size passes the cap.
var errTooLarge = errors.New("the archive is larger than the extraction cap")

func writeEntry(ctx context.Context, entry *zip.File, path string, remaining int64, writeExecutable func(string, os.FileMode, func(io.Writer) error) error) (int64, error) {
	if remaining < 0 || entry.UncompressedSize64 > uint64(remaining) {
		return 0, errTooLarge
	}
	src, err := entry.Open()
	if err != nil {
		return 0, fmt.Errorf("open the archive entry %q: %w", entry.Name, err)
	}
	defer func() { _ = src.Close() }()
	var written int64
	fill := func(w io.Writer) error {
		n, err := io.Copy(w, io.LimitReader(extractionReader{ctx: ctx, src: src}, remaining+1))
		written = n
		if err != nil {
			return err
		}
		if n > remaining {
			return errTooLarge
		}
		return nil
	}
	if entry.Mode()&0o111 != 0 {
		err = writeExecutable(path, 0o755, fill)
	} else {
		err = createFile(path, 0o644, fill)
	}
	if err != nil {
		return 0, fmt.Errorf("write %q: %w", entry.Name, err)
	}
	return written, nil
}

// extractionReader checks for cancellation between reads of a ZIP entry.
type extractionReader struct {
	ctx context.Context
	src io.Reader
}

func (r extractionReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(buf)
}

func createFile(path string, perm os.FileMode, fill func(io.Writer) error) (err error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	return fill(file)
}

// entryPath joins a zip entry name into dest, and refuses a name that is
// absolute or that escapes dest.
func entryPath(dest, name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if filepath.IsAbs(clean) || filepath.VolumeName(clean) != "" || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("the archive entry %q escapes the install directory", name)
	}
	return filepath.Join(dest, clean), nil
}

const (
	maxSymlinkTargetBytes = 4096
	maxSymlinkHops        = 40
)

// extractLink creates a symbolic link entry (the macOS app bundle holds
// them). Its parent path must traverse no symlink and its target must stay
// inside dest.
func extractLink(dest string, entry *zip.File) (string, error) {
	path, err := entryPath(dest, entry.Name)
	if err != nil {
		return "", err
	}
	src, err := entry.Open()
	if err != nil {
		return "", err
	}
	target, err := io.ReadAll(io.LimitReader(src, maxSymlinkTargetBytes+1))
	_ = src.Close()
	if err != nil {
		return "", err
	}
	if len(target) > maxSymlinkTargetBytes {
		return "", fmt.Errorf("the archive link %q target is longer than %d bytes", entry.Name, maxSymlinkTargetBytes)
	}
	link := string(target)
	if filepath.IsAbs(link) || strings.HasPrefix(link, "/") || strings.HasPrefix(link, `\`) || hasVolumePrefix(link) {
		return "", fmt.Errorf("the archive link %q escapes the install directory: it points at an absolute path", entry.Name)
	}
	resolved := filepath.Join(filepath.Dir(path), filepath.FromSlash(link))
	rel, err := filepath.Rel(dest, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("the archive link %q escapes the install directory", entry.Name)
	}
	if err := ensureNoSymlinkAncestor(dest, filepath.Dir(path), entry.Name); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.Symlink(link, path); err != nil {
		return "", err
	}
	return path, nil
}

// ensureNoSymlinkAncestor rejects any existing symlink component between dest
// and parent so a symlink entry cannot be written through an earlier symlink.
func ensureNoSymlinkAncestor(dest, parent, entryName string) error {
	rel, err := filepath.Rel(dest, parent)
	if err != nil || rel == "." {
		return nil
	}
	cur := dest
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("the archive link %q escapes the install directory through a symlink parent", entryName)
		}
	}
	return nil
}

// verifyLinksWithinRoot resolves every extracted symlink chain component by
// component and rejects any link whose chain escapes dest or loops.
func verifyLinksWithinRoot(dest string, linkPaths []string) error {
	destReal, err := filepath.EvalSymlinks(dest)
	if err != nil {
		return err
	}
	destReal = filepath.Clean(destReal)
	for _, linkPath := range linkPaths {
		rel, err := filepath.Rel(dest, linkPath)
		if err != nil {
			return err
		}
		if err := resolveLinkWithinRoot(destReal, filepath.Join(destReal, rel), rel); err != nil {
			return err
		}
	}
	return nil
}

func resolveLinkWithinRoot(rootReal, linkReal, entryName string) error {
	target, err := os.Readlink(linkReal)
	if err != nil {
		return err
	}
	cur := filepath.Dir(linkReal)
	parts := splitSlashComponents(target)
	hops := 1
	for len(parts) > 0 {
		part := parts[0]
		parts = parts[1:]
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			if cur == rootReal {
				return fmt.Errorf("the archive link %q escapes the install directory", entryName)
			}
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		info, err := os.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			cur = next
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			hops++
			if hops > maxSymlinkHops {
				return fmt.Errorf("the archive link %q escapes the install directory: too many symbolic links", entryName)
			}
			nested, err := os.Readlink(next)
			if err != nil {
				return err
			}
			if filepath.IsAbs(nested) || strings.HasPrefix(nested, "/") || strings.HasPrefix(nested, `\`) || hasVolumePrefix(nested) {
				return fmt.Errorf("the archive link %q escapes the install directory: it points at an absolute path", entryName)
			}
			parts = append(splitSlashComponents(nested), parts...)
			continue
		}
		cur = next
	}
	if cur != rootReal && !strings.HasPrefix(cur, rootReal+string(filepath.Separator)) {
		return fmt.Errorf("the archive link %q escapes the install directory", entryName)
	}
	return nil
}

func splitSlashComponents(target string) []string {
	return strings.Split(filepath.ToSlash(target), "/")
}

// otherVersions lists the directories in dir, other than keep, whose name is
// a four-part version, '-', and a platform of the pin file, and that hold that
// platform's executable. Nothing else in dir counts as a version.
func otherVersions(dir, keep string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	known := knownPlatforms()
	var out []string
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if !entry.IsDir() || path == keep {
			continue
		}
		match := versionDirName.FindStringSubmatch(entry.Name())
		if match == nil || !known[match[2]] {
			continue
		}
		if _, ok := executableIn(path, match[2]); !ok {
			continue
		}
		out = append(out, path)
	}
	return out
}

func knownPlatforms() map[string]bool {
	known := make(map[string]bool, len(cftPlatforms))
	for _, name := range cftPlatforms {
		known[name] = true
	}
	return known
}

// prune deletes the other versions as opts.Prune says. A deletion first
// renames the directory to the staging pattern, so a removal that stops
// midway leaves a directory that a later install's sweep finishes removing.
func (opts InstallOptions) prune(ctx context.Context, keep string) {
	if opts.Prune == PruneNone {
		return
	}
	candidates := otherVersions(opts.Dir, keep)
	if len(candidates) == 0 {
		return
	}
	running := opts.runningExecutables
	if running == nil {
		running = runningExecutables
	}
	inUseRaw, err := running(ctx)
	if err != nil {
		slog.Warn("browser install: list the running processes failed; keeping every other version", "error", err)
		return
	}
	inUse := make(map[string]bool, len(inUseRaw))
	for exe, active := range inUseRaw {
		if active {
			inUse[normalizeExecutablePath(exe)] = true
		}
	}
	for _, dir := range candidates {
		match := versionDirName.FindStringSubmatch(filepath.Base(dir))
		exe, _ := executableIn(dir, match[2])
		if inUse[normalizeExecutablePath(exe)] {
			continue
		}
		if opts.Prune == PruneStale && !opts.stale(dir) {
			continue
		}
		staging := filepath.Join(opts.Dir, stagingPrefix+randomID())
		if err := os.Rename(dir, staging); err != nil {
			slog.Warn("browser install: prune failed", "dir", dir, "error", err)
			continue
		}
		if err := opts.pruneRemove()(staging); err != nil {
			slog.Warn("browser install: prune left a directory for the next install", "dir", staging, "error", err)
		}
	}
}

func (opts InstallOptions) stale(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, lastUsedName))
	if err != nil {
		info, err = os.Stat(dir)
		if err != nil {
			return false
		}
	}
	return opts.clock().Sub(info.ModTime()) > staleAfter
}

func hasVolumePrefix(path string) bool {
	if filepath.VolumeName(path) != "" {
		return true
	}
	return len(path) >= 2 && path[1] == ':' && ((path[0] >= 'a' && path[0] <= 'z') || (path[0] >= 'A' && path[0] <= 'Z'))
}

func normalizeExecutablePath(path string) string {
	return normalizeExecutablePathForOS(path, runtime.GOOS)
}

func normalizeExecutablePathForOS(path, goos string) string {
	path = pathutil.Canonicalize(path)
	if goos == "windows" {
		path = strings.ToLower(path)
	}
	return path
}

// runningExecutables lists the executable paths of the running processes.
func runningExecutables(ctx context.Context) (map[string]bool, error) {
	processes, err := process.ProcessesWithContext(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range processes {
		exe, err := p.ExeWithContext(ctx)
		if err != nil || exe == "" {
			continue
		}
		out[normalizeExecutablePath(exe)] = true
	}
	return out, nil
}
