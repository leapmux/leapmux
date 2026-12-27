package zcode

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/procutil"
)

// ZCode is the only provider LeapMux launches that ships NO executable of its own.
// The desktop application carries a CommonJS script, `zcode.cjs`, and runs it with the
// installation's Electron binary in ELECTRON_RUN_AS_NODE mode. On macOS that binary is
// the UI-element Helper (the main Contents/MacOS executable still appears in the Dock).
// So the "probe a bare name in the login shell" model every other provider uses cannot
// find ZCode, and this file supplies the ResolverFunc that replaces it (see
// launch.Custom in agent/internal/launch/locate.go).
//
// Resolution order:
//
//  1. The LEAPMUX_ZCODE_SCRIPT / LEAPMUX_ZCODE_NODE overrides, for an installation in a
//     place this file does not know.
//  2. A `zcode` command on PATH. A future release that ships a launcher then needs no code
//     change, and a user's own wrapper script wins over the bundle.
//  3. The bundled `zcode.cjs`, run by an interpreter that has `node:sqlite`.
//
// The interpreter requirement is not cosmetic: ZCode's app-server opens its session store
// through `node:sqlite`, which arrived in Node 22 behind a flag and is unflagged in Node
// 24. An older `node` on PATH starts and then fails inside the first RPC, which reads as a
// broken provider. So every interpreter is probed for that module before it is accepted.
const (
	// zcodeScriptEnvOverride points directly at a `zcode.cjs`.
	zcodeScriptEnvOverride = "LEAPMUX_ZCODE_SCRIPT"
	// zcodeNodeEnvOverride points at the interpreter to run it with. It is honored only
	// together with a script (an interpreter alone has nothing to run), and it REPLACES
	// interpreter discovery rather than being tried first: an operator who specifies an
	// interpreter must not silently get a different one. It is still probed for
	// `node:sqlite`, so an override that cannot work fails at launch resolution instead
	// of two RPCs later.
	zcodeNodeEnvOverride = "LEAPMUX_ZCODE_NODE"

	// These are ZCode's own process-level provider configuration overrides. ZCode
	// 0.16.9 requires them for the desktop bundle because its script-local fallback
	// paths do not point at the file that the application ships.
	zcodeBuiltinProviderConfigEnv  = "ZCODE_BUILTIN_PROVIDER_CONFIG_FILE"
	zcodePersonalProviderConfigEnv = "ZCODE_PERSONAL_PROVIDER_CONFIG_FILE"

	// zcodeDataBaseDirEnv overrides the base directory that holds `.zcode/v2/runtime`.
	// LeapMux reads it from the agent's shell environment and never injects it.
	zcodeDataBaseDirEnv = "ZCODE_DATA_BASE_DIR"

	zcodeBuiltinProviderConfigFilename = "zcode-builtin.json"
)

// zcodeBinaryCandidates are the PATH names probed in step 2 above, from
// contracts/providers.json. ZCode registers resolveZCodeLaunch as its locator, so its
// locator lists no bare name, and the availability scan and the launch both go through
// the resolver.
var zcodeBinaryCandidates = contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE]

// zcodeNodeSQLiteProbeScript is run by a candidate interpreter. `require` is used rather
// than `import`, because the interpreter is handed a CommonJS script (`zcode.cjs`) and must
// therefore support `require` regardless.
const zcodeNodeSQLiteProbeScript = "require('node:sqlite')"

// zcodeElectronAsNodeEnv makes ZCode's own Electron binary behave as a Node interpreter.
// Without it that binary starts the desktop application and never looks at the script
// argument.
const zcodeElectronAsNodeEnv = "ELECTRON_RUN_AS_NODE=1"

// zcodeResolveDeps holds the environment lookups launch resolution makes. Tests substitute
// them; production uses zcodeProductionDeps. The seam exists because every one of them is a
// real filesystem or a real subprocess, and the three-state contract has branches (an
// interpreter that neither works nor proves it cannot) that a live machine cannot be asked
// to produce on demand.
type zcodeResolveDeps struct {
	// getenv reads the override variables.
	getenv func(string) string
	// fileExists reports whether a regular file is present at the path.
	fileExists func(string) bool
	// probeName answers whether a bare name resolves in the user's shell.
	probeName func(ctx context.Context, shellPath string, loginShell bool, name string) launch.ProbeResult
	// resolveProgramPath returns the absolute path of a bare name in the user's shell.
	// The path is empty unless the result is ProbeYes.
	resolveProgramPath func(ctx context.Context, shellPath string, loginShell bool, name string) (string, launch.ProbeResult)
	// probeInterpreter answers whether the program at this path can run a CommonJS
	// `require('node:sqlite')`.
	probeInterpreter func(ctx context.Context, program string, env []string) launch.ProbeResult
}

