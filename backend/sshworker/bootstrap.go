package sshworker

import (
	"bufio"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/util/version"
)

// ProgressFunc receives live progress updates during probing, uploading, or
// downloading a remote Worker binary.
type ProgressFunc func(stage leapmuxv1.SshHostStage, detail string, percent int32)

// RemoteProbe holds the platform, environment, and tool discovery returned by
// SingleSession.Probe over a single POSIX sh round-trip.
type RemoteProbe struct {
	OS                       string
	Arch                     string
	Hostname                 string
	HomeDir                  string
	ResolvedDataDir          string
	HomeWritable             bool
	HomeNoExec               bool
	HasCurl                  bool
	HasWget                  bool
	HasTar                   bool
	HasGzip                  bool
	HasSha256                bool
	ExistingBinaryPath       string
	ExistingBinaryVersion    string
	CachedBinaryPath         string
	FallbackCachedBinaryPath string
	DetectedAgents           []string
}

// BootstrapOptions configures ensureRemoteBinaryOnSession.
type BootstrapOptions struct {
	// LocalBinaryPath is the host-arch leapmux CLI binary passed explicitly by
	// Hub, Solo, Desktop, or CLI callers. Uploaded ONLY when binary_source is
	// AUTO or UPLOAD AND (probe.OS, probe.Arch) == (runtime.GOOS, runtime.GOARCH).
	LocalBinaryPath string

	// OverrideBinaryPath is an explicit operator/CLI override (from
	// LEAPMUX_SSH_WORKER_BINARY or local CLI --worker-binary). Handled before
	// cached and remote PATH checks whenever binary_source != EXISTING, after
	// strict ELF/Mach-O target validation.
	OverrideBinaryPath string

	// BinaryProvider fetches official release archives over HTTPS.
	BinaryProvider *BinaryProvider

	// ExpectedVersion overrides version.Value (primarily for tests).
	ExpectedVersion string

	// ExpectedCommit overrides version.CommitHash (primarily for tests).
	ExpectedCommit string

	// ForceRefresh skips the remote cached binary (and remote PATH under AUTO)
	// so an explicit update/restart fetches or uploads a fresh binary.
	ForceRefresh bool
}

// CacheVersion returns the remote cache directory segment for a binary build.
// Release builds use their version string verbatim; dev builds incorporate a
// commit hash or local binary SHA-256 prefix so rebuilds invalidate the cache.
func CacheVersion(ver, commit, localBinaryPath string) string {
	ver = strings.TrimSpace(ver)
	if ver == "" {
		ver = "dev"
	}
	if !version.IsDevVersion(ver) {
		return sanitizePathToken(ver)
	}
	if commit = strings.TrimSpace(commit); commit != "" {
		base := commit
		dirty := false
		if strings.HasSuffix(strings.ToLower(base), "-dirty") {
			base = base[:len(base)-len("-dirty")]
			dirty = true
		}
		if len(base) > 12 {
			base = base[:12]
		}
		if dirty {
			if localBinaryPath != "" {
				if sum, err := sha256File(localBinaryPath); err == nil && len(sum) >= 12 {
					return sanitizePathToken(ver + "-" + base + "-dirty-" + sum[:12])
				}
			}
			return sanitizePathToken(ver + "-" + base + "-dirty")
		}
		return sanitizePathToken(ver + "-" + base)
	}
	if localBinaryPath != "" {
		if sum, err := sha256File(localBinaryPath); err == nil && len(sum) >= 12 {
			return sanitizePathToken(ver + "-" + sum[:12])
		}
	}
	return sanitizePathToken(ver + "-local")
}

func sanitizePathToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "dev"
	}
	return b.String()
}

func effectiveRemoteDataDir(cfg *leapmuxv1.SshHostConfig) string {
	if cfg != nil && strings.TrimSpace(cfg.GetRemoteDataDir()) != "" {
		return strings.TrimSpace(cfg.GetRemoteDataDir())
	}
	return DefaultRemoteDataDir
}

// remoteDataDirExpr returns a POSIX shell expression expanding a leading "~/"
// against remote "$HOME" while safely shell-quoting the remainder.
func remoteDataDirExpr(dir string) string {
	sh := shellquote.ForOS("linux")
	if strings.HasPrefix(dir, "~/") {
		return `"$HOME"/` + sh.Arg(dir[2:])
	}
	return sh.Arg(dir)
}

