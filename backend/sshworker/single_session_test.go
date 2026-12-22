package sshworker

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/sshworker/sshtest"
	"github.com/leapmux/leapmux/util/procutil"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// chunkingWriter breaks every Write into tiny maxChunk-byte writes to exercise
// short-read handling in POSIX `dd` on pipes.
type chunkingWriter struct {
	w        io.Writer
	maxChunk int
}

func (c *chunkingWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		n := len(p)
		if n > c.maxChunk {
			n = c.maxChunk
		}
		written, err := c.w.Write(p[:n])
		total += written
		if err != nil {
			return total, err
		}
		p = p[written:]
	}
	return total, nil
}

func TestSingleSessionShortReadUploadAndSha256Rejection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh -s single session test runs on Unix")
	}

	shells := []string{"/bin/sh"}
	if dashPath, err := exec.LookPath("dash"); err == nil {
		shells = append(shells, dashPath)
	}

	// Deterministic ~210 KiB payload (> 3 chunks, non-multiple of 137) so both
	// raw and gzip streams cross multiple CHUNK frames and short pipe reads.
	payload := make([]byte, 210*1024+73)
	for i := range payload {
		payload[i] = byte((i*31 + i/257) & 0xff)
	}
	sumBytes := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sumBytes[:])
	wrongSHA := strings.Repeat("0", 64)

	for _, shell := range shells {
		for _, forceDDFallback := range []bool{false, true} {
			for _, useGzip := range []bool{false, true} {
				if forceDDFallback && useGzip {
					continue
				}
				name := fmt.Sprintf("%s_dd=%v_gzip=%v", filepath.Base(shell), forceDDFallback, useGzip)
				t.Run(name, func(t *testing.T) {
					remoteHome := t.TempDir()
					cmd := exec.Command(shell, "-s")
					env := append(os.Environ(), "HOME="+remoteHome)
					if forceDDFallback {
						// Shadow `head` with a wrapper rejecting `-c` so Phase 1 sets HAS_HEAD_C=0
						// and exercises the POSIX `dd` short-read fallback path.
						realHead, lookErr := exec.LookPath("head")
						require.NoError(t, lookErr)
						fakeBin := t.TempDir()
						testutil.WriteExecutable(t, filepath.Join(fakeBin, "head"), fmt.Sprintf("#!/bin/sh\nfor a in \"$@\"; do [ \"$a\" = \"-c\" ] && exit 1; done\nexec %q \"$@\"\n", realHead))
						env = append(env, "PATH="+fakeBin+":"+os.Getenv("PATH"))
					}
					cmd.Env = env
					stdinPipe, err := cmd.StdinPipe()
					require.NoError(t, err)
					stdoutPipe, err := cmd.StdoutPipe()
					require.NoError(t, err)
					var stderrBuf syncBuffer
					cmd.Stderr = &stderrBuf
					require.NoError(t, cmd.Start())
					t.Cleanup(func() {
						_ = stdinPipe.Close()
						_ = cmd.Process.Kill()
						_ = cmd.Wait()
					})

					// Wrap stdinPipe in a 137-byte chunkingWriter to simulate short
					// SSH packet reads inside the remote shell's `dd` loop.
					cw := &chunkingWriter{w: stdinPipe, maxChunk: 137}
					br := bufio.NewReaderSize(stdoutPipe, 64*1024)

					script := buildSingleSessionCompoundScript(DefaultRemoteDataDir, "1.0.0", "1.0.0")
					_, err = io.WriteString(cw, script)
					require.NoError(t, err)

					// Read through __LEAPMUX_PROBE_END__.
					var probeOut strings.Builder
					for {
						line, readErr := readSessionLine(br)
						require.NoError(t, readErr, "stderr: %s", stderrBuf.String())
						if line == sessionProbeEndSentinel {
							break
						}
						probeOut.WriteString(line)
						probeOut.WriteByte('\n')
					}
					assert.Contains(t, probeOut.String(), "LMX_WRITABLE=1")

					sendUpload := func(subdir, expectedSHA string, body []byte) string {
						gzFlag := 0
						wireBody := body
						if useGzip {
							gzFlag = 1
							var gzBuf bytes.Buffer
							gz := gzip.NewWriter(&gzBuf)
							_, wErr := gz.Write(body)
							require.NoError(t, wErr)
							require.NoError(t, gz.Close())
							wireBody = gzBuf.Bytes()
						}
						_, err := fmt.Fprintf(cw, "UPLOAD_BEGIN %s %d %s\n", subdir, gzFlag, expectedSHA)
						require.NoError(t, err)
						ready, err := readSessionLine(br)
						require.NoError(t, err)
						require.Equal(t, sessionUploadReadySentinel, ready)

						for off := 0; off < len(wireBody); {
							end := min(off+16384, len(wireBody))
							chunk := wireBody[off:end]
							_, err := fmt.Fprintf(cw, "CHUNK %d\n", len(chunk))
							require.NoError(t, err)
							_, err = cw.Write(chunk)
							require.NoError(t, err)
							ack, err := readSessionLine(br)
							require.NoError(t, err)
							require.Equal(t, sessionChunkOKSentinel, ack)
							off = end
						}
						_, err = io.WriteString(cw, "UPLOAD_END\n")
						require.NoError(t, err)
						reply, err := readSessionLine(br)
						require.NoError(t, err)
						return reply
					}

					// 1. Valid upload installs exact bytes and leaves framing in sync.
					okReply := sendUpload("override-good1", wantSHA, payload)
					require.True(t, strings.HasPrefix(okReply, sessionUploadOKPrefix), "got %q (stderr: %s)", okReply, stderrBuf.String())
					installedPath := strings.TrimSpace(strings.TrimPrefix(okReply, sessionUploadOKPrefix))
					gotBytes, err := os.ReadFile(installedPath)
					require.NoError(t, err)
					assert.Equal(t, payload, gotBytes)

					// 2. Follow-up CHECK_OVERRIDE proves zero parser/stdin desync.
					_, err = fmt.Fprintf(cw, "CHECK_OVERRIDE override-good1 %s\n", wantSHA)
					require.NoError(t, err)
					checkReply, err := readSessionLine(br)
					require.NoError(t, err)
					assert.Equal(t, sessionOverrideOKPrefix+installedPath, checkReply)

					// 3. Corrupted checksum returns __LEAPMUX_ERR__ without installing
					// and keeps the session alive.
					badReply := sendUpload("override-bad1", wrongSHA, payload)
					assert.True(t, strings.HasPrefix(badReply, sessionErrPrefix), "expected __LEAPMUX_ERR__, got %q", badReply)
					_, statErr := os.Stat(filepath.Join(remoteHome, ".leapmux-remote", "bin", "override-bad1", "leapmux"))
					assert.ErrorIs(t, statErr, os.ErrNotExist)

					// 4. QUIT exits cleanly with status 0.
					_, err = io.WriteString(cw, "QUIT\n")
					require.NoError(t, err)
					require.NoError(t, stdinPipe.Close())
					require.NoError(t, cmd.Wait())
				})
			}
		}
	}
}