func zcodeProductionDeps() zcodeResolveDeps {
	return zcodeResolveDeps{
		getenv:             os.Getenv,
		fileExists:         fileExists,
		probeName:          launch.CheckBinary,
		resolveProgramPath: launch.ProgramPath,
		probeInterpreter:   probeNodeSQLite,
	}
}

// fileExists reports whether path points at an existing regular file. A directory at the path
// is NOT a file: `/opt/ZCode/resources/glm/zcode.cjs` as a directory would otherwise be
// handed to the interpreter, which fails with EISDIR at launch.
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func resolveZCodeLaunch(ctx context.Context, shellPath string, loginShell bool) (shellwrap.Spec, launch.Resolution) {
	return resolveZCodeLaunchWith(ctx, shellPath, loginShell, zcodeProductionDeps())
}

// resolveZCodeLaunchWith resolves how to launch ZCode using the supplied lookups.
//
// The three-state answer is the whole point of the function, so read the returns carefully:
// Missing means every probe RAN and ZCode is not usable here; Unknown means at
// least one probe established nothing, and the caller must retry. Every return below picks
// between them deliberately.
func resolveZCodeLaunchWith(
	ctx context.Context,
	shellPath string,
	loginShell bool,
	deps zcodeResolveDeps,
) (shellwrap.Spec, launch.Resolution) {
	// 1. Explicit override. It replaces discovery, so a wrong value is an error the user
	// can see rather than a silent fall-through to a different installation.
	if script := strings.TrimSpace(deps.getenv(zcodeScriptEnvOverride)); script != "" {
		absoluteScript, err := absoluteOverridePath(script)
		if err != nil {
			return shellwrap.Spec{}, launch.Unknown
		}
		if !deps.fileExists(absoluteScript) {
			return shellwrap.Spec{}, launch.Missing
		}
		// No PATH probe ran, so nothing about it is inconclusive.
		return resolveZCodeInterpreter(ctx, shellPath, loginShell, absoluteScript, deps, false)
	}

	// 2. A `zcode` launcher on PATH.
	onPath := deps.probeName(ctx, shellPath, loginShell, zcodeBinaryCandidates[0])
	if onPath == launch.ProbeYes {
		spec := shellwrap.ShellCommands(zcodeBinaryCandidates...)
		if script, found := findZCodeScript(deps.fileExists); found {
			spec.Env = zcodeProviderConfigEnv(script, deps)
		}
		return spec, launch.Found
	}

	// 3. The bundled script plus an interpreter that has node:sqlite.
	script, found := findZCodeScript(deps.fileExists)
	if !found {
		// No script AND no PATH launcher. That is an authoritative absence only when the
		// PATH probe actually ran: a shell that could not start says nothing about
		// whether ZCode is installed.
		if !onPath.Settled() {
			return shellwrap.Spec{}, launch.Unknown
		}
		return shellwrap.Spec{}, launch.Missing
	}
	// Keep the result inconclusive if neither the launcher probe nor the
	// interpreter search can establish whether ZCode is usable.
	return resolveZCodeInterpreter(ctx, shellPath, loginShell, script, deps, !onPath.Settled())
}

// Resolve path overrides against the Worker before the probe and the
// app-server start in their own directories.
func absoluteOverridePath(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	return filepath.Abs(path)
}

// zcodeInterpreter is one candidate program that might be able to run zcode.cjs.
type zcodeInterpreter struct {
	program string
	// env holds the extra KEY=VALUE entries this candidate needs -- see
	// zcodeElectronAsNodeEnv. Empty for a plain Node.
	env []string
}

