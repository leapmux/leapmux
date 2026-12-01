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
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/sshworker/sshtest"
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
		ControlDir:     filepath.Join(dir, "ctl"),
	}
	cfg := &leapmuxv1.SshHostConfig{Target: "bootbox"}
	probe, err := ProbeHostKey(context.Background(), runner, cfg)
	require.NoError(t, err)
	require.NoError(t, TrustHostKey(context.Background(), runner, cfg, probe.Fingerprint))
	t.Cleanup(func() { runner.CloseMaster(context.Background(), cfg) })
	return srv, runner, cfg
}

func TestBinaryProviderHTTPSOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("rejects http:// index URL and http:// archive URL", func(t *testing.T) {
		pHTTP := &BinaryProvider{ReleasesURL: "http://insecure.example.com/releases"}
		_, err := pHTTP.FetchReleaseEntry(ctx, "linux", "amd64")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "https://")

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
		assert.Contains(t, err.Error(), "https://")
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
		entries, err := os.ReadDir(cacheDir)
		require.NoError(t, err)
		assert.Empty(t, entries)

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

func TestBootstrapWaterfall(t *testing.T) {
	ctx := context.Background()

	t.Run("exercises override preemption, cache reuse, EXISTING matching, and UPLOAD modes", func(t *testing.T) {
		srv, runner, cfg := startTrustedSSHTestServer(t, nil)

		// Initial probe on clean remote home.
		probe, err := ProbeRemote(ctx, runner, cfg, "1.2.3")
		require.NoError(t, err)
		assert.Equal(t, runtime.GOOS, probe.OS)
		assert.Equal(t, runtime.GOARCH, probe.Arch)
		assert.True(t, probe.HomeWritable)
		assert.False(t, probe.HomeNoExec)
		assert.Empty(t, probe.CachedBinaryPath)

		// EXISTING fails cleanly when no binary is installed.
		cfgExisting := &leapmuxv1.SshHostConfig{Target: "bootbox", BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING}
		probeNoPath := *probe
		probeNoPath.ExistingBinaryPath = ""
		_, err = EnsureRemoteBinary(ctx, runner, cfgExisting, &probeNoPath, BootstrapOptions{ExpectedVersion: "1.2.3"}, nil)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, ErrorCodeOf(err))

		// LocalBinaryPath upload (gzip path).
		localBin := filepath.Join(t.TempDir(), "leapmux-local")
		localBinBytes := hostTargetBinaryBytes(t)
		require.NoError(t, os.WriteFile(localBin, localBinBytes, 0o600))

		var stages []leapmuxv1.SshHostStage
		uploadedPath, err := EnsureRemoteBinary(ctx, runner, cfg, &probeNoPath, BootstrapOptions{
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

		// Raw upload path (HasGzip = false).
		probeRaw := probeNoPath
		probeRaw.HasGzip = false
		rawPath, err := EnsureRemoteBinary(ctx, runner, cfg, &probeRaw, BootstrapOptions{
			LocalBinaryPath: localBin,
			ExpectedVersion: "1.2.4",
		}, nil)
		require.NoError(t, err)
		gotRaw, err := os.ReadFile(rawPath)
		require.NoError(t, err)
		assert.Equal(t, localBinBytes, gotRaw)

		// Re-probing finds cached 1.2.3 binary and reuses it without uploading.
		probe2, err := ProbeRemote(ctx, runner, cfg, "1.2.3")
		require.NoError(t, err)
		assert.Equal(t, uploadedPath, probe2.CachedBinaryPath)
		reused, err := EnsureRemoteBinary(ctx, runner, cfg, probe2, BootstrapOptions{ExpectedVersion: "1.2.3"}, nil)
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
		_, err = EnsureRemoteBinary(ctx, runner, cfgExisting, &probeWithExist, BootstrapOptions{ExpectedVersion: "9.9.9"}, nil)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_BINARY_UNAVAILABLE, ErrorCodeOf(err))

		// Compatible version on PATH succeeds under EXISTING even when data dir is noexec.
		probeNoExecExist := probeWithExist
		probeNoExecExist.HomeNoExec = true
		gotExist, err := EnsureRemoteBinary(ctx, runner, cfgExisting, &probeNoExecExist, BootstrapOptions{ExpectedVersion: "0.9.0"}, nil)
		require.NoError(t, err)
		assert.Equal(t, existingPath, gotExist)

		cfgUpload := &leapmuxv1.SshHostConfig{Target: "bootbox", BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD}
		gotUpload, err := EnsureRemoteBinary(ctx, runner, cfgUpload, &probeWithExist, BootstrapOptions{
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
		probeBackslash := probeNoPath
		bsPath, err := EnsureRemoteBinary(ctx, runner, cfgBackslash, &probeBackslash, BootstrapOptions{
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

		overrideRemote, err := EnsureRemoteBinary(ctx, runner, cfg, probe2, BootstrapOptions{
			OverrideBinaryPath: overrideBin,
			LocalBinaryPath:    localBin,
			ExpectedVersion:    "1.2.3",
		}, nil)
		require.NoError(t, err)
		assert.Contains(t, overrideRemote, "override-")
		gotOverride, err := os.ReadFile(overrideRemote)
		require.NoError(t, err)
		assert.Equal(t, overrideBytes, gotOverride)

		// Mismatched override binary fails fast before uploading.
		wrongBin := filepath.Join(t.TempDir(), "wrong-arch")
		require.NoError(t, os.WriteFile(wrongBin, []byte("not-an-exec"), 0o600))
		_, err = EnsureRemoteBinary(ctx, runner, cfg, probe2, BootstrapOptions{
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

		probe, err := ProbeRemote(ctx, runner, cfg, "2.0.0")
		require.NoError(t, err)
		probe.CachedBinaryPath = ""
		probe.ExistingBinaryPath = ""

		// 1. binary_source=DOWNLOAD skips LocalBinaryPath and downloads remotely.
		cfgDownload := &leapmuxv1.SshHostConfig{Target: "bootbox", BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD}
		dlPath, err := EnsureRemoteBinary(ctx, runner, cfgDownload, probe, BootstrapOptions{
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
		crossPath, err := EnsureRemoteBinary(ctx, runner, cfg, &crossProbe, BootstrapOptions{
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
		_, err := parseRemoteProbe("LMX_OS=FreeBSD\nLMX_ARCH=amd64\nLMX_WRITABLE=1\nLMX_NOEXEC=0\n")
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSUPPORTED_PLATFORM, ErrorCodeOf(err))

		_, err = parseRemoteProbe("LMX_OS=Linux\nLMX_ARCH=amd64\nLMX_WRITABLE=1\nLMX_NOEXEC=1\n")
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REMOTE_NOEXEC, ErrorCodeOf(err))

		probeExistingNoExec, err := parseRemoteProbeForSource("LMX_OS=Linux\nLMX_ARCH=amd64\nLMX_WRITABLE=1\nLMX_NOEXEC=1\n", leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING)
		require.NoError(t, err)
		assert.True(t, probeExistingNoExec.HomeNoExec)

		agentsList := probeAgentExecutablesList()
		assert.Contains(t, agentsList, "claude")
		assert.Contains(t, agentsList, "kiro-cli-chat")
		assert.Contains(t, agentsList, "agy")
		assert.NotContains(t, agentsList, "aider")

		_, err = parseRemoteProbe("LMX_OS=Linux\nLMX_ARCH=amd64\nLMX_WRITABLE=0\nLMX_NOEXEC=0\n")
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
		assert.Equal(t, "1.4.0", CacheVersion("1.4.0", "abcdef12", f1))
	})
}