// posixAwkBytesExpr emits a POSIX sh command substitution that reconstructs s
// byte-for-byte with LC_ALL=C so GNU gawk in UTF-8 locales outputs exact raw
// bytes >= 128, while containing zero single quotes, zero backslashes, and zero
// newlines so non-POSIX login shells (fish, tcsh, csh, nu) pass it verbatim to
// `/bin/sh -c '...'`.
func posixAwkBytesExpr(s string) string {
	var b strings.Builder
	b.WriteString(`$(LC_ALL=C awk -v f=%c "BEGIN{for(i=1;i<ARGC;i++)printf f,ARGV[i]}"`)
	for i := 0; i < len(s); i++ {
		b.WriteByte(' ')
		b.WriteString(strconv.Itoa(int(s[i])))
	}
	b.WriteByte(')')
	return b.String()
}

// remoteDataDirUploadExpr returns a POSIX sh expression usable inside a
// single-quoted `/bin/sh -c '...'` command with ZERO single quotes, ZERO
// backslashes, and ZERO newlines so non-POSIX login shells (fish, tcsh, csh,
// nu) pass the command cleanly to /bin/sh.
func remoteDataDirUploadExpr(dir string) string {
	prefix := ""
	rest := dir
	if strings.HasPrefix(rest, "~/") {
		prefix = `"$HOME"/`
		rest = rest[2:]
	}
	if isPlainPosixToken(rest) {
		return prefix + rest
	}
	return prefix + posixAwkBytesExpr(rest)
}

func isPlainPosixToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isSafe := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-' || c == '/' || c == '+'
		if !isSafe {
			return false
		}
	}
	return true
}

func probeAgentExecutablesList() string {
	seen := make(map[string]struct{})
	var names []string
	for _, exes := range contracts.ProviderExecutables {
		for _, exe := range exes {
			if exe == "" || strings.Contains(exe, "windows") {
				continue
			}
			if _, ok := seen[exe]; !ok {
				seen[exe] = struct{}{}
				names = append(names, exe)
			}
		}
	}
	slices.Sort(names)
	sh := shellquote.ForOS("linux")
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = sh.Arg(n)
	}
	return strings.Join(quoted, " ")
}

func enrichHostKeyError(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig, se *SshError) error {
	if hk, hkErr := ProbeHostKey(ctx, runner, cfg); hkErr == nil {
		se.HostKeyType = hk.KeyType
		se.HostKeyFingerprint = hk.Fingerprint
	} else if errors.Is(hkErr, context.Canceled) || errors.Is(hkErr, context.DeadlineExceeded) {
		return hkErr
	}
	if se.HostKeyKnownHostsEntry == "" {
		se.HostKeyKnownHostsEntry = ResolveKnownHostsEntry(ctx, runner, cfg)
	}
	return se
}

func parseRemoteProbeForSource(output string, binarySource leapmuxv1.SshBinarySource) (*RemoteProbe, error) {
	kv := make(map[string]string)
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if !strings.HasPrefix(line, "LMX_") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		kv[k] = v
	}

	rawOS := strings.TrimSpace(kv["LMX_OS"])
	rawArch := strings.TrimSpace(kv["LMX_ARCH"])
	normOS, normArch, err := normalizePlatform(rawOS, rawArch)
	if err != nil {
		return nil, err
	}

	probe := &RemoteProbe{
		OS:                       normOS,
		Arch:                     normArch,
		Hostname:                 strings.TrimSpace(kv["LMX_HOST"]),
		HomeDir:                  strings.TrimSpace(kv["LMX_HOME"]),
		ResolvedDataDir:          strings.TrimSpace(kv["LMX_DATA_DIR"]),
		HomeWritable:             kv["LMX_WRITABLE"] == "1",
		HomeNoExec:               kv["LMX_NOEXEC"] == "1",
		HasCurl:                  kv["LMX_CURL"] == "1",
		HasWget:                  kv["LMX_WGET"] == "1",
		HasTar:                   kv["LMX_TAR"] == "1",
		HasGzip:                  kv["LMX_GZIP"] == "1",
		HasSha256:                kv["LMX_SHA256"] == "1",
		ExistingBinaryPath:       strings.TrimSpace(kv["LMX_EXIST"]),
		ExistingBinaryVersion:    strings.TrimSpace(kv["LMX_EXIST_VER"]),
		CachedBinaryPath:         strings.TrimSpace(kv["LMX_CACHED"]),
		FallbackCachedBinaryPath: strings.TrimSpace(kv["LMX_FALLBACK_CACHED"]),
	}
	if agents := strings.TrimSpace(kv["LMX_AGENTS"]); agents != "" {
		probe.DetectedAgents = strings.Split(agents, ",")
	}

	if probe.HomeNoExec && binarySource != leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING {
		return probe, &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REMOTE_NOEXEC,
			Message: fmt.Sprintf("remote directory %s is mounted noexec; configure a different remote_data_dir on an executable filesystem", cmp.Or(probe.ResolvedDataDir, DefaultRemoteDataDir)),
		}
	}
	if !probe.HomeWritable {
		return probe, &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
			Message: fmt.Sprintf("remote directory %s is not writable; check remote permissions or configure remote_data_dir", cmp.Or(probe.ResolvedDataDir, DefaultRemoteDataDir)),
		}
	}
	return probe, nil
}