// resolveZCodeInterpreter finds an interpreter for the script and builds the launch spec.
//
// Candidates are probed in preference order, and each group is resolved only when the
// previous one produced nothing, so the common case (a complete installation) spawns one
// subprocess and never touches the shell:
//
//  1. the LEAPMUX_ZCODE_NODE override, alone when it is set;
//  2. the runtime shipped INSIDE the same installation -- preferred because it is the exact
//     version ZCode itself runs the script with, so its node:sqlite behavior is the one the
//     script expects;
//  3. a `node` from the user's login shell, for an installation whose runtime was stripped.
//
// A candidate that proves nothing -- a subprocess the context killed, a shell that would
// not start -- makes the whole answer Unknown even when a later candidate answered
// "no" conclusively. The caller can retry an inconclusive result.
func resolveZCodeInterpreter(
	ctx context.Context,
	shellPath string,
	loginShell bool,
	script string,
	deps zcodeResolveDeps,
	sawInconclusive bool,
) (shellwrap.Spec, launch.Resolution) {
	search := zcodeInterpreterSearch{
		ctx:             ctx,
		script:          script,
		deps:            deps,
		sawInconclusive: sawInconclusive,
		launchEnv:       zcodeProviderConfigEnv(script, deps),
	}

	if node := strings.TrimSpace(deps.getenv(zcodeNodeEnvOverride)); node != "" {
		if !strings.ContainsAny(node, "/\\") && filepath.VolumeName(node) == "" {
			path, result := deps.resolveProgramPath(ctx, shellPath, loginShell, node)
			if result == launch.ProbeUnknown {
				return shellwrap.Spec{}, launch.Unknown
			}
			if result == launch.ProbeNo {
				return shellwrap.Spec{}, search.result()
			}
			node = path
		} else {
			path, err := absoluteOverridePath(node)
			if err != nil {
				return shellwrap.Spec{}, launch.Unknown
			}
			node = path
		}
		if spec, ok := search.try(zcodeInterpreter{program: node}); ok {
			return spec, launch.Found
		}
		return shellwrap.Spec{}, search.result()
	}

	if spec, ok := search.try(bundledInterpreters(script, deps.fileExists)...); ok {
		return spec, launch.Found
	}

	// The launch runs through the login shell, which sources the user's profile -- so a
	// `node` installed by nvm, mise, or fnm is on PATH there and not in the worker's own
	// environment. Resolve the name in that shell and carry the ABSOLUTE path forward, so
	// the interpreter probe below runs the same program the launch will run (and the
	// program word reaching the shell needs no PATH lookup, which is why
	// Wrap quotes it).
	checkedPaths := make(map[string]struct{})
	for _, name := range nodeInterpreterNames() {
		path, res := deps.resolveProgramPath(ctx, shellPath, loginShell, name)
		if !res.Settled() {
			search.sawInconclusive = true
			continue
		}
		if res != launch.ProbeYes || path == "" {
			continue
		}
		key := path
		if runtime.GOOS == "windows" {
			key = strings.ToLower(filepath.Clean(path))
		}
		if _, checked := checkedPaths[key]; checked {
			continue
		}
		checkedPaths[key] = struct{}{}
		if spec, ok := search.try(zcodeInterpreter{program: path}); ok {
			return spec, launch.Found
		}
	}
	return shellwrap.Spec{}, search.result()
}

// zcodeInterpreterSearch accumulates the three-state answer across candidate groups, so a
// single inconclusive probe anywhere in the search decides the whole result.
type zcodeInterpreterSearch struct {
	ctx             context.Context
	script          string
	deps            zcodeResolveDeps
	sawInconclusive bool
	launchEnv       []string
}

func (s *zcodeInterpreterSearch) try(candidates ...zcodeInterpreter) (shellwrap.Spec, bool) {
	for _, c := range candidates {
		res := s.deps.probeInterpreter(s.ctx, c.program, c.env)
		if res == launch.ProbeYes {
			return shellwrap.Spec{
				Program:     c.program,
				PrefixArgs:  []string{s.script},
				Env:         slices.Clone(s.launchEnv),
				RequiredEnv: slices.Clone(c.env),
			}, true
		}
		if !res.Settled() {
			s.sawInconclusive = true
		}
	}
	return shellwrap.Spec{}, false
}

// zcodeProviderConfigEnv returns the provider paths that make the Node bundle
// use the files that ZCode installed.
//
// ZCode 0.16.9 checks `<glm>/provider` and a five-parent fallback. The macOS
// application ships the release at `<Resources>/config/provider`, so neither
// check can succeed. Setting both paths also stops the CLI from copying the
// built-in release to a versioned runtime path. The stable source path lets the
// account-provider handshake identify the same built-in revision later.
func zcodeProviderConfigEnv(script string, deps zcodeResolveDeps) []string {
	builtin := strings.TrimSpace(deps.getenv(zcodeBuiltinProviderConfigEnv))
	if builtin == "" {
		var ok bool
		builtin, ok = findZCodeBuiltinProviderConfig(script, deps.fileExists)
		if !ok {
			return nil
		}
	}
	env := []string{zcodeBuiltinProviderConfigEnv + "=" + builtin}
	if personal := strings.TrimSpace(deps.getenv(zcodePersonalProviderConfigEnv)); personal != "" {
		return append(env, zcodePersonalProviderConfigEnv+"="+personal)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return env
	}
	return append(env, zcodePersonalProviderConfigEnv+"="+
		filepath.Join(home, ".zcode", "v2", "provider_config.json"))
}

