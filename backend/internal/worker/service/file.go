package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
)

// maxDirEntries is the maximum number of entries returned by ListDirectory.
// Larger directories are truncated to avoid slow transfers and unusable UIs.
const maxDirEntries = 256

// payloadBudget is the largest response body this sender accepts: the tighter
// of the worker's configured max_message_size and the channel's negotiated
// payload budget (min(hub, worker)) when the writer is channel-backed.
//
// A response above it is one the receiver refuses, and on the unary path that
// refusal surfaces as ResourceExhausted. Three handlers here spend it, for
// different reasons: ReadFile and ReadGitFile clamp what a caller may ASK for
// (readLimit), and ListDirectory stops adding listings to a chain before the
// reply outgrows it.
func (svc *Service) payloadBudget(sender channel.ResponseWriter) int64 {
	configured := channelwire.ResolveMaxMessageSize(svc.MaxMessageSize)
	if sender != nil {
		if n := sender.MaxPayloadBudget(); n > 0 && n < configured {
			return int64(n)
		}
	}
	return int64(configured)
}

// readLimit resolves the limit of a ReadFile or a ReadGitFile request to the
// most bytes that the read returns. A limit of zero or less reads the default,
// contracts.FileReadLimitBytes.
//
// No read returns more than the payload budget of the sender. The limit comes
// straight off the request, and the handler allocates a buffer of that size,
// so an uncapped limit lets one request choose how much memory the worker
// reserves, up to gigabytes. A response above the budget is also one that the
// channel refuses, and sendInnerResponse can answer it only with
// ResourceExhausted. Cutting the read is the useful answer: the response
// carries total_size, so the caller sees the cut, and a ReadFile caller reads
// the rest with offset. The stdout scanners of the agents hold themselves to
// the same producer ceiling.
func (svc *Service) readLimit(requested int64, sender channel.ResponseWriter) int64 {
	return min(requestedReadLimit(requested), svc.payloadBudget(sender))
}

func requestedReadLimit(limit int64) int64 {
	if limit <= 0 {
		return contracts.FileReadLimitBytes
	}
	return limit
}

