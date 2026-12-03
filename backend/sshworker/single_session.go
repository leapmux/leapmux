package sshworker

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/util/version"
)

const (
	sessionProbeEndSentinel     = "__LEAPMUX_PROBE_END__"
	sessionOverrideOKPrefix     = "__LEAPMUX_OVERRIDE_OK__ "
	sessionOverrideMissSentinel = "__LEAPMUX_OVERRIDE_MISS__"
	sessionUploadReadySentinel  = "__LEAPMUX_UPLOAD_READY__"
	sessionChunkOKSentinel      = "__LEAPMUX_CHUNK_OK__"
	sessionUploadOKPrefix       = "__LEAPMUX_UPLOAD_OK__ "
	sessionDownloadOKPrefix     = "__LEAPMUX_DOWNLOAD_OK__ "
	sessionPongSentinel         = "__LEAPMUX_PONG__"
	sessionErrPrefix            = "__LEAPMUX_ERR__ "

	maxSessionProbeBytes = 256 * 1024
	uploadChunkSize      = 4 * 1024 * 1024
	uploadPipeBufSize    = 256 * 1024
)

// SingleSession drives one authenticated OpenSSH `/bin/sh -s` process across
// remote probing, optional binary provisioning, and final `exec _ssh-bridge`
// handoff without opening additional SSH connections.
type SingleSession struct {
	runner *Runner
	cfg    *leapmuxv1.SshHostConfig
	proc   *BridgeProcess
	br     *bufio.Reader

	mu         sync.Mutex
	probed     bool
	handedOff  bool
	closed     bool
	usedKeyIDs []string
}

// OpenSingleSession starts a single SSH `/bin/sh -s` session on
// context.Background() so caller cancellation can be attached via AttachContext
// and detached before parking or promoting the underlying SSH process.
func OpenSingleSession(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig, execCfg *AttemptExecConfig) (*SingleSession, error) {
	if runner == nil {
		runner = &Runner{}
	}
	if err := ValidateConfig(cfg); err != nil {
		return nil, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	proc, err := runner.StartSession(cfg, execCfg)
	if err != nil {
		return nil, err
	}
	return &SingleSession{
		runner: runner,
		cfg:    cfg,
		proc:   proc,
		br:     bufio.NewReaderSize(proc.Stdout, 64*1024),
	}, nil
}

// AttachContext links ctx cancellation to closing the underlying SSH process
// until the returned detach function is called. Detach must be invoked before
// handing the session or its BridgeProcess to any surviving owner.
func (s *SingleSession) AttachContext(ctx context.Context) (detach func()) {
	if s == nil || ctx == nil {
		return func() {}
	}
	var (
		mu       sync.Mutex
		detached bool
	)
	stop := context.AfterFunc(ctx, func() {
		mu.Lock()
		if detached {
			mu.Unlock()
			return
		}
		mu.Unlock()
		_ = s.proc.Close()
	})
	return func() {
		mu.Lock()
		detached = true
		mu.Unlock()
		stop()
	}
}

// UsedKeyIDs returns a copy of vault key IDs associated with this session.
func (s *SingleSession) UsedKeyIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.usedKeyIDs...)
}

// SetUsedKeyIDs records vault key IDs used while opening this session.
func (s *SingleSession) SetUsedKeyIDs(ids []string) {
	s.mu.Lock()
	s.usedKeyIDs = append([]string(nil), ids...)
	s.mu.Unlock()
}