func TestSingleSessionDownloadFailureFallsThroughToUpload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH single-session test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	// Fake curl on remote PATH that always exits 1 (simulating air-gapped
	// remote host), while local BinaryProvider serves a valid archive over HTTPS.
	fakeToolsDir := t.TempDir()
	testutil.WriteExecutable(t, filepath.Join(fakeToolsDir, "curl"), "#!/bin/sh\necho 'curl: network unreachable' >&2\nexit 1\n")
	testutil.WriteExecutable(t, filepath.Join(fakeToolsDir, "wget"), "#!/bin/sh\necho 'wget: network unreachable' >&2\nexit 1\n")

	// Package a host-valid binary inside a tar.gz release archive so Step 5
	// local download passes ValidateLocalBinaryForTarget, then verify the
	// uploaded bytes and run EXEC_BRIDGE on the exact same open session.
	hostBin := hostTargetBinaryBytes(t)
	tarGz, tarHex := buildReleaseTarGz(t, hostBin)

	role, err := ReleaseRole(runtime.GOOS, runtime.GOARCH)
	require.NoError(t, err)
	fileName := fmt.Sprintf("leapmux-v2.0.0-%s.tar.gz", role)

	var srvURL string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/stable.txt":
			_, _ = fmt.Fprintf(w, "%s %s %d %s/releases/%s\n", role, tarHex, len(tarGz), srvURL, fileName)
		case "/releases/" + fileName:
			_, _ = w.Write(tarGz)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	srvURL = ts.URL

	srv, err := sshtest.New(sshtest.Options{
		ExtraEnv: map[string]string{
			"PATH": fakeToolsDir + ":" + os.Getenv("PATH"),
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	cfgDir := t.TempDir()
	sshCfgPath, _, khPath, err := srv.WriteSSHConfig(cfgDir, "airgap")
	require.NoError(t, err)
	runner := &Runner{SSHConfigPath: sshCfgPath, KnownHostsPath: khPath}
	cfg := &leapmuxv1.SshHostConfig{
		Target:       "airgap",
		BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
	}
	require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
	srv.ResetAuthAttempts()

	ctx := testutil.WallClockContext(t)
	sess, err := OpenSingleSession(ctx, runner, cfg, nil)
	require.NoError(t, err)
	detach := sess.AttachContext(ctx)
	t.Cleanup(func() {
		detach()
		_ = sess.Close()
	})

	probe, err := sess.Probe(ctx, "2.0.0", "2.0.0")
	require.NoError(t, err)
	assert.True(t, probe.HasCurl)

	provider := &BinaryProvider{
		ReleasesURL: srvURL + "/releases",
		Channel:     "stable",
		CacheDir:    t.TempDir(),
		HTTPClient:  ts.Client(),
	}
	remoteBin, err := ensureRemoteBinaryOnSession(ctx, sess, cfg, probe, BootstrapOptions{
		ExpectedVersion: "2.0.0",
		BinaryProvider:  provider,
	}, nil)
	require.NoError(t, err)
	assert.NotEmpty(t, remoteBin)
	uploadedBytes, err := os.ReadFile(remoteBin)
	require.NoError(t, err)
	assert.Equal(t, hostBin, uploadedBytes)

	bridgeHelper := filepath.Join(t.TempDir(), "fake-bridge")
	testutil.WriteExecutable(t, bridgeHelper, "#!/bin/sh\nif [ \"$1\" = \"_ssh-bridge\" ]; then printf 'BRIDGE_OK\\n'; exit 0; fi\nexit 1\n")
	proc, br, err := sess.ExecBridge(bridgeHelper)
	require.NoError(t, err)
	detach()
	line, err := readSessionLine(br)
	require.NoError(t, err)
	assert.Equal(t, "BRIDGE_OK", line)
	require.NoError(t, proc.Wait())

	assert.Equal(t, int32(1), srv.AuthAttempts(), "probe + failed DOWNLOAD + fallback UPLOAD + EXEC_BRIDGE must all run on 1 SSH auth")
	private, err := OpenSingleSession(ctx, runner, cfg, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = private.Close() })
	privateProbe, err := private.Probe(ctx, "2.0.0", "2.0.0")
	require.NoError(t, err)
	require.NoError(t, private.BeginRefresh("00000000000000010000000000000001"))
	staged, err := ensureRemoteBinaryOnSession(ctx, private, cfg, privateProbe, BootstrapOptions{ExpectedVersion: "2.0.0", BinaryProvider: provider, ForceRefresh: true}, nil)
	require.NoError(t, err)
	require.Contains(t, staged, "/.refresh-")
	got, err := os.ReadFile(staged)
	require.NoError(t, err)
	assert.Equal(t, hostBin, got)
	require.NoError(t, private.finishRefresh())
	assert.NoFileExists(t, staged)
	assert.FileExists(t, remoteBin)
	assert.EqualValues(t, 2, srv.AuthAttempts())
}

func TestSingleSessionSurvivesCallerContextCancelAfterDetach(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH single-session test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	srv, err := sshtest.New(sshtest.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	cfgDir := t.TempDir()
	sshCfgPath, _, khPath, err := srv.WriteSSHConfig(cfgDir, "detachbox")
	require.NoError(t, err)
	runner := &Runner{SSHConfigPath: sshCfgPath, KnownHostsPath: khPath}
	cfg := &leapmuxv1.SshHostConfig{Target: "detachbox"}
	require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

	callerCtx, callerCancel := context.WithCancel(context.Background())
	sess, err := OpenSingleSession(callerCtx, runner, cfg, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close() })

	detach := sess.AttachContext(callerCtx)
	probe, err := sess.Probe(callerCtx, "1.0.0", "1.0.0")
	require.NoError(t, err)
	assert.True(t, probe.HomeWritable)

	// Detach callerCtx BEFORE canceling it: the underlying SSH session must stay alive.
	detach()
	callerCancel()

	// Session continues answering directives after callerCtx cancellation.
	require.NoError(t, sess.Ping(context.Background()))
	_, ok := sess.CheckOverrideHash(context.Background(), "override-none", strings.Repeat("a", 64))
	assert.False(t, ok)

	// Graceful close sends QUIT and exits cleanly.
	require.NoError(t, sess.CloseGraceful(5*time.Second))
}

func TestSingleSessionUploadLargeBinaryOverRealSSH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH single-session test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	srv, err := sshtest.New(sshtest.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	cfgDir := t.TempDir()
	sshCfgPath, _, khPath, err := srv.WriteSSHConfig(cfgDir, "largebox")
	require.NoError(t, err)
	runner := &Runner{SSHConfigPath: sshCfgPath, KnownHostsPath: khPath}
	cfg := &leapmuxv1.SshHostConfig{Target: "largebox"}
	require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

	// 16 MiB semi-compressible binary-like payload (~3:1 ratio, matching a real
	// compiled Go binary) exercises deflate's small ~240-byte internal writes
	// across real OpenSSH; without chunk coalescing and fast remote framing,
	// this spawns tens of thousands of remote subshells and times out.
	const payloadSize = 16 * 1024 * 1024
	payload := make([]byte, payloadSize)
	var x uint64 = 0x9e3779b97f4a7c15
	for i := 0; i < len(payload); i += 16 {
		// Half pseudo-random bytes, half repeating structure -> ~3:1 deflate ratio.
		if (i/64)%3 == 0 {
			x ^= x << 13
			x ^= x >> 7
			x ^= x << 17
			for j := 0; j < 16 && i+j < len(payload); j++ {
				payload[i+j] = byte(x >> (uint(j%8) * 8))
			}
		} else {
			for j := 0; j < 16 && i+j < len(payload); j++ {
				payload[i+j] = byte((i/256 + j*13) & 0xff)
			}
		}
	}
	sumBytes := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sumBytes[:])
	localPath := filepath.Join(t.TempDir(), "leapmux-large")
	require.NoError(t, os.WriteFile(localPath, payload, 0o600))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	sess, err := OpenSingleSession(ctx, runner, cfg, nil)
	require.NoError(t, err)
	detach := sess.AttachContext(ctx)
	t.Cleanup(func() {
		detach()
		_ = sess.Close()
	})

	probe, err := sess.Probe(ctx, "1.0.0", "1.0.0")
	require.NoError(t, err)

	var lastPct int32 = -1
	start := time.Now()
	remotePath, err := sess.UploadBinary(ctx, probe, localPath, wantSHA, "large-1", func(_ leapmuxv1.SshHostStage, msg string, pct int32) {
		if pct != lastPct && (pct%10 == 0 || pct <= 5 || pct == 100) {
			lastPct = pct
			t.Logf("progress t=%v pct=%d msg=%q", time.Since(start).Round(time.Millisecond), pct, msg)
		}
	})
	require.NoError(t, err, "stderr: %s", sess.proc.Stderr())
	t.Logf("uploaded 16 MiB in %v", time.Since(start).Round(time.Millisecond))

	gotBytes, err := os.ReadFile(remotePath)
	require.NoError(t, err)
	assert.Equal(t, payload, gotBytes)

	// Session must remain in sync for follow-up directives after large upload.
	require.NoError(t, sess.Ping(ctx))
	detach()
	require.NoError(t, sess.CloseGraceful(5*time.Second))
}