// registerFileHandlers registers handlers for file operations on the local filesystem.
func registerFileHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerFileServiceListFilesystemRootsProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, _ *leapmuxv1.ListFilesystemRootsRequest, sender channel.ResponseWriter) {
		// No path to sanitize and no directory to read, so there is nothing
		// here that can fail: the roots are a property of the host, and both
		// seams guarantee at least one.
		sendProtoResponse(sender, &leapmuxv1.ListFilesystemRootsResponse{
			Roots: pathutil.FilesystemRoots(),
		})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerFileServiceListDirectoryProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListDirectoryRequest, sender channel.ResponseWriter) {
		dirPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		// Resolve symlinks so paths are consistent (e.g. /var → /private/var on macOS).
		dirPath = pathutil.Canonicalize(dirPath)

		// from_root is validated HERE, not inside chainDirs, so one rejection
		// class carries one status code: a path this worker refuses to accept
		// is PermissionDenied whichever field carried it. What chainDirs
		// reports is the relationship between the two paths, and that is a
		// genuine InvalidArgument -- the caller can fix it.
		fromRoot := r.GetFromRoot()
		if fromRoot != "" {
			fromRoot, err = validate.ResolveLiteralPath(fromRoot, svc.HomeDir)
			if err != nil {
				sendPermissionDenied(sender, "access denied")
				return
			}
			fromRoot = pathutil.Canonicalize(fromRoot)
		}

		dirs, err := chainDirs(dirPath, fromRoot)
		if err != nil {
			sendInvalidArgument(sender, err.Error())
			return
		}

		listings, unreadable, err := listChain(ctx, dirs, svc.payloadBudget(sender), r.GetMaxDepth(), r.GetDirsOnly())
		if err != nil {
			// A cancelled session is not a failure to report: the caller is gone,
			// so an error response only queues bytes nobody reads.
			if ctx.Err() != nil {
				return
			}
			// dirs[0] is the directory that failed, because listChain returns an
			// error only for the outermost one.
			slog.Error("failed to list directory", "path", dirs[0], "error", err)
			sendInternalError(sender, "failed to list directory")
			return
		}

		sendProtoResponse(sender, &leapmuxv1.ListDirectoryResponse{
			Listings:   listings,
			Unreadable: unreadable,
		})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerFileServiceReadFileProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.ReadFileRequest, sender channel.ResponseWriter) {
		filePath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		prefix := r.GetPreviewPrefixBytes()
		if prefix < 0 || prefix > contracts.FileReadLimitBytes || (prefix > 0 && !r.GetIncludePreviewDigest()) {
			sendInvalidArgument(sender, "invalid file preview prefix length")
			return
		}
		regular := r.GetIncludePreviewDigest() || r.GetRequireRegularFile()
		var f *os.File
		if regular {
			f, err = os.OpenFile(filePath, previewReadFlags, 0)
		} else {
			f, err = os.Open(filePath)
		}
		if err != nil {
			// Some platforms reject sockets before we can inspect the descriptor.
			if regular && !errors.Is(err, fs.ErrPermission) && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				if info, statErr := os.Stat(filePath); statErr == nil && !info.Mode().IsRegular() {
					sendInvalidArgument(sender, "file preview requires a regular file")
					return
				}
			}
			sendReadFileError(sender, "failed to open file", err)
			return
		}
		defer func() { _ = f.Close() }()

		info, err := f.Stat()
		if err != nil {
			sendReadFileError(sender, "failed to stat file", err)
			return
		}

		if info.IsDir() {
			sendInvalidArgument(sender, "path is a directory")
			return
		}

		if regular && !info.Mode().IsRegular() {
			sendInvalidArgument(sender, "file preview requires a regular file")
			return
		}
		totalSize := info.Size()

		offset := r.GetOffset()
		limit := svc.readLimit(r.GetLimit(), sender)
		// Return metadata alone for an oversize file. Verified previews can
		// continue on a smaller channel, so use the caller's original limit.
		window := limit
		if r.GetIncludePreviewDigest() {
			window = requestedReadLimit(r.GetLimit())
		}
		if r.GetMetaOnlyIfTruncated() && offset < totalSize-window {
			sendProtoResponse(sender, &leapmuxv1.ReadFileResponse{
				Path:      filePath,
				TotalSize: totalSize,
				ModTime:   formatModTime(info.ModTime()),
			})
			return
		}
		if r.GetIncludePreviewDigest() {
			sendFilePreviewSnapshot(sender, f, info, filePath, offset, limit, prefix)
			return
		}

		if offset > 0 {
			if _, err := f.Seek(offset, io.SeekStart); err != nil {
				sendReadFileError(sender, "failed to seek file", err)
				return
			}
		}

		buf := make([]byte, limit)
		n, err := io.ReadFull(f, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			sendReadFileError(sender, "failed to read file", err)
			return
		}

		sendProtoResponse(sender, &leapmuxv1.ReadFileResponse{
			Path:      filePath,
			Content:   buf[:n],
			TotalSize: totalSize,
			ModTime:   formatModTime(info.ModTime()),
		})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerFileServiceStatFileProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.StatFileRequest, sender channel.ResponseWriter) {
		filePath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
		if err != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}

		info, err := os.Stat(filePath)
		if err != nil {
			if errors.Is(err, syscall.ENOTDIR) {
				sendNotFoundError(sender, "file not found")
				return
			}
			sendFileError(sender, "failed to stat file", filePath, err)
			return
		}

		if r.GetRequireRegularFile() && !info.Mode().IsRegular() {
			sendInvalidArgument(sender, "file preview requires a regular file")
			return
		}
		sendProtoResponse(sender, &leapmuxv1.StatFileResponse{
			Info:          fileInfoToProto(info, filePath),
			CanonicalPath: pathutil.Canonicalize(filePath),
		})
	})

	registerFileSearchHandlers(d, svc)
}

