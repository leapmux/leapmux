package sshworker

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/util/atomicfile"
)

const (
	// DefaultReleasesURL is the default LeapMux releases base directory,
	// matching site/static/install.sh.
	DefaultReleasesURL = "https://leapmux.dev/releases"

	// EnvReleasesURL overrides the releases base URL.
	EnvReleasesURL = "LEAPMUX_RELEASES_URL"

	// EnvChannel selects the release channel ("default", "stable", or "prerelease").
	EnvChannel = "LEAPMUX_CHANNEL"
)

// ReleaseEntry describes one release archive line from <releases_url>/<channel>.txt.
type ReleaseEntry struct {
	Role   string
	SHA256 string
	Size   int64
	URL    string
}

// ReleaseRole maps a normalized remote OS/arch pair to the release-index role
// name defined in site/static/install.sh.
func ReleaseRole(goos, goarch string) (string, error) {
	switch goos {
	case "linux":
		switch goarch {
		case "amd64", "arm64":
			return "cli-linux-" + goarch + "-tar", nil
		}
	case "darwin":
		if goarch == "arm64" {
			return "cli-macos-arm64-tar", nil
		}
	}
	return "", &SshError{
		Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSUPPORTED_PLATFORM,
		Message: fmt.Sprintf("unsupported remote platform %s/%s (supported: linux/amd64, linux/arm64, darwin/arm64)", goos, goarch),
	}
}

// BinaryProvider fetches and verifies official LeapMux release binaries over
// HTTPS with SHA-256 verification and local disk caching.
type BinaryProvider struct {
	ReleasesURL string
	Channel     string
	CacheDir    string
	HTTPClient  *http.Client
}

func (p *BinaryProvider) effectiveReleasesURL() string {
	if p != nil && strings.TrimSpace(p.ReleasesURL) != "" {
		return strings.TrimSpace(p.ReleasesURL)
	}
	if env := strings.TrimSpace(os.Getenv(EnvReleasesURL)); env != "" {
		return env
	}
	return DefaultReleasesURL
}

func (p *BinaryProvider) effectiveChannel() (string, error) {
	ch := ""
	if p != nil {
		ch = strings.TrimSpace(p.Channel)
	}
	if ch == "" {
		ch = strings.TrimSpace(os.Getenv(EnvChannel))
	}
	if ch == "" {
		return "default", nil
	}
	switch ch {
	case "default", "stable", "prerelease":
		return ch, nil
	default:
		return "", fmt.Errorf("invalid release channel %q (expected default, stable, or prerelease)", ch)
	}
}

func (p *BinaryProvider) effectiveCacheDir() (string, error) {
	if p != nil && strings.TrimSpace(p.CacheDir) != "" {
		return strings.TrimSpace(p.CacheDir), nil
	}
	cacheRoot, err := os.UserCacheDir()
	if err != nil || cacheRoot == "" {
		home, hErr := os.UserHomeDir()
		if hErr != nil || home == "" {
			return "", errors.New("cannot resolve local cache directory")
		}
		cacheRoot = filepath.Join(home, ".cache")
	}
	return filepath.Join(cacheRoot, "leapmux", "ssh-binaries"), nil
}

func (p *BinaryProvider) httpClient() *http.Client {
	base := &http.Client{Timeout: 5 * time.Minute}
	if p != nil && p.HTTPClient != nil {
		cp := *p.HTTPClient
		base = &cp
	}
	prevRedirect := base.CheckRedirect
	base.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := requireHTTPSURL(req.URL.String()); err != nil {
			return fmt.Errorf("redirect refused: %w", err)
		}
		if prevRedirect != nil {
			return prevRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return base
}

func requireHTTPSURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid release URL %q: %w", raw, err)
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return fmt.Errorf("release URL %q must use https://", raw)
	}
	return nil
}