func normalizePlatform(rawOS, rawArch string) (string, string, error) {
	var normOS string
	switch strings.ToLower(rawOS) {
	case "linux":
		normOS = "linux"
	case "darwin":
		normOS = "darwin"
	default:
		return "", "", &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSUPPORTED_PLATFORM,
			Message: fmt.Sprintf("unsupported remote OS %q (supported: linux, darwin)", rawOS),
		}
	}

	var normArch string
	switch strings.ToLower(rawArch) {
	case "x86_64", "amd64":
		normArch = "amd64"
	case "arm64", "aarch64":
		normArch = "arm64"
	default:
		return "", "", &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSUPPORTED_PLATFORM,
			Message: fmt.Sprintf("unsupported remote architecture %q (supported: amd64, arm64)", rawArch),
		}
	}

	if _, err := ReleaseRole(normOS, normArch); err != nil {
		return "", "", err
	}
	return normOS, normArch, nil
}

func (opts BootstrapOptions) overridePath() string {
	return cmp.Or(strings.TrimSpace(opts.OverrideBinaryPath), strings.TrimSpace(os.Getenv(EnvSSHWorkerBinary)))
}

func (opts BootstrapOptions) canUploadLocal(source leapmuxv1.SshBinarySource, probe *RemoteProbe) bool {
	return (source == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO ||
		source == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD ||
		source == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UNSPECIFIED) &&
		opts.LocalBinaryPath != "" && probe.OS == runtime.GOOS && probe.Arch == runtime.GOARCH &&
		ValidateLocalBinaryForTarget(opts.LocalBinaryPath, probe.OS, probe.Arch) == nil
}

// A release index identifies an archive but does not report its commit time.
// Never assume a download, a custom override or a remote PATH binary matches
// the gateway. Only advertise the CLI that ships with this gateway.
func (opts BootstrapOptions) refreshBuild(source leapmuxv1.SshBinarySource, probe *RemoteProbe) *leapmuxv1.BuildInfo {
	if opts.overridePath() != "" || !opts.canUploadLocal(source, probe) {
		return nil
	}
	build := version.BuildInfoProto()
	build.Version = cmp.Or(opts.ExpectedVersion, build.Version)
	build.CommitHash = cmp.Or(opts.ExpectedCommit, build.CommitHash)
	if !gatewayCLI(opts.LocalBinaryPath, build.CommitHash) {
		return nil
	}
	return build
}

func gatewayCLI(path, commit string) bool {
	// A standalone gateway uploads its own executable. Desktop ships a separate
	// CLI. Check its embedded revision without executing it on the gateway.
	if exe, err := os.Executable(); err == nil {
		self, selfErr := os.Stat(exe)
		cli, cliErr := os.Stat(path)
		if selfErr == nil && cliErr == nil && os.SameFile(self, cli) {
			return true
		}
	}
	info, err := buildinfo.ReadFile(path)
	if err != nil || info.Path != "github.com/leapmux/leapmux/cmd/leapmux" {
		return false
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" {
			return version.CommitsMatch(commit, setting.Value)
		}
	}
	return false
}