type infiniteByteReader byte

func (b infiniteByteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(b)
	}
	return len(p), nil
}

func TestReadSessionLineRejectsOverlongLine(t *testing.T) {
	t.Parallel()

	t.Run("rejects overlong line exceeding maximum length", func(t *testing.T) {
		t.Parallel()
		br := bufio.NewReaderSize(io.LimitReader(infiniteByteReader('a'), 2<<20), 4096)
		_, err := readSessionLine(br)
		require.Error(t, err)
	})

	t.Run("reads multi-buffer valid line and trims CRLF", func(t *testing.T) {
		t.Parallel()
		body := strings.Repeat("x", 90*1024)
		br := bufio.NewReaderSize(strings.NewReader(body+"\r\n"), 4096)
		got, err := readSessionLine(br)
		require.NoError(t, err)
		assert.Equal(t, body, got)
	})

	t.Run("reads EOF-terminated line without newline", func(t *testing.T) {
		t.Parallel()
		br := bufio.NewReaderSize(strings.NewReader("tail-line"), 4096)
		got, err := readSessionLine(br)
		require.NoError(t, err)
		assert.Equal(t, "tail-line", got)

		_, err = readSessionLine(br)
		assert.ErrorIs(t, err, io.EOF)
	})
}

func TestSessionAndBridgeDeadlineExceededMapsToTimeout(t *testing.T) {
	t.Parallel()

	t.Run("OpenSingleSession wraps DeadlineExceeded as TIMEOUT SshError", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		_, err := OpenSingleSession(ctx, &Runner{}, &leapmuxv1.SshHostConfig{Target: "devbox"}, nil)
		require.Error(t, err)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT, ErrorCodeOf(err))
	})

	t.Run("UploadBinary wraps DeadlineExceeded as TIMEOUT SshError", func(t *testing.T) {
		t.Parallel()
		localFile := filepath.Join(t.TempDir(), "bin")
		require.NoError(t, os.WriteFile(localFile, []byte("hello"), 0o600))

		prIn, pwIn := io.Pipe()
		prOut, pwOut := io.Pipe()
		defer func() {
			_ = prIn.Close()
			_ = pwIn.Close()
			_ = prOut.Close()
			_ = pwOut.Close()
		}()

		// Respond READY to UPLOAD_BEGIN, then expire ctx before the chunk loop.
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		go func() {
			brIn := bufio.NewReader(prIn)
			_, _ = brIn.ReadString('\n')
			_, _ = io.WriteString(pwOut, sessionUploadReadySentinel+"\n")
		}()

		sess := &SingleSession{
			proc: &BridgeProcess{Stdin: pwIn, Stdout: prOut},
			br:   bufio.NewReader(prOut),
		}
		_, err := sess.UploadBinary(ctx, &RemoteProbe{OS: "linux", Arch: "amd64"}, localFile, strings.Repeat("a", 64), "v1", nil)
		require.Error(t, err)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT, ErrorCodeOf(err))
	})

	t.Run("readSingleShotReplyLine wraps DeadlineExceeded as TIMEOUT SshError", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		proc := &BridgeProcess{}
		br := bufio.NewReader(strings.NewReader(""))
		_, err := readSingleShotReplyLine(ctx, &Runner{}, &leapmuxv1.SshHostConfig{Target: "devbox"}, proc, br)
		require.Error(t, err)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT, ErrorCodeOf(err))
	})
}