const singleSessionCompoundScriptTemplate = `{
set -u
OS=$(uname -s 2>/dev/null || echo unknown)
ARCH=$(uname -m 2>/dev/null || echo unknown)
if [ "$OS" = "Darwin" ] && [ "$ARCH" = "x86_64" ]; then
  if [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = "1" ]; then
    ARCH=arm64
  fi
fi
HOST=$(hostname 2>/dev/null || uname -n 2>/dev/null || echo unknown)
DATA_DIR=__DATA_DIR_EXPR__
CACHE_VER=__CACHE_VER_ARG__
FALLBACK_VER=__FALLBACK_VER_ARG__
printf 'LMX_OS=%s\n' "$OS"
printf 'LMX_ARCH=%s\n' "$ARCH"
printf 'LMX_HOST=%s\n' "$HOST"
printf 'LMX_HOME=%s\n' "$HOME"
printf 'LMX_DATA_DIR=%s\n' "$DATA_DIR"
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
printf 'LMX_WRITABLE=%s\n' "$WRITABLE"
printf 'LMX_NOEXEC=%s\n' "$NOEXEC"
has() { command -v "$1" >/dev/null 2>&1 && echo 1 || echo 0; }
printf 'LMX_CURL=%s\n' "$(has curl)"
printf 'LMX_WGET=%s\n' "$(has wget)"
printf 'LMX_TAR=%s\n' "$(has tar)"
printf 'LMX_GZIP=%s\n' "$(has gzip)"
if command -v sha256sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1; then
  printf 'LMX_SHA256=1\n'
else
  printf 'LMX_SHA256=0\n'
fi
CACHED="$DATA_DIR/bin/$CACHE_VER/leapmux"
if [ -x "$CACHED" ]; then
  printf 'LMX_CACHED=%s\n' "$CACHED"
else
  printf 'LMX_CACHED=\n'
fi
FALLBACK_CACHED="$DATA_DIR/bin/$FALLBACK_VER/leapmux"
if [ -x "$FALLBACK_CACHED" ]; then
  printf 'LMX_FALLBACK_CACHED=%s\n' "$FALLBACK_CACHED"
else
  printf 'LMX_FALLBACK_CACHED=\n'
fi
EXIST=""
if command -v leapmux >/dev/null 2>&1; then
  EXIST=$(command -v leapmux)
elif [ -x "$HOME/.local/bin/leapmux" ]; then
  EXIST="$HOME/.local/bin/leapmux"
fi
printf 'LMX_EXIST=%s\n' "$EXIST"
EVER=""
if [ -n "$EXIST" ]; then
  EVER=$("$EXIST" version 2>/dev/null | head -n 1 || true)
fi
printf 'LMX_EXIST_VER=%s\n' "$EVER"
AGENTS=""
for a in __AGENTS_LIST__; do
  if command -v "$a" >/dev/null 2>&1; then
    AGENTS="${AGENTS}${AGENTS:+,}$a"
  fi
done
printf 'LMX_AGENTS=%s\n' "$AGENTS"
HAS_HEAD_C=0
if [ "$(printf 'ab' | head -c 1 2>/dev/null || true)" = "a" ]; then
  HAS_HEAD_C=1
fi
printf '__LEAPMUX_PROBE_END__\n'

_up_sub=""
_up_gz=""
_up_sha=""
_up_work=""
_up_raw=""
_up_part=""
_up_expect=0
while IFS= read -r _lmx_line; do
  case "$_lmx_line" in
    *" "*)
      _lmx_cmd="${_lmx_line%% *}"
      _lmx_rest="${_lmx_line#* }"
      ;;
    *)
      _lmx_cmd="$_lmx_line"
      _lmx_rest=""
      ;;
  esac
  case "$_lmx_cmd" in
    CHECK_OVERRIDE)
      _sub="${_lmx_rest%% *}"
      _sha="${_lmx_rest#* }"
      if _out=$( (
        set -eu
        TARGET="$DATA_DIR/bin/$_sub/leapmux"
        [ -x "$TARGET" ] || exit 1
        if command -v sha256sum >/dev/null 2>&1; then
          GOT=$(sha256sum < "$TARGET" | cut -d " " -f 1)
        elif command -v shasum >/dev/null 2>&1; then
          GOT=$(shasum -a 256 < "$TARGET" | cut -d " " -f 1)
        else
          exit 1
        fi
        [ "$GOT" = "$_sha" ] || exit 1
        printf '%s' "$TARGET"
      ) 2>/dev/null ); then
        printf '__LEAPMUX_OVERRIDE_OK__ %s\n' "$_out"
      else
        printf '__LEAPMUX_OVERRIDE_MISS__\n'
      fi
      ;;
    UPLOAD_BEGIN)
      _up_sub="${_lmx_rest%% *}"
      _rem1="${_lmx_rest#* }"
      _up_gz="${_rem1%% *}"
      _up_sha="${_rem1#* }"
      _up_work="$DATA_DIR/.up-tmp-$$"
      _up_raw="$_up_work/raw"
      _up_part="$_up_work/part"
      _up_expect=0
      _errf="$DATA_DIR/.err-$$"
      if (
        set -eu
        rm -rf "$_up_work"
        mkdir -p "$DATA_DIR/bin/$_up_sub" "$_up_work"
        : > "$_up_raw"
      ) 2>"$_errf"; then
        rm -f "$_errf" 2>/dev/null || true
        printf '__LEAPMUX_UPLOAD_READY__\n'
      else
        _msg=$(tr '\r\n' '  ' < "$_errf" 2>/dev/null || true)
        rm -f "$_errf" 2>/dev/null || true
        printf '__LEAPMUX_ERR__ %s\n' "${_msg:-upload init failed}"
      fi
      ;;
    CHUNK)
      _rem="$_lmx_rest"
      _up_ok=1
      _up_expect=$((_up_expect + _rem))
      if [ "$HAS_HEAD_C" = "1" ]; then
        if ! head -c "$_rem" >> "$_up_raw" 2>/dev/null; then
          _up_ok=0
        else
          _have=$(wc -c < "$_up_raw" | tr -d ' \t')
          if [ "$_have" != "$_up_expect" ]; then
            _up_ok=0
          fi
        fi
      else
        while [ "$_rem" -gt 0 ]; do
          if ! dd bs="$_rem" count=1 of="$_up_part" 2>/dev/null; then
            _up_ok=0
            break
          fi
          _got=$(wc -c < "$_up_part" | tr -d ' \t')
          if [ -z "$_got" ] || [ "$_got" -le 0 ]; then
            _up_ok=0
            break
          fi
          if ! cat "$_up_part" >> "$_up_raw"; then
            _up_ok=0
            break
          fi
          _rem=$((_rem - _got))
        done
      fi
      if [ "$_up_ok" -ne 1 ]; then
        rm -rf "$_up_work" 2>/dev/null || true
        printf '__LEAPMUX_ERR__ chunk read failed\n'
        exit 1
      fi
      printf '__LEAPMUX_CHUNK_OK__\n'
      ;;
    UPLOAD_END)
      _errf="$DATA_DIR/.err-$$"
      if _out=$( (
        set -eu
        BIN_DIR="$DATA_DIR/bin/$_up_sub"
        TARGET="$BIN_DIR/leapmux"
        TMP="$TARGET.tmp.$$"
        cleanup() { rm -f "$TMP"; rm -rf "$_up_work"; }
        trap cleanup EXIT
        if [ "$_up_gz" = "1" ]; then
          gzip -dc < "$_up_raw" > "$TMP"
        else
          mv -f "$_up_raw" "$TMP"
        fi
        if command -v sha256sum >/dev/null 2>&1; then
          GOT=$(sha256sum < "$TMP" | cut -d " " -f 1)
        elif command -v shasum >/dev/null 2>&1; then
          GOT=$(shasum -a 256 < "$TMP" | cut -d " " -f 1)
        else
          GOT="$_up_sha"
        fi
        if [ "$GOT" != "$_up_sha" ]; then
          echo "uploaded binary sha256 mismatch: got $GOT" >&2
          exit 1
        fi
        chmod 755 "$TMP"
        mv -f "$TMP" "$TARGET"
        ln -sf leapmux "$BIN_DIR/lmx"
        rm -rf "$_up_work"
        trap - EXIT
        printf '%s' "$TARGET"
      ) 2>"$_errf" ); then
        rm -f "$_errf" 2>/dev/null || true
        printf '__LEAPMUX_UPLOAD_OK__ %s\n' "$_out"
      else
        _msg=$(tr '\r\n' '  ' < "$_errf" 2>/dev/null || true)
        rm -f "$_errf" 2>/dev/null || true
        rm -rf "$_up_work" 2>/dev/null || true
        printf '__LEAPMUX_ERR__ %s\n' "${_msg:-upload failed}"
      fi
      ;;
    DOWNLOAD)
      _dl_sub="${_lmx_rest%% *}"
      _r1="${_lmx_rest#* }"
      _dl_tool="${_r1%% *}"
      _r2="${_r1#* }"
      _dl_sha="${_r2%% *}"
      _dl_url="${_r2#* }"
      _errf="$DATA_DIR/.err-$$"
      if _out=$( (
        set -eu
        BIN_DIR="$DATA_DIR/bin/$_dl_sub"
        TARGET="$BIN_DIR/leapmux"
        WORK="$DATA_DIR/.dl-tmp-$$"
        cleanup() { rm -rf "$WORK"; }
        trap cleanup EXIT
        mkdir -p "$BIN_DIR" "$WORK"
        ARCHIVE="$WORK/release.tar.gz"
        if [ "$_dl_tool" = "curl" ]; then
          curl -fsSL --retry 2 --proto '=https' --proto-redir '=https' -o "$ARCHIVE" "$_dl_url"
        else
          wget -q -O "$ARCHIVE" "$_dl_url"
        fi
        if command -v sha256sum >/dev/null 2>&1; then
          GOT=$(sha256sum < "$ARCHIVE" | cut -d " " -f 1)
        elif command -v shasum >/dev/null 2>&1; then
          GOT=$(shasum -a 256 < "$ARCHIVE" | cut -d " " -f 1)
        else
          echo "remote host lacks sha256sum and shasum" >&2
          exit 1
        fi
        if [ "$GOT" != "$_dl_sha" ]; then
          echo "remote archive sha256 mismatch: got $GOT" >&2
          exit 1
        fi
        tar -xzf "$ARCHIVE" -C "$WORK"
        EXTRACTED=$(find "$WORK" -type f -name leapmux | head -n 1)
        [ -n "$EXTRACTED" ] || { echo "archive missing leapmux binary" >&2; exit 1; }
        chmod 755 "$EXTRACTED"
        mv -f "$EXTRACTED" "$TARGET"
        ln -sf leapmux "$BIN_DIR/lmx"
        rm -rf "$WORK"
        trap - EXIT
        printf '%s' "$TARGET"
      ) 2>"$_errf" ); then
        rm -f "$_errf" 2>/dev/null || true
        printf '__LEAPMUX_DOWNLOAD_OK__ %s\n' "$_out"
      else
        _msg=$(tr '\r\n' '  ' < "$_errf" 2>/dev/null || true)
        rm -f "$_errf" 2>/dev/null || true
        printf '__LEAPMUX_ERR__ %s\n' "${_msg:-download failed}"
      fi
      ;;
    EXEC_BRIDGE)
      exec "$_lmx_rest" _ssh-bridge
      ;;
    PING)
      printf '__LEAPMUX_PONG__\n'
      ;;
    QUIT)
      exit 0
      ;;
    "")
      ;;
    *)
      printf '__LEAPMUX_ERR__ unknown directive\n'
      ;;
  esac
done
}
`