func sendFilePreviewSnapshot(sender channel.ResponseWriter, file fs.File, info fs.FileInfo, path string, offset, limit, prefix int64) {
	response := &leapmuxv1.ReadFileResponse{Path: path, TotalSize: info.Size(), ModTime: formatModTime(info.ModTime())}
	length := info.Size()
	if prefix > 0 {
		// Linux procfs and sysfs files can report zero or a page size for
		// readable text. Read up to the prefix limit even for a small file.
		length = prefix
	} else if length > contracts.MaxArtifactMarkupBytes {
		sendProtoResponse(sender, response)
		return
	}
	// Hash the selected bytes once. A one-byte probe needs only the range
	// it returns and a small buffer, even for a complete HTML snapshot.
	start := min(max(offset, 0), length)
	end := start + min(limit, length-start)
	digest := sha256.New()
	data := make([]byte, 0, min(end-start, max(0, info.Size()-start)))
	buf := make([]byte, min(length, 32*1024))
	var read int64
	for read < length {
		n, err := io.ReadFull(file, buf[:min(int64(len(buf)), length-read)])
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			sendReadFileError(sender, "failed to read file", err)
			return
		}
		_, _ = digest.Write(buf[:n])
		next := read + int64(n)
		if from, to := max(start, read), min(end, next); from < to {
			data = append(data, buf[from-read:to-read]...)
		}
		read = next
		if err != nil {
			break
		}
	}
	current, err := file.Stat()
	if err != nil {
		sendReadFileError(sender, "failed to stat file", err)
		return
	}
	if (prefix == 0 && read != length) || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		_ = sender.SendError(int32(codes.Aborted), "the file changed while it was read")
		return
	}
	if read < length || read > info.Size() {
		response.TotalSize = read
	}
	response.Content = data
	response.PreviewSha256 = digest.Sum(nil)
	sendProtoResponse(sender, response)
}

// sendReadFileError maps a filesystem error and logs only its operation and status.
func sendReadFileError(sender channel.ResponseWriter, operation string, err error) {
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		sendNotFoundError(sender, "file not found")
	case errors.Is(err, fs.ErrPermission):
		sendPermissionDenied(sender, "permission denied")
	default:
		slog.Error("file read failed", "method", leapmuxv1connect.WorkerFileServiceReadFileProcedure,
			"status", codes.Internal)
		sendInternalError(sender, operation)
	}
}

// sendFileError maps a filesystem open or stat error to its RPC error response.
func sendFileError(sender channel.ResponseWriter, op, filePath string, err error) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		sendNotFoundError(sender, "file not found")
	case errors.Is(err, fs.ErrPermission):
		sendPermissionDenied(sender, "permission denied")
	default:
		slog.Error(op, "path", filePath, "error", err)
		sendInternalError(sender, op)
	}
}

// modTimeLayout is the layout every modification time on the wire uses.
//
// RFC3339 with a FIXED-WIDTH nanosecond field. Two properties matter, and both
// break if someone substitutes a stock layout:
//
//   - time.RFC3339 truncates to whole seconds. A formatter or a codemod writes
//     many files inside one second, and the sidebar's "Newest first" order then
//     ties them all and falls back to the name -- which is the alphabetical
//     order the user chose a time order to escape.
//   - time.RFC3339Nano TRIMS trailing zeros, so the width varies. The frontend
//     comparator compares these strings LEXICOGRAPHICALLY instead of parsing
//     them, which is only chronological while the width is constant. The
//     literal ".000000000" forces all nine digits; UTC renders the offset as a
//     one-character "Z", so every value is exactly 30 characters.
//
// time.Parse(time.RFC3339, …) accepts the fractional part, so this stays
// readable by any RFC3339 consumer.
const modTimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// formatModTime renders a modification time in modTimeLayout, in UTC.
func formatModTime(t time.Time) string {
	return t.UTC().Format(modTimeLayout)
}

// maxChainListings caps how many directories one ListDirectory request walks.
//
// A cheap O(1) guard against a pathological path, sitting in front of the
// payload budget that does the real limiting. 64 levels is already past any
// usable directory depth, so a chain that hits this is a bug or an attack, not
// a user.
const maxChainListings = 64

