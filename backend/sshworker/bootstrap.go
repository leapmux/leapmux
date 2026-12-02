package sshworker

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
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
// ProbeRemote over a single POSIX sh round-trip.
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
	AnyCachedBinaryPath      string
	DetectedAgents           []string
}

// BootstrapOptions configures EnsureRemoteBinary.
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
}

// CacheVersion returns the remote cache directory segment for a binary build.
// Release builds use their version string verbatim; dev builds incorporate a
// commit hash or local binary SHA-256 prefix so rebuilds invalidate the cache.
func CacheVersion(ver, commit, localBinaryPath string) string {
	ver = strings.TrimSpace(ver)
	if ver == "" {
		ver = "dev"
	}
	if ver != "dev" && !strings.HasSuffix(ver, "-dev") {
		return sanitizePathToken(ver)
	}
	if commit = strings.TrimSpace(commit); commit != "" {
		if len(commit) > 12 {
			commit = commit[:12]
		}
		return sanitizePathToken(ver + "-" + commit)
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

func randomHexSuffix() string {
	var randBuf [6]byte
	_, _ = rand.Read(randBuf[:])
	return hex.EncodeToString(randBuf[:])
}

// posixSha256StdinSnippet emits a POSIX sh snippet that computes the SHA-256
// digest of fileVar via stdin redirection (`< "$VAR"`), preventing GNU
// sha256sum from prepending an escape backslash on paths containing `\`.
func posixSha256StdinSnippet(fileVar, missingFallback string) string {
	return fmt.Sprintf(`if command -v sha256sum >/dev/null 2>&1; then
  GOT=$(sha256sum < "$%s" | cut -d " " -f 1)
elif command -v shasum >/dev/null 2>&1; then
  GOT=$(shasum -a 256 < "$%s" | cut -d " " -f 1)
else
  %s
fi`, fileVar, fileVar, missingFallback)
}

// ProbeRemote probes the remote host's OS, CPU architecture, tools, directory
// executability/writability, existing/cached LeapMux binaries, and coding
// agents in one POSIX `/bin/sh -s` invocation (safe across bash, zsh, fish,
// tcsh, csh, and nu login shells).
//
// fallbackCacheVer specifies the cross-platform cache token (such as
// CacheVersion(ver, commit, "")) checked when cacheVer includes a host-arch
// binary hash; empty defaults to CacheVersion(version.Value, version.CommitHash, "").
func ProbeRemote(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig, cacheVer, fallbackCacheVer string) (*RemoteProbe, error) {
	if runner == nil {
		runner = &Runner{}
	}
	if err := ValidateConfig(cfg); err != nil {
		return nil, err
	}
	dataDir := effectiveRemoteDataDir(cfg)
	if cacheVer == "" {
		cacheVer = CacheVersion(version.Value, version.CommitHash, "")
	}
	if fallbackCacheVer == "" {
		fallbackCacheVer = CacheVersion(version.Value, version.CommitHash, "")
	}
	sh := shellquote.ForOS("linux")
	dataDirExpr := remoteDataDirExpr(dataDir)
	cacheVerArg := sh.Arg(cacheVer)
	fallbackCacheVerArg := sh.Arg(fallbackCacheVer)
	agentsList := probeAgentExecutablesList()

	script := fmt.Sprintf(`set -u
OS=$(uname -s 2>/dev/null || echo unknown)
ARCH=$(uname -m 2>/dev/null || echo unknown)
if [ "$OS" = "Darwin" ] && [ "$ARCH" = "x86_64" ]; then
  if [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = "1" ]; then
    ARCH=arm64
  fi
fi
HOST=$(hostname 2>/dev/null || uname -n 2>/dev/null || echo unknown)
DATA_DIR=%s
CACHE_VER=%s
FALLBACK_VER=%s
printf 'LMX_OS=%%s\n' "$OS"
printf 'LMX_ARCH=%%s\n' "$ARCH"
printf 'LMX_HOST=%%s\n' "$HOST"
printf 'LMX_HOME=%%s\n' "$HOME"
printf 'LMX_DATA_DIR=%%s\n' "$DATA_DIR"
WRITABLE=0
NOEXEC=0
if mkdir -p "$DATA_DIR/bin" 2>/dev/null; then
  PROBE="$DATA_DIR/.lmx-probe-$$"
  if printf '#!/bin/sh\necho ok\n' > "$PROBE" 2>/dev/null; then
    WRITABLE=1
    chmod 700 "$PROBE" 2>/dev/null || true
    if [ "$("$PROBE" 2>/dev/null || true)" != "ok" ]; then
      NOEXEC=1
    fi
    rm -f "$PROBE" 2>/dev/null || true
  fi
fi
printf 'LMX_WRITABLE=%%s\n' "$WRITABLE"
printf 'LMX_NOEXEC=%%s\n' "$NOEXEC"
has() { command -v "$1" >/dev/null 2>&1 && echo 1 || echo 0; }
printf 'LMX_CURL=%%s\n' "$(has curl)"
printf 'LMX_WGET=%%s\n' "$(has wget)"
printf 'LMX_TAR=%%s\n' "$(has tar)"
printf 'LMX_GZIP=%%s\n' "$(has gzip)"
if command -v sha256sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1; then
  printf 'LMX_SHA256=1\n'
else
  printf 'LMX_SHA256=0\n'
fi
CACHED="$DATA_DIR/bin/$CACHE_VER/leapmux"
if [ -x "$CACHED" ]; then
  printf 'LMX_CACHED=%%s\n' "$CACHED"
else
  printf 'LMX_CACHED=\n'
fi
FALLBACK_CACHED="$DATA_DIR/bin/$FALLBACK_VER/leapmux"
if [ -x "$FALLBACK_CACHED" ]; then
  printf 'LMX_FALLBACK_CACHED=%%s\n' "$FALLBACK_CACHED"
else
  printf 'LMX_FALLBACK_CACHED=\n'
fi
ANY_BIN=""
for b in "$DATA_DIR/bin/"*/leapmux; do
  if [ -x "$b" ]; then
    ANY_BIN="$b"
  fi
done
printf 'LMX_ANY_BIN=%%s\n' "$ANY_BIN"
EXIST=""
if command -v leapmux >/dev/null 2>&1; then
  EXIST=$(command -v leapmux)
elif [ -x "$HOME/.local/bin/leapmux" ]; then
  EXIST="$HOME/.local/bin/leapmux"
fi
printf 'LMX_EXIST=%%s\n' "$EXIST"
EVER=""
if [ -n "$EXIST" ]; then
  EVER=$("$EXIST" version 2>/dev/null | head -n 1 || true)
fi
printf 'LMX_EXIST_VER=%%s\n' "$EVER"
AGENTS=""
for a in %s; do
  if command -v "$a" >/dev/null 2>&1; then
    AGENTS="${AGENTS}${AGENTS:+,}$a"
  fi
done
printf 'LMX_AGENTS=%%s\n' "$AGENTS"
`, dataDirExpr, cacheVerArg, fallbackCacheVerArg, agentsList)

	stdout, stderr, err := runner.Exec(ctx, cfg, "/bin/sh -s", strings.NewReader(script))
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		// If the host key is unknown or changed, enrich with ProbeHostKey details.
		var se *SshError
		if errors.As(err, &se) {
			if se.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN || se.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
				return nil, enrichHostKeyError(ctx, runner, cfg, se)
			}
			return nil, se
		}
		if len(bytes.TrimSpace(stdout)) == 0 {
			return nil, ClassifyStderr(string(stderr), err)
		}
		return nil, err
	}

	probe, err := parseRemoteProbeForSource(string(stdout), cfg.GetBinarySource())
	if err != nil {
		return nil, err
	}
	// On cross-platform dev builds without a commit hash, EnsureRemoteBinary
	// caches under fallbackCacheVer rather than cacheVer (which hashes the local
	// host-arch binary). Promote it here so every caller (Test, Connect, status
	// updates) observes the reusable cached binary consistently.
	if probe.CachedBinaryPath == "" && probe.FallbackCachedBinaryPath != "" &&
		fallbackCacheVer != cacheVer &&
		(probe.OS != runtime.GOOS || probe.Arch != runtime.GOARCH) {
		probe.CachedBinaryPath = probe.FallbackCachedBinaryPath
	}
	return probe, nil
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
		AnyCachedBinaryPath:      strings.TrimSpace(kv["LMX_ANY_BIN"]),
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

// EnsureRemoteBinary executes LeapMux's zero-preinstall binary provisioning
// waterfall and returns the remote executable path ready for `_ssh-bridge`.
func EnsureRemoteBinary(
	ctx context.Context,
	runner *Runner,
	cfg *leapmuxv1.SshHostConfig,
	probe *RemoteProbe,
	opts BootstrapOptions,
	onProgress ProgressFunc,
) (string, error) {
	if runner == nil {
		runner = &Runner{}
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
	dataDir := effectiveRemoteDataDir(cfg)

	overridePath := strings.TrimSpace(opts.OverrideBinaryPath)
	if overridePath == "" {
		overridePath = strings.TrimSpace(os.Getenv(EnvSSHWorkerBinary))
	}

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
		if existing, ok := checkRemoteOverrideHash(ctx, runner, cfg, dataDir, overrideSubdir, sum); ok {
			return existing, nil
		}
		return uploadBinaryOverSSH(ctx, runner, cfg, probe, overridePath, sum, dataDir, overrideSubdir, onProgress)
	}

	// Step 1: Reuse cached version-matched binary (not used under EXISTING).
	if binarySource != leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING && probe.CachedBinaryPath != "" {
		return probe.CachedBinaryPath, nil
	}

	// Step 2: Reuse compatible binary already on remote PATH or ~/.local/bin/leapmux
	// ONLY when binary_source is AUTO or EXISTING and its reported version matches.
	if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO || binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING {
		if probe.ExistingBinaryPath != "" && isExistingBinaryCompatible(probe.ExistingBinaryVersion, expectedVer) {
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
	// or UPLOAD AND (probe.OS, probe.Arch) matches the host runtime.
	if (binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO || binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD) &&
		opts.LocalBinaryPath != "" &&
		probe.OS == runtime.GOOS && probe.Arch == runtime.GOARCH {
		if err := ValidateLocalBinaryForTarget(opts.LocalBinaryPath, probe.OS, probe.Arch); err == nil {
			sum, hashErr := sha256File(opts.LocalBinaryPath)
			if hashErr != nil {
				return "", fmt.Errorf("hash local worker binary: %w", hashErr)
			}
			return uploadBinaryOverSSH(ctx, runner, cfg, probe, opts.LocalBinaryPath, sum, dataDir, cacheVer, onProgress)
		}
	}

	provider := opts.BinaryProvider
	if provider == nil {
		provider = &BinaryProvider{}
	}

	// Step 4: Remote direct HTTPS download when binary_source is AUTO or DOWNLOAD.
	var prefetchedEntry *ReleaseEntry
	if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO || binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD {
		remotePath, fetched, dlErr := downloadBinaryDirectlyOnRemote(ctx, runner, cfg, probe, provider, dataDir, cacheVer, onProgress)
		if dlErr == nil {
			return remotePath, nil
		}
		prefetchedEntry = fetched
		if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD {
			return "", &SshError{
				Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
				Message: fmt.Sprintf("remote release download failed: %v", dlErr),
				Cause:   dlErr,
			}
		}
		// Under AUTO, fall through to Step 5 (local download + SSH upload) for
		// air-gapped remote hosts.
	}

	// Step 5: Local download + local cache + SSH stdin upload fallback.
	var (
		localBin string
		err      error
	)
	if prefetchedEntry != nil {
		localBin, err = provider.resolveLocalOrDownloadEntry(ctx, probe.OS, probe.Arch, *prefetchedEntry, onProgress)
	} else {
		localBin, err = provider.ResolveLocalOrDownload(ctx, probe.OS, probe.Arch, onProgress)
	}
	if err != nil {
		var se *SshError
		if errors.As(err, &se) {
			return "", se
		}
		return "", &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
			Message: fmt.Sprintf("failed to obtain leapmux binary for %s/%s: %v", probe.OS, probe.Arch, err),
			Cause:   err,
		}
	}
	sum, err := sha256File(localBin)
	if err != nil {
		return "", fmt.Errorf("hash locally cached binary: %w", err)
	}
	return uploadBinaryOverSSH(ctx, runner, cfg, probe, localBin, sum, dataDir, cacheVer, onProgress)
}

// isExistingBinaryCompatible reports whether a remote `leapmux version` banner
// matches expectedVersion.
func isExistingBinaryCompatible(existingVersionBanner, expectedVersion string) bool {
	want := strings.TrimPrefix(strings.TrimSpace(expectedVersion), "v")
	if want == "" {
		return false
	}
	got := parseVersionToken(existingVersionBanner)
	if got == "" {
		return false
	}
	return got == want
}

func parseVersionToken(banner string) string {
	line := strings.TrimSpace(banner)
	if line == "" {
		return ""
	}
	fields := strings.Fields(line)
	for _, f := range fields {
		lower := strings.ToLower(f)
		if lower == "cli:" || lower == "leapmux" || lower == "version" {
			continue
		}
		tok := strings.TrimPrefix(f, "v")
		if tok != "" {
			return tok
		}
	}
	return ""
}

func checkRemoteOverrideHash(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig, dataDir, subdir, expectedSHA string) (string, bool) {
	sh := shellquote.ForOS("linux")
	script := fmt.Sprintf(`set -eu
DATA_DIR=%s
TARGET="$DATA_DIR/bin/"%s"/leapmux"
[ -x "$TARGET" ] || exit 1
%s
[ "$GOT" = %s ] || exit 1
printf '%%s\n' "$TARGET"
`, remoteDataDirExpr(dataDir), sh.Arg(subdir), posixSha256StdinSnippet("TARGET", "exit 1"), sh.Arg(expectedSHA))

	stdout, _, err := runner.Exec(ctx, cfg, "/bin/sh -s", strings.NewReader(script))
	if err != nil {
		return "", false
	}
	p := strings.TrimSpace(string(stdout))
	if p == "" {
		return "", false
	}
	return p, true
}

func uploadBinaryOverSSH(
	ctx context.Context,
	runner *Runner,
	cfg *leapmuxv1.SshHostConfig,
	probe *RemoteProbe,
	localPath, expectedSHA, dataDir, versionDir string,
	onProgress ProgressFunc,
) (string, error) {
	info, err := os.Stat(localPath)
	if err != nil {
		return "", fmt.Errorf("stat local binary: %w", err)
	}
	rawFile, err := os.Open(localPath)
	if err != nil {
		return "", fmt.Errorf("open local binary: %w", err)
	}
	defer func() { _ = rawFile.Close() }()

	if onProgress != nil {
		onProgress(leapmuxv1.SshHostStage_SSH_HOST_STAGE_UPLOADING_BINARY, fmt.Sprintf("Uploading leapmux (%s/%s)", probe.OS, probe.Arch), 0)
	}

	randSuffix := randomHexSuffix()
	safeVersionDir := sanitizePathToken(versionDir)
	unpackCmd := `cat > "$TMP"`
	if probe.HasGzip {
		unpackCmd = `gzip -dc > "$TMP"`
	}

	// Build a single-line POSIX sh script containing ZERO single quotes, ZERO
	// backslashes, and ZERO newlines so `/bin/sh -c '...'` works identically
	// under bash, zsh, dash, fish, tcsh, csh, and nu login shells while stdin
	// remains free to carry the binary stream.
	innerScript := fmt.Sprintf(
		`set -eu; DATA_DIR=%s; BIN_DIR="$DATA_DIR/bin/%s"; TARGET="$BIN_DIR/leapmux"; TMP="$TARGET.tmp.%s"; cleanup() { rm -f "$TMP"; }; trap cleanup EXIT; mkdir -p "$BIN_DIR"; %s; if command -v sha256sum >/dev/null 2>&1; then GOT=$(sha256sum < "$TMP" | cut -d " " -f 1); elif command -v shasum >/dev/null 2>&1; then GOT=$(shasum -a 256 < "$TMP" | cut -d " " -f 1); else GOT=%s; fi; if [ "$GOT" != %s ]; then echo "uploaded binary sha256 mismatch: got $GOT" >&2; exit 1; fi; chmod 755 "$TMP"; mv -f "$TMP" "$TARGET"; ln -sf leapmux "$BIN_DIR/lmx"; trap - EXIT; echo "$TARGET"`,
		remoteDataDirUploadExpr(dataDir), safeVersionDir, randSuffix, unpackCmd, expectedSHA, expectedSHA,
	)
	remoteCmd := "/bin/sh -c '" + innerScript + "'"

	progressReader := &countingReader{
		r:     rawFile,
		total: info.Size(),
		onPercent: func(pct int32) {
			if onProgress != nil {
				onProgress(leapmuxv1.SshHostStage_SSH_HOST_STAGE_UPLOADING_BINARY, fmt.Sprintf("Uploading leapmux (%s/%s)", probe.OS, probe.Arch), pct)
			}
		},
	}

	var stdinReader io.Reader = progressReader
	if probe.HasGzip {
		pr, pw := io.Pipe()
		gzipDone := make(chan struct{})
		go func() {
			defer close(gzipDone)
			gz := gzip.NewWriter(pw)
			_, copyErr := io.Copy(gz, progressReader)
			closeErr := gz.Close()
			if copyErr != nil {
				_ = pw.CloseWithError(copyErr)
				return
			}
			_ = pw.CloseWithError(closeErr)
		}()
		stdinReader = pr
		// Close pr and wait for the gzip goroutine to exit BEFORE rawFile.Close()
		// runs and before returning so no late onProgress callback or rawFile read
		// can race with caller teardown.
		defer func() {
			_ = pr.Close()
			<-gzipDone
		}()
	}

	stdout, stderr, err := runner.Exec(ctx, cfg, remoteCmd, stdinReader)
	if err != nil {
		return "", fmt.Errorf("upload leapmux binary over SSH: %w (stderr: %s)", err, strings.TrimSpace(string(stderr)))
	}
	if onProgress != nil {
		onProgress(leapmuxv1.SshHostStage_SSH_HOST_STAGE_UPLOADING_BINARY, "Upload verified", 100)
	}
	remotePath := strings.TrimSpace(string(stdout))
	if remotePath == "" {
		return "", errors.New("remote upload script returned empty binary path")
	}
	return remotePath, nil
}

func downloadBinaryDirectlyOnRemote(
	ctx context.Context,
	runner *Runner,
	cfg *leapmuxv1.SshHostConfig,
	probe *RemoteProbe,
	provider *BinaryProvider,
	dataDir, cacheVer string,
	onProgress ProgressFunc,
) (string, *ReleaseEntry, error) {
	if !probe.HasTar || (!probe.HasCurl && !probe.HasWget) {
		return "", nil, errors.New("remote host lacks tar or curl/wget for direct download")
	}
	entry, err := provider.FetchReleaseEntry(ctx, probe.OS, probe.Arch)
	if err != nil {
		return "", nil, err
	}
	if onProgress != nil {
		onProgress(leapmuxv1.SshHostStage_SSH_HOST_STAGE_DOWNLOADING_BINARY, fmt.Sprintf("Downloading %s on remote host", entry.Role), -1)
	}

	randSuffix := randomHexSuffix()
	sh := shellquote.ForOS("linux")

	var fetchCmd string
	if probe.HasCurl {
		fetchCmd = fmt.Sprintf(`curl -fsSL --retry 2 --proto '=https' --proto-redir '=https' -o "$ARCHIVE" %s`, sh.Arg(entry.URL))
	} else {
		fetchCmd = fmt.Sprintf(`wget -q -O "$ARCHIVE" %s`, sh.Arg(entry.URL))
	}

	remoteScript := fmt.Sprintf(`set -eu
DATA_DIR=%s
BIN_DIR="$DATA_DIR/bin/"%s
TARGET="$BIN_DIR/leapmux"
WORK="$DATA_DIR/.dl-tmp-"%s
cleanup() { rm -rf "$WORK"; }
trap cleanup EXIT
mkdir -p "$BIN_DIR" "$WORK"
ARCHIVE="$WORK/release.tar.gz"
%s
%s
if [ "$GOT" != %s ]; then
  echo "remote archive sha256 mismatch: got $GOT" >&2
  exit 1
fi
tar -xzf "$ARCHIVE" -C "$WORK"
EXTRACTED=$(find "$WORK" -type f -name leapmux | head -n 1)
[ -n "$EXTRACTED" ] || { echo "archive missing leapmux binary" >&2; exit 1; }
chmod 755 "$EXTRACTED"
mv -f "$EXTRACTED" "$TARGET"
ln -sf leapmux "$BIN_DIR/lmx"
printf '%%s\n' "$TARGET"
`, remoteDataDirExpr(dataDir), sh.Arg(cacheVer), sh.Arg(randSuffix), fetchCmd, posixSha256StdinSnippet("ARCHIVE", `echo "remote host lacks sha256sum and shasum" >&2; exit 1`), sh.Arg(entry.SHA256))

	stdout, stderr, err := runner.Exec(ctx, cfg, "/bin/sh -s", strings.NewReader(remoteScript))
	if err != nil {
		return "", &entry, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(stderr)))
	}
	remotePath := strings.TrimSpace(string(stdout))
	if remotePath == "" {
		return "", &entry, errors.New("remote download script returned empty binary path")
	}
	if onProgress != nil {
		onProgress(leapmuxv1.SshHostStage_SSH_HOST_STAGE_DOWNLOADING_BINARY, "Remote download verified", 100)
	}
	return remotePath, &entry, nil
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

type countingReader struct {
	r         io.Reader
	total     int64
	read      int64
	lastPct   int32
	onPercent func(int32)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.read += int64(n)
		if c.total > 0 && c.onPercent != nil {
			pct := int32((c.read * 100) / c.total)
			if pct > 100 {
				pct = 100
			}
			if pct != c.lastPct {
				c.lastPct = pct
				c.onPercent(pct)
			}
		}
	}
	return n, err
}