// buildSingleSessionCompoundScript constructs ONE top-level `{ ... }\n` POSIX
// compound block containing both Phase 1 (probe) and Phase 2 (control loop).
// Wrapping the entire script inside `{ ... }` guarantees `/bin/dash` parses
// the full block once before executing Phase 1 and never steals Phase 2
// directives or BootstrapEnvelope bytes into its parser lookahead buffer.
func buildSingleSessionCompoundScript(dataDir, cacheVer, fallbackCacheVer string) string {
	sh := shellquote.ForOS("linux")
	return strings.NewReplacer(
		"__DATA_DIR_EXPR__", remoteDataDirExpr(dataDir),
		"__CACHE_VER_ARG__", sh.Arg(cacheVer),
		"__FALLBACK_VER_ARG__", sh.Arg(fallbackCacheVer),
		"__AGENTS_LIST__", probeAgentExecutablesList(),
	).Replace(singleSessionCompoundScriptTemplate)
}

// Probe writes the single-session compound script on stdin and reads Phase 1
// probe output until `__LEAPMUX_PROBE_END__`, leaving the remote `/bin/sh -s`
// session ready for Phase 2 directives.
func (s *SingleSession) Probe(ctx context.Context, cacheVer, fallbackCacheVer string) (*RemoteProbe, error) {
	s.mu.Lock()
	if s.closed || s.handedOff {
		s.mu.Unlock()
		return nil, errors.New("ssh single session is closed")
	}
	if s.probed {
		s.mu.Unlock()
		return nil, errors.New("ssh single session already probed")
	}
	s.probed = true
	s.mu.Unlock()

	if cacheVer == "" {
		cacheVer = CacheVersion(version.Value, version.CommitHash, "")
	}
	if fallbackCacheVer == "" {
		fallbackCacheVer = CacheVersion(version.Value, version.CommitHash, "")
	}
	script := buildSingleSessionCompoundScript(effectiveRemoteDataDir(s.cfg), cacheVer, fallbackCacheVer)
	if _, err := io.WriteString(s.proc.Stdin, script); err != nil {
		return nil, s.classifyFailure(ctx, fmt.Errorf("write probe script: %w", err))
	}

	var out strings.Builder
	totalBytes := 0
	foundEnd := false
	for {
		line, err := readSessionLine(s.br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, s.classifyFailure(ctx, err)
		}
		if line == sessionProbeEndSentinel {
			foundEnd = true
			break
		}
		totalBytes += len(line) + 1
		if totalBytes > maxSessionProbeBytes {
			return nil, errors.New("remote probe output exceeded limit before sentinel")
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}

	if !foundEnd {
		return nil, s.classifyFailure(ctx, io.ErrUnexpectedEOF)
	}

	probe, err := parseRemoteProbeForSource(out.String(), s.cfg.GetBinarySource())
	if err != nil {
		return nil, err
	}
	if probe.CachedBinaryPath == "" && probe.FallbackCachedBinaryPath != "" &&
		fallbackCacheVer != cacheVer &&
		(probe.OS != runtime.GOOS || probe.Arch != runtime.GOARCH) {
		probe.CachedBinaryPath = probe.FallbackCachedBinaryPath
	}
	return probe, nil
}

// Ping sends a lightweight liveness probe to an already-probed remote
// `/bin/sh -s` session (used when adopting a parked Test session to confirm the
// remote shell is still alive before proceeding).
func (s *SingleSession) Ping(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	s.mu.Lock()
	if s.closed || s.handedOff {
		s.mu.Unlock()
		return errors.New("ssh single session is closed")
	}
	s.mu.Unlock()
	if _, err := io.WriteString(s.proc.Stdin, "PING\n"); err != nil {
		return err
	}
	line, err := readSessionLine(s.br)
	if err != nil {
		return err
	}
	if line != sessionPongSentinel {
		return fmt.Errorf("unexpected PING reply %q", line)
	}
	return nil
}

// CheckOverrideHash queries the remote session for an existing executable
// override binary matching expectedSHA without opening a new SSH process.
func (s *SingleSession) CheckOverrideHash(ctx context.Context, subdir, expectedSHA string) (string, bool) {
	if ctx != nil && ctx.Err() != nil {
		return "", false
	}
	safeSubdir := sanitizePathToken(subdir)
	if !isPlainPosixToken(expectedSHA) {
		return "", false
	}
	if _, err := fmt.Fprintf(s.proc.Stdin, "CHECK_OVERRIDE %s %s\n", safeSubdir, expectedSHA); err != nil {
		return "", false
	}
	line, err := readSessionLine(s.br)
	if err != nil {
		return "", false
	}
	if path, ok := strings.CutPrefix(line, sessionOverrideOKPrefix); ok && strings.TrimSpace(path) != "" {
		return strings.TrimSpace(path), true
	}
	return "", false
}

// UploadBinary streams localPath into the open remote `/bin/sh -s` session
// using short-read-safe `CHUNK` framing (with optional gzip compression) and
// verifies its SHA-256 checksum before atomically installing it.
func (s *SingleSession) UploadBinary(
	ctx context.Context,
	probe *RemoteProbe,
	localPath, expectedSHA, versionDir string,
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

	safeSubdir := sanitizePathToken(versionDir)
	gzFlag := 0
	if probe.HasGzip {
		gzFlag = 1
	}
	if _, err := fmt.Fprintf(s.proc.Stdin, "UPLOAD_BEGIN %s %d %s\n", safeSubdir, gzFlag, expectedSHA); err != nil {
		return "", s.classifyFailure(ctx, fmt.Errorf("send UPLOAD_BEGIN: %w", err))
	}
	readyLine, err := readSessionLine(s.br)
	if err != nil {
		return "", s.classifyFailure(ctx, fmt.Errorf("read UPLOAD_BEGIN reply: %w", err))
	}
	if msg, isErr := strings.CutPrefix(readyLine, sessionErrPrefix); isErr {
		return "", fmt.Errorf("remote upload init failed: %s", msg)
	}
	if readyLine != sessionUploadReadySentinel {
		return "", fmt.Errorf("unexpected UPLOAD_BEGIN reply %q", readyLine)
	}

	progressReader := &countingReader{
		r:     rawFile,
		total: info.Size(),
		onPercent: func(pct int32) {
			if onProgress != nil {
				onProgress(leapmuxv1.SshHostStage_SSH_HOST_STAGE_UPLOADING_BINARY, fmt.Sprintf("Uploading leapmux (%s/%s)", probe.OS, probe.Arch), pct)
			}
		},
	}

	var (
		streamReader io.Reader = progressReader
		gzipErr      error
		gzipDone     chan struct{}
		pr           *io.PipeReader
	)
	if probe.HasGzip {
		var pw *io.PipeWriter
		pr, pw = io.Pipe()
		gzipDone = make(chan struct{})
		go func() {
			defer close(gzipDone)
			// Buffer deflate's small internal writes (~240 bytes) before crossing
			// the unbuffered io.Pipe boundary.
			bw := bufio.NewWriterSize(pw, uploadPipeBufSize)
			gz, lvlErr := gzip.NewWriterLevel(bw, gzip.BestSpeed)
			if lvlErr != nil {
				gzipErr = lvlErr
				_ = pw.CloseWithError(lvlErr)
				return
			}
			_, copyErr := io.Copy(gz, progressReader)
			closeErr := gz.Close()
			if copyErr != nil {
				gzipErr = copyErr
				_ = pw.CloseWithError(copyErr)
				return
			}
			if closeErr != nil {
				gzipErr = closeErr
				_ = pw.CloseWithError(closeErr)
				return
			}
			flushErr := bw.Flush()
			gzipErr = flushErr
			_ = pw.CloseWithError(flushErr)
		}()
		streamReader = pr
		defer func() {
			_ = pr.Close()
			<-gzipDone
		}()
	}

	buf := make([]byte, uploadChunkSize)
	for {
		if ctx != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		// Coalesce reads into full uploadChunkSize chunks so remote framing
		// executes only a handful of `head -c` / `dd` invocations per binary.
		n, readErr := io.ReadFull(streamReader, buf)
		if n > 0 {
			if _, err := fmt.Fprintf(s.proc.Stdin, "CHUNK %d\n", n); err != nil {
				return "", s.classifyFailure(ctx, fmt.Errorf("write CHUNK header: %w", err))
			}
			if _, err := s.proc.Stdin.Write(buf[:n]); err != nil {
				return "", s.classifyFailure(ctx, fmt.Errorf("write CHUNK payload: %w", err))
			}
			// Wait for per-chunk acknowledgement before sending the next directive
			// so stdio-buffered `head -c` implementations (e.g. macOS BSD head)
			// never over-read subsequent directive bytes from the pipe.
			ackLine, err := readSessionLine(s.br)
			if err != nil {
				return "", s.classifyFailure(ctx, fmt.Errorf("read CHUNK reply: %w", err))
			}
			if msg, isErr := strings.CutPrefix(ackLine, sessionErrPrefix); isErr {
				return "", fmt.Errorf("upload leapmux binary chunk over SSH: %s", msg)
			}
			if ackLine != sessionChunkOKSentinel {
				return "", fmt.Errorf("unexpected CHUNK reply %q", ackLine)
			}
		}
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			break
		}
		if readErr != nil {
			return "", fmt.Errorf("read local binary stream: %w", readErr)
		}
	}
	if gzipDone != nil {
		<-gzipDone
		if gzipErr != nil {
			return "", fmt.Errorf("compress local binary: %w", gzipErr)
		}
	}

	if _, err := io.WriteString(s.proc.Stdin, "UPLOAD_END\n"); err != nil {
		return "", s.classifyFailure(ctx, fmt.Errorf("send UPLOAD_END: %w", err))
	}
	resLine, err := readSessionLine(s.br)
	if err != nil {
		return "", s.classifyFailure(ctx, fmt.Errorf("read UPLOAD_END reply: %w", err))
	}
	if msg, isErr := strings.CutPrefix(resLine, sessionErrPrefix); isErr {
		return "", fmt.Errorf("upload leapmux binary over SSH: %s", msg)
	}
	remotePath, ok := strings.CutPrefix(resLine, sessionUploadOKPrefix)
	remotePath = strings.TrimSpace(remotePath)
	if !ok || remotePath == "" {
		return "", fmt.Errorf("unexpected UPLOAD_END reply %q", resLine)
	}
	if onProgress != nil {
		onProgress(leapmuxv1.SshHostStage_SSH_HOST_STAGE_UPLOADING_BINARY, "Upload verified", 100)
	}
	return remotePath, nil
}