// chainDirs returns the directories one ListDirectory request must list,
// outermost first.
//
// With no fromRoot that is dirPath alone, which is the whole request. With one
// it is every directory from fromRoot down to dirPath, so a tree rooted at "/"
// can reveal a deep selection in one round trip instead of one per level.
//
// BOTH paths must already be sanitized and canonicalized, by the same pair of
// calls: a symlinked ancestor -- /tmp on macOS, which resolves to /private/tmp
// -- must reach the containment test in the same spelling as its descendant,
// or a textual comparison rejects a real ancestor.
//
// A dirPath that is not a directory ends the chain at its parent, so revealing
// a FILE costs one request too. That rule applies only to the chain form: with
// no fromRoot the caller asked to list a file, and listDirectory reports that
// as the error it is.
func chainDirs(dirPath, root string) ([]string, error) {
	if root == "" {
		return []string{dirPath}, nil
	}

	if !pathutil.HasPathPrefix(dirPath, root) {
		return nil, fmt.Errorf("from_root %q is not an ancestor of %q", root, dirPath)
	}

	// Drop a trailing non-directory, so the chain ends at the deepest
	// directory the caller gave. os.Stat, not the dir entry: dirPath may be a
	// symlink to a directory, and that is a directory to every other part of
	// this file.
	tail := dirPath
	if info, err := os.Stat(tail); err == nil && !info.IsDir() {
		tail = filepath.Dir(tail)
		// The parent can fall outside the root only when dirPath WAS the
		// root and the root is not a directory. Nothing to list then.
		if !pathutil.HasPathPrefix(tail, root) {
			return nil, fmt.Errorf("from_root %q is not a directory", root)
		}
	}

	// Walk up from the tail, then reverse: filepath.Dir is the one operation
	// that is correct for every root spelling ("/", "C:\\", "\\\\srv\\share\\"),
	// because it stops at the volume rather than one segment past it.
	//
	// The walk itself has no limit because it costs only string operations and
	// the OS already limits how many components a path can hold. The cap below
	// limits what is expensive: one directory read per surviving entry.
	dirs := []string{tail}
	for cur := tail; !pathutil.SamePath(cur, root); {
		parent := filepath.Dir(cur)
		if parent == cur {
			break // At a root already; Dir is idempotent there.
		}
		dirs = append(dirs, parent)
		cur = parent
	}
	slices.Reverse(dirs)

	// Truncate AFTER the reverse, so the cap drops the deepest levels and
	// keeps the outermost. A caller renders its tree from the root down, and a
	// chain missing its root renders nothing at all; a chain missing its tail
	// just leaves the caller the levels it already knows how to fetch.
	if len(dirs) > maxChainListings {
		dirs = dirs[:maxChainListings]
	}
	return dirs, nil
}

// unreadableReason turns a listDirectory failure into a short fixed phrase a
// person can read.
//
// Never err.Error(): the operating system's own message carries the path, the
// errno spelling and the syscall name, all of which differ per platform and
// none of which a caller needs. The path is already in the response.
func unreadableReason(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	case errors.Is(err, fs.ErrNotExist):
		return "no such directory"
	default:
		return "cannot be read"
	}
}

// listChain lists every directory in dirs, outermost first, and stops before
// the reply outgrows budget.
//
// It returns an error only when the OUTERMOST directory fails, which is the
// request's failure. With no from_root that is the directory the caller asked
// about. With one it is from_root, and the chain has to start there: the
// caller keys the first listing to the root it asked for, so a chain that
// skips its own root mounts every remaining listing under the wrong path.
//
// A deeper failure only shortens the chain, which the response already allows:
// a directory the caller cannot read is one it would have discovered on its
// own next request.
//
// A cancelled ctx returns ctx.Err() and no listing, because the caller is
// already gone.
//
// The second return value names the directory a READ failure stopped the chain
// at, so the caller can say why that row will not open. It stays nil when the
// chain is complete and when a cap cut it, because neither is a failure.
func listChain(ctx context.Context, dirs []string, budget int64, maxDepth int32, dirsOnly bool) ([]*leapmuxv1.DirectoryListing, *leapmuxv1.UnreadableDirectory, error) {
	listings := make([]*leapmuxv1.DirectoryListing, 0, len(dirs))
	var used int64
	for _, dir := range dirs {
		// One chain request performs up to maxChainListings directory walks,
		// each with its own ReadDir and up to maxDirEntries Stat calls. The
		// caller may be gone well before the last one, and the session context
		// is cancelled when the channel closes.
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}

		entries, truncated, totalEntries, err := listDirectory(dir, dir, maxDepth, 0, dirsOnly)
		if err != nil {
			if len(listings) == 0 {
				return nil, nil, err
			}
			return listings, &leapmuxv1.UnreadableDirectory{
				Path:   dir,
				Reason: unreadableReason(err),
			}, nil
		}

		listing := &leapmuxv1.DirectoryListing{
			Path:         dir,
			Entries:      entries,
			Truncated:    truncated,
			TotalEntries: int32(totalEntries),
		}
		// Stop before the response outgrows what the channel accepts, rather
		// than after. A chain of deep directories listed with dirs_only=false
		// carries up to maxDirEntries FileInfos per level, and a response above
		// the negotiated budget comes back to the caller as ResourceExhausted
		// -- losing the levels it could have had. The first listing is always
		// kept, because a response with no listing at all is not an answer.
		//
		// proto.Size walks the whole message, so it runs only where its answer
		// is read: never for the first listing, and therefore never at all on
		// the single-directory path that every ordinary tree click takes.
		if len(listings) > 0 {
			size := int64(proto.Size(listing))
			if used+size > budget {
				break
			}
			used += size
		}
		listings = append(listings, listing)
	}
	return listings, nil, nil
}