func TestSingleSessionAbortedUploadCleansUpRemoteTempDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh -s single session test runs on Unix")
	}

	remoteHome := t.TempDir()
	cmd := exec.Command("/bin/sh", "-s")
	cmd.Env = append(os.Environ(), "HOME="+remoteHome)
	stdinPipe, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdoutPipe, err := cmd.StdoutPipe()
	require.NoError(t, err)
	var stderrBuf syncBuffer
	cmd.Stderr = &stderrBuf
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = stdinPipe.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	br := bufio.NewReaderSize(stdoutPipe, 64*1024)
	script := buildSingleSessionCompoundScript(DefaultRemoteDataDir, "1.0.0", "1.0.0")
	_, err = io.WriteString(stdinPipe, script)
	require.NoError(t, err)

	var dataDir string
	for {
		line, readErr := readSessionLine(br)
		require.NoError(t, readErr, "stderr: %s", stderrBuf.String())
		if val, ok := strings.CutPrefix(line, "LMX_DATA_DIR="); ok {
			dataDir = val
		}
		if line == sessionProbeEndSentinel {
			break
		}
	}
	require.NotEmpty(t, dataDir)

	// Start an upload and send one chunk, then abort by closing stdin without UPLOAD_END.
	_, err = fmt.Fprintf(stdinPipe, "UPLOAD_BEGIN abort-test 0 %s\n", strings.Repeat("a", 64))
	require.NoError(t, err)
	ready, err := readSessionLine(br)
	require.NoError(t, err)
	require.Equal(t, sessionUploadReadySentinel, ready)

	_, err = io.WriteString(stdinPipe, "CHUNK 4\nabcd")
	require.NoError(t, err)
	ack, err := readSessionLine(br)
	require.NoError(t, err)
	require.Equal(t, sessionChunkOKSentinel, ack)

	matchesBefore, err := filepath.Glob(filepath.Join(dataDir, ".up-tmp-*"))
	require.NoError(t, err)
	require.NotEmpty(t, matchesBefore, "expected remote upload temp dir to exist during active upload")

	// Abort the session by closing stdin without UPLOAD_END.
	require.NoError(t, stdinPipe.Close())
	require.NoError(t, cmd.Wait())

	matchesAfter, err := filepath.Glob(filepath.Join(dataDir, ".up-tmp-*"))
	require.NoError(t, err)
	assert.Empty(t, matchesAfter, "aborted upload must clean up remote .up-tmp-* temp dir on exit")
}