// DownloadBinary downloads a release archive directly on the remote host
// inside a subshell on the open SingleSession. Failures emit `__LEAPMUX_ERR__`
// without terminating `/bin/sh -s` so AUTO provisioning can fall through to
// Step 5 upload on the exact same session.
func (s *SingleSession) DownloadBinary(
	ctx context.Context,
	probe *RemoteProbe,
	provider *BinaryProvider,
	cacheVer string,
	onProgress ProgressFunc,
) (string, *ReleaseEntry, error) {
	if !probe.HasTar || (!probe.HasCurl && !probe.HasWget) {
		return "", nil, errors.New("remote host lacks tar or curl/wget for direct download")
	}
	entry, err := provider.FetchReleaseEntry(ctx, probe.OS, probe.Arch)
	if err != nil {
		return "", nil, err
	}
	if containsWhitespaceOrControl(entry.URL) || entry.URL == "" {
		return "", &entry, fmt.Errorf("invalid release download URL %q", entry.URL)
	}
	if !isPlainPosixToken(entry.SHA256) {
		return "", &entry, fmt.Errorf("invalid release SHA-256 %q", entry.SHA256)
	}
	if onProgress != nil {
		onProgress(leapmuxv1.SshHostStage_SSH_HOST_STAGE_DOWNLOADING_BINARY, fmt.Sprintf("Downloading %s on remote host", entry.Role), -1)
	}

	tool := "wget"
	if probe.HasCurl {
		tool = "curl"
	}
	safeSubdir := sanitizePathToken(cacheVer)
	if _, err := fmt.Fprintf(s.proc.Stdin, "DOWNLOAD %s %s %s %s\n", safeSubdir, tool, entry.SHA256, entry.URL); err != nil {
		return "", &entry, s.classifyFailure(ctx, fmt.Errorf("send DOWNLOAD: %w", err))
	}
	resLine, err := readSessionLine(s.br)
	if err != nil {
		return "", &entry, s.classifyFailure(ctx, fmt.Errorf("read DOWNLOAD reply: %w", err))
	}
	if msg, isErr := strings.CutPrefix(resLine, sessionErrPrefix); isErr {
		return "", &entry, errors.New(msg)
	}
	remotePath, ok := strings.CutPrefix(resLine, sessionDownloadOKPrefix)
	remotePath = strings.TrimSpace(remotePath)
	if !ok || remotePath == "" {
		return "", &entry, fmt.Errorf("unexpected DOWNLOAD reply %q", resLine)
	}
	if onProgress != nil {
		onProgress(leapmuxv1.SshHostStage_SSH_HOST_STAGE_DOWNLOADING_BINARY, "Remote download verified", 100)
	}
	return remotePath, &entry, nil
}