// ensureRemoteBinaryOnSession executes LeapMux's zero-preinstall binary
// provisioning waterfall over an already-authenticated SingleSession without
// opening additional SSH connections, and returns the remote executable path
// ready for `_ssh-bridge`.
func ensureRemoteBinaryOnSession(
	ctx context.Context,
	sess *SingleSession,
	cfg *leapmuxv1.SshHostConfig,
	probe *RemoteProbe,
	opts BootstrapOptions,
	onProgress ProgressFunc,
) (string, error) {
	if sess == nil {
		return "", errors.New("single session is required")
	}
	if probe == nil {
		return "", errors.New("remote probe is required")
	}
	binarySource := cfg.GetBinarySource()
	if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UNSPECIFIED {
		binarySource = leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO
	}
	if probe.HomeNoExec && binarySource != leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING {
		return "", &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REMOTE_NOEXEC,
			Message: "remote directory is mounted noexec",
		}
	}
	if !probe.HomeWritable {
		return "", &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
			Message: "remote directory is not writable",
		}
	}

	expectedVer := opts.ExpectedVersion
	if expectedVer == "" {
		expectedVer = version.Value
	}
	expectedCommit := opts.ExpectedCommit
	if expectedCommit == "" {
		expectedCommit = version.CommitHash
	}
	cacheVer := CacheVersion(expectedVer, expectedCommit, opts.LocalBinaryPath)

	overridePath := opts.overridePath()

	// Step 0: Explicit override binary (LEAPMUX_SSH_WORKER_BINARY or local CLI
	// --worker-binary) preempts cached and remote PATH binaries whenever
	// binary_source != EXISTING.
	if overridePath != "" && binarySource != leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING {
		if err := ValidateLocalBinaryForTarget(overridePath, probe.OS, probe.Arch); err != nil {
			return "", fmt.Errorf("invalid override worker binary %s for %s/%s: %w", overridePath, probe.OS, probe.Arch, err)
		}
		sum, err := sha256File(overridePath)
		if err != nil {
			return "", fmt.Errorf("hash override worker binary: %w", err)
		}
		overrideSubdir := "override-" + sum[:12]
		if sess.refreshID == "" {
			if existing, ok := sess.CheckOverrideHash(ctx, overrideSubdir, sum); ok {
				return existing, nil
			}
		}
		return sess.UploadBinary(ctx, probe, overridePath, sum, overrideSubdir, onProgress)
	}

	// Step 1: Reuse cached version-matched binary (not used under EXISTING or ForceRefresh).
	if !opts.ForceRefresh && binarySource != leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING && probe.CachedBinaryPath != "" {
		return probe.CachedBinaryPath, nil
	}

	canUploadLocal := opts.canUploadLocal(binarySource, probe)

	// Step 2: Reuse compatible binary already on remote PATH or ~/.local/bin/leapmux
	// when binary_source is EXISTING, or under AUTO when ForceRefresh is false.
	if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING ||
		(binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO && !opts.ForceRefresh) {
		allowUnverifiedDev := binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING || !canUploadLocal
		if probe.ExistingBinaryPath != "" && isExistingBinaryCompatible(probe.ExistingBinaryVersion, expectedVer, expectedCommit, allowUnverifiedDev) {
			return probe.ExistingBinaryPath, nil
		}
		if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING {
			msg := "binary_source=EXISTING requested, but no compatible leapmux binary was found on remote PATH or ~/.local/bin/leapmux"
			if probe.ExistingBinaryPath != "" {
				msg = fmt.Sprintf("binary_source=EXISTING requested, but %s reported incompatible version %q (expected %q)", probe.ExistingBinaryPath, strings.TrimSpace(probe.ExistingBinaryVersion), expectedVer)
			}
			return "", &SshError{
				Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
				Message: msg,
			}
		}
	}

	// Step 3: Upload host-arch LocalBinaryPath ONLY when binary_source is AUTO
	// or UPLOAD AND (probe.OS, probe.Arch) matches the host runtime and validates.
	if canUploadLocal {
		sum, hashErr := sha256File(opts.LocalBinaryPath)
		if hashErr != nil {
			return "", fmt.Errorf("hash local worker binary: %w", hashErr)
		}
		return sess.UploadBinary(ctx, probe, opts.LocalBinaryPath, sum, cacheVer, onProgress)
	}

	provider := opts.BinaryProvider
	if provider == nil {
		provider = &BinaryProvider{}
	}
	// Prerelease and local -dev builds default to the prerelease channel so they
	// resolve published prerelease archives even after a stable release exists,
	// while still honoring an explicit BinaryProvider.Channel or LEAPMUX_CHANNEL.
	if version.IsDevVersion(expectedVer) {
		provider = provider.withDefaultChannel("prerelease")
	}

	canRemoteDownload := probe.HasTar && (probe.HasCurl || probe.HasWget)
	if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD && !canRemoteDownload {
		dlErr := errors.New("remote host lacks tar or curl/wget for direct download")
		return "", formatReleaseDownloadError(
			fmt.Sprintf("remote release download failed: %v", dlErr),
			dlErr,
			expectedVer,
		)
	}

	entry, err := provider.FetchReleaseEntry(ctx, probe.OS, probe.Arch)
	if err != nil {
		if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD {
			return "", formatReleaseDownloadError(
				fmt.Sprintf("remote release download failed: %v", err),
				err,
				expectedVer,
			)
		}
		return "", formatReleaseDownloadError(
			fmt.Sprintf("failed to obtain leapmux binary for %s/%s: %v", probe.OS, probe.Arch, err),
			err,
			expectedVer,
		)
	}

	// Step 4: Remote direct HTTPS download when binary_source is AUTO or DOWNLOAD.
	if (binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO || binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD) && canRemoteDownload {
		remotePath, dlErr := sess.downloadBinaryEntry(ctx, probe, entry, cacheVer, onProgress)
		if dlErr == nil {
			return remotePath, nil
		}
		if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD {
			return "", formatReleaseDownloadError(
				fmt.Sprintf("remote release download failed: %v", dlErr),
				dlErr,
				expectedVer,
			)
		}
		if ctx.Err() != nil || sess.refreshID != "" && !errors.Is(dlErr, errRefreshDownloadRefused) {
			return "", dlErr
		}
		// Under AUTO, fall through to Step 5 (local download + SSH upload) for
		// air-gapped remote hosts.
	}

	// Step 5: Local download + local cache + SSH stdin upload fallback.
	localBin, err := provider.resolveLocalOrDownloadEntry(ctx, probe.OS, probe.Arch, entry, onProgress)
	if err != nil {
		return "", formatReleaseDownloadError(
			fmt.Sprintf("failed to obtain leapmux binary for %s/%s: %v", probe.OS, probe.Arch, err),
			err,
			expectedVer,
		)
	}
	sum, err := sha256File(localBin)
	if err != nil {
		return "", fmt.Errorf("hash locally cached binary: %w", err)
	}
	return sess.UploadBinary(ctx, probe, localBin, sum, cacheVer, onProgress)
}