// FetchReleaseEntry downloads and parses <releases_url>/<channel>.txt over
// HTTPS and returns the ReleaseEntry matching (goos, goarch).
func (p *BinaryProvider) FetchReleaseEntry(ctx context.Context, goos, goarch string) (ReleaseEntry, error) {
	role, err := ReleaseRole(goos, goarch)
	if err != nil {
		return ReleaseEntry{}, err
	}
	baseURL := strings.TrimRight(p.effectiveReleasesURL(), "/")
	if err := requireHTTPSURL(baseURL); err != nil {
		return ReleaseEntry{}, err
	}
	channel, err := p.effectiveChannel()
	if err != nil {
		return ReleaseEntry{}, err
	}
	indexURL := baseURL + "/" + channel + ".txt"
	if err := requireHTTPSURL(indexURL); err != nil {
		return ReleaseEntry{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, indexURL, nil)
	if err != nil {
		return ReleaseEntry{}, fmt.Errorf("build release index request: %w", err)
	}
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return ReleaseEntry{}, fmt.Errorf("fetch release index %s: %w", indexURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ReleaseEntry{}, fmt.Errorf("fetch release index %s: HTTP %d", indexURL, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return ReleaseEntry{}, fmt.Errorf("read release index: %w", err)
	}
	return parseReleaseIndex(string(body), role)
}

func parseReleaseIndex(text, role string) (ReleaseEntry, error) {
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		if fields[0] != role {
			continue
		}
		sum := strings.ToLower(fields[1])
		if len(sum) != 64 {
			return ReleaseEntry{}, fmt.Errorf("release index entry for %s has invalid SHA-256 %q", role, fields[1])
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return ReleaseEntry{}, fmt.Errorf("release index entry for %s has non-hex SHA-256", role)
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size <= 0 || size > maxReleaseArchiveBytes {
			return ReleaseEntry{}, fmt.Errorf("release index entry for %s has invalid size %q", role, fields[2])
		}
		archiveURL := fields[3]
		if err := requireHTTPSURL(archiveURL); err != nil {
			return ReleaseEntry{}, fmt.Errorf("release index entry for %s: %w", role, err)
		}
		return ReleaseEntry{
			Role:   role,
			SHA256: sum,
			Size:   size,
			URL:    archiveURL,
		}, nil
	}
	return ReleaseEntry{}, &SshError{
		Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
		Message: fmt.Sprintf("release index contains no archive for role %q", role),
	}
}

type binaryCacheLockEntry struct {
	ch   chan struct{}
	refs int
}

var (
	binaryCacheLocksMu sync.Mutex
	binaryCacheLocks   = make(map[string]*binaryCacheLockEntry)
)

func acquireBinaryCacheLock(ctx context.Context, key string) (func(), error) {
	binaryCacheLocksMu.Lock()
	entry, ok := binaryCacheLocks[key]
	if !ok {
		entry = &binaryCacheLockEntry{ch: make(chan struct{}, 1)}
		binaryCacheLocks[key] = entry
	}
	entry.refs++
	binaryCacheLocksMu.Unlock()

	releaseRef := func() {
		binaryCacheLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(binaryCacheLocks, key)
		}
		binaryCacheLocksMu.Unlock()
	}

	select {
	case entry.ch <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() {
				<-entry.ch
				releaseRef()
			})
		}, nil
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	}
}

// ResolveLocalOrDownload resolves a locally cached release binary for
// (goos, goarch), or downloads, SHA-256 verifies, extracts, and caches it.
func (p *BinaryProvider) ResolveLocalOrDownload(ctx context.Context, goos, goarch string, onProgress ProgressFunc) (string, error) {
	entry, err := p.FetchReleaseEntry(ctx, goos, goarch)
	if err != nil {
		return "", err
	}
	return p.resolveLocalOrDownloadEntry(ctx, goos, goarch, entry, onProgress)
}