// ExecBridge executes `exec "$BIN" _ssh-bridge` on the remote `/bin/sh -s`
// session and transfers ownership of the underlying BridgeProcess and buffered
// stdout reader to the caller.
func (s *SingleSession) ExecBridge(binPath string) (*BridgeProcess, *bufio.Reader, error) {
	if binPath == "" || strings.ContainsAny(binPath, "\r\n\x00") {
		return nil, nil, fmt.Errorf("invalid remote bridge binary path %q", binPath)
	}
	s.mu.Lock()
	if s.closed || s.handedOff {
		s.mu.Unlock()
		return nil, nil, errors.New("ssh single session is closed or already handed off")
	}
	s.handedOff = true
	s.mu.Unlock()

	if _, err := fmt.Fprintf(s.proc.Stdin, "EXEC_BRIDGE %s\n", binPath); err != nil {
		_ = s.proc.Close()
		_ = s.proc.Wait()
		return nil, nil, ClassifyStderr(s.proc.Stderr(), fmt.Errorf("send EXEC_BRIDGE: %w", err))
	}
	return s.proc, s.br, nil
}

// CloseGraceful sends QUIT to the remote `/bin/sh -s` session and waits up to
// timeout for clean exit before escalating. Safe to call after ExecBridge or
// multiple times.
func (s *SingleSession) CloseGraceful(timeout time.Duration) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed || s.handedOff {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	_, _ = io.WriteString(s.proc.Stdin, "QUIT\n")
	return s.proc.GracefulClose(timeout)
}

// Close immediately terminates and reaps the underlying SSH process if not
// handed off. Safe to call multiple times.
func (s *SingleSession) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed || s.handedOff {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	_ = s.proc.Close()
	return s.proc.Wait()
}

func (s *SingleSession) classifyFailure(ctx context.Context, cause error) error {
	_ = s.proc.Close()
	waitErr := s.proc.Wait()
	if ctx != nil && ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return ctx.Err()
		}
		return ClassifyStderr(s.proc.Stderr(), ctx.Err())
	}
	effectiveErr := waitErr
	if effectiveErr == nil {
		effectiveErr = cause
	}
	classified := ClassifyStderr(s.proc.Stderr(), effectiveErr)
	if classified.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN ||
		classified.Code == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED {
		return enrichHostKeyError(ctx, s.runner, s.cfg, classified)
	}
	return classified
}

func readSessionLine(br *bufio.Reader) (string, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && len(line) > 0 {
			return strings.TrimRight(line, "\r\n"), nil
		}
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
