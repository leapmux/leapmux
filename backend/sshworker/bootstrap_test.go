package sshworker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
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
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/sshworker/sshtest"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/verifieddownload"
)

// makeMinimalELF64 creates a minimal valid 64-bit little-endian ELF executable
// header with the requested machine, type, OSABI, and entry point for tests.
func makeMinimalELF64(machine uint16, elfType uint16, osabi byte, entry uint64) []byte {
	hdr := make([]byte, 64)
	copy(hdr[0:4], "\x7fELF")
	hdr[4] = 2 // ELFCLASS64
	hdr[5] = 1 // ELFDATA2LSB
	hdr[6] = 1 // EV_CURRENT
	hdr[7] = osabi
	binary.LittleEndian.PutUint16(hdr[16:18], elfType)
	binary.LittleEndian.PutUint16(hdr[18:20], machine)
	binary.LittleEndian.PutUint32(hdr[20:24], 1)
	binary.LittleEndian.PutUint64(hdr[24:32], entry)
	binary.LittleEndian.PutUint16(hdr[52:54], 64) // e_ehsize
	return hdr
}

// makeMinimalMachO64 creates a minimal valid 64-bit little-endian Mach-O header
// with the given CPU and file type for tests.
func makeMinimalMachO64(cpu uint32, fileType uint32) []byte {
	hdr := make([]byte, 32)
	binary.LittleEndian.PutUint32(hdr[0:4], 0xfeedfacf) // Magic64
	binary.LittleEndian.PutUint32(hdr[4:8], cpu)
	binary.LittleEndian.PutUint32(hdr[8:12], 0)
	binary.LittleEndian.PutUint32(hdr[12:16], fileType)
	return hdr
}

// makeMinimalFatMachO wraps two Mach-O slices into a universal Mach-O fat binary.
func makeMinimalFatMachO(slices ...struct {
	cpu  uint32
	data []byte
}) []byte {
	hdrSize := 8 + len(slices)*20
	// Align each slice to 16 bytes.
	offsets := make([]int, len(slices))
	cur := (hdrSize + 15) &^ 15
	for i, s := range slices {
		offsets[i] = cur
		cur += (len(s.data) + 15) &^ 15
	}
	buf := make([]byte, cur)
	binary.BigEndian.PutUint32(buf[0:4], 0xcafebabe) // MagicFat
	binary.BigEndian.PutUint32(buf[4:8], uint32(len(slices)))
	for i, s := range slices {
		off := 8 + i*20
		binary.BigEndian.PutUint32(buf[off:off+4], s.cpu)
		binary.BigEndian.PutUint32(buf[off+4:off+8], 0)
		binary.BigEndian.PutUint32(buf[off+8:off+12], uint32(offsets[i]))
		binary.BigEndian.PutUint32(buf[off+12:off+16], uint32(len(s.data)))
		binary.BigEndian.PutUint32(buf[off+16:off+20], 4)
		copy(buf[offsets[i]:], s.data)
	}
	return buf
}

func buildReleaseTarGz(t *testing.T, binBytes []byte) (archive []byte, shaHex string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name: "leapmux",
		Mode: 0o755,
		Size: int64(len(binBytes)),
	}))
	_, err := tw.Write(binBytes)
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	archive = buf.Bytes()
	sum := sha256.Sum256(archive)
	return archive, hex.EncodeToString(sum[:])
}

func hostTargetBinaryBytes(t *testing.T) []byte {
	t.Helper()
	switch runtime.GOOS {
	case "darwin":
		cpu := uint32(0x0100000c) // CpuArm64
		if runtime.GOARCH == "amd64" {
			cpu = 0x01000007 // CpuAmd64
		}
		return makeMinimalMachO64(cpu, 2) // TypeExec
	case "linux":
		mach := uint16(62) // EM_X86_64
		if runtime.GOARCH == "arm64" {
			mach = 183 // EM_AARCH64
		}
		return makeMinimalELF64(mach, 2, 0, 0x401000) // ET_EXEC, ELFOSABI_NONE
	default:
		t.Skipf("unsupported host OS %s for bootstrap test", runtime.GOOS)
		return nil
	}
}

func startTrustedSSHTestServer(t *testing.T, extraEnv map[string]string) (*sshtest.Server, *Runner, *leapmuxv1.SshHostConfig) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the bootstrap fixture runs the remote host's POSIX shell locally")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}
	srv, err := sshtest.New(sshtest.Options{ExtraEnv: extraEnv})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	dir := t.TempDir()
	cfgPath, _, khPath, err := srv.WriteSSHConfig(dir, "bootbox")
	require.NoError(t, err)
	runner := &Runner{
		SSHConfigPath:  cfgPath,
		KnownHostsPath: khPath,
	}
	cfg := &leapmuxv1.SshHostConfig{Target: "bootbox"}
	probe, err := ProbeHostKey(context.Background(), runner, cfg)
	require.NoError(t, err)
	require.NoError(t, TrustHostKey(context.Background(), runner, cfg, probe.Fingerprint))
	return srv, runner, cfg
}

func TestBinaryProviderHTTPSOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("rejects http:// index URL and http:// archive URL", func(t *testing.T) {
		pHTTP := &BinaryProvider{ReleasesURL: "http://insecure.example.com/releases"}
		_, err := pHTTP.FetchReleaseEntry(ctx, "linux", "amd64")
		require.Error(t, err)
		require.EqualError(t, err, "release URL \"http://insecure.example.com/releases\" must use https://")

		// HTTPS index serving an http:// archive URL must be rejected.
		ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprintf(w, "cli-linux-amd64-tar %s 123 http://evil.example.com/leapmux.tar.gz\n", strings.Repeat("a", 64))
		}))
		defer ts.Close()

		pBadArchive := &BinaryProvider{
			ReleasesURL: ts.URL,
			HTTPClient:  ts.Client(),
			CacheDir:    t.TempDir(),
		}
		_, err = pBadArchive.FetchReleaseEntry(ctx, "linux", "amd64")
		require.Error(t, err)
		require.EqualError(t, err, "release index entry for cli-linux-amd64-tar: release URL \"http://evil.example.com/leapmux.tar.gz\" must use https://")
	})

	t.Run("verifies SHA-256 over TLS and refuses tampered archive with zero cached file", func(t *testing.T) {
		validELF := makeMinimalELF64(62, 2, 0, 0x401000)
		archiveBytes, goodSum := buildReleaseTarGz(t, validELF)

		var serveTampered bool
		var srvURL string
		ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/default.txt":
				_, _ = fmt.Fprintf(w, "# channel: stable\ncli-linux-amd64-tar %s %d %s/leapmux.tar.gz\n", goodSum, len(archiveBytes), srvURL)
			case "/leapmux.tar.gz":
				if serveTampered {
					tampered := append([]byte(nil), archiveBytes...)
					tampered[len(tampered)-1] ^= 0xff
					_, _ = w.Write(tampered)
					return
				}
				_, _ = w.Write(archiveBytes)
			default:
				http.NotFound(w, r)
			}
		}))
		defer ts.Close()
		srvURL = ts.URL

		cacheDir := t.TempDir()
		provider := &BinaryProvider{
			ReleasesURL: ts.URL,
			HTTPClient:  ts.Client(),
			CacheDir:    cacheDir,
		}

		// Tampered archive fails closed and leaves zero executable in cacheDir.
		serveTampered = true
		_, err := provider.ResolveLocalOrDownload(ctx, "linux", "amd64", nil)
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, ErrorCodeOf(err))
		assertNoCachedBinary(t, cacheDir)

		// Valid archive succeeds and caches executable.
		serveTampered = false
		gotPath, err := provider.ResolveLocalOrDownload(ctx, "linux", "amd64", nil)
		require.NoError(t, err)
		gotBytes, err := os.ReadFile(gotPath)
		require.NoError(t, err)
		assert.Equal(t, validELF, gotBytes)
	})

	t.Run("validates ELF (PIE/OSABI/shared-lib) and Mach-O (single + fat universal)", func(t *testing.T) {
		dir := t.TempDir()
		write := func(name string, data []byte) string {
			p := filepath.Join(dir, name)
			require.NoError(t, os.WriteFile(p, data, 0o600))
			return p
		}

		elfAmd64Exec := write("elf_amd64_exec", makeMinimalELF64(62, 2, 0, 0x401000))
		elfArm64PIE := write("elf_arm64_pie", makeMinimalELF64(183, 3, 3, 0x1000)) // ET_DYN + Entry!=0 + Linux ABI
		elfSharedLib := write("elf_so", makeMinimalELF64(62, 3, 0, 0))             // ET_DYN + Entry==0
		elfFreeBSD := write("elf_freebsd", makeMinimalELF64(62, 2, 9, 0x401000))   // ELFOSABI_FREEBSD
		machoArm64 := write("macho_arm64", makeMinimalMachO64(0x0100000c, 2))      // CpuArm64, TypeExec
		machoDylib := write("macho_dylib", makeMinimalMachO64(0x0100000c, 6))      // TypeDylib
		machoFat := write("macho_fat", makeMinimalFatMachO(
			struct {
				cpu  uint32
				data []byte
			}{0x01000007, makeMinimalMachO64(0x01000007, 2)},
			struct {
				cpu  uint32
				data []byte
			}{0x0100000c, makeMinimalMachO64(0x0100000c, 2)},
		))
		corrupt := write("corrupt", []byte("not-a-binary"))

		assert.NoError(t, ValidateLocalBinaryForTarget(elfAmd64Exec, "linux", "amd64"))
		assert.Error(t, ValidateLocalBinaryForTarget(elfAmd64Exec, "linux", "arm64"))
		assert.NoError(t, ValidateLocalBinaryForTarget(elfArm64PIE, "linux", "arm64"))
		assert.Error(t, ValidateLocalBinaryForTarget(elfSharedLib, "linux", "amd64"))
		assert.Error(t, ValidateLocalBinaryForTarget(elfFreeBSD, "linux", "amd64"))
		assert.NoError(t, ValidateLocalBinaryForTarget(machoArm64, "darwin", "arm64"))
		assert.Error(t, ValidateLocalBinaryForTarget(machoDylib, "darwin", "arm64"))
		assert.NoError(t, ValidateLocalBinaryForTarget(machoFat, "darwin", "arm64"))
		assert.Error(t, ValidateLocalBinaryForTarget(corrupt, "linux", "amd64"))
		assert.Error(t, ValidateLocalBinaryForTarget(corrupt, "darwin", "arm64"))
	})
}

