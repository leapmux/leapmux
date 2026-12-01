package sshworker

import (
	"bytes"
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
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/util/version"
)

// ProgressFunc receives live progress updates during probing, uploading, or
// downloading a remote Worker binary.
type ProgressFunc func(stage, detail string, percent int32)

// RemoteProbe holds the platform, environment, and tool discovery returned by
// ProbeRemote over a single POSIX sh round-trip.
type RemoteProbe struct {
	OS                    string
	Arch                  string
	Hostname              string
	HomeDir               string
	ResolvedDataDir       string
	HomeWritable          bool
	HomeNoExec            bool
	HasCurl               bool
	HasWget               bool
	HasTar                bool
	HasGzip               bool
	HasSha256             bool
	ExistingBinaryPath    string
	ExistingBinaryVersion string
	CachedBinaryPath      string
	DetectedAgents        []string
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

// ProbeRemote probes the remote host's OS, CPU architecture, tools, directory
// executability/writability, existing/cached LeapMux binaries, and coding
// agents in one POSIX sh invocation.
func ProbeRemote(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig, cacheVer string) (*RemoteProbe, error) {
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
	sh := shellquote.ForOS("linux")
	dataDirExpr := remoteDataDirExpr(dataDir)
	cacheVerArg := sh.Arg(cacheVer)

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
for a in claude codex gemini copilot opencode goose aider pi amp cline kiro-cli qwen; do
  if command -v "$a" >/dev/null 2>&1; then
    AGENTS="${AGENTS}${AGENTS:+,}$a"
  fi
done
printf 'LMX_AGENTS=%%s\n' "$AGENTS"
`, dataDirExpr, cacheVerArg)

	stdout, stderr, err := runner.Exec(ctx, cfg, script, nil)
	if err != nil {
		// If the host key is unknown or changed, enrich with ProbeHostKey details.
		var se *SshError
		if errors.As(err, &se) && (se.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN || se.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED) {
			if hk, hkErr := ProbeHostKey(ctx, runner, cfg); hkErr == nil {
				se.HostKeyType = hk.KeyType
				se.HostKeyFingerprint = hk.Fingerprint
			}
			return nil, se
		}
		if len(bytes.TrimSpace(stdout)) == 0 {
			return nil, ClassifyStderr(string(stderr), err)
		}
		return nil, err
	}

	probe, err := parseRemoteProbe(string(stdout))
	if err != nil {
		return nil, err
	}
	return probe, nil
}

func parseRemoteProbe(output string) (*RemoteProbe, error) {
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
		OS:                    normOS,
		Arch:                  normArch,
		Hostname:              strings.TrimSpace(kv["LMX_HOST"]),
		HomeDir:               strings.TrimSpace(kv["LMX_HOME"]),
		ResolvedDataDir:       strings.TrimSpace(kv["LMX_DATA_DIR"]),
		HomeWritable:          kv["LMX_WRITABLE"] == "1",
		HomeNoExec:            kv["LMX_NOEXEC"] == "1",
		HasCurl:               kv["LMX_CURL"] == "1",
		HasWget:               kv["LMX_WGET"] == "1",
		HasTar:                kv["LMX_TAR"] == "1",
		HasGzip:               kv["LMX_GZIP"] == "1",
		HasSha256:             kv["LMX_SHA256"] == "1",
		ExistingBinaryPath:    strings.TrimSpace(kv["LMX_EXIST"]),
		ExistingBinaryVersion: strings.TrimSpace(kv["LMX_EXIST_VER"]),
		CachedBinaryPath:      strings.TrimSpace(kv["LMX_CACHED"]),
	}
	if agents := strings.TrimSpace(kv["LMX_AGENTS"]); agents != "" {
		probe.DetectedAgents = strings.Split(agents, ",")
	}

	if probe.HomeNoExec {
		return probe, &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REMOTE_NOEXEC,
			Message: fmt.Sprintf("remote directory %s is mounted noexec; configure a different remote_data_dir on an executable filesystem", nonEmptyOr(probe.ResolvedDataDir, DefaultRemoteDataDir)),
		}
	}
	if !probe.HomeWritable {
		return probe, &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
			Message: fmt.Sprintf("remote directory %s is not writable; check remote permissions or configure remote_data_dir", nonEmptyOr(probe.ResolvedDataDir, DefaultRemoteDataDir)),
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
	if probe.HomeNoExec {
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

	binarySource := cfg.GetBinarySource()
	if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UNSPECIFIED {
		binarySource = leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO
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
	// ONLY when binary_source is AUTO or EXISTING.
	if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO || binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING {
		if probe.ExistingBinaryPath != "" {
			return probe.ExistingBinaryPath, nil
		}
		if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING {
			return "", &SshError{
				Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
				Message: "binary_source=EXISTING requested, but no compatible leapmux binary was found on remote PATH or ~/.local/bin/leapmux",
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
	if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO || binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD {
		remotePath, dlErr := downloadBinaryDirectlyOnRemote(ctx, runner, cfg, probe, provider, dataDir, cacheVer, onProgress)
		if dlErr == nil {
			return remotePath, nil
		}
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
	localBin, err := provider.ResolveLocalOrDownload(ctx, probe.OS, probe.Arch, onProgress)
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

func checkRemoteOverrideHash(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig, dataDir, subdir, expectedSHA string) (string, bool) {
	sh := shellquote.ForOS("linux")
	script := fmt.Sprintf(`set -eu
DATA_DIR=%s
TARGET="$DATA_DIR/bin/"%s"/leapmux"
[ -x "$TARGET" ] || exit 1
if command -v sha256sum >/dev/null 2>&1; then
  GOT=$(sha256sum "$TARGET" | cut -d ' ' -f 1)
elif command -v shasum >/dev/null 2>&1; then
  GOT=$(shasum -a 256 "$TARGET" | cut -d ' ' -f 1)
else
  exit 1
fi
[ "$GOT" = %s ] || exit 1
printf '%%s\n' "$TARGET"
`, remoteDataDirExpr(dataDir), sh.Arg(subdir), sh.Arg(expectedSHA))

	stdout, _, err := runner.Exec(ctx, cfg, script, nil)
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
		onProgress("uploading_binary", fmt.Sprintf("Uploading leapmux (%s/%s)", probe.OS, probe.Arch), 0)
	}

	var randBuf [6]byte
	_, _ = rand.Read(randBuf[:])
	randSuffix := hex.EncodeToString(randBuf[:])

	sh := shellquote.ForOS("linux")
	unpackCmd := "cat > \"$TMP\""
	if probe.HasGzip {
		unpackCmd = "gzip -dc > \"$TMP\""
	}

	remoteScript := fmt.Sprintf(`set -eu
DATA_DIR=%s
BIN_DIR="$DATA_DIR/bin/"%s
TARGET="$BIN_DIR/leapmux"
TMP="$TARGET.tmp."%s
cleanup() { rm -f "$TMP"; }
trap cleanup EXIT
mkdir -p "$BIN_DIR"
%s
if command -v sha256sum >/dev/null 2>&1; then
  GOT=$(sha256sum "$TMP" | cut -d ' ' -f 1)
elif command -v shasum >/dev/null 2>&1; then
  GOT=$(shasum -a 256 "$TMP" | cut -d ' ' -f 1)
else
  GOT=%s
fi
if [ "$GOT" != %s ]; then
  echo "uploaded binary sha256 mismatch: got $GOT" >&2
  exit 1
fi
chmod 755 "$TMP"
mv -f "$TMP" "$TARGET"
ln -sf leapmux "$BIN_DIR/lmx"
trap - EXIT
printf '%%s\n' "$TARGET"
`, remoteDataDirExpr(dataDir), sh.Arg(versionDir), sh.Arg(randSuffix), unpackCmd, sh.Arg(expectedSHA), sh.Arg(expectedSHA))

	progressReader := &countingReader{
		r:     rawFile,
		total: info.Size(),
		onPercent: func(pct int32) {
			if onProgress != nil {
				onProgress("uploading_binary", fmt.Sprintf("Uploading leapmux (%s/%s)", probe.OS, probe.Arch), pct)
			}
		},
	}

	var stdinReader io.Reader = progressReader
	var pipeCleanup func()
	if probe.HasGzip {
		pr, pw := io.Pipe()
		go func() {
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
		pipeCleanup = func() { _ = pr.Close() }
		defer pipeCleanup()
	}

	stdout, stderr, err := runner.Exec(ctx, cfg, remoteScript, stdinReader)
	if err != nil {
		return "", fmt.Errorf("upload leapmux binary over SSH: %w (stderr: %s)", err, strings.TrimSpace(string(stderr)))
	}
	if onProgress != nil {
		onProgress("uploading_binary", "Upload verified", 100)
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
) (string, error) {
	if !probe.HasTar || (!probe.HasCurl && !probe.HasWget) {
		return "", errors.New("remote host lacks tar or curl/wget for direct download")
	}
	entry, err := provider.FetchReleaseEntry(ctx, probe.OS, probe.Arch)
	if err != nil {
		return "", err
	}
	if onProgress != nil {
		onProgress("downloading_binary", fmt.Sprintf("Downloading %s on remote host", entry.Role), -1)
	}

	var randBuf [6]byte
	_, _ = rand.Read(randBuf[:])
	randSuffix := hex.EncodeToString(randBuf[:])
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
if command -v sha256sum >/dev/null 2>&1; then
  GOT=$(sha256sum "$ARCHIVE" | cut -d ' ' -f 1)
elif command -v shasum >/dev/null 2>&1; then
  GOT=$(shasum -a 256 "$ARCHIVE" | cut -d ' ' -f 1)
else
  echo "remote host lacks sha256sum and shasum" >&2
  exit 1
fi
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
`, remoteDataDirExpr(dataDir), sh.Arg(cacheVer), sh.Arg(randSuffix), fetchCmd, sh.Arg(entry.SHA256))

	stdout, stderr, err := runner.Exec(ctx, cfg, remoteScript, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(stderr)))
	}
	remotePath := strings.TrimSpace(string(stdout))
	if remotePath == "" {
		return "", errors.New("remote download script returned empty binary path")
	}
	if onProgress != nil {
		onProgress("downloading_binary", "Remote download verified", 100)
	}
	return remotePath, nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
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