// curl 8.14.1, which macOS 27.3 includes, exits with 0 after a failed request
// when --retry is set, and it writes no file. The reply must state the failed
// download, and not a missing file or a wrong checksum.
func TestSingleSessionReportsADownloadThatWroteNoFile(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX session fixture")
	}
	for tool, body := range map[string]string{
		"curl": "echo 'curl: (22) The requested URL returned error: 404' >&2\nexit 0\n",
		"wget": "exit 0\n",
	} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			testutil.WriteExecutable(t, filepath.Join(root, tool), "#!/bin/sh\n"+body)
			cmd := exec.CommandContext(testutil.WallClockContext(t), "/bin/sh", "-s")
			cmd.Env = append(os.Environ(), "HOME="+root, "PATH="+root+":"+os.Getenv("PATH"))
			input, err := cmd.StdinPipe()
			require.NoError(t, err)
			stdout, err := cmd.StdoutPipe()
			require.NoError(t, err)
			require.NoError(t, cmd.Start())
			_, err = io.WriteString(input, buildSingleSessionCompoundScript(DefaultRemoteDataDir, "v1", "v1"))
			require.NoError(t, err)
			// The client sends a directive only after the probe. dash reads its
			// input ahead, so an earlier directive would become a part of the
			// script, and the shell would run it as a command.
			reader := bufio.NewReader(stdout)
			for line := ""; strings.TrimSpace(line) != sessionProbeEndSentinel; {
				line, err = reader.ReadString('\n')
				require.NoError(t, err)
			}
			_, err = io.WriteString(input, "DOWNLOAD v1 "+tool+" "+strings.Repeat("a", 64)+" https://fixture.invalid/archive\n")
			require.NoError(t, err)
			require.NoError(t, input.Close())
			output, err := io.ReadAll(reader)
			require.NoError(t, err)
			require.NoError(t, cmd.Wait())
			_, reply, found := strings.Cut(string(output), "__LEAPMUX_ERR__ ")
			require.True(t, found, "%s", output)
			assert.Contains(t, reply, "cannot download https://fixture.invalid/archive")
			if tool == "curl" {
				assert.Contains(t, reply, "returned error: 404", "the message of the tool states the cause")
			}
		})
	}
}