func (p *BinaryProvider) resolveLocalOrDownloadEntry(
	ctx context.Context,
	goos, goarch string,
	entry ReleaseEntry,
	onProgress ProgressFunc,
) (string, error) {
	if entry.Size <= 0 || entry.Size > maxReleaseArchiveBytes {
		return "", &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
			Message: fmt.Sprintf("release archive size %d is outside allowed range (1..%d bytes)", entry.Size, maxReleaseArchiveBytes),
		}
	}
	cacheDir, err := p.effectiveCacheDir()
	if err != nil {
		return "", err
	}
	targetDir := filepath.Join(cacheDir, entry.Role+"-"+entry.SHA256)
	targetPath := filepath.Join(targetDir, "leapmux")
	if info, statErr := os.Stat(targetPath); statErr == nil && !info.IsDir() {
		if err := ValidateLocalBinaryForTarget(targetPath, goos, goarch); err == nil {
			return targetPath, nil
		}
	}

	// Serialize concurrent cold-cache downloads for the same target path in this
	// process so only one caller downloads and renames into the cache.
	releaseMemLock, err := acquireBinaryCacheLock(ctx, filepath.Clean(targetPath))
	if err != nil {
		return "", err
	}
	defer releaseMemLock()

	// Re-check cache now that we hold the per-target lock.
	if info, statErr := os.Stat(targetPath); statErr == nil && !info.IsDir() {
		if err := ValidateLocalBinaryForTarget(targetPath, goos, goarch); err == nil {
			return targetPath, nil
		}
	}

	if onProgress != nil {
		onProgress(leapmuxv1.SshHostStage_SSH_HOST_STAGE_DOWNLOADING_BINARY, fmt.Sprintf("Downloading %s locally", entry.Role), 0)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, entry.URL, nil)
	if err != nil {
		return "", fmt.Errorf("build archive request: %w", err)
	}
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("download release archive %s: %w", entry.URL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download release archive %s: HTTP %d", entry.URL, resp.StatusCode)
	}
	if resp.ContentLength > entry.Size {
		return "", &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
			Message: fmt.Sprintf("release archive exceeds declared size (%d > %d bytes)", resp.ContentLength, entry.Size),
		}
	}

	tmpDir, err := os.MkdirTemp("", "leapmux-ssh-dl-*")
	if err != nil {
		return "", fmt.Errorf("create download temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	archiveFilePath := filepath.Join(tmpDir, "archive.tar.gz")
	archiveFile, err := os.OpenFile(archiveFilePath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return "", fmt.Errorf("create temp archive file: %w", err)
	}

	hasher := sha256.New()
	progressReader := &countingReader{
		r:     io.LimitReader(resp.Body, entry.Size+1),
		total: entry.Size,
		onPercent: func(pct int32) {
			if onProgress != nil {
				onProgress(leapmuxv1.SshHostStage_SSH_HOST_STAGE_DOWNLOADING_BINARY, fmt.Sprintf("Downloading %s locally", entry.Role), pct)
			}
		},
	}
	downloaded, copyErr := io.Copy(io.MultiWriter(archiveFile, hasher), progressReader)
	if copyErr != nil {
		_ = archiveFile.Close()
		return "", fmt.Errorf("read release archive: %w", copyErr)
	}
	if downloaded > entry.Size {
		_ = archiveFile.Close()
		return "", &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
			Message: fmt.Sprintf("release archive exceeds declared size (%d bytes)", entry.Size),
		}
	}
	if downloaded != entry.Size {
		_ = archiveFile.Close()
		return "", &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
			Message: fmt.Sprintf("release archive truncated: expected %d bytes, got %d", entry.Size, downloaded),
		}
	}

	actualSum := hex.EncodeToString(hasher.Sum(nil))
	if actualSum != entry.SHA256 {
		_ = archiveFile.Close()
		return "", &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
			Message: fmt.Sprintf("release archive SHA-256 mismatch: expected %s, got %s", entry.SHA256, actualSum),
		}
	}

	if _, err := archiveFile.Seek(0, io.SeekStart); err != nil {
		_ = archiveFile.Close()
		return "", err
	}
	if err := atomicfile.MkdirAllPrivate(targetDir); err != nil {
		_ = archiveFile.Close()
		return "", fmt.Errorf("create binary cache dir: %w", err)
	}

	// Coordinate across processes around staging and renaming into targetDir so
	// concurrent LeapMux processes never race on os.Rename (notably on Windows).
	lockPath := filepath.Join(targetDir, ".install.lock")
	lockFile, err := filelock.Open(lockPath, false)
	if err != nil {
		_ = archiveFile.Close()
		return "", fmt.Errorf("open binary cache lock: %w", err)
	}
	defer func() { _ = lockFile.Close() }()
	if err := filelock.Lock(ctx, lockFile); err != nil {
		_ = archiveFile.Close()
		return "", fmt.Errorf("acquire binary cache lock: %w", err)
	}
	defer func() { _ = filelock.Unlock(lockFile) }()

	if info, statErr := os.Stat(targetPath); statErr == nil && !info.IsDir() {
		if err := ValidateLocalBinaryForTarget(targetPath, goos, goarch); err == nil {
			_ = archiveFile.Close()
			return targetPath, nil
		}
	}

	stagedFile, err := os.CreateTemp(targetDir, ".leapmux-extract-*")
	if err != nil {
		_ = archiveFile.Close()
		return "", fmt.Errorf("create staged binary file: %w", err)
	}
	stagedBin := stagedFile.Name()
	cleanupStaged := true
	defer func() {
		if cleanupStaged {
			_ = os.Remove(stagedBin)
		}
	}()

	extractErr := extractLeapmuxFromTarGzToWriter(archiveFile, stagedFile, maxExtractedBinaryBytes)
	closeArchiveErr := archiveFile.Close()
	closeStagedErr := stagedFile.Close()
	if extractErr != nil {
		return "", extractErr
	}
	if closeArchiveErr != nil {
		return "", closeArchiveErr
	}
	if closeStagedErr != nil {
		return "", fmt.Errorf("close staged binary: %w", closeStagedErr)
	}

	if err := ValidateLocalBinaryForTarget(stagedBin, goos, goarch); err != nil {
		return "", fmt.Errorf("extracted release binary validation failed: %w", err)
	}
	if err := os.Chmod(stagedBin, 0o755); err != nil {
		return "", fmt.Errorf("chmod extracted binary: %w", err)
	}
	if err := os.Rename(stagedBin, targetPath); err != nil {
		// On Windows, a concurrent reader holding targetPath open can reject
		// os.Rename even after a peer already installed the valid binary.
		if ValidateLocalBinaryForTarget(targetPath, goos, goarch) == nil {
			return targetPath, nil
		}
		return "", fmt.Errorf("cache binary at %s: %w", targetPath, err)
	}
	cleanupStaged = false
	return targetPath, nil
}

