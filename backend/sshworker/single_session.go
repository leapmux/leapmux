package sshworker

import (
	"bufio"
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
	maxSessionLineBytes  = 1 << 20
	uploadChunkSize      = 4 * 1024 * 1024
	uploadPipeBufSize    = 256 * 1024
)

var errSessionLineTooLong = errors.New("ssh session output line exceeded maximum length")

// SingleSession drives one authenticated OpenSSH `/bin/sh -s` process across
// remote probing, optional binary provisioning, and final `exec _ssh-bridge`
// handoff without opening additional SSH connections.
type SingleSession struct {
	refreshID        string
	removalSeen      bool
	removalConfirmed bool
	cancelOnce       sync.Once
	cleanupTimer     *time.Timer
	runner           *Runner
	cfg              *leapmuxv1.SshHostConfig
	proc             *BridgeProcess
	br               *bufio.Reader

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
			return nil, classifyContextError("", err)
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
	return attachDetachableCancel(ctx, func() {
		_ = s.proc.Close()
	})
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
sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum < "$1" | cut -d " " -f 1
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 < "$1" | cut -d " " -f 1
  else
    return 1
  fi
}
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
_refresh=""
_stage=""
_candidate=""
_candidate_id=""
_watch=""
_deadline=""
_transfer=""
stop_child() {
  if [ -n "$1" ]; then
    # SIGTERM can report success while a child blocked in read or a FIFO open
    # keeps running, and wait then stalls until the session deadline.
    # Stop direct descendants first so a deadline timer is not left behind.
    ps -A -o pid= -o ppid= 2>/dev/null | while read -r _pid _ppid; do
      if [ "$_ppid" = "$1" ]; then
        kill -KILL "$_pid" 2>/dev/null || :
      fi
    done
    kill -KILL "$1" 2>/dev/null || :
    # bash 3.2 can hang in wait after the child is already gone. Reap only
    # while the PID still exists, including as a zombie.
    if kill -0 "$1" 2>/dev/null; then
      wait "$1" 2>/dev/null || :
    fi
  fi
}
finish_session() {
  trap - EXIT INT TERM HUP
  stop_child "$_watch"
  stop_child "$_deadline"
  stop_child "$_transfer"
  if [ -n "$_up_work" ]; then rm -rf -- "$_up_work" 2>/dev/null || :; fi
  if [ -n "$_refresh" ]; then
    _disposition=REFRESH_UNCONFIRMED
    if rm -rf -- "$_refresh" && [ ! -e "$_refresh" ]; then _disposition=REFRESH_REMOVED; fi
    if [ -n "$_stage" ]; then printf '%s %s\n' "$_disposition" "$_stage"; fi
  fi
}
set_deadline() {
  stop_child "$_deadline"
  (
    sleep "$1" &
    _timer=$!
    trap 'stop_child "$_timer"; exit 0' TERM
    wait "$_timer" && kill -TERM "$$"
  ) </dev/null >/dev/null 2>&1 &
  _deadline=$!
}
file_identity() {
  [ -f "$1" ] && [ -x "$1" ] && [ ! -L "$1" ] || return 1
  case "$OS" in
    Darwin) stat -f '%d:%i' "$1" ;;
    Linux) stat -c '%d:%i' -- "$1" ;;
    *) return 1 ;;
  esac
}
watch_input() {
  # The gateway waits for our reply. EOF or any input before then cancels.
  # A stop signal exits the watcher. EOF or unexpected input cancels the session.
  (
    trap 'exit 0' HUP INT TERM
    IFS= read -r _unexpected <&3 || :
    kill -TERM "$$"
  ) &
  _watch=$!
}
join_input_watcher() {
  stop_child "$_watch"
  _watch=""
}
wait_transfer() {
  _transfer_status=0
  wait "$_transfer" || _transfer_status=$?
  _transfer=""
  return "$_transfer_status"
}
begin_transfer() {
  # A signal can arrive between starting a child and recording its PID.
  # Defer exit until finish_session can stop and join that child.
  _interrupted=0
  trap '_interrupted=1' HUP INT TERM
}
track_transfer() {
  _transfer=$!
  trap 'exit 1' HUP INT TERM
  [ "$_interrupted" = 0 ] || exit 1
}
read_upload_chunk() {
  _chunk_output="$1"
  shift
  if [ -z "$_stage" ]; then
    "$@" >> "$_chunk_output" 2>/dev/null
    return
  fi
  begin_transfer
  "$@" <&3 >> "$_chunk_output" 2>/dev/null &
  track_transfer
  wait_transfer
}
private_download() {
  _archive="$_refresh/release.tar.gz"
  _bin="$DATA_DIR/bin/$_dl_sub"
  mkdir -p "$_bin" "$_refresh/unpack" || return 1
  begin_transfer
  if [ "$_dl_tool" = curl ]; then
    curl -fsSL --proto '=https' --proto-redir '=https' -o "$_archive" "$_dl_url" </dev/null &
  else
    wget -q -O "$_archive" "$_dl_url" </dev/null &
  fi
  track_transfer
  watch_input
  if ! wait_transfer; then
    rm -f "$_archive" || exit 1
    join_input_watcher
    printf '__LEAPMUX_ERR__ remote download refused\n'
    return 0
  fi
  _got=$(sha256_file "$_archive") || return 1
  [ "$_got" = "$_dl_sha" ] || return 1
  begin_transfer
  tar -xzf "$_archive" -C "$_refresh/unpack" </dev/null &
  track_transfer
  wait_transfer || return 1
  _extracted=$(find "$_refresh/unpack" -type f -name leapmux | head -n 1)
  [ -n "$_extracted" ] && chmod 700 "$_extracted" && mv "$_extracted" "$_bin/leapmux" || return 1
  _candidate="$_bin/leapmux"
  join_input_watcher
  printf '__LEAPMUX_DOWNLOAD_OK__ %s\n' "$_candidate"
}
private_upload_finish() {
  _bin="$DATA_DIR/bin/$_up_sub"
  _candidate="$_bin/leapmux"
  watch_input
  if [ "$_up_gz" = 1 ]; then
    begin_transfer
    gzip -dc < "$_up_raw" > "$_candidate" &
    track_transfer
    wait_transfer || return 1
  else
    mv -- "$_up_raw" "$_candidate" || return 1
  fi
  _got=$(sha256_file "$_candidate") || return 1
  [ "$_got" = "$_up_sha" ] || return 1
  chmod 700 "$_candidate" && rm -rf -- "$_up_work" || return 1
  _up_work=""
  join_input_watcher
  printf '__LEAPMUX_UPLOAD_OK__ %s\n' "$_candidate"
}
trap finish_session EXIT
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
    REVIEWED_BINARY)
      case "$_lmx_rest" in *[!0-9a-f]*) exit 1;; esac
      [ "${#_lmx_rest}" = 16 ] && [ -z "$_stage" ] || exit 1
      _dir="$DATA_DIR/bin/reviewed-$_lmx_rest"
      _file="$_dir/leapmux"
      [ ! -L "$_dir" ] && [ ! -L "$_file" ] && [ -x "$DATA_DIR/bin" ] || exit 1
      if [ ! -e "$_dir" ] || { [ -d "$_dir" ] && [ -x "$_dir" ] && [ ! -e "$_file" ]; }; then
        _reviewed_path=""
        printf 'REVIEWED_MISS\n'
      elif _ident=$(file_identity "$_file"); then
        _reviewed_path="$_file"
        _reviewed_identity="$_ident"
        printf 'REVIEWED_BINARY %s %s\n' "$_ident" "$_file"
      else
        printf '__LEAPMUX_ERR__ invalid promoted executable\n'
      fi
      ;;
    BEGIN_REFRESH)
      case "$_lmx_rest" in *[!0-9a-f]*|0000000000000000*) exit 1;; esac
      [ "${#_lmx_rest}" = 32 ] && [ -z "$_stage" ] && [ -z "$_up_work" ] || exit 1
      _stage="$_lmx_rest"
      umask 077
      _refresh=$(mktemp -d "$DATA_DIR/.refresh-XXXXXXXX") || exit 1
      trap 'exit 1' HUP INT TERM
      DATA_DIR="$_refresh"
      exec 3<&0
      set_deadline 600
      printf 'REFRESH_READY\n'
      ;;
    INSPECT_REVIEWED)
      [ -z "$_stage" ] && [ -n "${_reviewed_path:-}" ] && [ "$_lmx_rest" = "$_reviewed_path" ] && [ "$(file_identity "$_reviewed_path")" = "$_reviewed_identity" ] || exit 1
      "$_reviewed_path" --worker-preflight </dev/null || exit 1
      [ "$(file_identity "$_reviewed_path")" = "$_reviewed_identity" ] || exit 1
      printf 'REVIEWED_INSPECTED\n'
      ;;
    INSPECT_REFRESH)
      [ -n "$_stage" ] && [ -n "$_candidate" ] && [ -z "$_candidate_id" ] && [ "$_lmx_rest" = "$_candidate" ] || exit 1
      _candidate_id=$(file_identity "$_candidate") || exit 1
      begin_transfer
      "$_candidate" --worker-preflight </dev/null >"$_refresh/build" &
      track_transfer
      watch_input
      wait_transfer || exit 1
      join_input_watcher
      [ "$(wc -c < "$_refresh/build")" -le 65536 ] || exit 1
      set_deadline 120
      cat "$_refresh/build" || exit 1
      printf 'REVIEWED_INSPECTED\n'
      ;;
    CHECK_OVERRIDE)
      [ -z "$_stage" ] || exit 1
      _sub="${_lmx_rest%% *}"
      _sha="${_lmx_rest#* }"
      if _out=$( (
        set -eu
        TARGET="$DATA_DIR/bin/$_sub/leapmux"
        [ -x "$TARGET" ] || exit 1
        GOT=$(sha256_file "$TARGET") || exit 1
        [ "$GOT" = "$_sha" ] || exit 1
        printf '%s' "$TARGET"
      ) 2>/dev/null ); then
        printf '__LEAPMUX_OVERRIDE_OK__ %s\n' "$_out"
      else
        printf '__LEAPMUX_OVERRIDE_MISS__\n'
      fi
      ;;
    UPLOAD_BEGIN)
      if [ -n "$_up_work" ]; then
        rm -rf -- "$_up_work" 2>/dev/null || true
      fi
      _up_sub="${_lmx_rest%% *}"
      _rem1="${_lmx_rest#* }"
      case "$_up_sub" in ""|.|..|*[!a-zA-Z0-9._-]*) exit 1;; esac
      [ -z "$_candidate" ] || exit 1
      _up_gz="${_rem1%% *}"
      _up_sha="${_rem1#* }"
      _up_work="$DATA_DIR/.up-tmp-$$"
      _up_raw="$_up_work/raw"
      _up_part="$_up_work/part"
      _up_expect=0
      _errf="$DATA_DIR/.err-$$"
      if (
        set -eu
        trap - EXIT
        rm -rf -- "$_up_work"
        mkdir -p "$DATA_DIR/bin/$_up_sub" "$_up_work"
        : > "$_up_raw"
      ) 2>"$_errf"; then
        rm -f "$_errf" 2>/dev/null || true
        printf '__LEAPMUX_UPLOAD_READY__\n'
      else
        _msg=$(tr '\r\n' '  ' < "$_errf" 2>/dev/null || true)
        rm -f "$_errf" 2>/dev/null || true
        rm -rf -- "$_up_work" 2>/dev/null || true
        _up_work=""
        printf '__LEAPMUX_ERR__ %s\n' "${_msg:-upload init failed}"
      fi
      ;;
    CHUNK)
      _rem="$_lmx_rest"
      _up_ok=1
      _up_expect=$((_up_expect + _rem))
      if [ "$HAS_HEAD_C" = "1" ]; then
        if ! read_upload_chunk "$_up_raw" head -c "$_rem"; then
          _up_ok=0
        else
          _have=$(wc -c < "$_up_raw" | tr -d ' \t')
          if [ "$_have" != "$_up_expect" ]; then
            _up_ok=0
          fi
        fi
      else
        while [ "$_rem" -gt 0 ]; do
          if ! read_upload_chunk /dev/null dd bs="$_rem" count=1 of="$_up_part"; then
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
        rm -rf -- "$_up_work" 2>/dev/null || true
        _up_work=""
        printf '__LEAPMUX_ERR__ chunk read failed\n'
        exit 1
      fi
      printf '__LEAPMUX_CHUNK_OK__\n'
      ;;
    UPLOAD_END)
      if [ -n "$_stage" ]; then
        [ -n "$_up_work" ] || exit 1
        private_upload_finish || exit 1
        continue
      fi
      _errf="$DATA_DIR/.err-$$"
      if _out=$( (
        set -eu
        BIN_DIR="$DATA_DIR/bin/$_up_sub"
        TARGET="$BIN_DIR/leapmux"
        TMP="$TARGET.tmp.$$"
        cleanup() { rm -f "$TMP"; rm -rf -- "$_up_work"; }
        trap cleanup EXIT
        if [ "$_up_gz" = "1" ]; then
          gzip -dc < "$_up_raw" > "$TMP"
        else
          mv -f "$_up_raw" "$TMP"
        fi
        GOT=$(sha256_file "$TMP") || GOT="$_up_sha"
        if [ "$GOT" != "$_up_sha" ]; then
          echo "uploaded binary sha256 mismatch: got $GOT" >&2
          exit 1
        fi
        chmod 755 "$TMP"
        mv -f "$TMP" "$TARGET"
        ln -sf leapmux "$BIN_DIR/lmx"
        rm -rf -- "$_up_work"
        trap - EXIT
        printf '%s' "$TARGET"
      ) 2>"$_errf" ); then
        rm -f "$_errf" 2>/dev/null || true
        _up_work=""
        printf '__LEAPMUX_UPLOAD_OK__ %s\n' "$_out"
      else
        _msg=$(tr '\r\n' '  ' < "$_errf" 2>/dev/null || true)
        rm -f "$_errf" 2>/dev/null || true
        rm -rf -- "$_up_work" 2>/dev/null || true
        _up_work=""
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
      case "$_dl_sub" in ""|.|..|*[!a-zA-Z0-9._-]*) exit 1;; esac
      if [ -n "$_stage" ]; then
        [ -z "$_candidate" ] || exit 1
        private_download 2>"$_refresh/download.err" || exit 1
        continue
      fi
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
        # curl 8.14.1, which macOS 27.3 includes, exits with 0 after a failed
        # request when --retry is set. Such a request writes no file.
        [ -f "$ARCHIVE" ] || { echo "cannot download $_dl_url" >&2; exit 1; }
        GOT=$(sha256_file "$ARCHIVE") || { echo "remote host lacks sha256sum and shasum" >&2; exit 1; }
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
      if [ -n "$_stage" ]; then
        [ -n "$_candidate_id" ] && [ "$_candidate" = "$_lmx_rest" ] && [ "$(file_identity "$_candidate")" = "$_candidate_id" ] || exit 1
        # Keep the stage cleanup proof until a complete request arrives.
        IFS= read -r _request || exit 1
        [ "$(file_identity "$_candidate")" = "$_candidate_id" ] || exit 1
        stop_child "$_deadline"
        _deadline=""
        # A dispatched request can still be refused. Report cleanup separately.
        exec 3<&-
        printf '%s\n' "$_request" | "$_candidate" _ssh-bridge
        exit $?
      fi
      if [ "${_reviewed_path:-}" = "$_lmx_rest" ]; then
        [ "$(file_identity "$_reviewed_path")" = "$_reviewed_identity" ] || exit 1
      fi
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
		line, err := s.readReply()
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
		return classifyContextError(s.proc.Stderr(), ctx.Err())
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
	line, err := s.readReply()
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
	line, err := s.readReply()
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
	readyLine, err := s.readReply()
	if err != nil {
		return "", s.classifyFailure(ctx, fmt.Errorf("read UPLOAD_BEGIN reply: %w", err))
	}
	if msg, isErr := strings.CutPrefix(readyLine, sessionErrPrefix); isErr {
		return "", fmt.Errorf("remote upload init failed: %s", msg)
	}
	if readyLine != sessionUploadReadySentinel {
		return "", fmt.Errorf("unexpected UPLOAD_BEGIN reply %q", readyLine)
	}

	stream := newUploadStream(rawFile, info.Size(), probe, onProgress)
	defer stream.Close()

	buf := make([]byte, uploadChunkSize)
	for {
		if ctx != nil && ctx.Err() != nil {
			return "", classifyContextError(s.proc.Stderr(), ctx.Err())
		}
		// Coalesce reads into full uploadChunkSize chunks so remote framing
		// executes only a handful of `head -c` / `dd` invocations per binary.
		n, readErr := io.ReadFull(stream.reader, buf)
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
			ackLine, err := s.readReply()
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
	if err := stream.Wait(); err != nil {
		return "", fmt.Errorf("compress local binary: %w", err)
	}

	if _, err := io.WriteString(s.proc.Stdin, "UPLOAD_END\n"); err != nil {
		return "", s.classifyFailure(ctx, fmt.Errorf("send UPLOAD_END: %w", err))
	}
	resLine, err := s.readReply()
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
	remotePath, err := s.downloadBinaryEntry(ctx, probe, entry, cacheVer, onProgress)
	return remotePath, &entry, err
}