func formatReleaseDownloadError(fallbackMsg string, err error, expectedVer string) error {
	var se *SshError
	hasSshErr := errors.As(err, &se)
	if hasSshErr && (se.Code != leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE || !version.IsDevVersion(expectedVer)) {
		return se
	}
	msg := fallbackMsg
	if hasSshErr {
		msg = se.Message
	}
	if version.IsDevVersion(expectedVer) {
		msg += fmt.Sprintf(
			"; for local dev builds, set %s on the gateway Worker (or pass --worker-binary <path> in local fallback mode), or install leapmux on remote PATH and use binary_source=existing",
			EnvSSHWorkerBinary,
		)
	}
	return &SshError{
		Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
		Message: msg,
		Cause:   err,
	}
}

// isExistingBinaryCompatible reports whether a remote `leapmux version` banner
// matches expectedVersion (and expectedCommit on -dev builds). When expected
// is an untagged -dev build (expectedCommit == ""), allowUnverifiedDev controls
// whether an existing remote -dev binary is accepted.
func isExistingBinaryCompatible(existingVersionBanner, expectedVersion, expectedCommit string, allowUnverifiedDev bool) bool {
	wantVer := version.NormalizeVersion(expectedVersion)
	if wantVer == "" {
		return false
	}
	gotVer, gotCommit := version.ParseBanner(existingVersionBanner)
	if gotVer == "" || gotVer != wantVer {
		return false
	}
	if !version.IsDevVersion(wantVer) {
		return true
	}
	wantCommit := strings.TrimSpace(expectedCommit)
	if wantCommit != "" {
		return version.CommitsMatch(gotCommit, wantCommit)
	}
	return allowUnverifiedDev
}