// findZCodeBuiltinProviderConfig returns the first installed provider release.
func findZCodeBuiltinProviderConfig(script string, exists func(string) bool) (string, bool) {
	if script == "" || !filepath.IsAbs(script) {
		return "", false
	}
	for _, path := range zcodeBuiltinProviderConfigCandidates(script) {
		if exists(path) {
			return path, true
		}
	}
	return "", false
}

// zcodeDirEntryIsDir reports whether entry is a directory or a symlink to one.
func zcodeDirEntryIsDir(parentDir string, entry os.DirEntry) bool {
	if entry.IsDir() {
		return true
	}
	if entry.Type()&os.ModeSymlink == 0 {
		return false
	}
	info, err := os.Stat(filepath.Join(parentDir, entry.Name()))
	return err == nil && info.IsDir()
}

// readZCodeBuiltinRevisionAndModTime opens path once and returns its validated
// revision and modification time from the same file descriptor.
func readZCodeBuiltinRevisionAndModTime(path string) (int64, time.Time, bool) {
	f, info, err := regularfile.Open(path)
	if err != nil {
		return 0, time.Time{}, false
	}
	defer func() { _ = f.Close() }()
	data, err := regularfile.ReadAll(f, regularfile.ConfigLimit)
	if err != nil {
		return 0, time.Time{}, false
	}
	release, err := decodeZCodeBuiltinProviderBytes(data, path)
	if err != nil {
		return 0, time.Time{}, false
	}
	return *release.Revision, info.ModTime(), true
}

// findZCodeRuntimeBuiltinConfig returns the newest valid desktop-maintained
// built-in provider config for appVersion under dataBaseDir that is at or above
// bundlePath's revision.
func findZCodeRuntimeBuiltinConfig(dataBaseDir, appVersion, bundlePath string) (string, bool) {
	if dataBaseDir == "" || appVersion == "" || appVersion == zcodeUnknownAppVersion {
		return "", false
	}
	providerDir := filepath.Join(dataBaseDir, ".zcode", "v2", "runtime", "provider")
	platforms, err := os.ReadDir(providerDir)
	if err != nil {
		return "", false
	}
	var (
		bundleChecked  bool
		minRevision    int64
		hasMinRevision bool
		bestPath       string
		bestRevision   int64
		bestModTime    time.Time
		found          bool
	)
	for _, platform := range platforms {
		if !zcodeDirEntryIsDir(providerDir, platform) {
			continue
		}
		versionDir := filepath.Join(providerDir, platform.Name(), appVersion)
		endpoints, err := os.ReadDir(versionDir)
		if err != nil {
			continue
		}
		for _, endpoint := range endpoints {
			if !strings.HasPrefix(endpoint.Name(), "endpoint-") || !zcodeDirEntryIsDir(versionDir, endpoint) {
				continue
			}
			candidate := filepath.Join(versionDir, endpoint.Name(), zcodeBuiltinProviderConfigFilename)
			rev, modTime, ok := readZCodeBuiltinRevisionAndModTime(candidate)
			if !ok {
				continue
			}
			if !bundleChecked {
				bundleChecked = true
				if bundlePath != "" {
					if bundleRev, _, ok := readZCodeBuiltinRevisionAndModTime(bundlePath); ok {
						minRevision = bundleRev
						hasMinRevision = true
					}
				}
			}
			if hasMinRevision && rev < minRevision {
				continue
			}
			if !found ||
				rev > bestRevision ||
				(rev == bestRevision && modTime.After(bestModTime)) ||
				(rev == bestRevision && modTime.Equal(bestModTime) && candidate > bestPath) {
				found = true
				bestPath = candidate
				bestRevision = rev
				bestModTime = modTime
			}
		}
	}
	return bestPath, found
}

// zcodeBuiltinProviderConfigCandidates covers both layouts that the Node bundle
// can use and the sibling `config` layout that ZCode 3.14.0 installs.
func zcodeBuiltinProviderConfigCandidates(script string) []string {
	dir := filepath.Dir(script)
	return []string{
		filepath.Join(dir, "provider", zcodeBuiltinProviderConfigFilename),
		filepath.Join(filepath.Dir(dir), "config", "provider", zcodeBuiltinProviderConfigFilename),
		filepath.Clean(filepath.Join(dir, "..", "..", "..", "..", "..", "config", "provider", zcodeBuiltinProviderConfigFilename)),
	}
}