func (s *SingleSession) downloadBinaryEntry(
	ctx context.Context,
	probe *RemoteProbe,
	entry ReleaseEntry,
	cacheVer string,
	onProgress ProgressFunc,
) (string, error) {
	if !probe.HasTar || (!probe.HasCurl && !probe.HasWget) {
		return "", errors.New("remote host lacks tar or curl/wget for direct download")
	}
	if containsWhitespaceOrControl(entry.URL) || entry.URL == "" {
		return "", fmt.Errorf("invalid release download URL %q", entry.URL)
	}
	if !isPlainPosixToken(entry.SHA256) {
		return "", fmt.Errorf("invalid release SHA-256 %q", entry.SHA256)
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
		return "", s.classifyFailure(ctx, fmt.Errorf("send DOWNLOAD: %w", err))
	}
	resLine, err := s.readReply()
	if err != nil {
		return "", s.classifyFailure(ctx, fmt.Errorf("read DOWNLOAD reply: %w", err))
	}
	if msg, isErr := strings.CutPrefix(resLine, sessionErrPrefix); isErr {
		if s.refreshID != "" && msg == "remote download refused" {
			return "", errRefreshDownloadRefused
		}
		return "", errors.New(msg)
	}
	remotePath, ok := strings.CutPrefix(resLine, sessionDownloadOKPrefix)
	remotePath = strings.TrimSpace(remotePath)
	if !ok || remotePath == "" {
		return "", fmt.Errorf("unexpected DOWNLOAD reply %q", resLine)
	}
	if onProgress != nil {
		onProgress(leapmuxv1.SshHostStage_SSH_HOST_STAGE_DOWNLOADING_BINARY, "Remote download verified", 100)
	}
	return remotePath, nil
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
		if s.refreshID == "" {
			_ = s.proc.Close()
			_ = s.proc.Wait()
		}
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
	if s.refreshID != "" {
		return cause
	}
	_ = s.proc.Close()
	waitErr := s.proc.Wait()
	if ctx != nil && ctx.Err() != nil {
		return classifyContextError(s.proc.Stderr(), ctx.Err())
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
	return readSessionLineLimit(br, maxSessionLineBytes, false)
}

func readSessionLineLimit(br *bufio.Reader, maxBytes int, requireLF bool) (string, error) {
	var buf strings.Builder
	for {
		frag, err := br.ReadSlice('\n')
		if buf.Len()+len(frag) > maxBytes {
			return "", fmt.Errorf("%w (%d bytes)", errSessionLineTooLong, maxBytes)
		}
		if err == nil {
			buf.Write(frag[:len(frag)-1])
			line := buf.String()
			if requireLF {
				if strings.ContainsRune(line, '\r') {
					return "", errInvalidSessionReply
				}
				return line, nil
			}
			return strings.TrimRight(line, "\r"), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			buf.Write(frag)
			continue
		}
		if errors.Is(err, io.EOF) {
			if requireLF || buf.Len() == 0 && len(frag) == 0 {
				return "", io.EOF
			}
			buf.Write(frag)
			return strings.TrimRight(buf.String(), "\r\n"), nil
		}
		return "", err
	}
}

var errInvalidSessionReply = errors.New("invalid SSH session reply")

var errRefreshDownloadRefused = errors.New("the SSH host could not download the archive")

func (s *SingleSession) ReviewedBinary(key string) (path, identity string, err error) {
	if !isValidHexKey(key, 16) {
		return "", "", ErrHostChanged
	}
	if _, err := fmt.Fprintf(s.proc.Stdin, "REVIEWED_BINARY %s\n", key); err != nil {
		return "", "", err
	}
	line, err := s.readReply()
	if err != nil {
		return "", "", err
	}
	if line == "REVIEWED_MISS" {
		return "", "absent", nil
	}
	rest, ok := strings.CutPrefix(line, "REVIEWED_BINARY ")
	identity, path, found := strings.Cut(rest, " ")
	if !ok || !found || !promotionID.MatchString(identity) || !strings.HasPrefix(path, "/") || !strings.HasSuffix(path, "/bin/reviewed-"+key+"/leapmux") || strings.ContainsAny(path, "\r\n\x00") {
		return "", "", ErrHostChanged
	}
	return path, identity, nil
}

// InspectReviewedBinary observes the build of the selected promotion in the
// same session. The remote shell checks that selection before and after the read.
func (s *SingleSession) InspectReviewedBinary(path string) (*leapmuxv1.BuildInfo, error) {
	if path == "" || strings.ContainsAny(path, "\r\n\x00") {
		return nil, ErrHostChanged
	}
	if _, err := fmt.Fprintf(s.proc.Stdin, "INSPECT_REVIEWED %s\n", path); err != nil {
		return nil, err
	}
	return readReviewedBuild(func() (string, error) {
		return readSessionLineLimit(s.br, 64<<10, true)
	})
}

func (s *SingleSession) BeginRefresh(id string) error {
	if _, err := stageSequence(id); err != nil || s.refreshID != "" || !s.probed {
		return ErrHostChanged
	}
	s.refreshID = id
	if _, err := fmt.Fprintf(s.proc.Stdin, "BEGIN_REFRESH %s\n", id); err != nil {
		return err
	}
	line, err := s.readReply()
	if err != nil || line != "REFRESH_READY" {
		return ErrHostChanged
	}
	return nil
}

func (s *SingleSession) InspectRefresh(path string) (*leapmuxv1.BuildInfo, error) {
	if s.refreshID == "" || path == "" || strings.ContainsAny(path, "\r\n\x00") {
		return nil, ErrHostChanged
	}
	if _, err := fmt.Fprintf(s.proc.Stdin, "INSPECT_REFRESH %s\n", path); err != nil {
		return nil, err
	}
	return readReviewedBuild(func() (string, error) {
		return s.readReplyLimit(64 << 10)
	})
}

func readReviewedBuild(readLine func() (string, error)) (*leapmuxv1.BuildInfo, error) {
	line, err := readLine()
	if err != nil {
		return nil, err
	}
	build, err := ParseWorkerPreflight([]byte(line))
	if err != nil {
		return nil, err
	}
	ack, err := readLine()
	if err != nil {
		return nil, err
	}
	if ack != "REVIEWED_INSPECTED" {
		return nil, ErrHostChanged
	}
	return build, nil
}

// The transfer and cleanup share one reader. A remote timeout may replace
// any intermediate response with the final cleanup result.
func (s *SingleSession) readReply() (string, error) {
	return s.readReplyLimit(maxSessionLineBytes)
}

func (s *SingleSession) readReplyLimit(limit int) (string, error) {
	line, err := readSessionLineLimit(s.br, limit, s.refreshID != "")
	if err == nil && s.refreshID != "" && (strings.HasPrefix(line, "REFRESH_REMOVED ") || strings.HasPrefix(line, "REFRESH_UNCONFIRMED ")) {
		s.removalSeen = true
		s.removalConfirmed = line == "REFRESH_REMOVED "+s.refreshID
		return "", errCleanupUnconfirmed
	}
	return line, err
}

func (s *SingleSession) cancelRefresh() {
	s.cancelOnce.Do(func() {
		s.cleanupTimer = time.AfterFunc(10*time.Second, func() { _ = s.proc.Close() })
		_ = s.proc.Stdin.Close()
	})
}

func (s *SingleSession) finishRefresh() error {
	if s.refreshID == "" {
		_ = s.Close()
		return nil
	}
	s.cancelRefresh()
	defer s.cleanupTimer.Stop()
	for !s.removalSeen {
		if _, err := s.readReply(); err != nil {
			break
		}
	}
	if !s.removalSeen {
		_ = s.proc.Close()
	}
	_ = s.proc.Wait()
	if !s.removalConfirmed {
		return errCleanupUnconfirmed
	}
	return nil
}