func TestReviewedSessionCancellation(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX session fixture")
	}
	for _, scenario := range []string{"download", "interrupted launch", "expiry", "extraction", "inspection", "after upload", "partial upload", "upload deadline with head", "upload deadline with dd"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			ctx := testutil.WallClockContext(t)
			downloader := filepath.Join(root, "curl")
			testutil.WriteExecutable(t, downloader, "#!/bin/sh\necho STARTED\nexec cat < \"$HOME/blocked\"\n")
			require.NoError(t, exec.CommandContext(ctx, "mkfifo", filepath.Join(root, "blocked")).Run())
			if scenario == "extraction" {
				testutil.WriteExecutable(t, filepath.Join(root, "tar"), "#!/bin/sh\necho STARTED >&4\nexec cat < \"$HOME/blocked\"\n")
				testutil.WriteExecutable(t, downloader, "#!/bin/sh\nwhile [ \"$1\" != -o ]; do shift; done\nprintf archive > \"$2\"\n")
			}
			uploadDeadline := strings.HasPrefix(scenario, "upload deadline")
			deadline := filepath.Join(root, "deadline")
			if uploadDeadline {
				require.NoError(t, exec.CommandContext(ctx, "mkfifo", deadline).Run())
				reader := "head"
				readsChunk := `[ "$1" = -c ] && [ "$2" = 20 ]`
				if scenario == "upload deadline with dd" {
					reader = "dd"
					// The first dd reads the seven bytes already in the pipe.
					readsChunk = `[ "$1" = bs=13 ]`
				}
				readerPath, err := exec.LookPath(reader)
				require.NoError(t, err)
				readerScript := fmt.Sprintf(`#!/bin/sh
if %s; then printf 'READING %%s\n' "$$" >&4; fi
exec %q "$@"
`, readsChunk, readerPath)
				testutil.WriteExecutable(t, filepath.Join(root, reader), readerScript)
			}
			cmd := exec.CommandContext(ctx, "/bin/sh", "-s")
			cmd.Env = append(os.Environ(), "HOME="+root, "PATH="+root+":"+os.Getenv("PATH"))
			input, err := cmd.StdinPipe()
			require.NoError(t, err)
			output, err := cmd.StdoutPipe()
			require.NoError(t, err)
			owner := procutil.PrepareProcess(cmd)
			require.NoError(t, owner.Start())
			proc := &BridgeProcess{Cmd: cmd, Stdin: input, Stdout: output, owner: owner}
			t.Cleanup(func() { _ = proc.Close(); _ = proc.Wait() })
			session := &SingleSession{proc: proc, br: bufio.NewReader(output), probed: true}
			script := buildSingleSessionCompoundScript(DefaultRemoteDataDir, "v1", "v1")
			if scenario == "expiry" {
				script = strings.Replace(script, "set_deadline 600", "set_deadline 1", 1)
			}
			if scenario == "interrupted launch" {
				testutil.WriteExecutable(t, downloader, "#!/bin/sh\nexec cat < \"$HOME/blocked\"\n")
				// Deliver TERM after the shell starts the transfer, before it
				// records the PID for its exit trap.
				script = strings.ReplaceAll(script, "_transfer=$!", `printf 'LAUNCHED %s\n' "$!" >&4
  kill -TERM "$$"
  _transfer=$!`)
			}
			if scenario == "extraction" || scenario == "interrupted launch" || uploadDeadline {
				script = strings.Replace(script, "set -u", "set -u\nexec 4>&1", 1)
			}
			if uploadDeadline {
				script = strings.Replace(script, `sleep "$1" &`, `cat "$HOME/deadline" &`, 1)
			}
			if scenario == "upload deadline with dd" {
				script = strings.Replace(script, "printf '__LEAPMUX_PROBE_END__", "HAS_HEAD_C=0\nprintf '__LEAPMUX_PROBE_END__", 1)
			}
			_, err = io.WriteString(input, script)
			require.NoError(t, err)
			var dir string
			for {
				line, err := session.readReply()
				require.NoError(t, err)
				if strings.HasPrefix(line, "LMX_DATA_DIR=") {
					dir = strings.TrimPrefix(line, "LMX_DATA_DIR=")
				}
				if line == sessionProbeEndSentinel {
					break
				}
			}
			require.NotEmpty(t, dir)
			_, identity, err := session.ReviewedBinary("0123456789abcdef")
			require.NoError(t, err)
			require.Equal(t, "absent", identity)
			require.NoError(t, session.BeginRefresh("00000000000000011111222233334444"))
			switch scenario {
			case "download", "interrupted launch", "expiry", "extraction":
				hash := strings.Repeat("a", 64)
				if scenario == "extraction" {
					archive := filepath.Join(root, "expected-archive")
					require.NoError(t, os.WriteFile(archive, []byte("archive"), 0o600))
					hash, err = sha256File(archive)
					require.NoError(t, err)
				}
				_, err = fmt.Fprintf(input, "DOWNLOAD v1 curl %s https://fixture.invalid/archive\n", hash)
				require.NoError(t, err)
				started, err := session.readReply()
				require.NoError(t, err)
				if scenario == "interrupted launch" {
					pid, ok := strings.CutPrefix(started, "LAUNCHED ")
					require.True(t, ok)
					require.Regexp(t, "^[1-9][0-9]*$", pid)
					require.NoError(t, output.(*os.File).SetReadDeadline(time.Now().Add(10*time.Second)))
					for !session.removalSeen {
						if _, err := session.readReply(); err != nil {
							break
						}
					}
					require.True(t, session.removalConfirmed)
					require.NoError(t, exec.CommandContext(ctx, "/bin/sh", "-c", `! kill -0 "$1" 2>/dev/null`, "sh", pid).Run(), "a removal receipt must follow transfer exit")
				} else {
					require.Equal(t, "STARTED", started)
				}
				if scenario == "expiry" {
					_, err = session.readReply()
					require.Error(t, err)
				}
			case "partial upload", "upload deadline with head", "upload deadline with dd":
				_, err = fmt.Fprintf(input, "UPLOAD_BEGIN v1 0 %s\n", strings.Repeat("a", 64))
				require.NoError(t, err)
				_, err = session.readReply()
				require.NoError(t, err)
				_, err = io.WriteString(input, "CHUNK 20\npartial")
				require.NoError(t, err)
				if uploadDeadline {
					started, err := session.readReply()
					require.NoError(t, err)
					pid, ok := strings.CutPrefix(started, "READING ")
					require.True(t, ok, "expected a stalled chunk reader, got %q", started)
					require.Regexp(t, `^[1-9][0-9]*$`, pid)
					require.NoError(t, exec.CommandContext(ctx, "/bin/sh", "-c", `printf x > "$1"`, "sh", deadline).Run())
					require.NoError(t, output.(*os.File).SetReadDeadline(time.Now().Add(10*time.Second)))
					_, err = session.readReply()
					require.True(t, session.removalConfirmed, "expected matching cleanup proof with input still open, got %v", err)
					require.NoError(t, exec.CommandContext(ctx, "/bin/sh", "-c", `! kill -0 "$1" 2>/dev/null`, "sh", pid).Run(), "the cleanup proof must follow chunk reader exit")
				}
			case "after upload", "inspection":
				path := filepath.Join(root, "fixture")
				helper := `#!/bin/sh
printf '%s\n' '{"lifecycle":true,"build":{"version":"older","commitHash":"","commitTime":"","buildTime":"","branch":""}}'
`
				if scenario == "inspection" {
					helper = "#!/bin/sh\nprintf x > \"$HOME/inspecting\"\nexec cat < \"$HOME/blocked\"\n"
				}
				testutil.WriteExecutable(t, path, helper)
				hash, err := sha256File(path)
				require.NoError(t, err)
				staged, err := session.UploadBinary(ctx, &RemoteProbe{HasSha256: true}, path, hash, "v1", nil)
				require.NoError(t, err)
				if scenario == "inspection" {
					_, err := fmt.Fprintf(input, "INSPECT_REFRESH %s\n", staged)
					require.NoError(t, err)
					require.Eventually(t, func() bool {
						_, err := os.Stat(filepath.Join(root, "inspecting"))
						return err == nil
					}, 5*time.Second, 10*time.Millisecond)
				} else {
					build, err := session.InspectRefresh(staged)
					require.NoError(t, err)
					require.Equal(t, "older", build.Version)
				}
			}
			require.NoError(t, session.finishRefresh())
			remaining, err := filepath.Glob(filepath.Join(dir, ".refresh-*"))
			require.NoError(t, err)
			require.Empty(t, remaining)
		})
	}
}

func TestReviewedCleanupProof(t *testing.T) {
	t.Parallel()
	const id = "00000000000000011111222233334444"
	for _, tt := range []struct {
		line      string
		confirmed bool
	}{
		{"REFRESH_REMOVED " + id, false},
		{"REFRESH_REMOVED " + id + "\r\r\n", false},
		{"REFRESH_REMOVED " + id + "\n", true},
		{"REFRESH_REMOVED " + id + "0\n", false},
		{"REFRESH_UNCONFIRMED " + id + "\n", false},
		{"", false},
	} {
		s := &SingleSession{br: bufio.NewReaderSize(strings.NewReader(tt.line), 16), refreshID: id}
		_, err := s.readReply()
		assert.Error(t, err)
		assert.Equal(t, tt.confirmed, s.removalConfirmed, "%q", tt.line)
	}
}