// maxExtractedBinaryBytes caps extracted leapmux executable size at 512 MiB to
// prevent decompression bombs from exhausting memory or disk.
const maxExtractedBinaryBytes = 512 * 1024 * 1024

// maxReleaseArchiveBytes caps downloaded release tar.gz archives at 512 MiB.
const maxReleaseArchiveBytes = maxExtractedBinaryBytes

func extractLeapmuxFromTarGzToWriter(r io.Reader, dst io.Writer, maxBytes int64) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("open release tar.gz: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read release tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean := filepath.Clean(hdr.Name)
		if filepath.Base(clean) == "leapmux" {
			n, copyErr := io.Copy(dst, io.LimitReader(tr, maxBytes+1))
			if copyErr != nil {
				return fmt.Errorf("extract leapmux from tar: %w", copyErr)
			}
			if n > maxBytes {
				return &SshError{
					Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
					Message: fmt.Sprintf("extracted leapmux binary exceeds maximum allowed size (%d bytes)", maxBytes),
				}
			}
			return nil
		}
	}
	return &SshError{
		Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
		Message: "release archive does not contain a 'leapmux' executable",
	}
}

// ValidateLocalBinaryForTarget verifies that path is a valid executable binary
// matching (targetOS, targetArch) using stdlib debug/elf (for Linux) or
// debug/macho (including universal fat binaries, for macOS).
func ValidateLocalBinaryForTarget(path, targetOS, targetArch string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat binary %s: %w", path, err)
	}
	if info.IsDir() {
		return fmt.Errorf("binary path %s is a directory", path)
	}

	switch targetOS {
	case "linux":
		return validateELFExecutable(path, targetArch)
	case "darwin":
		return validateMachOExecutable(path, targetArch)
	default:
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSUPPORTED_PLATFORM,
			Message: fmt.Sprintf("unsupported target OS %q for binary validation", targetOS),
		}
	}
}

func validateELFExecutable(path, targetArch string) error {
	f, err := elf.Open(path)
	if err != nil {
		return fmt.Errorf("binary %s is not a valid Linux ELF executable: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	if f.Class != elf.ELFCLASS64 {
		return fmt.Errorf("ELF binary %s has class %s, expected ELFCLASS64", path, f.Class)
	}
	if f.OSABI != elf.ELFOSABI_NONE && f.OSABI != elf.ELFOSABI_LINUX {
		return fmt.Errorf("ELF binary %s targets OSABI %s, expected Linux", path, f.OSABI)
	}
	if f.Type != elf.ET_EXEC && (f.Type != elf.ET_DYN || f.Entry == 0) {
		return fmt.Errorf("ELF binary %s is type %s with entry %#x (not a runnable executable)", path, f.Type, f.Entry)
	}
	var wantMachine elf.Machine
	switch targetArch {
	case "amd64":
		wantMachine = elf.EM_X86_64
	case "arm64":
		wantMachine = elf.EM_AARCH64
	default:
		return fmt.Errorf("unsupported Linux architecture %q", targetArch)
	}
	if f.Machine != wantMachine {
		return fmt.Errorf("ELF binary %s targets %s, expected %s (%s)", path, f.Machine, wantMachine, targetArch)
	}
	return nil
}

func validateMachOExecutable(path, targetArch string) error {
	var wantCPU macho.Cpu
	switch targetArch {
	case "arm64":
		wantCPU = macho.CpuArm64
	case "amd64":
		wantCPU = macho.CpuAmd64
	default:
		return fmt.Errorf("unsupported macOS architecture %q", targetArch)
	}

	if f, err := macho.Open(path); err == nil {
		defer func() { _ = f.Close() }()
		if f.Type != macho.TypeExec {
			return fmt.Errorf("Mach-O binary %s has type %v, expected executable", path, f.Type)
		}
		if f.Cpu != wantCPU {
			return fmt.Errorf("Mach-O binary %s targets %v, expected %v (%s)", path, f.Cpu, wantCPU, targetArch)
		}
		return nil
	}

	fat, err := macho.OpenFat(path)
	if err != nil {
		return fmt.Errorf("binary %s is not a valid macOS Mach-O executable: %w", path, err)
	}
	defer func() { _ = fat.Close() }()

	for _, arch := range fat.Arches {
		if arch.Cpu == wantCPU && arch.Type == macho.TypeExec {
			return nil
		}
	}
	return fmt.Errorf("universal Mach-O binary %s contains no executable slice for %s", path, targetArch)
}