type sha256CacheEntry struct {
	size    int64
	modTime int64
	sum     string
}

var (
	sha256CacheMu sync.Mutex
	sha256Cache   = make(map[string]sha256CacheEntry)
)

func sha256File(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	size := info.Size()
	modTime := info.ModTime().UnixNano()

	sha256CacheMu.Lock()
	if cached, ok := sha256Cache[path]; ok && cached.size == size && cached.modTime == modTime {
		sha256CacheMu.Unlock()
		return cached.sum, nil
	}
	sha256CacheMu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))

	sha256CacheMu.Lock()
	if len(sha256Cache) > 64 {
		clear(sha256Cache)
	}
	sha256Cache[path] = sha256CacheEntry{size: size, modTime: modTime, sum: sum}
	sha256CacheMu.Unlock()
	return sum, nil
}

type uploadStream struct {
	reader io.Reader
	pr     *io.PipeReader
	done   chan struct{}
	err    error
}

// newUploadStream wraps src with upload progress reporting and, when
// probe.HasGzip is true, streams it through a buffered BestSpeed gzip pipe.
// Callers must defer Close() before closing src and call Wait() after draining
// reader to retrieve any compression error.
func newUploadStream(
	src io.Reader,
	totalBytes int64,
	probe *RemoteProbe,
	onProgress ProgressFunc,
) *uploadStream {
	progressReader := &countingReader{
		r:     src,
		total: totalBytes,
		onPercent: func(pct int32) {
			if onProgress != nil {
				onProgress(
					leapmuxv1.SshHostStage_SSH_HOST_STAGE_UPLOADING_BINARY,
					fmt.Sprintf("Uploading leapmux (%s/%s)", probe.OS, probe.Arch),
					pct,
				)
			}
		},
	}
	us := &uploadStream{reader: progressReader}
	if !probe.HasGzip {
		return us
	}

	pr, pw := io.Pipe()
	us.pr = pr
	us.done = make(chan struct{})
	us.reader = pr
	go func() {
		defer close(us.done)
		// Buffer deflate's small internal writes (~240 bytes) before crossing
		// the unbuffered io.Pipe boundary.
		bw := bufio.NewWriterSize(pw, uploadPipeBufSize)
		gz, lvlErr := gzip.NewWriterLevel(bw, gzip.BestSpeed)
		if lvlErr != nil {
			us.err = lvlErr
			_ = pw.CloseWithError(lvlErr)
			return
		}
		_, copyErr := io.Copy(gz, progressReader)
		closeErr := gz.Close()
		if copyErr != nil {
			us.err = copyErr
			_ = pw.CloseWithError(copyErr)
			return
		}
		if closeErr != nil {
			us.err = closeErr
			_ = pw.CloseWithError(closeErr)
			return
		}
		flushErr := bw.Flush()
		us.err = flushErr
		_ = pw.CloseWithError(flushErr)
	}()
	return us
}

func (u *uploadStream) Close() {
	if u.pr != nil {
		_ = u.pr.Close()
		<-u.done
	}
}

func (u *uploadStream) Wait() error {
	if u.done == nil {
		return nil
	}
	<-u.done
	return u.err
}

// countingReader reports how much of r has been read, as a percentage of
// total, each time that percentage changes.
type countingReader struct {
	r         io.Reader
	total     int64
	onPercent func(int32)

	read    int64
	lastPct int32
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.read += int64(n)
		if c.total > 0 && c.onPercent != nil {
			var pct int32
			if c.read >= c.total {
				pct = 100
			} else {
				hi, lo := bits.Mul64(uint64(c.read), 100)
				q, _ := bits.Div64(hi, lo, uint64(c.total))
				pct = int32(min(100, q))
			}
			if pct != c.lastPct {
				c.lastPct = pct
				c.onPercent(pct)
			}
		}
	}
	return n, err
}