// fileInfoToProto converts an os.FileInfo into a protobuf FileInfo.
func fileInfoToProto(info os.FileInfo, absPath string) *leapmuxv1.FileInfo {
	return &leapmuxv1.FileInfo{
		Name:        info.Name(),
		Path:        absPath,
		IsDir:       info.IsDir(),
		Size:        info.Size(),
		ModTime:     formatModTime(info.ModTime()),
		Permissions: fmt.Sprintf("%04o", info.Mode().Perm()),
		Hidden:      isHidden(absPath, info.Name()),
	}
}

// isDirEntry reports whether de is a directory or a symlink to a directory
// under parentDir. It follows symlinks, unlike de.IsDir().
func isDirEntry(de os.DirEntry, parentDir string) bool {
	if de.IsDir() {
		return true
	}
	if de.Type()&os.ModeSymlink == 0 {
		return false
	}
	info, err := os.Stat(filepath.Join(parentDir, de.Name()))
	return err == nil && info.IsDir()
}

// sortableDirEntry carries the two values the listing order needs, computed
// once per entry. Both are expensive to derive in a comparator: isDirEntry
// runs os.Stat for a symlink, and strings.ToLower allocates.
type sortableDirEntry struct {
	de        os.DirEntry
	isDir     bool
	lowerName string
}