func openProbedSession(
	t *testing.T,
	ctx context.Context,
	runner *Runner,
	cfg *leapmuxv1.SshHostConfig,
	cacheVer, fallbackCacheVer string,
) (*SingleSession, *RemoteProbe) {
	t.Helper()
	sess, err := OpenSingleSession(ctx, runner, cfg, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.CloseGraceful(DefaultPersistentCloseTimeout) })
	detach := sess.AttachContext(ctx)
	probe, err := sess.Probe(ctx, cacheVer, fallbackCacheVer)
	detach()
	require.NoError(t, err)
	return sess, probe
}

func TestBootstrapWaterfall(t *testing.T) {
	ctx := context.Background()

	t.Run("exercises override preemption, cache reuse, EXISTING matching, and UPLOAD modes", func(t *testing.T) {
		srv, runner, cfg := startTrustedSSHTestServer(t, nil)

		// Initial probe on clean remote home over SingleSession.
		sess, probe := openProbedSession(t, ctx, runner, cfg, "1.2.3", "1.2.3")
		assert.Equal(t, runtime.GOOS, probe.OS)
		assert.Equal(t, runtime.GOARCH, probe.Arch)
		assert.True(t, probe.HomeWritable)
		assert.False(t, probe.HomeNoExec)
		assert.Empty(t, probe.CachedBinaryPath)

		// EXISTING fails cleanly when no binary is installed.
		cfgExisting := &leapmuxv1.SshHostConfig{Target: "bootbox", BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING}
		probeNoPath := *probe
		probeNoPath.ExistingBinaryPath = ""
		_, err := ensureRemoteBinaryOnSession(ctx, sess, cfgExisting, &probeNoPath, BootstrapOptions{ExpectedVersion: "1.2.3"}, nil)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, ErrorCodeOf(err))

		// LocalBinaryPath upload (gzip path).
		localBin := filepath.Join(t.TempDir(), "leapmux-local")
		localBinBytes := hostTargetBinaryBytes(t)
		require.NoError(t, os.WriteFile(localBin, localBinBytes, 0o600))

		var stages []leapmuxv1.SshHostStage
		uploadedPath, err := ensureRemoteBinaryOnSession(ctx, sess, cfg, &probeNoPath, BootstrapOptions{
			LocalBinaryPath: localBin,
			ExpectedVersion: "1.2.3",
		}, func(stage leapmuxv1.SshHostStage, _ string, _ int32) {
			stages = append(stages, stage)
		})
		require.NoError(t, err)
		assert.Contains(t, uploadedPath, filepath.Join("bin", "1.2.3", "leapmux"))
		assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_UPLOADING_BINARY)
		gotRemote, err := os.ReadFile(uploadedPath)
		require.NoError(t, err)
		assert.Equal(t, localBinBytes, gotRemote)
		// lmx symlink exists beside leapmux.
		linkTarget, err := os.Readlink(filepath.Join(filepath.Dir(uploadedPath), "lmx"))
		require.NoError(t, err)
		assert.Equal(t, "leapmux", linkTarget)

		// Raw upload path (HasGzip = false) on the same SingleSession.
		probeRaw := probeNoPath
		probeRaw.HasGzip = false
		rawPath, err := ensureRemoteBinaryOnSession(ctx, sess, cfg, &probeRaw, BootstrapOptions{
			LocalBinaryPath: localBin,
			ExpectedVersion: "1.2.4",
		}, nil)
		require.NoError(t, err)
		gotRaw, err := os.ReadFile(rawPath)
		require.NoError(t, err)
		assert.Equal(t, localBinBytes, gotRaw)

		// Re-probing finds cached 1.2.3 binary and reuses it without uploading.
		sess2, probe2 := openProbedSession(t, ctx, runner, cfg, "1.2.3", "1.2.3")
		assert.Equal(t, uploadedPath, probe2.CachedBinaryPath)
		reused, err := ensureRemoteBinaryOnSession(ctx, sess2, cfg, probe2, BootstrapOptions{ExpectedVersion: "1.2.3"}, nil)
		require.NoError(t, err)
		assert.Equal(t, uploadedPath, reused)

		// Install an existing binary at ~/.local/bin/leapmux: EXISTING accepts
		// matching versions and rejects incompatible versions, while
		// binary_source=UPLOAD skips PATH and uploads LocalBinaryPath.
		localBinDir := filepath.Join(srv.RemoteHome(), ".local", "bin")
		require.NoError(t, os.MkdirAll(localBinDir, 0o700))
		existingPath := filepath.Join(localBinDir, "leapmux")
		testutil.WriteExecutable(t, existingPath, "#!/bin/sh\necho 0.9.0\n")

		probeWithExist := *probe2
		probeWithExist.CachedBinaryPath = ""
		probeWithExist.ExistingBinaryPath = existingPath
		probeWithExist.ExistingBinaryVersion = "0.9.0"

		// Incompatible version on PATH is rejected by EXISTING and skipped by AUTO.
		_, err = ensureRemoteBinaryOnSession(ctx, sess2, cfgExisting, &probeWithExist, BootstrapOptions{ExpectedVersion: "9.9.9"}, nil)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, ErrorCodeOf(err))

		// Compatible version on PATH succeeds under EXISTING even when data dir is noexec.
		probeNoExecExist := probeWithExist
		probeNoExecExist.HomeNoExec = true
		gotExist, err := ensureRemoteBinaryOnSession(ctx, sess2, cfgExisting, &probeNoExecExist, BootstrapOptions{ExpectedVersion: "0.9.0"}, nil)
		require.NoError(t, err)
		assert.Equal(t, existingPath, gotExist)

		cfgUpload := &leapmuxv1.SshHostConfig{Target: "bootbox", BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD}
		gotUpload, err := ensureRemoteBinaryOnSession(ctx, sess2, cfgUpload, &probeWithExist, BootstrapOptions{
			LocalBinaryPath: localBin,
			ExpectedVersion: "9.9.9",
		}, nil)
		require.NoError(t, err)
		assert.NotEqual(t, existingPath, gotUpload)
		assert.Contains(t, gotUpload, filepath.Join("bin", "9.9.9", "leapmux"))

		// Backslash in remote_data_dir uploads and verifies SHA-256 cleanly (stdin redirection avoids leading `\` escape).
		cfgBackslash := &leapmuxv1.SshHostConfig{
			Target:        "bootbox",
			RemoteDataDir: `~/data\dir`,
			BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD,
		}
		sessBackslash, probeBackslash := openProbedSession(t, ctx, runner, cfgBackslash, "1.2.5", "1.2.5")
		probeBackslash.CachedBinaryPath = ""
		probeBackslash.ExistingBinaryPath = ""
		bsPath, err := ensureRemoteBinaryOnSession(ctx, sessBackslash, cfgBackslash, probeBackslash, BootstrapOptions{
			LocalBinaryPath: localBin,
			ExpectedVersion: "1.2.5",
		}, nil)
		require.NoError(t, err)
		gotBS, err := os.ReadFile(bsPath)
		require.NoError(t, err)
		assert.Equal(t, localBinBytes, gotBS)

		// OverrideBinaryPath preempts BOTH cached and PATH binaries into override-<hash>.
		overrideBin := filepath.Join(t.TempDir(), "leapmux-override")
		overrideBytes := append(hostTargetBinaryBytes(t), []byte("override-payload-v2")...)
		require.NoError(t, os.WriteFile(overrideBin, overrideBytes, 0o600))

		overrideRemote, err := ensureRemoteBinaryOnSession(ctx, sess2, cfg, probe2, BootstrapOptions{
			OverrideBinaryPath: overrideBin,
			LocalBinaryPath:    localBin,
			ExpectedVersion:    "1.2.3",
		}, nil)
		require.NoError(t, err)
		assert.Contains(t, overrideRemote, "override-")
		gotOverride, err := os.ReadFile(overrideRemote)
		require.NoError(t, err)
		assert.Equal(t, overrideBytes, gotOverride)

		// A second override check reuses the already-uploaded override via CHECK_OVERRIDE.
		var overrideStages []leapmuxv1.SshHostStage
		overrideReused, err := ensureRemoteBinaryOnSession(ctx, sess2, cfg, probe2, BootstrapOptions{
			OverrideBinaryPath: overrideBin,
			LocalBinaryPath:    localBin,
			ExpectedVersion:    "1.2.3",
		}, func(stage leapmuxv1.SshHostStage, _ string, _ int32) {
			overrideStages = append(overrideStages, stage)
		})
		require.NoError(t, err)
		assert.Equal(t, overrideRemote, overrideReused)
		assert.Empty(t, overrideStages, "cached override binary must be reused without re-uploading")

		// Mismatched override binary fails fast before uploading.
		wrongBin := filepath.Join(t.TempDir(), "wrong-arch")
		require.NoError(t, os.WriteFile(wrongBin, []byte("not-an-exec"), 0o600))
		_, err = ensureRemoteBinaryOnSession(ctx, sess2, cfg, probe2, BootstrapOptions{
			OverrideBinaryPath: wrongBin,
			ExpectedVersion:    "1.2.3",
		}, nil)
		require.Error(t, err)
	})

	t.Run("binary_source=DOWNLOAD skips LocalBinaryPath and downloads over TLS; cross-platform LocalBinaryPath falls through to release download", func(t *testing.T) {
		// Prepare a TLS release server serving a host-compatible binary AND a
		// cross-platform linux/amd64 binary.
		hostBin := hostTargetBinaryBytes(t)
		hostArchive, hostSum := buildReleaseTarGz(t, hostBin)
		hostRole, err := ReleaseRole(runtime.GOOS, runtime.GOARCH)
		require.NoError(t, err)

		crossOS, crossArch := "linux", "amd64"
		if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
			crossOS, crossArch = "linux", "arm64"
		}
		crossRole, err := ReleaseRole(crossOS, crossArch)
		require.NoError(t, err)
		var crossBin []byte
		if crossArch == "amd64" {
			crossBin = makeMinimalELF64(62, 2, 0, 0x401000)
		} else {
			crossBin = makeMinimalELF64(183, 2, 0, 0x401000)
		}
		crossArchive, crossSum := buildReleaseTarGz(t, crossBin)

		var srvURL string
		ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/default.txt":
				_, _ = fmt.Fprintf(w, "%s %s %d %s/host.tar.gz\n", hostRole, hostSum, len(hostArchive), srvURL)
				_, _ = fmt.Fprintf(w, "%s %s %d %s/cross.tar.gz\n", crossRole, crossSum, len(crossArchive), srvURL)
			case "/host.tar.gz":
				_, _ = w.Write(hostArchive)
			case "/cross.tar.gz":
				_, _ = w.Write(crossArchive)
			default:
				http.NotFound(w, r)
			}
		}))
		defer ts.Close()
		srvURL = ts.URL

		// Write TLS test server's self-signed cert into a PEM bundle so remote
		// curl trusts it via CURL_CA_BUNDLE.
		caFile := filepath.Join(t.TempDir(), "ca.pem")
		caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
		require.NoError(t, os.WriteFile(caFile, caPEM, 0o600))

		_, runner, cfg := startTrustedSSHTestServer(t, map[string]string{
			"CURL_CA_BUNDLE": caFile,
		})

		provider := &BinaryProvider{
			ReleasesURL: ts.URL,
			HTTPClient:  ts.Client(),
			CacheDir:    t.TempDir(),
		}

		// LocalBinaryPath holds distinct bytes so we can prove DOWNLOAD did NOT
		// upload LocalBinaryPath.
		localBin := filepath.Join(t.TempDir(), "local-distinct")
		require.NoError(t, os.WriteFile(localBin, append(hostTargetBinaryBytes(t), []byte("LOCAL-MARKER")...), 0o600))

		sess, probe := openProbedSession(t, ctx, runner, cfg, "2.0.0", "2.0.0")
		probe.CachedBinaryPath = ""
		probe.ExistingBinaryPath = ""

		// 1. binary_source=DOWNLOAD skips LocalBinaryPath and downloads remotely.
		cfgDownload := &leapmuxv1.SshHostConfig{Target: "bootbox", BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD}
		dlPath, err := ensureRemoteBinaryOnSession(ctx, sess, cfgDownload, probe, BootstrapOptions{
			LocalBinaryPath: localBin,
			BinaryProvider:  provider,
			ExpectedVersion: "2.0.0",
		}, nil)
		require.NoError(t, err)
		gotDL, err := os.ReadFile(dlPath)
		require.NoError(t, err)
		assert.Equal(t, hostBin, gotDL, "DOWNLOAD must fetch from release server, not upload LocalBinaryPath")

		// 2. Cross-platform remote skips host-arch LocalBinaryPath and falls
		// through to local download + SSH upload (Step 5 when remote lacks curl/wget).
		crossProbe := *probe
		crossProbe.OS = crossOS
		crossProbe.Arch = crossArch
		crossProbe.HasCurl = false
		crossProbe.HasWget = false
		crossPath, err := ensureRemoteBinaryOnSession(ctx, sess, cfg, &crossProbe, BootstrapOptions{
			LocalBinaryPath: localBin,
			BinaryProvider:  provider,
			ExpectedVersion: "2.1.0",
		}, nil)
		require.NoError(t, err)
		gotCross, err := os.ReadFile(crossPath)
		require.NoError(t, err)
		assert.Equal(t, crossBin, gotCross, "cross-platform must fall through to release download, never upload host binary")
	})

	t.Run("classifies noexec, !HomeWritable, UNSUPPORTED_PLATFORM, and 0.0.1-dev cache invalidation", func(t *testing.T) {
		_, err := parseRemoteProbeForSource("LMX_OS=FreeBSD\nLMX_ARCH=amd64\nLMX_WRITABLE=1\nLMX_NOEXEC=0\n", leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSUPPORTED_PLATFORM, ErrorCodeOf(err))

		_, err = parseRemoteProbeForSource("LMX_OS=Linux\nLMX_ARCH=amd64\nLMX_WRITABLE=1\nLMX_NOEXEC=1\n", leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REMOTE_NOEXEC, ErrorCodeOf(err))

		probeExistingNoExec, err := parseRemoteProbeForSource("LMX_OS=Linux\nLMX_ARCH=amd64\nLMX_WRITABLE=1\nLMX_NOEXEC=1\n", leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING)
		require.NoError(t, err)
		assert.True(t, probeExistingNoExec.HomeNoExec)

		agentsList := probeAgentExecutablesList()
		assert.Contains(t, agentsList, "claude")
		assert.Contains(t, agentsList, "devin")
		assert.Contains(t, agentsList, "hermes")
		assert.Contains(t, agentsList, "agy")
		assert.NotContains(t, agentsList, "aider")

		_, err = parseRemoteProbeForSource("LMX_OS=Linux\nLMX_ARCH=amd64\nLMX_WRITABLE=0\nLMX_NOEXEC=0\n", leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, ErrorCodeOf(err))

		// 0.0.1-dev cache version incorporates binary hash so rebuilds never collide.
		f1 := filepath.Join(t.TempDir(), "b1")
		f2 := filepath.Join(t.TempDir(), "b2")
		require.NoError(t, os.WriteFile(f1, []byte("build-one"), 0o600))
		require.NoError(t, os.WriteFile(f2, []byte("build-two"), 0o600))
		cv1 := CacheVersion("0.0.1-dev", "", f1)
		cv2 := CacheVersion("0.0.1-dev", "", f2)
		assert.NotEqual(t, cv1, cv2)
		assert.True(t, strings.HasPrefix(cv1, "0.0.1-dev-"))
		assert.Equal(t, "0.0.1-dev-98b623b4c768", CacheVersion("0.0.1-dev", "98b623b4c768ca5dddb66fbbc2f903768ae10978", f1))
		assert.Equal(t, "0.0.1-dev-98b623b4c-dirty", CacheVersion("0.0.1-dev", "98b623b4c-dirty", ""))
		dirty1 := CacheVersion("0.0.1-dev", "98b623b4c-dirty", f1)
		dirty2 := CacheVersion("0.0.1-dev", "98b623b4c-dirty", f2)
		assert.NotEqual(t, dirty1, dirty2)
		assert.True(t, strings.HasPrefix(dirty1, "0.0.1-dev-98b623b4c-dirty-"))
		assert.Equal(t, "1.4.0", CacheVersion("1.4.0", "abcdef12", f1))
	})
}