// zcodeInstalledScript returns the bundled zcode.cjs of the installation that a launch
// spec runs, or "" when it finds none. A spec that runs the script carries it as its one
// prefix argument (see zcodeInterpreterSearch.try). A `zcode` launcher on PATH carries
// none, so the script comes from the install locations, as the launcher's provider
// configuration does (resolveZCodeLaunchWith).
func zcodeInstalledScript(spec shellwrap.Spec, exists func(string) bool) string {
	if len(spec.PrefixArgs) > 0 {
		return spec.PrefixArgs[0]
	}
	script, _ := findZCodeScript(exists)
	return script
}

// zcodeAppVersion returns the version of the ZCode application that a bundled script
// belongs to, or zcodeUnknownAppVersion when it cannot tell.
//
// Every build keeps the version in the package.json of resources/app.asar, the archive
// beside the glm directory, and the desktop inlines the same value at build time. A
// relative script path identifies no installation that LeapMux can locate. The archive
// header is large, so the result is kept for each archive path, size, and modification
// time: an update of the application changes the last two.
func zcodeAppVersion(script string) string {
	if script == "" || !filepath.IsAbs(script) {
		return zcodeUnknownAppVersion
	}
	archive := filepath.Join(filepath.Dir(filepath.Dir(script)), "app.asar")
	info, err := os.Stat(archive)
	if err != nil || !info.Mode().IsRegular() {
		return zcodeUnknownAppVersion
	}
	key := zcodeAppVersionKey{path: archive, size: info.Size(), modTime: info.ModTime().UnixNano()}
	return zcodeAppVersions.load(key, readZCodeAsarPackageVersion)
}

// zcodeAppVersionCache keeps version discovery local to one archive generation.
// The reader parameter permits deterministic concurrent-miss tests.
type zcodeAppVersionCache struct{ entries sync.Map }

type zcodeAppVersionEntry struct {
	done chan struct{}
	// version is written before done closes.
	version string
}

func (c *zcodeAppVersionCache) load(key zcodeAppVersionKey, read func(string, int64) (string, error)) string {
	if cached, ok := c.entries.Load(key); ok {
		entry := cached.(*zcodeAppVersionEntry)
		<-entry.done
		return entry.version
	}
	entry := &zcodeAppVersionEntry{done: make(chan struct{})}
	actual, loaded := c.entries.LoadOrStore(key, entry)
	if loaded {
		entry = actual.(*zcodeAppVersionEntry)
	} else {
		version, err := read(key.path, key.size)
		if err != nil || !zcodeAppVersionPattern.MatchString(version) {
			version = zcodeUnknownAppVersion
		}
		entry.version = version
		close(entry.done)
	}
	<-entry.done
	return entry.version
}