// listDirectory reads directory entries, sorts them (directories first, then
// alphabetically), truncates to maxDirEntries, and optionally merges
// single-child directories. The third return value is how many entries the
// directory held BEFORE truncation, so the caller can report the size of what
// it is not showing.
//
// Symlink resolution happens exactly once per entry, before the sort, and the
// os.Stat that builds each returned FileInfo happens only after truncation, so
// we never stat an entry that will be discarded.
func listDirectory(dirPath, basePath string, maxDepth int32, currentDepth int32, dirsOnly bool) ([]*leapmuxv1.FileInfo, bool, int, error) {
	dirEntries, err := os.ReadDir(dirPath)
	if err != nil {
		return nil, false, 0, err
	}

	// One pass computes the sort keys and applies the dirs-only filter, so
	// isDirEntry runs N times rather than once per comparison. It resolves a
	// symlink with os.Stat, and a comparator would repeat that O(N log N)
	// times for a directory of symlinks.
	//
	// The dirs-only filter MUST stay here, before the sort and the truncation
	// below, so that maxDirEntries counts only directories. Move it after the
	// truncation and a directory that holds 256 files plus one subdirectory
	// returns no subdirectory at all to the picker.
	decorated := make([]sortableDirEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		isDir := isDirEntry(de, dirPath)
		if dirsOnly && !isDir {
			continue
		}
		decorated = append(decorated, sortableDirEntry{
			de:        de,
			isDir:     isDir,
			lowerName: strings.ToLower(de.Name()),
		})
	}

	slices.SortFunc(decorated, func(a, b sortableDirEntry) int {
		if a.isDir != b.isDir {
			if a.isDir {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.lowerName, b.lowerName)
	})

	// Counted before the slice below, and after the dirs-only filter, so it
	// describes the same population the entries come from.
	totalEntries := len(decorated)
	// Truncate before stat-ing to avoid unnecessary syscalls.
	truncated := totalEntries > maxDirEntries
	if truncated {
		decorated = decorated[:maxDirEntries]
	}

	var entries []*leapmuxv1.FileInfo
	for _, sde := range decorated {
		de := sde.de
		entryPath := filepath.Join(dirPath, de.Name())
		info, err := os.Stat(entryPath)
		if err != nil {
			// Skip entries we cannot stat (e.g. broken symlinks).
			slog.Debug("skipping unreadable entry", "path", entryPath, "error", err)
			continue
		}

		fi := fileInfoToProto(info, entryPath)

		// Merge single-child directories: if the entry is a directory, max_depth > 0,
		// and it has exactly one child that is also a directory, collapse them.
		// The hidden flag is propagated so the frontend can still filter merged entries.
		if fi.IsDir && maxDepth > 0 && currentDepth < maxDepth {
			fi = mergeSingleChildDirs(fi, entryPath, maxDepth, currentDepth)
		}

		entries = append(entries, fi)
	}

	return entries, truncated, totalEntries, nil
}

// mergeReadTimeout bounds how long a single readDirN call may block.
// macOS TCC-protected directories (e.g. ~/Library/Messages) can hang
// os.Open or ReadDir indefinitely; this prevents the ListDirectory
// handler from stalling.
const mergeReadTimeout = 500 * time.Millisecond

// readDirN reads at most n entries from a directory within mergeReadTimeout.
// Returns an error if the directory cannot be opened or read in time.
func readDirN(dirPath string, n int) ([]os.DirEntry, error) {
	return readDirNWithTimeout(dirPath, n, mergeReadTimeout, openDirFile)
}

func openDirFile(dirPath string) (fs.ReadDirFile, error) {
	return os.Open(dirPath)
}

// readDirNWithTimeout is readDirN with a caller-supplied timeout and open
// function, exposed for tests.
func readDirNWithTimeout(
	dirPath string,
	n int,
	timeout time.Duration,
	open func(string) (fs.ReadDirFile, error),
) ([]os.DirEntry, error) {
	type result struct {
		entries []os.DirEntry
		err     error
	}
	ch := make(chan result, 1)

	// Only this goroutine uses the open directory. The timeout below cannot
	// close it to end a slow read: os.File.Close discards the buffer of a
	// ReadDir that is still in progress, without the lock that ReadDir holds.
	// ReadDir then panics here, where nothing recovers, and the Worker exits.
	//
	// After a timeout, the goroutine keeps running until its syscall returns,
	// because Go has no portable way to cancel a syscall in flight. It then
	// closes the directory itself.
	go func() {
		f, err := open(dirPath)
		if err != nil {
			ch <- result{nil, err}
			return
		}
		entries, err := f.ReadDir(n)
		_ = f.Close()
		ch <- result{entries, err}
	}()

	select {
	case r := <-ch:
		return r.entries, r.err
	case <-time.After(timeout):
		return nil, fmt.Errorf("readDirN timed out for %s", dirPath)
	}
}

// mergeSingleChildDirs recursively merges directories that contain exactly one
// child directory into a single entry (e.g. "src/main/java").
func mergeSingleChildDirs(fi *leapmuxv1.FileInfo, dirPath string, maxDepth int32, currentDepth int32) *leapmuxv1.FileInfo {
	if currentDepth >= maxDepth {
		return fi
	}

	children, err := readDirN(dirPath, 2)
	if err != nil || len(children) != 1 {
		return fi
	}

	child := children[0]
	if !child.IsDir() {
		return fi
	}

	childPath := filepath.Join(dirPath, child.Name())
	childInfo, err := os.Stat(childPath)
	if err != nil {
		return fi
	}

	merged := fileInfoToProto(childInfo, childPath)
	// Breadcrumb label; always '/' so rendering is uniform across OSes.
	merged.Name = fi.Name + "/" + child.Name()
	if fi.Hidden {
		merged.Hidden = true
	}

	// Recursively merge if still a single child directory.
	return mergeSingleChildDirs(merged, childPath, maxDepth, currentDepth+1)
}