func TestRemoteDataDirUploadExprUsesLCAllCForUTF8(t *testing.T) {
	t.Parallel()

	dir := "~/데이터/work dir"
	expr := remoteDataDirUploadExpr(dir)
	assert.Contains(t, expr, "LC_ALL=C awk", "upload expr must force LC_ALL=C so GNU gawk emits raw UTF-8 bytes")
	assert.NotContains(t, expr, "'")
	assert.NotContains(t, expr, `\`)
	assert.NotContains(t, expr, "\n")

	if runtime.GOOS != "windows" {
		cmd := exec.Command("/bin/sh", "-c", `HOME=/tmp/home; DATA_DIR=`+expr+`; printf '%s' "$DATA_DIR"`)
		cmd.Env = append(os.Environ(), "LC_ALL=en_US.UTF-8")
		out, err := cmd.Output()
		require.NoError(t, err)
		assert.Equal(t, "/tmp/home/데이터/work dir", string(out))
	}
}

func TestBinaryProviderRejectsOversizedAndTruncatedArchives(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	validELF := makeMinimalELF64(62, 2, 0, 0x401000)
	archiveBytes, goodSum := buildReleaseTarGz(t, validELF)

	t.Run("rejects oversized archive before reading full body or hashing", func(t *testing.T) {
		var mode string
		var extraBytesWritten atomic.Int64
		var srvURL string
		ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/default.txt":
				switch mode {
				case "oversized":
					_, _ = fmt.Fprintf(w, "cli-linux-amd64-tar %s %d %s/archive.tar.gz\n", goodSum, len(archiveBytes), srvURL)
				case "truncated":
					_, _ = fmt.Fprintf(w, "cli-linux-amd64-tar %s %d %s/archive.tar.gz\n", goodSum, len(archiveBytes)+128, srvURL)
				case "huge-index":
					_, _ = fmt.Fprintf(w, "cli-linux-amd64-tar %s %d %s/archive.tar.gz\n", goodSum, int64(1)<<30, srvURL)
				}
			case "/archive.tar.gz":
				_, _ = w.Write(archiveBytes)
				if mode == "oversized" {
					chunk := bytes.Repeat([]byte("X"), 64*1024)
					for range 64 { // 4 MiB excess payload
						n, wErr := w.Write(chunk)
						extraBytesWritten.Add(int64(n))
						if wErr != nil {
							return
						}
					}
				}
			default:
				http.NotFound(w, r)
			}
		}))
		defer ts.Close()
		srvURL = ts.URL

		cacheDir := t.TempDir()
		provider := &BinaryProvider{
			ReleasesURL: ts.URL,
			HTTPClient:  ts.Client(),
			CacheDir:    cacheDir,
		}

		mode = "oversized"
		_, err := provider.ResolveLocalOrDownload(ctx, "linux", "amd64", nil)
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, ErrorCodeOf(err))
		assert.Contains(t, err.Error(), "exceeds declared size")
		assertNoCachedBinary(t, cacheDir)

		mode = "truncated"
		_, err = provider.ResolveLocalOrDownload(ctx, "linux", "amd64", nil)
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, ErrorCodeOf(err))
		assert.EqualError(t, err, fmt.Sprintf("release archive truncated: expected %d bytes, got %d", len(archiveBytes)+128, len(archiveBytes)))

		mode = "huge-index"
		_, err = provider.FetchReleaseEntry(ctx, "linux", "amd64")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid size")
	})
}

// releaseArchiveError keeps the errors that this provider returned before
// verifieddownload: a size or digest verdict is BINARY_UNAVAILABLE, and an HTTP
// status or a transport failure is a plain error that identifies the archive.
func TestReleaseArchiveErrorMapsEachRefusal(t *testing.T) {
	t.Parallel()
	const archiveURL = "https://releases.example.com/leapmux.tar.gz"

	for kind, message := range map[verifieddownload.ErrorKind]string{
		verifieddownload.ErrorSizeOutOfRange: "size 0 is outside the allowed range (at least 1 byte)",
		verifieddownload.ErrorTooLarge:       "exceeds declared size (101 > 100 bytes)",
		verifieddownload.ErrorTruncated:      "truncated: expected 100 bytes, got 99",
		verifieddownload.ErrorDigestMismatch: "SHA-256 mismatch: expected a, got b",
	} {
		// Fetch wraps the verdict of its last attempt.
		refused := &verifieddownload.Error{Kind: kind, Message: message}
		err := releaseArchiveError(archiveURL, fmt.Errorf("%w (after 4 attempts)", refused))
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, ErrorCodeOf(err), message)
		assert.Contains(t, err.Error(), "release archive "+message)
	}

	err := releaseArchiveError(archiveURL, &verifieddownload.Error{Kind: verifieddownload.ErrorHTTPStatus, Message: "HTTP 404"})
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED, ErrorCodeOf(err), "an HTTP status is no verdict on the archive")
	assert.EqualError(t, err, "download release archive "+archiveURL+": HTTP 404")

	transport := errors.New("connection reset by peer")
	err = releaseArchiveError(archiveURL, transport)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED, ErrorCodeOf(err))
	assert.EqualError(t, err, "download release archive "+archiveURL+": connection reset by peer")
	assert.ErrorIs(t, err, transport, "a transport failure keeps its cause")
}

// An archive that the release server does not have is no verdict on the
// archive: the error identifies the archive and its status, and no binary is
// cached.
func TestBinaryProviderReportsAMissingArchiveAsAPlainError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, goodSum := buildReleaseTarGz(t, makeMinimalELF64(62, 2, 0, 0x401000))
	var srvURL string
	var archiveHits atomic.Int32
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/default.txt":
			_, _ = fmt.Fprintf(w, "cli-linux-amd64-tar %s 100 %s/missing.tar.gz\n", goodSum, srvURL)
		default:
			archiveHits.Add(1)
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	srvURL = ts.URL
	cacheDir := t.TempDir()
	provider := &BinaryProvider{ReleasesURL: ts.URL, HTTPClient: ts.Client(), CacheDir: cacheDir}

	_, err := provider.ResolveLocalOrDownload(ctx, "linux", "amd64", nil)
	require.Error(t, err)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED, ErrorCodeOf(err))
	assert.EqualError(t, err, "download release archive "+srvURL+"/missing.tar.gz: HTTP 404")
	assert.Equal(t, int32(1), archiveHits.Load(), "a missing archive is never fetched again")
	assertNoCachedBinary(t, cacheDir)
}

// A peer holding the cross-process install.lock installs the cached binary
// before releasing the lock. ResolveLocalOrDownload must wait for the lock and
// re-check the cache before downloading the archive from the server.
func TestBinaryProviderCrossProcessLockPreventsDuplicateDownload(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	validELF := makeMinimalELF64(62, 2, 0, 0x401000)
	archiveBytes, goodSum := buildReleaseTarGz(t, validELF)

	var archiveHits atomic.Int32
	indexServed := make(chan struct{})
	var indexOnce sync.Once
	var srvURL string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/default.txt":
			_, _ = fmt.Fprintf(w, "cli-linux-amd64-tar %s %d %s/archive.tar.gz\n", goodSum, len(archiveBytes), srvURL)
			indexOnce.Do(func() { close(indexServed) })
		case "/archive.tar.gz":
			archiveHits.Add(1)
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	srvURL = ts.URL

	cacheDir := t.TempDir()
	targetDir := filepath.Join(cacheDir, "cli-linux-amd64-tar-"+goodSum)
	targetPath := filepath.Join(targetDir, "leapmux")
	// The product refuses a cache directory that is not private to this
	// account, so the test creates it the same way it does.
	require.NoError(t, atomicfile.MkdirAllPrivate(targetDir))

	// Hold the cross-process install lock as another process would.
	lockFile, err := filelock.Open(filepath.Join(targetDir, "install.lock"), false)
	require.NoError(t, err)
	defer func() { _ = lockFile.Close() }()
	require.NoError(t, filelock.Lock(ctx, lockFile))

	provider := &BinaryProvider{
		ReleasesURL: ts.URL,
		HTTPClient:  ts.Client(),
		CacheDir:    cacheDir,
	}

	type result struct {
		path string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		p, err := provider.ResolveLocalOrDownload(ctx, "linux", "amd64", nil)
		done <- result{path: p, err: err}
	}()

	<-indexServed
	lockKey := filepath.Clean(targetPath)
	require.Eventually(t, func() bool {
		binaryCacheLocksMu.Lock()
		defer binaryCacheLocksMu.Unlock()
		entry := binaryCacheLocks[lockKey]
		return entry != nil && len(entry.ch) == 1
	}, 10*time.Second, time.Millisecond)

	// Write the valid binary while holding the lock, then release the lock.
	testutil.WriteExecutable(t, targetPath, string(validELF))
	require.NoError(t, filelock.Unlock(lockFile))

	res := <-done
	require.NoError(t, res.err)
	assert.Equal(t, targetPath, res.path)
	assert.Zero(t, archiveHits.Load(), "waiting for install.lock and re-checking cache must avoid a duplicate archive download")
}

func TestBinaryProviderConcurrentColdCacheDownloadSingleFlights(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	validELF := makeMinimalELF64(62, 2, 0, 0x401000)
	archiveBytes, goodSum := buildReleaseTarGz(t, validELF)

	var archiveHits atomic.Int32
	downloadEntered := make(chan struct{})
	releaseDownload := make(chan struct{})
	var enterOnce sync.Once
	var srvURL string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/default.txt":
			_, _ = fmt.Fprintf(w, "cli-linux-amd64-tar %s %d %s/archive.tar.gz\n", goodSum, len(archiveBytes), srvURL)
		case "/archive.tar.gz":
			archiveHits.Add(1)
			enterOnce.Do(func() { close(downloadEntered) })
			<-releaseDownload
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	srvURL = ts.URL

	cacheDir := t.TempDir()
	provider := &BinaryProvider{
		ReleasesURL: ts.URL,
		HTTPClient:  ts.Client(),
		CacheDir:    cacheDir,
	}

	const workers = 6
	paths := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			paths[idx], errs[idx] = provider.ResolveLocalOrDownload(ctx, "linux", "amd64", nil)
		}(i)
	}
	testCtx := testutil.DeadlineContext(t)
	select {
	case <-downloadEntered:
	case <-testCtx.Done():
		t.Fatal("first download did not start")
	}
	close(releaseDownload)
	wg.Wait()

	for i := range workers {
		require.NoError(t, errs[i])
		assert.Equal(t, paths[0], paths[i])
	}
	assert.Equal(t, int32(1), archiveHits.Load(), "concurrent cold-cache downloads for the same target must serialize and download once")
}

func TestEnsureRemoteBinaryOnSessionFallsBackWithoutFetchingReleaseIndexTwice(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	ctx := context.Background()

	hostBin := hostTargetBinaryBytes(t)
	hostArchive, hostSum := buildReleaseTarGz(t, hostBin)
	hostRole, err := ReleaseRole(runtime.GOOS, runtime.GOARCH)
	require.NoError(t, err)

	var indexHits atomic.Int32
	var srvURL string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/default.txt":
			indexHits.Add(1)
			_, _ = fmt.Fprintf(w, "%s %s %d %s/host.tar.gz\n", hostRole, hostSum, len(hostArchive), srvURL)
		case "/host.tar.gz":
			_, _ = w.Write(hostArchive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	srvURL = ts.URL

	// Remote does NOT trust the self-signed test CA, so Step 4 remote curl fails
	// and ensureRemoteBinaryOnSession falls back to Step 5 local download + SSH upload.
	_, runner, cfg := startTrustedSSHTestServer(t, map[string]string{
		"CURL_CA_BUNDLE": filepath.Join(t.TempDir(), "nonexistent-ca.pem"),
	})
	provider := &BinaryProvider{
		ReleasesURL: ts.URL,
		HTTPClient:  ts.Client(),
		CacheDir:    t.TempDir(),
	}

	sess, probe := openProbedSession(t, ctx, runner, cfg, "3.0.0", "3.0.0")
	probe.CachedBinaryPath = ""
	probe.ExistingBinaryPath = ""
	probe.HasCurl = true
	probe.HasTar = true

	gotPath, err := ensureRemoteBinaryOnSession(ctx, sess, cfg, probe, BootstrapOptions{
		BinaryProvider:  provider,
		ExpectedVersion: "3.0.0",
	}, nil)
	require.NoError(t, err)
	gotBytes, err := os.ReadFile(gotPath)
	require.NoError(t, err)
	assert.Equal(t, hostBin, gotBytes)
	assert.Equal(t, int32(1), indexHits.Load(), "fallback from Step 4 to Step 5 must not fetch <channel>.txt twice")
}

func TestSingleSessionProbeUsesExplicitFallbackCacheVerAndPromotesCrossPlatform(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}

	dir := t.TempDir()
	capturedScript := filepath.Join(dir, "probe_script.sh")
	fakeSSH := filepath.Join(dir, "fake-ssh")
	crossOS := "Linux"
	crossArch := "x86_64"
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		crossArch = "aarch64"
	}
	fallbackPath := "/remote/data/bin/9.8.7-dev-local/leapmux"
	testutil.WriteExecutable(t, fakeSSH, fmt.Sprintf("#!/bin/sh\n"+
		"while IFS= read -r line; do\n"+
		"  printf '%%s\\n' \"$line\"\n"+
		"  [ \"$line\" = \"}\" ] && break\n"+
		"done > %s\n"+
		"printf 'LMX_OS=%s\\nLMX_ARCH=%s\\nLMX_HOST=crossbox\\nLMX_HOME=/remote\\nLMX_DATA_DIR=/remote/data\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=\\nLMX_FALLBACK_CACHED=%s\\n__LEAPMUX_PROBE_END__\\n'\n"+
		"exec cat >/dev/null\n",
		shellquote.POSIX.Arg(capturedScript), crossOS, crossArch, fallbackPath,
	))

	runner := &Runner{SSHBinary: fakeSSH}
	cfg := &leapmuxv1.SshHostConfig{Target: "crossbox"}

	_, probe := openProbedSession(t, context.Background(), runner, cfg, "9.8.7-dev-abcdef012345", "9.8.7-dev-local")

	rawScript, err := os.ReadFile(capturedScript)
	require.NoError(t, err)
	assert.Contains(t, string(rawScript), "FALLBACK_VER="+shellquote.POSIX.Arg("9.8.7-dev-local")+"\n", "SingleSession.Probe must pass caller fallbackCacheVer instead of hardcoding global version.Value")
	assert.Equal(t, fallbackPath, probe.CachedBinaryPath, "SingleSession.Probe must promote FallbackCachedBinaryPath for cross-platform remote hosts")

	// Supervisor.Test must also report the promoted fallback cached binary path.
	sup, err := NewSupervisor(SupervisorConfig{
		Runner:          runner,
		LocalBinaryPath: fakeSSH,
		Version:         "9.8.7-dev",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	res, err := sup.Test(testutil.WallClockContext(t), cfg, TestOptions{})
	require.NoError(t, err)
	require.True(t, res.GetReachable(), "SSH probe failed with %s", res.GetErrorMessage())
	assert.Equal(t, fallbackPath, res.GetExistingWorkerPath())
	assert.Equal(t, "9.8.7-dev", res.GetExistingWorkerVersion())
}

// assertNoCachedBinary verifies that cacheDir contains no cached executable or
// staged extraction file (only lock and directory-publication metadata may exist).
func assertNoCachedBinary(t *testing.T, cacheDir string) {
	t.Helper()
	entries, err := os.ReadDir(cacheDir)
	require.NoError(t, err)
	for _, entry := range entries {
		if !entry.IsDir() {
			t.Fatalf("unexpected file %q in cacheDir", entry.Name())
		}
		sub, err := os.ReadDir(filepath.Join(cacheDir, entry.Name()))
		require.NoError(t, err)
		for _, f := range sub {
			switch f.Name() {
			case "install.lock", ".leapmux-directory-publication.yaml":
			default:
				t.Fatalf("failed download left unexpected cache entry %q behind", f.Name())
			}
		}
	}
}

// Read one byte at a time, a reader of 200 bytes passes each percentage once,
// in order, from 1 to 100.
func TestCountingReaderReportsEachPercentageOnce(t *testing.T) {
	t.Parallel()
	var seen []int32
	buf := bytes.Repeat([]byte("a"), 200)
	r := &countingReader{r: iotest.OneByteReader(bytes.NewReader(buf)), total: 200, onPercent: func(p int32) { seen = append(seen, p) }}
	n, err := io.Copy(io.Discard, r)
	require.NoError(t, err)
	assert.Equal(t, int64(200), n)
	want := make([]int32, 0, 100)
	for p := int32(1); p <= 100; p++ {
		want = append(want, p)
	}
	assert.Equal(t, want, seen)
}

// A negative total and a nil callback report nothing, and the reader still
// passes every byte and the end of its source through.
func TestCountingReaderPassesTheBytesThroughWhenItReportsNothing(t *testing.T) {
	t.Parallel()
	buf := []byte("hello")
	called := false
	negative := &countingReader{r: bytes.NewReader(buf), total: -1, onPercent: func(int32) { called = true }}
	got, err := io.ReadAll(negative)
	require.NoError(t, err)
	assert.Equal(t, buf, got)
	assert.False(t, called)

	silent := &countingReader{r: bytes.NewReader(buf), total: 5}
	got, err = io.ReadAll(silent)
	require.NoError(t, err)
	assert.Equal(t, buf, got)
	n, err := silent.Read(make([]byte, 1))
	assert.Zero(t, n)
	assert.ErrorIs(t, err, io.EOF)
}

func TestCountingReaderCapsAtOneHundredAndIgnoresAZeroTotal(t *testing.T) {
	t.Parallel()
	var seen []int32
	r := &countingReader{r: bytes.NewReader(bytes.Repeat([]byte("a"), 20)), total: 10, onPercent: func(p int32) { seen = append(seen, p) }}
	_, err := io.Copy(io.Discard, r)
	require.NoError(t, err)
	assert.Equal(t, int32(100), seen[len(seen)-1])
	for _, p := range seen {
		assert.LessOrEqual(t, p, int32(100))
	}

	called := false
	zero := &countingReader{r: bytes.NewReader([]byte("hello")), total: 0, onPercent: func(int32) { called = true }}
	_, err = io.Copy(io.Discard, zero)
	require.NoError(t, err)
	assert.False(t, called)
}

func TestBinaryProviderEffectiveCacheDirFollowsXDG(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if runtime.GOOS == "windows" {
		t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	}

	explicit := filepath.Join(t.TempDir(), "custom-cache")
	got, err := (&BinaryProvider{CacheDir: explicit}).effectiveCacheDir()
	require.NoError(t, err)
	assert.Equal(t, explicit, got)

	xdgCache := filepath.Join(t.TempDir(), "xdg-cache")
	t.Setenv("XDG_CACHE_HOME", xdgCache)
	got, err = (&BinaryProvider{}).effectiveCacheDir()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(xdgCache, "leapmux", "ssh-binaries"), got)

	// Relative XDG_CACHE_HOME must be ignored per XDG spec.
	t.Setenv("XDG_CACHE_HOME", "relative-cache")
	got, err = (&BinaryProvider{}).effectiveCacheDir()
	require.NoError(t, err)
	if runtime.GOOS == "windows" {
		assert.Equal(t, filepath.Join(home, "AppData", "Local", "leapmux", "cache", "ssh-binaries"), got)
	} else {
		assert.Equal(t, filepath.Join(home, ".cache", "leapmux", "ssh-binaries"), got)
	}
}

func TestIsExistingBinaryCompatible_DevCommit(t *testing.T) {
	t.Parallel()

	assert.True(t, isExistingBinaryCompatible("0.4.2 · abc1234", "0.4.2", "", false))
	assert.False(t, isExistingBinaryCompatible("0.4.1 · abc1234", "0.4.2", "", true))
	assert.True(t, isExistingBinaryCompatible("0.0.1-dev · fad9377 · Wed, 12/16/2026", "0.0.1-dev", "fad9377", false))
	assert.True(t, isExistingBinaryCompatible("0.0.1-dev · fad9377 · Wed, 12/16/2026", "0.0.1-dev", "fad93771234567890", false))
	assert.True(t, isExistingBinaryCompatible("0.0.1-dev · 98b623b4c-dirty · Thu, 12/17/2026", "0.0.1-dev", "98b623b-dirty", false))
	assert.False(t, isExistingBinaryCompatible("0.0.1-dev · 98b623b4c-dirty · Thu, 12/17/2026", "0.0.1-dev", "98b623b4c", true))
	assert.True(t, isExistingBinaryCompatible("0.0.1-dev · 8472910 · Wed, 12/16/2026", "0.0.1-dev", "8472910", false))
	assert.False(t, isExistingBinaryCompatible("0.0.1-dev · f9a8603 · Mon, 12/14/2026", "0.0.1-dev", "fad9377", true))
	assert.False(t, isExistingBinaryCompatible("0.0.1-dev · Wed, 12/16/2026", "0.0.1-dev", "fad9377", true))
	assert.False(t, isExistingBinaryCompatible("0.0.1-dev · f9a8603", "0.0.1-dev", "", false))
	assert.True(t, isExistingBinaryCompatible("0.0.1-dev · f9a8603", "0.0.1-dev", "", true))
}

func TestRefreshBuild(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows gateways cannot upload their own binary")
	}
	exe, err := os.Executable()
	require.NoError(t, err)
	probe := &RemoteProbe{OS: runtime.GOOS, Arch: runtime.GOARCH}
	opts := BootstrapOptions{LocalBinaryPath: exe}
	const auto = leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO
	require.NotNil(t, opts.refreshBuild(auto, probe))
	require.NotNil(t, opts.refreshBuild(leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD, probe))
	assert.Nil(t, opts.refreshBuild(leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD, probe))
	assert.Nil(t, opts.refreshBuild(leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING, probe))
	assert.Nil(t, opts.refreshBuild(auto, &RemoteProbe{OS: runtime.GOOS, Arch: "other"}))
	opts.OverrideBinaryPath = "operator-selected"
	assert.Nil(t, opts.refreshBuild(auto, probe))
	opts = BootstrapOptions{}
	assert.Nil(t, opts.refreshBuild(auto, probe))
	opts.LocalBinaryPath = filepath.Join(t.TempDir(), "custom")
	testutil.WriteExecutable(t, opts.LocalBinaryPath, string(hostTargetBinaryBytes(t)))
	assert.Nil(t, opts.refreshBuild(auto, probe))
}

func TestEnsureRemoteBinary_ForceRefresh(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	hostBin := append(hostTargetBinaryBytes(t), []byte("prerelease-host")...)
	hostArchive, hostSum := buildReleaseTarGz(t, hostBin)
	hostRole, err := ReleaseRole(runtime.GOOS, runtime.GOARCH)
	require.NoError(t, err)

	otherOS, otherArch := "linux", "amd64"
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		otherOS, otherArch = "linux", "arm64"
	}
	crossRole, err := ReleaseRole(otherOS, otherArch)
	require.NoError(t, err)
	var crossBin []byte
	if otherArch == "amd64" {
		crossBin = append(makeMinimalELF64(62, 2, 0, 0x401000), []byte("prerelease-cross")...)
	} else {
		crossBin = append(makeMinimalELF64(183, 2, 0, 0x401000), []byte("prerelease-cross")...)
	}
	crossArchive, crossSum := buildReleaseTarGz(t, crossBin)

	defaultCrossBin := append(makeMinimalELF64(62, 2, 0, 0x401000), []byte("default-channel-cross")...)
	if otherArch == "arm64" {
		defaultCrossBin = append(makeMinimalELF64(183, 2, 0, 0x401000), []byte("default-channel-cross")...)
	}
	defaultCrossArchive, defaultCrossSum := buildReleaseTarGz(t, defaultCrossBin)

	var (
		prereleaseHits atomic.Int32
		defaultHits    atomic.Int32
		serveEmpty     atomic.Bool
		srvURL         string
	)
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prerelease.txt":
			prereleaseHits.Add(1)
			if serveEmpty.Load() {
				_, _ = fmt.Fprint(w, "# LeapMux release index.\n# channel: prerelease\n# status: none\n")
				return
			}
			_, _ = fmt.Fprintf(w, "# channel: prerelease\n# status: released\n# version: 0.0.1-dev\n")
			_, _ = fmt.Fprintf(w, "%s %s %d %s/host.tar.gz\n", hostRole, hostSum, len(hostArchive), srvURL)
			_, _ = fmt.Fprintf(w, "%s %s %d %s/cross.tar.gz\n", crossRole, crossSum, len(crossArchive), srvURL)
		case "/default.txt":
			defaultHits.Add(1)
			_, _ = fmt.Fprintf(w, "%s %s %d %s/default-cross.tar.gz\n", crossRole, defaultCrossSum, len(defaultCrossArchive), srvURL)
		case "/host.tar.gz":
			_, _ = w.Write(hostArchive)
		case "/cross.tar.gz":
			_, _ = w.Write(crossArchive)
		case "/default-cross.tar.gz":
			_, _ = w.Write(defaultCrossArchive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	srvURL = ts.URL

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
	require.NoError(t, os.WriteFile(caFile, caPEM, 0o600))

	_, runner, cfg := startTrustedSSHTestServer(t, map[string]string{
		"CURL_CA_BUNDLE": caFile,
	})

	remoteDir := filepath.Join(t.TempDir(), "remote-refresh")
	cfg = &leapmuxv1.SshHostConfig{
		Target:        cfg.GetTarget(),
		RemoteDataDir: remoteDir,
		BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
	}

	localBin := filepath.Join(t.TempDir(), "leapmux-local")
	freshBytes := append(hostTargetBinaryBytes(t), []byte("fresh-build")...)
	testutil.WriteExecutable(t, localBin, string(freshBytes))

	// Pre-populate cached binary so Probe sees CachedBinaryPath != "".
	sess, err := OpenSingleSession(ctx, runner, cfg, nil)
	require.NoError(t, err)
	defer func() { _ = sess.Close() }()

	cacheVer := CacheVersion("0.0.1-dev", "", localBin)
	probe, err := sess.Probe(ctx, cacheVer, CacheVersion("0.0.1-dev", "", ""))
	require.NoError(t, err)
	probe.CachedBinaryPath = filepath.Join(remoteDir, "bin", cacheVer, "leapmux")
	probe.ExistingBinaryPath = "/usr/local/bin/leapmux"
	probe.ExistingBinaryVersion = "0.0.1-dev · f9a8603"

	// 1. With ForceRefresh=true on same-arch, skip cached & PATH and upload localBin.
	gotPath, err := ensureRemoteBinaryOnSession(ctx, sess, cfg, probe, BootstrapOptions{
		ExpectedVersion: "0.0.1-dev",
		LocalBinaryPath: localBin,
		ForceRefresh:    true,
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(remoteDir, "bin", cacheVer, "leapmux"), gotPath)
	gotBytes, err := os.ReadFile(gotPath)
	require.NoError(t, err)
	assert.Equal(t, freshBytes, gotBytes)

	provider := &BinaryProvider{
		ReleasesURL: ts.URL,
		HTTPClient:  ts.Client(),
		CacheDir:    t.TempDir(),
	}

	// 2. Cross-arch -dev ForceRefresh defaults to the prerelease channel and
	// downloads the remote binary (via Step 5 when remote lacks curl/wget).
	crossProbe := *probe
	crossProbe.OS = otherOS
	crossProbe.Arch = otherArch
	crossProbe.HasCurl = false
	crossProbe.HasWget = false
	gotPath, err = ensureRemoteBinaryOnSession(ctx, sess, cfg, &crossProbe, BootstrapOptions{
		ExpectedVersion: "0.0.1-dev",
		LocalBinaryPath: localBin,
		BinaryProvider:  provider,
		ForceRefresh:    true,
	}, nil)
	require.NoError(t, err)
	gotBytes, err = os.ReadFile(gotPath)
	require.NoError(t, err)
	assert.Equal(t, crossBin, gotBytes)
	assert.Equal(t, int32(1), prereleaseHits.Load(), "-dev build must fetch prerelease.txt by default")
	assert.Equal(t, int32(0), defaultHits.Load(), "-dev build must not fetch default.txt when Channel is unset")
	assert.Empty(t, provider.Channel, "caller BinaryProvider must not be mutated")

	// 3. Same-arch -dev ForceRefresh with binary_source=DOWNLOAD skips localBin
	// and downloads from prerelease.txt directly on the remote host.
	downloadCfg := &leapmuxv1.SshHostConfig{
		Target:        cfg.GetTarget(),
		RemoteDataDir: remoteDir,
		BinarySource:  leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD,
	}
	gotPath, err = ensureRemoteBinaryOnSession(ctx, sess, downloadCfg, probe, BootstrapOptions{
		ExpectedVersion: "0.0.1-dev",
		LocalBinaryPath: localBin,
		BinaryProvider:  provider,
		ForceRefresh:    true,
	}, nil)
	require.NoError(t, err)
	gotBytes, err = os.ReadFile(gotPath)
	require.NoError(t, err)
	assert.Equal(t, hostBin, gotBytes, "DOWNLOAD must install prerelease archive, not LocalBinaryPath")

	// 4. Cross-arch -dev initial connect (ForceRefresh=false) without cached or
	// PATH binary also resolves from prerelease.txt.
	crossNoCacheProbe := crossProbe
	crossNoCacheProbe.CachedBinaryPath = ""
	crossNoCacheProbe.ExistingBinaryPath = ""
	crossNoCacheProbe.ExistingBinaryVersion = ""
	gotPath, err = ensureRemoteBinaryOnSession(ctx, sess, cfg, &crossNoCacheProbe, BootstrapOptions{
		ExpectedVersion: "0.0.1-dev",
		LocalBinaryPath: localBin,
		BinaryProvider:  provider,
		ForceRefresh:    false,
	}, nil)
	require.NoError(t, err)
	gotBytes, err = os.ReadFile(gotPath)
	require.NoError(t, err)
	assert.Equal(t, crossBin, gotBytes)

	// 5. Explicit BinaryProvider.Channel overrides the -dev prerelease default.
	explicitDefaultProvider := &BinaryProvider{
		ReleasesURL: ts.URL,
		Channel:     "default",
		HTTPClient:  ts.Client(),
		CacheDir:    t.TempDir(),
	}
	gotPath, err = ensureRemoteBinaryOnSession(ctx, sess, cfg, &crossProbe, BootstrapOptions{
		ExpectedVersion: "0.0.1-dev",
		LocalBinaryPath: localBin,
		BinaryProvider:  explicitDefaultProvider,
		ForceRefresh:    true,
	}, nil)
	require.NoError(t, err)
	gotBytes, err = os.ReadFile(gotPath)
	require.NoError(t, err)
	assert.Equal(t, defaultCrossBin, gotBytes)
	assert.Equal(t, int32(1), defaultHits.Load(), "explicit Channel=default must be honored for -dev builds")

	// 6. When prerelease.txt has no matching archive (e.g. status: none), AUTO
	// fetches the index only once and returns BINARY_UNAVAILABLE with dev guidance.
	serveEmpty.Store(true)
	hitsBefore := prereleaseHits.Load()
	crossWithCurl := crossProbe
	crossWithCurl.HasCurl = true
	crossWithCurl.HasTar = true
	_, err = ensureRemoteBinaryOnSession(ctx, sess, cfg, &crossWithCurl, BootstrapOptions{
		ExpectedVersion: "0.0.1-dev",
		LocalBinaryPath: localBin,
		BinaryProvider:  provider,
		ForceRefresh:    true,
	}, nil)
	require.Error(t, err)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, ErrorCodeOf(err))
	assert.Equal(t, hitsBefore+1, prereleaseHits.Load(), "index lookup failure must not fetch prerelease.txt twice")
	assert.Contains(t, err.Error(), "release index contains no archive")
	assert.Contains(t, err.Error(), EnvSSHWorkerBinary)
	assert.Contains(t, err.Error(), "--worker-binary")
	assert.Contains(t, err.Error(), "binary_source=existing")

	// 7. binary_source=DOWNLOAD without remote tar or curl/wget fails fast without
	// fetching the release index, and includes the dev remediation hint.
	hitsBefore = prereleaseHits.Load()
	_, err = ensureRemoteBinaryOnSession(ctx, sess, downloadCfg, &crossProbe, BootstrapOptions{
		ExpectedVersion: "0.0.1-dev",
		LocalBinaryPath: localBin,
		BinaryProvider:  provider,
		ForceRefresh:    true,
	}, nil)
	require.Error(t, err)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, ErrorCodeOf(err))
	assert.Equal(t, hitsBefore, prereleaseHits.Load(), "DOWNLOAD without remote curl/wget must fail before fetching release index")
	assert.Contains(t, err.Error(), EnvSSHWorkerBinary)

	crossNoTar := crossWithCurl
	crossNoTar.HasTar = false
	_, err = ensureRemoteBinaryOnSession(ctx, sess, downloadCfg, &crossNoTar, BootstrapOptions{
		ExpectedVersion: "0.0.1-dev",
		LocalBinaryPath: localBin,
		BinaryProvider:  provider,
		ForceRefresh:    true,
	}, nil)
	require.Error(t, err)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, ErrorCodeOf(err))
	assert.Equal(t, hitsBefore, prereleaseHits.Load(), "DOWNLOAD without remote tar must fail before fetching release index")
	assert.Contains(t, err.Error(), EnvSSHWorkerBinary)
	serveEmpty.Store(false)

	// 8. Untagged dev gateway with an unvalidatable LocalBinaryPath still reuses
	// a compatible remote PATH binary under AUTO when ForceRefresh=false.
	invalidLocal := filepath.Join(t.TempDir(), "not-a-binary")
	require.NoError(t, os.WriteFile(invalidLocal, []byte("not-an-executable-header"), 0o600))
	noCacheProbe := *probe
	noCacheProbe.CachedBinaryPath = ""
	reusedPath, err := ensureRemoteBinaryOnSession(ctx, sess, cfg, &noCacheProbe, BootstrapOptions{
		ExpectedVersion: "0.0.1-dev",
		LocalBinaryPath: invalidLocal,
		ForceRefresh:    false,
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, noCacheProbe.ExistingBinaryPath, reusedPath)
}

func TestBinaryProviderWithDefaultChannel(t *testing.T) {
	t.Setenv(EnvChannel, "")
	t.Setenv(EnvReleasesURL, "")

	var nilProvider *BinaryProvider
	fromNil := nilProvider.withDefaultChannel("prerelease")
	assert.Equal(t, DefaultReleasesURL, fromNil.effectiveReleasesURL())
	ch, err := fromNil.effectiveChannel()
	require.NoError(t, err)
	assert.Equal(t, "prerelease", ch)

	base := &BinaryProvider{CacheDir: "/tmp/custom-cache"}
	fromBase := base.withDefaultChannel("prerelease")
	assert.Empty(t, base.Channel, "withDefaultChannel must not mutate receiver")
	assert.Equal(t, "/tmp/custom-cache", fromBase.CacheDir)
	ch, err = fromBase.effectiveChannel()
	require.NoError(t, err)
	assert.Equal(t, "prerelease", ch)

	whitespaceField := &BinaryProvider{Channel: "   "}
	ch, err = whitespaceField.withDefaultChannel("prerelease").effectiveChannel()
	require.NoError(t, err)
	assert.Equal(t, "prerelease", ch)

	explicit := &BinaryProvider{Channel: "default"}
	ch, err = explicit.withDefaultChannel("prerelease").effectiveChannel()
	require.NoError(t, err)
	assert.Equal(t, "default", ch)

	t.Setenv(EnvChannel, "  ")
	ch, err = base.withDefaultChannel("prerelease").effectiveChannel()
	require.NoError(t, err)
	assert.Equal(t, "prerelease", ch)

	t.Setenv(EnvChannel, "stable")
	ch, err = base.withDefaultChannel("prerelease").effectiveChannel()
	require.NoError(t, err)
	assert.Equal(t, "stable", ch)
}

func TestFormatReleaseDownloadError(t *testing.T) {
	t.Parallel()

	t.Run("preserves non-BINARY_UNAVAILABLE SshError on dev version", func(t *testing.T) {
		t.Parallel()
		orig := &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSUPPORTED_PLATFORM,
			Message: "unsupported remote platform freebsd/amd64",
		}
		got := formatReleaseDownloadError("fallback", orig, "0.0.1-dev")
		assert.Same(t, orig, got)
		assert.NotContains(t, got.Error(), EnvSSHWorkerBinary)
	})

	t.Run("preserves BINARY_UNAVAILABLE SshError on release version", func(t *testing.T) {
		t.Parallel()
		orig := &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
			Message: "release index contains no archive",
		}
		got := formatReleaseDownloadError("fallback", orig, "1.2.3")
		assert.Same(t, orig, got)
		assert.NotContains(t, got.Error(), EnvSSHWorkerBinary)
	})

	t.Run("appends dev guidance to BINARY_UNAVAILABLE SshError while keeping original message", func(t *testing.T) {
		t.Parallel()
		orig := &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE,
			Message: "release index contains no archive",
		}
		got := formatReleaseDownloadError("unused-fallback-message", orig, "0.0.1-dev")
		var se *SshError
		require.ErrorAs(t, got, &se)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, se.Code)
		assert.True(t, strings.HasPrefix(se.Message, "release index contains no archive;"))
		assert.NotContains(t, se.Message, "unused-fallback-message")
		assert.Contains(t, se.Message, EnvSSHWorkerBinary)
		assert.Contains(t, se.Message, "--worker-binary")
		assert.Contains(t, se.Message, "binary_source=existing")
		assert.ErrorIs(t, got, orig)
	})

	t.Run("wraps plain error without dev guidance on release version", func(t *testing.T) {
		t.Parallel()
		cause := errors.New("HTTP 503")
		got := formatReleaseDownloadError("remote release download failed: HTTP 503", cause, "1.2.3")
		var se *SshError
		require.ErrorAs(t, got, &se)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, se.Code)
		assert.Equal(t, "remote release download failed: HTTP 503", se.Message)
		assert.ErrorIs(t, got, cause)
	})

	t.Run("wraps plain error with dev guidance on dev version", func(t *testing.T) {
		t.Parallel()
		cause := errors.New("HTTP 503")
		got := formatReleaseDownloadError("remote release download failed: HTTP 503", cause, "0.0.1-dev")
		var se *SshError
		require.ErrorAs(t, got, &se)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, se.Code)
		assert.True(t, strings.HasPrefix(se.Message, "remote release download failed: HTTP 503;"))
		assert.Contains(t, se.Message, EnvSSHWorkerBinary)
		assert.ErrorIs(t, got, cause)
	})
}