// zcodeAppVersionPattern accepts a dotted version with an optional suffix. A value
// outside it, such as an unexpanded build variable, would misstate the version, and a
// control byte would make a header that the HTTP client refuses.
var zcodeAppVersionPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,3}([-+][0-9A-Za-z.-]+)?$`)

type zcodeAppVersionKey struct {
	path    string
	size    int64
	modTime int64
}

// zcodeAppVersions memoizes zcodeAppVersion. It holds one entry for each installed
// version that the Worker process has seen.
var zcodeAppVersions zcodeAppVersionCache

// zcodeAsarHeaderMaxBytes limits the JSON header of an asar archive. The header of
// ZCode 3.16 is about 7 MiB.
const zcodeAsarHeaderMaxBytes = 64 << 20

// readZCodeAsarPackageVersion reads the version of the package.json at the root of an
// asar archive of size bytes. The archive starts with two Chromium pickles: the first
// holds the size of the second, and the second holds the length of the JSON header and
// the header itself. File data starts after the second pickle, and the header states
// the offset of each file in that data.
func readZCodeAsarPackageVersion(archive string, size int64) (string, error) {
	f, _, err := regularfile.Open(archive)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	var prefix [16]byte
	if _, err := io.ReadFull(f, prefix[:]); err != nil {
		return "", errors.New("the archive is shorter than its header")
	}
	sizePickle := int64(binary.LittleEndian.Uint32(prefix[0:4]))
	headerPickle := int64(binary.LittleEndian.Uint32(prefix[4:8]))
	payload := int64(binary.LittleEndian.Uint32(prefix[8:12]))
	headerLength := int64(binary.LittleEndian.Uint32(prefix[12:16]))
	dataStart := 8 + headerPickle
	if sizePickle != 4 || payload+4 != headerPickle || payload < headerLength+4 ||
		headerLength > zcodeAsarHeaderMaxBytes || 16+headerLength > size || dataStart > size {
		return "", errors.New("the file is not an asar archive")
	}
	header := make([]byte, headerLength)
	if _, err := io.ReadFull(f, header); err != nil {
		return "", errors.New("the archive is shorter than its header")
	}
	var index struct {
		Files struct {
			PackageJSON *struct {
				Size     int64  `json:"size"`
				Offset   string `json:"offset"`
				Unpacked bool   `json:"unpacked"`
			} `json:"package.json"`
		} `json:"files"`
	}
	if err := json.Unmarshal(header, &index); err != nil || index.Files.PackageJSON == nil {
		return "", errors.New("the archive holds no package.json")
	}
	entry := index.Files.PackageJSON
	var data []byte
	if entry.Unpacked {
		err := sessionstore.ReadSidecarFile(filepath.Join(archive+".unpacked", "package.json"), sessionstore.MaxSidecarBytes,
			func(contents []byte) error {
				data = contents
				return nil
			})
		if err != nil {
			return "", err
		}
	} else {
		offset, err := strconv.ParseInt(entry.Offset, 10, 64)
		if err != nil || offset < 0 || entry.Size <= 0 || entry.Size > sessionstore.MaxSidecarBytes || dataStart+offset+entry.Size > size {
			return "", errors.New("the archive states no readable package.json")
		}
		data = make([]byte, entry.Size)
		if _, err := f.ReadAt(data, dataStart+offset); err != nil {
			return "", err
		}
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return "", err
	}
	return strings.TrimSpace(pkg.Version), nil
}

// result is the verdict once no candidate worked. An inconclusive probe anywhere makes the
// search retryable; otherwise every candidate ran and rejected the script, which is an
// established absence (the installation has no usable interpreter).
func (s *zcodeInterpreterSearch) result() launch.Resolution {
	if s.sawInconclusive {
		return launch.Unknown
	}
	return launch.Missing
}

// findZCodeScript returns the first `zcode.cjs` that exists among the per-OS install
// locations.
func findZCodeScript(exists func(string) bool) (string, bool) {
	for _, p := range zcodeScriptCandidates() {
		if exists(p) {
			return p, true
		}
	}
	return "", false
}

// zcodeScriptCandidates lists where the ZCode desktop application installs `zcode.cjs`,
// per OS and in preference order (a per-user install before a machine-wide one, because a
// user who installed their own copy means to run it).
func zcodeScriptCandidates() []string {
	const relMac = "Contents/Resources/glm/zcode.cjs"
	relOther := filepath.Join("resources", "glm", "zcode.cjs")
	home, _ := os.UserHomeDir()

	switch runtime.GOOS {
	case "darwin":
		var out []string
		if home != "" {
			out = append(out, filepath.Join(home, "Applications", "ZCode.app", relMac))
		}
		return append(out, filepath.Join("/Applications", "ZCode.app", relMac))
	case "windows":
		var out []string
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			out = append(out, filepath.Join(local, "Programs", "ZCode", relOther))
		}
		for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
			if base := os.Getenv(key); base != "" {
				out = append(out, filepath.Join(base, "ZCode", relOther))
			}
		}
		return out
	default:
		var out []string
		if home != "" {
			out = append(out, filepath.Join(home, ".local", "share", "ZCode", relOther))
		}
		return append(out,
			filepath.Join("/opt", "ZCode", relOther),
			filepath.Join("/usr", "share", "zcode", relOther),
			filepath.Join("/usr", "lib", "zcode", relOther),
		)
	}
}

// bundledInterpreters lists the installation's own runtime candidates that exist on disk.
func bundledInterpreters(script string, exists func(string) bool) []zcodeInterpreter {
	var out []zcodeInterpreter
	for _, p := range bundledRuntimeCandidates(script) {
		if exists(p) {
			out = append(out, zcodeInterpreter{program: p, env: []string{zcodeElectronAsNodeEnv}})
		}
	}
	return out
}

func nodeInterpreterNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"node.exe", "node"}
	}
	return []string{"node"}
}

// zcodeInstallRoot returns the installation root of a bundled script. The script
// always sits at <root>/<resources>/glm/zcode.cjs, so the root is three levels up:
// Contents on macOS, and the install directory elsewhere.
func zcodeInstallRoot(script string) string {
	return filepath.Dir(filepath.Dir(filepath.Dir(script)))
}

// bundledRuntimeCandidates derives the installation's own Electron binary from the script
// path. Each OS puts its executable in a known place under the installation root.
func bundledRuntimeCandidates(script string) []string {
	root := zcodeInstallRoot(script)
	switch runtime.GOOS {
	case "darwin":
		return bundledDarwinRuntimeCandidates(root)
	case "windows":
		return []string{filepath.Join(root, "ZCode.exe"), filepath.Join(root, "zcode.exe")}
	default:
		return []string{filepath.Join(root, "zcode"), filepath.Join(root, "ZCode")}
	}
}

// bundledDarwinRuntimeCandidates prefers Electron's UI-element Helper over the main
// application executable.
//
// The main binary lives at Contents/MacOS/<Name>. Launch Services treats that path as
// the ZCode application, so ELECTRON_RUN_AS_NODE still appears in the Dock. The
// unsuffixed Helper.app declares LSUIElement, so the same Node process does not.
// GPU/Plugin/Renderer helpers are Chromium roles and are not used as an interpreter.
func bundledDarwinRuntimeCandidates(contents string) []string {
	frameworks := filepath.Join(contents, "Frameworks")
	macOS := filepath.Join(contents, "MacOS")

	var out []string
	if entries, err := os.ReadDir(frameworks); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || !isDarwinElectronHelperApp(e.Name()) {
				continue
			}
			out = append(out, darwinHelperExecutable(filepath.Join(frameworks, e.Name())))
		}
	}
	if entries, err := os.ReadDir(macOS); err == nil {
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			out = append(out, filepath.Join(macOS, e.Name()))
		}
	}
	if len(out) > 0 {
		return out
	}
	return []string{
		filepath.Join(frameworks, "ZCode Helper.app", "Contents", "MacOS", "ZCode Helper"),
		filepath.Join(macOS, "ZCode"),
	}
}

// isDarwinElectronHelperApp reports whether name is Electron's unsuffixed Helper
// bundle: "ZCode Helper.app", not "ZCode Helper (GPU).app".
func isDarwinElectronHelperApp(name string) bool {
	const suffix = " Helper.app"
	if !strings.HasSuffix(name, suffix) {
		return false
	}
	stem := strings.TrimSuffix(name, ".app")
	return !strings.Contains(stem, " (")
}

// darwinHelperExecutable is the Mach-O inside a Helper.app. The executable's name
// matches the bundle stem; a missing MacOS directory still yields that conventional
// path so a stubbed exists() check can accept a Helper that is not on this machine.
func darwinHelperExecutable(helperApp string) string {
	macOS := filepath.Join(helperApp, "Contents", "MacOS")
	stem := strings.TrimSuffix(filepath.Base(helperApp), ".app")
	if entries, err := os.ReadDir(macOS); err == nil {
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			return filepath.Join(macOS, e.Name())
		}
	}
	return filepath.Join(macOS, stem)
}

// probeNodeSQLite runs `<program> -e "require('node:sqlite')"` and reports whether it
// succeeded, and whether the attempt ESTABLISHED anything.
//
// The program is executed DIRECTLY, not through the user's shell. Every candidate reaching
// here is an absolute path, so no PATH lookup is needed, and avoiding the shell avoids
// nesting a quoted script inside a quoted -c argument, where one dialect's escaping rules
// would silently corrupt the probe.
//
// Exit status alone cannot separate "this interpreter has no node:sqlite" from "this
// program could not be started at all", so:
//
//   - an interpreter that ran and exited 0 -- conclusive yes;
//   - an interpreter that ran and exited non-zero (no such module, or a syntax error
//     because the program is not a JavaScript engine) -- conclusive no;
//   - a program that could not be started (absent, not executable, EACCES, a fork failure
//     under load) or whose process the context killed -- inconclusive.
func probeNodeSQLite(ctx context.Context, program string, env []string) launch.ProbeResult {
	cmd := exec.CommandContext(ctx, program, "-e", zcodeNodeSQLiteProbeScript)
	cmd.Dir = os.TempDir()
	if launch.RefreshProbeCommandPath(ctx, cmd) != nil {
		return launch.ProbeUnknown
	}
	cmd.Env = append(cmd.Environ(), env...)
	procutil.HideConsoleWindow(cmd)
	procutil.DetachFromTerminal(cmd)
	// Both streams are discarded: a working interpreter still writes an ExperimentalWarning
	// about node:sqlite to stderr, and the exit status is the whole answer.
	err := cmd.Run()
	if ctx.Err() != nil {
		return launch.ProbeUnknown
	}
	if err == nil {
		return launch.ProbeYes
	}
	// An ExitError means the program ran and rejected the script. Anything else -- the
	// executable was absent, was not executable, or could not be forked -- proves nothing
	// about node:sqlite.
	if _, ok := errors.AsType[*exec.ExitError](err); ok {
		return launch.ProbeNo
	}
	return launch.ProbeUnknown
}

// InstalledVersion reads the desktop package selected by the Worker without
// starting the application or opening its account configuration.
func InstalledVersion() (string, error) {
	script := strings.TrimSpace(os.Getenv(zcodeScriptEnvOverride))
	if script == "" {
		script, _ = findZCodeScript(fileExists)
	} else {
		absolute, err := absoluteOverridePath(script)
		if err != nil {
			return "", err
		}
		script = absolute
	}
	return installedVersionForScript(script)
}

func installedVersionForScript(script string) (string, error) {
	if script == "" || !fileExists(script) {
		return "", errors.New("the ZCode installation has no bundled script")
	}
	version := zcodeAppVersion(script)
	if version == zcodeUnknownAppVersion {
		return "", errors.New("cannot identify the desktop version of the selected ZCode script")
	}
	return version, nil
}

type zcodeInspectDeps struct {
	resolve          zcodeResolveDeps
	lookupCommand    func(ctx context.Context, shellPath string, loginShell bool, name string) launch.Lookup
	cliVersion       func(ctx context.Context, locator launch.Locator, label string, opts agent.Options, timeout time.Duration) (string, error)
	installedVersion func(script string) (string, error)
}

func zcodeProductionInspectDeps() zcodeInspectDeps {
	return zcodeInspectDeps{
		resolve: zcodeProductionDeps(),
		lookupCommand: func(ctx context.Context, shellPath string, loginShell bool, name string) launch.Lookup {
			return launch.Binaries(name).Lookup(ctx, shellPath, loginShell)
		},
		cliVersion:       providerkit.CLIVersion,
		installedVersion: installedVersionForScript,
	}
}

// inspectInstallation describes the ZCode program that resolveZCodeLaunch selects.
func inspectInstallation(ctx context.Context, opts agent.Options) agent.Installation {
	return inspectInstallationWith(ctx, opts, zcodeProductionInspectDeps())
}

func inspectInstallationWith(ctx context.Context, opts agent.Options, deps zcodeInspectDeps) agent.Installation {
	timeout := opts.EffectiveAPITimeout()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	shell := opts.Shell
	if shell == "" {
		shell = terminal.ResolveDefaultShell()
	}

	spec, res := resolveZCodeLaunchWith(ctx, shell, opts.LoginShell, deps.resolve)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return agent.Installation{VersionErr: ctxErr}
	}
	override := strings.TrimSpace(deps.resolve.getenv(zcodeScriptEnvOverride))
	if res != launch.Found {
		return agent.Installation{Override: override}
	}
	if override != "" {
		script := override
		if len(spec.PrefixArgs) > 0 {
			script = spec.PrefixArgs[0]
		}
		version, err := deps.installedVersion(script)
		return agent.Installation{
			Override:   override,
			Path:       override,
			Version:    version,
			VersionErr: err,
		}
	}
	if candidates := spec.Candidates(); len(candidates) > 0 {
		cmdName := candidates[0]
		lookup := deps.lookupCommand(ctx, shell, opts.LoginShell, cmdName)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return agent.Installation{VersionErr: ctxErr}
		}
		inst := agent.Installation{
			Command:       cmdName,
			ShellCallable: lookup.ShellCallable,
		}
		if !lookup.ShellCallable {
			path, pathRes := deps.resolve.resolveProgramPath(ctx, shell, opts.LoginShell, cmdName)
			if ctxErr := ctx.Err(); ctxErr != nil {
				return agent.Installation{VersionErr: ctxErr}
			}
			if pathRes == launch.ProbeYes && path != "" {
				inst.Path = path
			}
		}
		remaining := timeout
		if deadline, ok := ctx.Deadline(); ok {
			remaining = time.Until(deadline)
			if remaining <= 0 {
				return agent.Installation{VersionErr: context.DeadlineExceeded}
			}
		}
		version, versionErr := deps.cliVersion(ctx, launch.Binaries(cmdName), "ZCode", opts, remaining)
		if ctxErr := ctx.Err(); ctxErr != nil {
			if versionErr == nil {
				versionErr = ctxErr
			}
			return agent.Installation{VersionErr: versionErr}
		}
		inst.Version = version
		inst.VersionErr = versionErr
		return inst
	}
	var script string
	if len(spec.PrefixArgs) > 0 {
		script = spec.PrefixArgs[0]
	}
	version, err := deps.installedVersion(script)
	return agent.Installation{
		Path:       script,
		Version:    version,
		VersionErr: err,
	}
}
