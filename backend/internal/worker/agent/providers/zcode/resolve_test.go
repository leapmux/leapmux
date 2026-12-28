package zcode

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// zcodeStubDeps is a resolveZCodeLaunchWith substitute whose every lookup is stated by
// the test. It defaults to "nothing exists and every probe is conclusive", so a test
// states only the facts it is about.
type zcodeStubDeps struct {
	env   map[string]string
	files map[string]bool
	// nameProbe is what the shell says about a bare `zcode`. ProbeNo by default: no
	// launcher, and the probe ran.
	nameProbe launch.ProbeResult
	// nameShellCallable reports whether a bare `zcode` resolves via an alias or function.
	nameShellCallable bool
	// paths maps a bare interpreter name to what the shell resolved it to. A name that
	// is absent from the map resolves conclusively to nothing.
	paths map[string]string
	// pathProbeFails lists the bare interpreter names whose SHELL probe proves nothing.
	pathProbeFails map[string]bool
	// interpreters maps a program path to its probe answer.
	interpreters map[string]launch.ProbeResult
	// calls records every interpreter probed, in order, so a test can assert the
	// preference order and that a resolved case probed only once.
	calls []string
}

func newZCodeStubDeps() *zcodeStubDeps {
	return &zcodeStubDeps{
		env:            map[string]string{},
		files:          map[string]bool{},
		nameProbe:      launch.ProbeNo,
		paths:          map[string]string{},
		pathProbeFails: map[string]bool{},
		interpreters:   map[string]launch.ProbeResult{},
	}
}

func (s *zcodeStubDeps) deps() zcodeResolveDeps {
	return zcodeResolveDeps{
		getenv:     func(k string) string { return s.env[k] },
		fileExists: func(p string) bool { return s.files[p] },
		lookupName: func(_ context.Context, _ string, _ bool, name string) launch.Lookup {
			switch s.nameProbe {
			case launch.ProbeYes:
				return launch.Lookup{
					Resolution:    launch.Found,
					Command:       name,
					Path:          s.paths[name],
					ShellCallable: s.nameShellCallable,
				}
			case launch.ProbeNo:
				return launch.Lookup{Resolution: launch.Missing}
			default:
				return launch.Lookup{Resolution: launch.Unknown}
			}
		},
		resolveProgramPath: func(_ context.Context, _ string, _ bool, name string) (string, launch.ProbeResult) {
			if s.pathProbeFails[name] {
				return "", launch.ProbeUnknown
			}
			if path := s.paths[name]; path != "" {
				return path, launch.ProbeYes
			}
			return "", launch.ProbeNo
		},
		probeInterpreter: func(_ context.Context, program string, _ []string) launch.ProbeResult {
			s.calls = append(s.calls, program)
			probe, ok := s.interpreters[program]
			if !ok {
				// A program the test did not list ran and rejected the script.
				return launch.ProbeNo
			}
			return probe
		},
	}
}

// resolve runs launch resolution with these stubbed lookups.
func (s *zcodeStubDeps) resolve(t *testing.T) (shellwrap.Spec, launch.Resolution) {
	t.Helper()
	return resolveZCodeLaunchWith(context.Background(), "/bin/zsh", true, s.deps())
}

// forceZCodeUnavailable makes ZCode resolve conclusively missing for the rest of the test.
//
// A missing script override bypasses launcher and bundled-script discovery,
// so the host's own ZCode installation cannot affect the test.
func forceZCodeUnavailable(t *testing.T) {
	t.Helper()
	t.Setenv(zcodeScriptEnvOverride, filepath.Join(t.TempDir(), "no-such-zcode.cjs"))
}

// registryWithZCodeResolver returns a registry of ZCode alone, with its launch
// resolver replaced by fn. Only the test that builds it sees the stub.
func registryWithZCodeResolver(fn launch.ResolverFunc) *agent.Registry {
	reg := Registration()
	reg.Locator = launch.Custom(fn)
	return agenttest.MustNewRegistry(reg)
}

// zcodeStubScript is a script path and the bundled interpreter derived from it, for the
// running OS -- so the test states the same relationship the resolver derives.
func zcodeStubScript() (script string, bundled []string) {
	candidates := zcodeScriptCandidates()
	script = candidates[len(candidates)-1]
	return script, bundledRuntimeCandidates(script)
}

// A `zcode` launcher on PATH wins outright: a future release that ships one needs no
// code change, and a user's own wrapper must beat the bundle.
func TestResolveZCodeLaunch_PathLauncherWins(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	stub.nameProbe = launch.ProbeYes
	script, bundled := zcodeStubScript()
	stub.files[script] = true
	for _, p := range bundled {
		stub.files[p] = true
	}

	spec, res := stub.resolve(t)
	assert.Equal(t, launch.Found, res)
	assert.Equal(t, shellwrap.ShellCommands("zcode"), spec)
	assert.Empty(t, spec.PrefixArgs, "a launcher takes the app-server arguments directly")
	assert.Empty(t, spec.Env)
	assert.Empty(t, stub.calls, "a PATH launcher needs no interpreter probe at all")
}

// The bundled runtime is preferred over a `node` from the shell: it is the exact version
// ZCode itself runs the script with, so its node:sqlite behavior is the one the script
// expects.
func TestResolveZCodeLaunch_BundledRuntimeIsPreferredOverPathNode(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	script, bundled := zcodeStubScript()
	require.NotEmpty(t, bundled)
	stub.files[script] = true
	stub.files[bundled[0]] = true
	stub.interpreters[bundled[0]] = launch.ProbeYes
	stub.paths["node"] = "/usr/local/bin/node"
	stub.interpreters["/usr/local/bin/node"] = launch.ProbeYes

	spec, res := stub.resolve(t)
	assert.Equal(t, launch.Found, res)
	assert.Equal(t, bundled[0], spec.Program)
	assert.Equal(t, []string{script}, spec.PrefixArgs)
	assert.Equal(t, []string{zcodeElectronAsNodeEnv}, spec.RequiredEnv,
		"the bundled runtime is Electron, which starts the desktop application without this")
	assert.Equal(t, []string{bundled[0]}, stub.calls,
		"a complete installation spawns ONE subprocess and never touches the shell")
}

// ZCode 0.16.9 moved the built-in provider release beside `glm`, while its CLI
// still searches only below `glm` and at a path that resolves from the filesystem
// root. The launcher must state the real file explicitly. It must also state the
// personal file, because the CLI skips the broken discovery only when both paths
// are present.
func TestResolveZCodeLaunch_BundledScriptCarriesProviderConfigPaths(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	script, bundled := zcodeStubScript()
	require.NotEmpty(t, bundled)
	config := filepath.Join(filepath.Dir(filepath.Dir(script)), "config", "provider", "zcode-builtin.json")
	stub.files[script] = true
	stub.files[config] = true
	stub.files[bundled[0]] = true
	stub.interpreters[bundled[0]] = launch.ProbeYes

	spec, res := stub.resolve(t)
	require.Equal(t, launch.Found, res)
	assert.Contains(t, spec.Env, "ZCODE_BUILTIN_PROVIDER_CONFIG_FILE="+config)
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	assert.Contains(t, spec.Env, "ZCODE_PERSONAL_PROVIDER_CONFIG_FILE="+
		filepath.Join(home, ".zcode", "v2", "provider_config.json"))
}

// An installation whose runtime was stripped still launches through a `node` from the
// LOGIN shell -- where a version manager's node lives, which the worker's own environment
// does not have.
func TestResolveZCodeLaunch_FallsBackToNodeFromTheLoginShell(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	script, _ := zcodeStubScript()
	stub.files[script] = true
	name := nodeInterpreterNames()[0]
	stub.paths[name] = "/opt/homebrew/bin/node"
	stub.interpreters["/opt/homebrew/bin/node"] = launch.ProbeYes

	spec, res := stub.resolve(t)
	assert.Equal(t, launch.Found, res)
	assert.Equal(t, "/opt/homebrew/bin/node", spec.Program,
		"the ABSOLUTE path is carried forward, so the probed program is the launched program")
	assert.Equal(t, []string{script}, spec.PrefixArgs)
	assert.Empty(t, spec.Env, "a plain Node needs no ELECTRON_RUN_AS_NODE")
}

// An interpreter without node:sqlite starts and then fails inside the first RPC, which
// reads as a broken provider. Every candidate rejecting the script is an ESTABLISHED
// absence: the installation has no usable interpreter.
func TestResolveZCodeLaunch_NoInterpreterWithSQLiteIsMissing(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	script, bundled := zcodeStubScript()
	stub.files[script] = true
	for _, p := range bundled {
		stub.files[p] = true
		stub.interpreters[p] = launch.ProbeNo
	}
	name := nodeInterpreterNames()[0]
	stub.paths[name] = "/usr/bin/node"
	stub.interpreters["/usr/bin/node"] = launch.ProbeNo

	spec, res := stub.resolve(t)
	assert.Equal(t, launch.Missing, res)
	assert.Empty(t, spec.Program)
	assert.Contains(t, stub.calls, "/usr/bin/node", "the shell fallback must still be tried")
}

// No script AND no launcher, with every probe conclusive, is the one authoritative
// absence.
func TestResolveZCodeLaunch_NothingInstalledIsMissing(t *testing.T) {
	t.Parallel()

	_, res := newZCodeStubDeps().resolve(t)
	assert.Equal(t, launch.Missing, res)
}

// A shell that could not start says NOTHING about whether ZCode is installed. Reporting
// missing here would treat a transient shell failure as a definitive absence.
func TestResolveZCodeLaunch_AnInconclusivePathProbeWithNoScriptIsUnknown(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	stub.nameProbe = launch.ProbeUnknown

	_, res := stub.resolve(t)
	assert.Equal(t, launch.Unknown, res)
}

// An inconclusive PATH probe is irrelevant once the script is found and an interpreter
// works: the answer is established by evidence that does not depend on the shell.
func TestResolveZCodeLaunch_AnInconclusivePathProbeWithAWorkingBundleIsFound(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	stub.nameProbe = launch.ProbeUnknown
	script, bundled := zcodeStubScript()
	require.NotEmpty(t, bundled)
	stub.files[script] = true
	stub.files[bundled[0]] = true
	stub.interpreters[bundled[0]] = launch.ProbeYes

	_, res := stub.resolve(t)
	assert.Equal(t, launch.Found, res)
}

// One inconclusive interpreter probe makes the WHOLE answer retryable, even when a later
// candidate answered no conclusively. Otherwise a single fork failure under load is
// reported as "ZCode is not installed".
func TestResolveZCodeLaunch_OneInconclusiveInterpreterMakesTheAnswerUnknown(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	script, bundled := zcodeStubScript()
	require.NotEmpty(t, bundled)
	stub.files[script] = true
	stub.files[bundled[0]] = true
	stub.interpreters[bundled[0]] = launch.ProbeUnknown
	name := nodeInterpreterNames()[0]
	stub.paths[name] = "/usr/bin/node"
	stub.interpreters["/usr/bin/node"] = launch.ProbeNo

	_, res := stub.resolve(t)
	assert.Equal(t, launch.Unknown, res)
}

// A shell that could not resolve the interpreter NAME is inconclusive for the same
// reason, and it must not be read as "there is no node".
func TestResolveZCodeLaunch_AnInconclusiveInterpreterPathProbeIsUnknown(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	script, _ := zcodeStubScript()
	stub.files[script] = true
	stub.pathProbeFails[nodeInterpreterNames()[0]] = true

	_, res := stub.resolve(t)
	assert.Equal(t, launch.Unknown, res)
}

// A resolved interpreter that is inconclusive on its own is still only one candidate --
// a LATER one that works decides. Darwin lists the Helper and then the main executable,
// so this runs there too.
func TestResolveZCodeLaunch_AWorkingCandidateAfterAnInconclusiveOneWins(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	script, bundled := zcodeStubScript()
	if len(bundled) < 2 {
		t.Skipf("%s derives one bundled runtime candidate", runtime.GOOS)
	}
	stub.files[script] = true
	stub.files[bundled[0]] = true
	stub.files[bundled[1]] = true
	stub.interpreters[bundled[0]] = launch.ProbeUnknown
	stub.interpreters[bundled[1]] = launch.ProbeYes

	spec, res := stub.resolve(t)
	assert.Equal(t, launch.Found, res)
	assert.Equal(t, bundled[1], spec.Program)
}

// The PATH interpreter is the next group after the bundled runtime, and an
// inconclusive bundled probe must not hide a working node.
func TestResolveZCodeLaunch_AWorkingPathNodeAfterAnInconclusiveBundleWins(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	script, bundled := zcodeStubScript()
	if len(bundled) == 0 {
		t.Skipf("%s derives no bundled runtime candidate", runtime.GOOS)
	}
	stub.files[script] = true
	stub.files[bundled[0]] = true
	stub.interpreters[bundled[0]] = launch.ProbeUnknown
	name := nodeInterpreterNames()[0]
	stub.paths[name] = "/usr/bin/node"
	stub.interpreters["/usr/bin/node"] = launch.ProbeYes

	spec, res := stub.resolve(t)
	assert.Equal(t, launch.Found, res)
	assert.Equal(t, "/usr/bin/node", spec.Program)
	assert.Equal(t, []string{script}, spec.PrefixArgs)
}

// --- the overrides ---

// The script override REPLACES discovery, so a wrong value is an error the user can see
// rather than a silent fall-through to a different installation.
func TestResolveZCodeLaunch_ScriptOverrideReplacesDiscovery(t *testing.T) {
	t.Parallel()

	t.Run("a script that exists is used", func(t *testing.T) {
		t.Parallel()
		stub := newZCodeStubDeps()
		stub.env[zcodeScriptEnvOverride] = "  " + testutil.NativeAbsPath("/custom/zcode.cjs") + "  "
		stub.files[testutil.NativeAbsPath("/custom/zcode.cjs")] = true
		for _, p := range bundledRuntimeCandidates(testutil.NativeAbsPath("/custom/zcode.cjs")) {
			stub.files[p] = true
			stub.interpreters[p] = launch.ProbeYes
		}

		spec, res := stub.resolve(t)
		assert.Equal(t, launch.Found, res)
		assert.Equal(t, []string{testutil.NativeAbsPath("/custom/zcode.cjs")}, spec.PrefixArgs, "the value is trimmed")
	})

	t.Run("a script that does not exist is missing, not a fall-through", func(t *testing.T) {
		t.Parallel()
		stub := newZCodeStubDeps()
		stub.env[zcodeScriptEnvOverride] = testutil.NativeAbsPath("/typo/zcode.cjs")
		stub.nameProbe = launch.ProbeYes // a launcher that WOULD have been found
		script, bundled := zcodeStubScript()
		stub.files[script] = true
		for _, p := range bundled {
			stub.files[p] = true
			stub.interpreters[p] = launch.ProbeYes
		}

		spec, res := stub.resolve(t)
		assert.Equal(t, launch.Missing, res)
		assert.Empty(t, spec.Program, "the override must not silently resolve to the bundle")
	})
}

// The interpreter override replaces DISCOVERY rather than being tried first: an operator
// who specifies an interpreter must not silently get a different one.
func TestResolveZCodeLaunch_NodeOverrideReplacesInterpreterDiscovery(t *testing.T) {
	t.Parallel()

	script, bundled := zcodeStubScript()

	t.Run("an override that works is used", func(t *testing.T) {
		t.Parallel()
		stub := newZCodeStubDeps()
		stub.files[script] = true
		stub.env[zcodeNodeEnvOverride] = "  " + testutil.NativeAbsPath("/custom/node") + "  "
		stub.interpreters[testutil.NativeAbsPath("/custom/node")] = launch.ProbeYes

		spec, res := stub.resolve(t)
		assert.Equal(t, launch.Found, res)
		assert.Equal(t, testutil.NativeAbsPath("/custom/node"), spec.Program)
		assert.Equal(t, []string{testutil.NativeAbsPath("/custom/node")}, stub.calls)
	})

	t.Run("an override that cannot work fails resolution", func(t *testing.T) {
		t.Parallel()
		stub := newZCodeStubDeps()
		stub.files[script] = true
		stub.env[zcodeNodeEnvOverride] = testutil.NativeAbsPath("/custom/node")
		stub.interpreters[testutil.NativeAbsPath("/custom/node")] = launch.ProbeNo
		// A bundled runtime that WOULD have worked.
		for _, p := range bundled {
			stub.files[p] = true
			stub.interpreters[p] = launch.ProbeYes
		}

		spec, res := stub.resolve(t)
		assert.Equal(t, launch.Missing, res,
			"the specified interpreter is the answer; discovery must not run behind it")
		assert.Empty(t, spec.Program)
		assert.Equal(t, []string{testutil.NativeAbsPath("/custom/node")}, stub.calls)
	})

	// A specified interpreter that proves nothing is retryable, not missing.
	t.Run("an inconclusive override is unknown", func(t *testing.T) {
		t.Parallel()
		stub := newZCodeStubDeps()
		stub.files[script] = true
		stub.env[zcodeNodeEnvOverride] = testutil.NativeAbsPath("/custom/node")
		stub.interpreters[testutil.NativeAbsPath("/custom/node")] = launch.ProbeUnknown

		_, res := stub.resolve(t)
		assert.Equal(t, launch.Unknown, res)
	})

	// The interpreter override alone has nothing to run, so it must not bypass the
	// script search.
	t.Run("an override with no script anywhere is missing", func(t *testing.T) {
		t.Parallel()
		stub := newZCodeStubDeps()
		stub.env[zcodeNodeEnvOverride] = testutil.NativeAbsPath("/custom/node")
		stub.interpreters[testutil.NativeAbsPath("/custom/node")] = launch.ProbeYes

		_, res := stub.resolve(t)
		assert.Equal(t, launch.Missing, res)
		assert.Empty(t, stub.calls, "with no script there is nothing to probe an interpreter for")
	})
}

// --- the script and interpreter location tables ---

// A DIRECTORY at a candidate path is not a script. Handing one to the interpreter fails
// with EISDIR at launch, long after resolution claimed success.
func TestFileExists_RejectsADirectory(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	assert.False(t, fileExists(dir))
	assert.False(t, fileExists(filepath.Join(dir, "absent")))

	file := filepath.Join(dir, "zcode.cjs")
	require.NoError(t, os.WriteFile(file, []byte("// script"), 0o600))
	assert.True(t, fileExists(file))
}

// A per-user installation is preferred over a machine-wide one: a user who installed
// their own copy means to run it.
func TestZCodeScriptCandidates_AreOrderedAndOSSpecific(t *testing.T) {
	t.Parallel()

	candidates := zcodeScriptCandidates()
	require.NotEmpty(t, candidates)
	for _, p := range candidates {
		assert.True(t, filepath.IsAbs(p), "a candidate must be an absolute path: %s", p)
		assert.Equal(t, "zcode.cjs", filepath.Base(p))
	}

	if runtime.GOOS == "darwin" {
		assert.Contains(t, candidates[len(candidates)-1], "/Applications/ZCode.app",
			"the machine-wide bundle is the last resort")
	}
}

func TestFindZCodeScript_TakesTheFirstThatExists(t *testing.T) {
	t.Parallel()

	candidates := zcodeScriptCandidates()
	if len(candidates) < 2 {
		t.Skipf("%s lists one script candidate", runtime.GOOS)
	}
	script, found := findZCodeScript(func(p string) bool { return p == candidates[1] })
	assert.True(t, found)
	assert.Equal(t, candidates[1], script)

	_, found = findZCodeScript(func(string) bool { return false })
	assert.False(t, found)
}

// The installation root is three levels above the script, which is what makes the
// bundled runtime derivable from the script path alone.
func TestBundledRuntimeCandidates_AreDerivedFromTheScriptPath(t *testing.T) {
	t.Parallel()

	script := testutil.NativeAbsPath("/tmp/install/resources/glm/zcode.cjs")
	candidates := bundledRuntimeCandidates(script)
	require.NotEmpty(t, candidates)
	for _, p := range candidates {
		assert.True(t, filepath.IsAbs(p), "a candidate must be an absolute path: %s", p)
	}
	switch runtime.GOOS {
	case "linux":
		assert.Equal(t, testutil.NativeAbsPath("/tmp/install/zcode"), candidates[0])
	case "windows":
		assert.Equal(t, []string{
			testutil.NativeAbsPath("/tmp/install/ZCode.exe"),
			testutil.NativeAbsPath("/tmp/install/zcode.exe"),
		}, candidates)
	case "darwin":
		assert.Equal(t, []string{
			testutil.NativeAbsPath("/tmp/install/Frameworks/ZCode Helper.app/Contents/MacOS/ZCode Helper"),
			testutil.NativeAbsPath("/tmp/install/MacOS/ZCode"),
		}, candidates, "the Helper is first so ELECTRON_RUN_AS_NODE does not appear in the Dock")
	}
}

// The scan walks a real Contents tree so it does not depend on /Applications.
func TestBundledDarwinRuntimeCandidates_PrefersTheHelperAndSkipsChromiumRoles(t *testing.T) {
	t.Parallel()

	contents := t.TempDir()
	helperMac := filepath.Join(contents, "Frameworks", "ZCode Helper.app", "Contents", "MacOS")
	require.NoError(t, os.MkdirAll(helperMac, 0o755))
	testutil.WriteExecutable(t, filepath.Join(helperMac, "ZCode Helper"), "x")

	gpuMac := filepath.Join(contents, "Frameworks", "ZCode Helper (GPU).app", "Contents", "MacOS")
	require.NoError(t, os.MkdirAll(gpuMac, 0o755))
	testutil.WriteExecutable(t, filepath.Join(gpuMac, "ZCode Helper (GPU)"), "x")
	pluginMac := filepath.Join(contents, "Frameworks", "ZCode Helper (Plugin).app", "Contents", "MacOS")
	require.NoError(t, os.MkdirAll(pluginMac, 0o755))
	testutil.WriteExecutable(t, filepath.Join(pluginMac, "ZCode Helper (Plugin)"), "x")
	rendererMac := filepath.Join(contents, "Frameworks", "ZCode Helper (Renderer).app", "Contents", "MacOS")
	require.NoError(t, os.MkdirAll(rendererMac, 0o755))
	testutil.WriteExecutable(t, filepath.Join(rendererMac, "ZCode Helper (Renderer)"), "x")

	mainMac := filepath.Join(contents, "MacOS")
	require.NoError(t, os.MkdirAll(mainMac, 0o755))
	testutil.WriteExecutable(t, filepath.Join(mainMac, "ZCode"), "x")
	require.NoError(t, os.WriteFile(filepath.Join(mainMac, ".DS_Store"), []byte("x"), 0o644))

	got := bundledDarwinRuntimeCandidates(contents)
	assert.Equal(t, []string{
		filepath.Join(helperMac, "ZCode Helper"),
		filepath.Join(mainMac, "ZCode"),
	}, got)
}

func TestBundledDarwinRuntimeCandidates_FallsBackWhenTheBundleIsAbsent(t *testing.T) {
	t.Parallel()

	contents := filepath.Join(t.TempDir(), "Contents")
	got := bundledDarwinRuntimeCandidates(contents)
	assert.Equal(t, []string{
		filepath.Join(contents, "Frameworks", "ZCode Helper.app", "Contents", "MacOS", "ZCode Helper"),
		filepath.Join(contents, "MacOS", "ZCode"),
	}, got)
}

func TestIsDarwinElectronHelperApp(t *testing.T) {
	t.Parallel()

	assert.True(t, isDarwinElectronHelperApp("ZCode Helper.app"))
	assert.True(t, isDarwinElectronHelperApp("Foo Helper.app"))
	assert.False(t, isDarwinElectronHelperApp("ZCode Helper (GPU).app"))
	assert.False(t, isDarwinElectronHelperApp("ZCode Helper (Plugin).app"))
	assert.False(t, isDarwinElectronHelperApp("ZCode Helper (Renderer).app"))
	// HasSuffix(" Helper.app") is true here; the paren check is what rejects it.
	assert.False(t, isDarwinElectronHelperApp("ZCode (Canary) Helper.app"))
	assert.False(t, isDarwinElectronHelperApp("ZCode.app"))
	assert.False(t, isDarwinElectronHelperApp("Electron Framework.framework"))
	assert.False(t, isDarwinElectronHelperApp(""))
	assert.False(t, isDarwinElectronHelperApp("Helper.app"))
}

func TestDarwinHelperExecutable_FallsBackToTheBundleStem(t *testing.T) {
	t.Parallel()

	helperApp := filepath.Join(t.TempDir(), "ZCode Helper.app")
	require.NoError(t, os.MkdirAll(filepath.Join(helperApp, "Contents", "MacOS"), 0o755))
	assert.Equal(t, filepath.Join(helperApp, "Contents", "MacOS", "ZCode Helper"),
		darwinHelperExecutable(helperApp))
}

// The Helper is probed before the main executable: both work as Node, and the Helper
// is the one that stays out of the Dock.
func TestResolveZCodeLaunch_BundledHelperIsPreferredOverTheMainExecutable(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("the Dock-hidden Helper is a macOS bundle")
	}

	stub := newZCodeStubDeps()
	script, bundled := zcodeStubScript()
	if len(bundled) < 2 || !strings.Contains(bundled[0], "Helper") {
		t.Skip("this install does not list the UI-element Helper first")
	}
	stub.files[script] = true
	for _, p := range bundled {
		stub.files[p] = true
		stub.interpreters[p] = launch.ProbeYes
	}

	spec, res := stub.resolve(t)
	require.Equal(t, launch.Found, res)
	assert.Equal(t, bundled[0], spec.Program)
	assert.Equal(t, []string{bundled[0]}, stub.calls,
		"the first working candidate stops the search")
}

// A Helper that is not on disk is skipped; the main executable still launches.
func TestResolveZCodeLaunch_MissingHelperFallsBackToTheMainExecutable(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("the Dock-hidden Helper is a macOS bundle")
	}

	stub := newZCodeStubDeps()
	script, bundled := zcodeStubScript()
	if len(bundled) < 2 {
		t.Skip("this install lists fewer than two bundled runtimes")
	}
	stub.files[script] = true
	stub.files[bundled[1]] = true
	stub.interpreters[bundled[1]] = launch.ProbeYes

	spec, res := stub.resolve(t)
	require.Equal(t, launch.Found, res)
	assert.Equal(t, bundled[1], spec.Program)
	assert.Equal(t, []string{bundled[1]}, stub.calls)
}

// A Helper that exists and cannot run node:sqlite is a conclusive no, not a missing
// file. The main executable is still the fallback.
func TestResolveZCodeLaunch_HelperThatCannotRunSQLiteFallsBackToTheMainExecutable(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("the Dock-hidden Helper is a macOS bundle")
	}

	stub := newZCodeStubDeps()
	script, bundled := zcodeStubScript()
	if len(bundled) < 2 || !strings.Contains(bundled[0], "Helper") {
		t.Skip("this install does not list the UI-element Helper first")
	}
	stub.files[script] = true
	stub.files[bundled[0]] = true
	stub.files[bundled[1]] = true
	stub.interpreters[bundled[0]] = launch.ProbeNo
	stub.interpreters[bundled[1]] = launch.ProbeYes

	spec, res := stub.resolve(t)
	require.Equal(t, launch.Found, res)
	assert.Equal(t, bundled[1], spec.Program)
	assert.Equal(t, []string{bundled[0], bundled[1]}, stub.calls)
}

// Only a runtime that EXISTS becomes a candidate, and each one carries the Electron
// environment it needs.
func TestBundledInterpreters_OnlyIncludesWhatExists(t *testing.T) {
	t.Parallel()

	script, bundled := zcodeStubScript()
	require.NotEmpty(t, bundled)

	interpreters := bundledInterpreters(script, func(p string) bool { return p == bundled[0] })
	require.Len(t, interpreters, 1)
	assert.Equal(t, bundled[0], interpreters[0].program)
	assert.Equal(t, []string{zcodeElectronAsNodeEnv}, interpreters[0].env)

	assert.Empty(t, bundledInterpreters(script, func(string) bool { return false }))
}

// --- the registration ---

// The resolver must be REGISTERED, or ZCode falls back to probing a bare `zcode` name
// that no installation provides, and the provider never appears as available.
// TestRegistryCoversEveryProvider, in the composition root, pins that ZCode's
// registration is in the worker's registry.
func TestZCodeLaunchResolverIsRegistered(t *testing.T) {
	entry := Registration()
	require.True(t, entry.Locator.Valid())

	// The two kinds of locator answer a shell that cannot start differently, which
	// tells them apart: a bare-name probe establishes nothing there, and ZCode's
	// resolver, pointed at an absent script, answers from the filesystem alone.
	forceZCodeUnavailable(t)
	missingShell := filepath.Join(t.TempDir(), "no-such-shell")
	assert.Equal(t, launch.Missing, launch.ScanAvailability(t.Context(), missingShell, false, []launch.Locator{entry.Locator})[0],
		"ZCode ships no PATH binary, so its locator must be its launch resolver")
}

// An inconclusive PATH probe is not settled by finding a script. If no interpreter
// works either, nothing ruled out a working `zcode` on PATH, so the scan must remain
// retryable instead of reporting ZCode as definitively absent.
func TestResolveZCodeLaunch_AnInconclusivePathProbeWithNoInterpreterIsUnknown(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	stub.nameProbe = launch.ProbeUnknown // a shell that would not start: the PATH probe proved nothing
	script, bundled := zcodeStubScript()
	stub.files[script] = true
	for _, p := range bundled {
		stub.files[p] = true
		stub.interpreters[p] = launch.ProbeNo
	}
	name := nodeInterpreterNames()[0]
	stub.paths[name] = "/usr/bin/node"
	stub.interpreters["/usr/bin/node"] = launch.ProbeNo

	_, res := stub.resolve(t)
	assert.Equal(t, launch.Unknown, res,
		"a PATH launcher was never ruled out, so the absence is not authoritative and must be retried")
}

// The same shape with a CONCLUSIVE PATH probe is a real absence: every probe ran, so
// reporting Missing is accurate. This is the twin that keeps the fix above from simply
// turning every missing install into an inconclusive scan.
func TestResolveZCodeLaunch_AConclusivePathProbeWithNoInterpreterIsMissing(t *testing.T) {
	t.Parallel()

	stub := newZCodeStubDeps()
	stub.nameProbe = launch.ProbeNo
	script, bundled := zcodeStubScript()
	stub.files[script] = true
	for _, p := range bundled {
		stub.files[p] = true
		stub.interpreters[p] = launch.ProbeNo
	}
	name := nodeInterpreterNames()[0]
	stub.paths[name] = "/usr/bin/node"
	stub.interpreters["/usr/bin/node"] = launch.ProbeNo

	_, res := stub.resolve(t)
	assert.Equal(t, launch.Missing, res)
}

// The registered resolver must recheck the absolute interpreter path on each scan.
func TestResolveZCodeLaunchReadsTheCurrentShellPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX profile")
	}
	root := t.TempDir()
	script := filepath.Join(root, "zcode.cjs")
	require.NoError(t, os.WriteFile(script, nil, 0o600))
	t.Setenv(zcodeScriptEnvOverride, script)
	t.Setenv(zcodeNodeEnvOverride, "node")
	t.Setenv("PATH", t.TempDir())
	registration := Registration()
	locators := []launch.Locator{registration.Locator}
	shell := "/bin/sh"
	assert.Equal(t, []launch.Resolution{launch.Missing}, launch.ScanAvailability(t.Context(), shell, false, locators))

	dir := t.TempDir()
	node := filepath.Join(dir, "node")
	testutil.WriteExecutable(t, node, "#!/bin/sh\n[ \"$1\" = -e ] && [ \"$2\" = \"require('node:sqlite')\" ]\n")
	t.Setenv("PATH", dir)
	assert.Equal(t, []launch.Resolution{launch.Found}, launch.ScanAvailability(t.Context(), shell, false, locators))
	spec, err := registration.Locator.Resolve(t.Context(), shell, false, "ZCode")
	require.NoError(t, err)
	assert.Equal(t, node, spec.Program)

	t.Setenv("PATH", t.TempDir())
	assert.Equal(t, []launch.Resolution{launch.Missing}, launch.ScanAvailability(t.Context(), shell, false, locators))
}

// Custom resolvers' three states reach the registry unchanged.
func TestListAvailableProvidersUsesTheLaunchResolver(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell on this machine")
	}
	tests := []struct {
		name         string
		resolution   launch.Resolution
		wantListed   bool
		wantComplete bool
	}{
		{name: "found is listed", resolution: launch.Found, wantListed: true, wantComplete: true},
		{name: "missing is a complete absence", resolution: launch.Missing, wantComplete: true},
		{
			// The load-bearing state: a resolver that established nothing must make the
			// whole scan retryable, exactly as an inconclusive PATH probe does.
			name:       "unknown makes the scan incomplete",
			resolution: launch.Unknown,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := registryWithZCodeResolver(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
				return shellwrap.Spec{Program: "/opt/node", PrefixArgs: []string{"/opt/zcode.cjs"}}, tc.resolution
			})

			providers, complete := r.ListAvailable(context.Background(), shell, false)

			assert.Equal(t, tc.wantComplete, complete)
			assert.Equal(t, tc.wantListed,
				slices.Contains(providers, leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE))
		})
	}
}

func TestZCodeInstallRoot(t *testing.T) {
	t.Parallel()

	mac := filepath.Join("Applications", "ZCode.app", "Contents")
	assert.Equal(t, mac, zcodeInstallRoot(filepath.Join(mac, "Resources", "glm", "zcode.cjs")))
	install := filepath.Join("opt", "ZCode")
	assert.Equal(t, install, zcodeInstallRoot(filepath.Join(install, "resources", "glm", "zcode.cjs")))
}

func TestZCodeInstalledScript(t *testing.T) {
	t.Parallel()

	nothing := func(string) bool { return false }
	assert.Equal(t, "/custom/zcode.cjs",
		zcodeInstalledScript(shellwrap.Spec{Program: "/usr/bin/node", PrefixArgs: []string{"/custom/zcode.cjs"}}, nothing),
		"a spec that runs the script carries it")

	script, _ := zcodeStubScript()
	installed := func(p string) bool { return p == script }
	assert.Equal(t, script, zcodeInstalledScript(shellwrap.Spec{Program: "zcode"}, installed),
		"a launcher on PATH beside an installed application finds the application's script")
	assert.Empty(t, zcodeInstalledScript(shellwrap.Spec{Program: "zcode"}, nothing),
		"a launcher on PATH with no installed application has no script")
}

// zcodeTestAsar writes an asar archive whose header lists entries and whose data holds
// files, in the layout that Electron writes: a pickle with the size of the header
// pickle, the header pickle with the JSON header, padding to 4 bytes, then the data.
func zcodeTestAsar(t *testing.T, path, headerJSON string, data []byte) {
	t.Helper()
	header := []byte(headerJSON)
	payload := 4 + len(header)
	if payload%4 != 0 {
		payload += 4 - payload%4
	}
	var out []byte
	out = binary.LittleEndian.AppendUint32(out, 4)
	out = binary.LittleEndian.AppendUint32(out, uint32(payload+4))
	out = binary.LittleEndian.AppendUint32(out, uint32(payload))
	out = binary.LittleEndian.AppendUint32(out, uint32(len(header)))
	out = append(out, header...)
	out = append(out, make([]byte, payload-4-len(header))...)
	out = append(out, data...)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, out, 0o600))
}

// zcodeTestPackageAsar writes an asar archive whose root package.json states version,
// beside a nested package.json that states another one.
func zcodeTestPackageAsar(t *testing.T, path, version string) {
	t.Helper()
	nested := []byte(`{"version":"9.9.9"}`)
	pkg := []byte(`{"name":"@zcode/desktop","version":` + strconv.Quote(version) + `}`)
	zcodeTestAsar(t, path, fmt.Sprintf(
		`{"files":{"node_modules":{"files":{"x":{"files":{"package.json":{"size":%d,"offset":"0"}}}}},"package.json":{"size":%d,"offset":"%d"}}}`,
		len(nested), len(pkg), len(nested)), append(nested, pkg...))
}

// Each case lays the installation out inside the test's own directory, and the lookup
// reads only the archive beside the glm directory, so no file outside the directory can
// decide a case.
func TestZCodeAppVersion(t *testing.T) {
	t.Parallel()

	macScript := filepath.Join("ZCode.app", "Contents", "Resources", "glm", "zcode.cjs")
	macArchive := filepath.Join("ZCode.app", "Contents", "Resources", "app.asar")
	for _, test := range []struct {
		name   string
		write  func(t *testing.T, dir string)
		script string
		want   string
	}{
		{
			name:   "the macOS bundle's archive",
			write:  func(t *testing.T, dir string) { zcodeTestPackageAsar(t, filepath.Join(dir, macArchive), "3.16.3") },
			script: macScript,
			want:   "3.16.3",
		},
		{
			name: "a Windows or Linux installation's archive",
			write: func(t *testing.T, dir string) {
				zcodeTestPackageAsar(t, filepath.Join(dir, "ZCode", "resources", "app.asar"), "3.16.4")
			},
			script: filepath.Join("ZCode", "resources", "glm", "zcode.cjs"),
			want:   "3.16.4",
		},
		{
			name: "an unpacked package.json",
			write: func(t *testing.T, dir string) {
				archive := filepath.Join(dir, macArchive)
				zcodeTestAsar(t, archive, `{"files":{"package.json":{"size":20,"unpacked":true}}}`, nil)
				require.NoError(t, os.MkdirAll(archive+".unpacked", 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(archive+".unpacked", "package.json"), []byte(`{"version":"3.17.0"}`), 0o600))
			},
			script: macScript,
			want:   "3.17.0",
		},
		{
			name: "only a nested package.json",
			write: func(t *testing.T, dir string) {
				zcodeTestAsar(t, filepath.Join(dir, macArchive),
					`{"files":{"node_modules":{"files":{"package.json":{"size":19,"offset":"0"}}}}}`, []byte(`{"version":"9.9.9"}`))
			},
			script: macScript,
			want:   zcodeUnknownAppVersion,
		},
		{
			name: "a file that is not an asar archive",
			write: func(t *testing.T, dir string) {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(macArchive)), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, macArchive), []byte("PK\x03\x04 not an asar archive"), 0o600))
			},
			script: macScript,
			want:   zcodeUnknownAppVersion,
		},
		{
			name: "a header longer than the file",
			write: func(t *testing.T, dir string) {
				zcodeTestPackageAsar(t, filepath.Join(dir, macArchive), "3.16.3")
				archive := filepath.Join(dir, macArchive)
				data, err := os.ReadFile(archive)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(archive, data[:40], 0o600))
			},
			script: macScript,
			want:   zcodeUnknownAppVersion,
		},
		{
			name: "an offset past the end of the file",
			write: func(t *testing.T, dir string) {
				zcodeTestAsar(t, filepath.Join(dir, macArchive), `{"files":{"package.json":{"size":20,"offset":"4096"}}}`, []byte(`{"version":"3.16.3"}`))
			},
			script: macScript,
			want:   zcodeUnknownAppVersion,
		},
		{
			name:   "a value that is not a version",
			write:  func(t *testing.T, dir string) { zcodeTestPackageAsar(t, filepath.Join(dir, macArchive), "${version}") },
			script: macScript,
			want:   zcodeUnknownAppVersion,
		},
		{
			name: "a value with a control character",
			write: func(t *testing.T, dir string) {
				zcodeTestPackageAsar(t, filepath.Join(dir, macArchive), "3.16.3\nX-Injected: 1")
			},
			script: macScript,
			want:   zcodeUnknownAppVersion,
		},
		{
			name:   "no archive",
			write:  func(*testing.T, string) {},
			script: macScript,
			want:   zcodeUnknownAppVersion,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			test.write(t, dir)
			assert.Equal(t, test.want, zcodeAppVersion(filepath.Join(dir, test.script)))
		})
	}

	assert.Equal(t, zcodeUnknownAppVersion, zcodeAppVersion(""), "no script")
	assert.Equal(t, zcodeUnknownAppVersion, zcodeAppVersion(macScript),
		"a relative script identifies no installation, so the worker's directory is never read")
}

// An update of the application replaces the archive, and the memo reads the new one.
func TestZCodeAppVersion_ReadsAnUpdatedArchive(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	archive := filepath.Join(dir, "ZCode.app", "Contents", "Resources", "app.asar")
	script := filepath.Join(dir, "ZCode.app", "Contents", "Resources", "glm", "zcode.cjs")
	zcodeTestPackageAsar(t, archive, "3.16.3")
	assert.Equal(t, "3.16.3", zcodeAppVersion(script))

	zcodeTestPackageAsar(t, archive, "3.16.4")
	later := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(archive, later, later))
	assert.Equal(t, "3.16.4", zcodeAppVersion(script))
}

func TestZCodeAppVersionCache_CoalescesConcurrentArchiveReads(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var cache zcodeAppVersionCache
		var reads atomic.Int32
		release := make(chan struct{})
		reader := func(string, int64) (string, error) { reads.Add(1); <-release; return "3.16.3", nil }
		key := zcodeAppVersionKey{path: "archive", size: 100, modTime: 1}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() { assert.Equal(t, "3.16.3", cache.load(key, reader)) })
		}
		synctest.Wait()
		assert.Equal(t, int32(1), reads.Load(), "one archive generation is read once")
		close(release)
		wg.Wait()
		assert.Equal(t, "3.16.3", cache.load(key, reader))
		assert.Equal(t, int32(1), reads.Load())
		key.modTime++
		assert.Equal(t, "3.16.3", cache.load(key, reader))
		assert.Equal(t, int32(2), reads.Load())
	})
}

func TestFindZCodeRuntimeBuiltinConfig(t *testing.T) {
	t.Parallel()

	runtimeFile := func(base, platform, version, endpoint string) string {
		return filepath.Join(base, ".zcode", "v2", "runtime", "provider", platform, version, endpoint, zcodeBuiltinProviderConfigFilename)
	}

	writeCopy := func(t *testing.T, path string, revision int64) {
		t.Helper()
		agenttest.WriteFixtureFile(t, path, zcodeBuiltinConfigAtRevision(revision))
	}

	writeBundle := func(t *testing.T, revision int64) string {
		t.Helper()
		bundlePath := filepath.Join(t.TempDir(), zcodeBuiltinProviderConfigFilename)
		writeCopy(t, bundlePath, revision)
		return bundlePath
	}

	t.Run("a copy of the installed version above the bundle revision", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		runtimePath := runtimeFile(base, "test-platform", "3.18.2", "endpoint-test")
		writeCopy(t, runtimePath, 31)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.True(t, ok)
		assert.Equal(t, runtimePath, got)
	})

	t.Run("a copy at the same revision as the bundle", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		runtimePath := runtimeFile(base, "test-platform", "3.18.2", "endpoint-test")
		writeCopy(t, runtimePath, 30)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.True(t, ok)
		assert.Equal(t, runtimePath, got)
	})

	t.Run("a copy older than the bundle", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		runtimePath := runtimeFile(base, "test-platform", "3.18.2", "endpoint-test")
		writeCopy(t, runtimePath, 29)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.False(t, ok)
		assert.Empty(t, got)
	})

	t.Run("an unreadable bundle still accepts a valid runtime copy", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		missingBundle := filepath.Join(t.TempDir(), "missing-zcode-builtin.json")
		runtimePath := runtimeFile(base, "test-platform", "3.18.2", "endpoint-test")
		writeCopy(t, runtimePath, 30)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", missingBundle)
		assert.True(t, ok)
		assert.Equal(t, runtimePath, got)
	})

	t.Run("copies of other versions only", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		otherPath := runtimeFile(base, "test-platform", "3.17.2", "endpoint-test")
		writeCopy(t, otherPath, 31)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.False(t, ok)
		assert.Empty(t, got)
	})

	t.Run("an unknown or empty app version", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		runtimePath := runtimeFile(base, "test-platform", "3.18.2", "endpoint-test")
		writeCopy(t, runtimePath, 31)

		got, ok := findZCodeRuntimeBuiltinConfig(base, zcodeUnknownAppVersion, bundlePath)
		assert.False(t, ok)
		assert.Empty(t, got)

		got, ok = findZCodeRuntimeBuiltinConfig(base, "", bundlePath)
		assert.False(t, ok)
		assert.Empty(t, got)
	})

	t.Run("an empty dataBaseDir", func(t *testing.T) {
		t.Parallel()
		bundlePath := writeBundle(t, 30)

		got, ok := findZCodeRuntimeBuiltinConfig("", "3.18.2", bundlePath)
		assert.False(t, ok)
		assert.Empty(t, got)
	})

	t.Run("two endpoint directories at different revisions", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		pathA := runtimeFile(base, "test-platform", "3.18.2", "endpoint-a")
		pathB := runtimeFile(base, "test-platform", "3.18.2", "endpoint-b")
		writeCopy(t, pathA, 30)
		writeCopy(t, pathB, 31)
		earlier := time.Now().Add(-time.Hour).Truncate(time.Second)
		later := earlier.Add(time.Hour)
		require.NoError(t, os.Chtimes(pathA, later, later))
		require.NoError(t, os.Chtimes(pathB, earlier, earlier))

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.True(t, ok)
		assert.Equal(t, pathB, got)
	})

	t.Run("two endpoint directories at one revision, different modification times", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		pathA := runtimeFile(base, "test-platform", "3.18.2", "endpoint-a")
		pathB := runtimeFile(base, "test-platform", "3.18.2", "endpoint-b")
		writeCopy(t, pathA, 31)
		writeCopy(t, pathB, 31)
		earlier := time.Now().Add(-time.Hour).Truncate(time.Second)
		later := earlier.Add(time.Hour)
		require.NoError(t, os.Chtimes(pathA, later, later))
		require.NoError(t, os.Chtimes(pathB, earlier, earlier))

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.True(t, ok)
		assert.Equal(t, pathA, got)
	})

	t.Run("two endpoint directories at one revision and one modification time", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		pathA := runtimeFile(base, "test-platform", "3.18.2", "endpoint-a")
		pathB := runtimeFile(base, "test-platform", "3.18.2", "endpoint-b")
		writeCopy(t, pathA, 31)
		writeCopy(t, pathB, 31)
		same := time.Now().Truncate(time.Second)
		require.NoError(t, os.Chtimes(pathA, same, same))
		require.NoError(t, os.Chtimes(pathB, same, same))

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.True(t, ok)
		assert.Equal(t, pathB, got)
	})

	t.Run("a data base directory whose name contains [", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		bundlePath := writeBundle(t, 30)
		bracketHome := filepath.Join(root, "home[1]")
		plainHome := filepath.Join(root, "home1")
		wantPath := runtimeFile(bracketHome, "test-platform", "3.18.2", "endpoint-test")
		decoyPath := runtimeFile(plainHome, "test-platform", "3.18.2", "endpoint-test")
		writeCopy(t, wantPath, 31)
		writeCopy(t, decoyPath, 99)

		got, ok := findZCodeRuntimeBuiltinConfig(bracketHome, "3.18.2", bundlePath)
		assert.True(t, ok)
		assert.Equal(t, wantPath, got)
	})

	t.Run("a regular file in place of a platform directory", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		agenttest.WriteFixtureFile(t, filepath.Join(base, ".zcode", "v2", "runtime", "provider", "test-platform"), "not-a-dir")

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.False(t, ok)
		assert.Empty(t, got)
	})

	t.Run("a regular file in place of an endpoint directory", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		agenttest.WriteFixtureFile(t, filepath.Join(base, ".zcode", "v2", "runtime", "provider", "test-platform", "3.18.2", "endpoint-a"), "not-a-dir")

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.False(t, ok)
		assert.Empty(t, got)
	})

	writeInvalidCandidates := func(t *testing.T, versionDir string) {
		t.Helper()
		for _, item := range []struct {
			name    string
			content string
		}{
			{name: "endpoint-a", content: "{"},
			{name: "endpoint-b", content: `{"config":{}}`},
			{name: "endpoint-c", content: `{"revision":-1}`},
		} {
			agenttest.WriteFixtureFile(t, filepath.Join(versionDir, item.name, zcodeBuiltinProviderConfigFilename), item.content)
		}
		require.NoError(t, os.MkdirAll(filepath.Join(versionDir, "endpoint-d", zcodeBuiltinProviderConfigFilename), 0o700))
	}

	t.Run("invalid candidates beside a valid one", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		versionDir := filepath.Join(base, ".zcode", "v2", "runtime", "provider", "test-platform", "3.18.2")
		writeInvalidCandidates(t, versionDir)
		validPath := runtimeFile(base, "test-platform", "3.18.2", "endpoint-e")
		writeCopy(t, validPath, 31)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.True(t, ok)
		assert.Equal(t, validPath, got)
	})

	t.Run("every candidate invalid", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		versionDir := filepath.Join(base, ".zcode", "v2", "runtime", "provider", "test-platform", "3.18.2")
		writeInvalidCandidates(t, versionDir)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.False(t, ok)
		assert.Empty(t, got)
	})

	t.Run("no runtime directory", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.False(t, ok)
		assert.Empty(t, got)
	})

	t.Run("a file in place of the provider directory", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		agenttest.WriteFixtureFile(t, filepath.Join(base, ".zcode", "v2", "runtime", "provider"), "not-a-dir")

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.False(t, ok)
		assert.Empty(t, got)
	})

	t.Run("an empty bundle path still accepts a valid runtime copy", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		runtimePath := runtimeFile(base, "test-platform", "3.18.2", "endpoint-test")
		writeCopy(t, runtimePath, 0)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", "")
		assert.True(t, ok)
		assert.Equal(t, runtimePath, got)
	})

	t.Run("a non-endpoint directory is ignored", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		writeCopy(t, runtimeFile(base, "test-platform", "3.18.2", "other-dir"), 99)
		validPath := runtimeFile(base, "test-platform", "3.18.2", "endpoint-a")
		writeCopy(t, validPath, 31)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.True(t, ok)
		assert.Equal(t, validPath, got)
	})

	t.Run("multiple platform directories pick the highest revision across platforms", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		writeCopy(t, runtimeFile(base, "platform-a", "3.18.2", "endpoint-test"), 31)
		pathB := runtimeFile(base, "platform-b", "3.18.2", "endpoint-test")
		writeCopy(t, pathB, math.MaxInt64)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.True(t, ok)
		assert.Equal(t, pathB, got)
	})

	t.Run("revision zero matches a revision zero bundle", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 0)
		runtimePath := runtimeFile(base, "test-platform", "3.18.2", "endpoint-test")
		writeCopy(t, runtimePath, 0)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.True(t, ok)
		assert.Equal(t, runtimePath, got)
	})

	t.Run("symlinked platform and endpoint directories are followed", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		realTarget := t.TempDir()
		realEndpoint := filepath.Join(realTarget, "real-endpoint")
		writeCopy(t, filepath.Join(realEndpoint, zcodeBuiltinProviderConfigFilename), 31)

		realPlatform := filepath.Join(realTarget, "real-platform")
		require.NoError(t, os.MkdirAll(filepath.Join(realPlatform, "3.18.2"), 0o700))
		if err := os.Symlink(realEndpoint, filepath.Join(realPlatform, "3.18.2", "endpoint-linked")); err != nil {
			t.Skipf("symlinks unsupported: %v", err)
		}
		providerDir := filepath.Join(base, ".zcode", "v2", "runtime", "provider")
		require.NoError(t, os.MkdirAll(providerDir, 0o700))
		if err := os.Symlink(realPlatform, filepath.Join(providerDir, "linked-platform")); err != nil {
			t.Skipf("symlinks unsupported: %v", err)
		}

		wantPath := runtimeFile(base, "linked-platform", "3.18.2", "endpoint-linked")
		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.True(t, ok)
		assert.Equal(t, wantPath, got)
	})

	t.Run("broken symlinks and non-regular config paths are skipped", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		bundlePath := writeBundle(t, 30)
		providerDir := filepath.Join(base, ".zcode", "v2", "runtime", "provider")
		require.NoError(t, os.MkdirAll(providerDir, 0o700))
		agenttest.WriteFixtureFile(t, filepath.Join(providerDir, "stray-file"), "ignored")
		if err := os.Symlink(filepath.Join(t.TempDir(), "missing-target"), filepath.Join(providerDir, "broken-platform")); err != nil {
			t.Skipf("symlinks unsupported: %v", err)
		}
		require.NoError(t, os.MkdirAll(runtimeFile(base, "test-platform", "3.18.2", "endpoint-dirconfig"), 0o700))
		validPath := runtimeFile(base, "test-platform", "3.18.2", "endpoint-good")
		writeCopy(t, validPath, 31)

		got, ok := findZCodeRuntimeBuiltinConfig(base, "3.18.2", bundlePath)
		assert.True(t, ok)
		assert.Equal(t, validPath, got)
	})
}

func TestFindZCodeBuiltinProviderConfig_RejectsEmptyOrRelativeScript(t *testing.T) {
	t.Parallel()
	probed := false
	exists := func(string) bool {
		probed = true
		return true
	}
	got, ok := findZCodeBuiltinProviderConfig("", exists)
	assert.False(t, ok)
	assert.Empty(t, got)
	got, ok = findZCodeBuiltinProviderConfig("glm/zcode.cjs", exists)
	assert.False(t, ok)
	assert.Empty(t, got)
	assert.False(t, probed, "empty or relative scripts must not probe relative CWD paths")
}

func TestZCodeProfileWrapperRemainsCallableAtLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a Bash profile fixture")
	}
	shell, err := exec.LookPath("bash")
	require.NoError(t, err)
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile")
	const body = "zcode() { printf 'profile zcode %s\\n' \"$1\"; }\n"
	require.NoError(t, os.WriteFile(profile, []byte(body), 0o600))
	t.Setenv("BASH_ENV", profile)
	t.Setenv(zcodeScriptEnvOverride, "")
	t.Setenv(zcodeNodeEnvOverride, "")
	t.Setenv("PATH", dir)

	spec, status := resolveZCodeLaunch(t.Context(), shell, false)
	require.Equal(t, launch.Found, status)
	prepared, err := launch.Wrap(t.Context(), shellwrap.WrapSpec{Shell: shell, Launch: spec, BaseArgs: []string{"app-server"}, WorkingDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, prepared.Close()) })
	output, err := prepared.Cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	assert.Contains(t, string(output), prepared.Delimiter+"\nprofile zcode app-server\n")
}

func TestZCodeRelativeOverridesResolveAgainstTheWorker(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX interpreter fixture")
	}
	worker := t.TempDir()
	t.Chdir(worker)
	checkout := t.TempDir()
	for _, dir := range []string{worker, checkout} {
		require.NoError(t, os.Mkdir(filepath.Join(dir, "runtime"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "runtime", "server.cjs"), []byte(dir), 0o600))
	}
	testutil.WriteExecutable(t, filepath.Join(worker, "runtime", "node"),
		"#!/bin/sh\nif [ \"$1\" = -e ]; then [ \"$2\" = \"require('node:sqlite')\" ]; exit $?; fi\nprintf 'worker interpreter: %s|%s\\n' \"$1\" \"$2\"\n")
	testutil.WriteExecutable(t, filepath.Join(checkout, "runtime", "node"), "#!/bin/sh\nprintf 'wrong interpreter\\n'\nexit 47\n")
	t.Setenv(zcodeScriptEnvOverride, "./runtime/server.cjs")
	t.Setenv(zcodeNodeEnvOverride, "./runtime/node")
	spec, status := resolveZCodeLaunch(t.Context(), "/bin/sh", false)
	require.Equal(t, launch.Found, status)
	cwd, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(cwd, "runtime", "node"), spec.Program)
	require.Equal(t, []string{filepath.Join(cwd, "runtime", "server.cjs")}, spec.PrefixArgs)
	prepared, err := launch.Wrap(t.Context(), shellwrap.WrapSpec{
		Shell: "/bin/sh", Launch: spec, BaseArgs: []string{"app-server"}, WorkingDir: checkout,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, prepared.Close()) })
	output, err := prepared.Cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	assert.Contains(t, string(output), "worker interpreter: "+spec.PrefixArgs[0]+"|app-server\n")
}

func TestInstalledVersionUsesTheSelectedZCodeBundle(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "glm", "zcode.cjs")
	t.Setenv(zcodeScriptEnvOverride, script)
	_, err := InstalledVersion()
	require.Error(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(script), 0700))
	require.NoError(t, os.WriteFile(script, nil, 0600))
	zcodeTestPackageAsar(t, filepath.Join(dir, "app.asar"), "3.16.4")
	version, err := InstalledVersion()
	require.NoError(t, err)
	assert.Equal(t, "3.16.4", version)
}

func TestInspectInstallation(t *testing.T) {
	t.Parallel()

	t.Run("override sets Override and Path in lookup and reads installed version", func(t *testing.T) {
		t.Parallel()
		stub := newZCodeStubDeps()
		script := testutil.NativeAbsPath("/custom/resources/glm/zcode.cjs")
		interp := testutil.NativeAbsPath("/custom/node")
		stub.env[zcodeScriptEnvOverride] = script
		stub.env[zcodeNodeEnvOverride] = interp
		stub.files[script] = true
		stub.interpreters[interp] = launch.ProbeYes

		lk := lookupZCodeLaunchWith(t.Context(), "/bin/sh", true, stub.deps())
		assert.Equal(t, launch.Found, lk.Resolution)
		assert.Equal(t, script, lk.Override)
		assert.Equal(t, script, lk.Path)
		assert.Empty(t, lk.Command)
		assert.False(t, lk.ShellCallable)

		inst := inspectInstallationWith(t.Context(), agent.Options{APITimeout: time.Second}, lk, zcodeInspectDeps{
			installedVersion: func(gotScript string) (string, error) {
				assert.Equal(t, script, gotScript)
				return "3.19.0", nil
			},
		})
		assert.Equal(t, "3.19.0", inst.Version)
		assert.NoError(t, inst.VersionErr)
	})

	t.Run("missing override reports Override on Missing lookup without running inspect", func(t *testing.T) {
		t.Parallel()
		stub := newZCodeStubDeps()
		script := testutil.NativeAbsPath("/missing/zcode.cjs")
		stub.env[zcodeScriptEnvOverride] = script

		lk := lookupZCodeLaunchWith(t.Context(), "/bin/sh", true, stub.deps())
		assert.Equal(t, launch.Missing, lk.Resolution)
		assert.Equal(t, script, lk.Override)
	})

	t.Run("launcher on PATH together with bundled script selects zcode command and path in one lookup", func(t *testing.T) {
		t.Parallel()
		stub := newZCodeStubDeps()
		script, bundled := zcodeStubScript()
		stub.files[script] = true
		stub.files[bundled[0]] = true
		stub.interpreters[bundled[0]] = launch.ProbeYes
		stub.nameProbe = launch.ProbeYes
		zcodePath := testutil.NativeAbsPath("/usr/local/bin/zcode")
		stub.paths["zcode"] = zcodePath

		lk := lookupZCodeLaunchWith(t.Context(), "/bin/sh", true, stub.deps())
		assert.Equal(t, launch.Found, lk.Resolution)
		assert.Empty(t, lk.Override)
		assert.Equal(t, "zcode", lk.Command)
		assert.Equal(t, zcodePath, lk.Path)
		assert.False(t, lk.ShellCallable)

		inst := inspectInstallationWith(t.Context(), agent.Options{APITimeout: time.Second}, lk, zcodeInspectDeps{
			cliVersion: func(_ context.Context, _ launch.Locator, _ string, _ agent.Options, _ time.Duration) (string, error) {
				return "3.20.1", nil
			},
		})
		assert.Equal(t, "3.20.1", inst.Version)
		assert.NoError(t, inst.VersionErr)
	})

	t.Run("shell alias zcode sets ShellCallable and leaves Path empty", func(t *testing.T) {
		t.Parallel()
		stub := newZCodeStubDeps()
		stub.nameProbe = launch.ProbeYes
		stub.nameShellCallable = true
		stub.paths["zcode"] = testutil.NativeAbsPath("/usr/local/bin/zcode")

		lk := lookupZCodeLaunchWith(t.Context(), "/bin/sh", true, stub.deps())
		assert.Equal(t, launch.Found, lk.Resolution)
		assert.Equal(t, "zcode", lk.Command)
		assert.True(t, lk.ShellCallable)
		assert.Empty(t, lk.Path)

		inst := inspectInstallationWith(t.Context(), agent.Options{APITimeout: time.Second}, lk, zcodeInspectDeps{
			cliVersion: func(_ context.Context, _ launch.Locator, _ string, _ agent.Options, _ time.Duration) (string, error) {
				return "3.21.0", nil
			},
		})
		assert.Equal(t, "3.21.0", inst.Version)
		assert.NoError(t, inst.VersionErr)
	})

	t.Run("bundled script alone sets Path and leaves Command empty", func(t *testing.T) {
		t.Parallel()
		stub := newZCodeStubDeps()
		script, bundled := zcodeStubScript()
		stub.files[script] = true
		stub.files[bundled[0]] = true
		stub.interpreters[bundled[0]] = launch.ProbeYes

		lk := lookupZCodeLaunchWith(t.Context(), "/bin/sh", true, stub.deps())
		assert.Equal(t, launch.Found, lk.Resolution)
		assert.Empty(t, lk.Override)
		assert.Empty(t, lk.Command)
		assert.False(t, lk.ShellCallable)
		assert.Equal(t, script, lk.Path)

		inst := inspectInstallationWith(t.Context(), agent.Options{APITimeout: time.Second}, lk, zcodeInspectDeps{
			installedVersion: func(gotScript string) (string, error) {
				assert.Equal(t, script, gotScript)
				return "3.18.2", nil
			},
		})
		assert.Equal(t, "3.18.2", inst.Version)
		assert.NoError(t, inst.VersionErr)
	})

	t.Run("cliVersion timeout returns VersionErr while lookup metadata stays on Lookup", func(t *testing.T) {
		t.Parallel()
		stub := newZCodeStubDeps()
		stub.nameProbe = launch.ProbeYes
		zcodePath := testutil.NativeAbsPath("/usr/local/bin/zcode")
		stub.paths["zcode"] = zcodePath

		lk := lookupZCodeLaunchWith(t.Context(), "/bin/sh", true, stub.deps())
		ctx, cancel := context.WithCancel(t.Context())
		inst := inspectInstallationWith(ctx, agent.Options{APITimeout: time.Second}, lk, zcodeInspectDeps{
			cliVersion: func(_ context.Context, _ launch.Locator, _ string, _ agent.Options, _ time.Duration) (string, error) {
				cancel()
				return "", context.DeadlineExceeded
			},
		})
		assert.Equal(t, "zcode", lk.Command)
		assert.Equal(t, zcodePath, lk.Path)
		assert.False(t, lk.ShellCallable)
		assert.ErrorIs(t, inst.VersionErr, context.DeadlineExceeded)
	})

	t.Run("hanging shell ends within APITimeout with VersionErr", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("shell script fixture uses /bin/sh")
		}
		hangShell := filepath.Join(t.TempDir(), "hang-shell")
		testutil.WriteExecutable(t, hangShell, "#!/bin/sh\nsleep 30\n")

		start := time.Now()
		inst := inspectInstallation(t.Context(), agent.Options{
			Shell:      hangShell,
			LoginShell: true,
			APITimeout: 250 * time.Millisecond,
		}, launch.Lookup{Resolution: launch.Found, Command: "zcode"})
		assert.Less(t, time.Since(start), 5*time.Second)
		require.Error(t, inst.VersionErr)
		assert.ErrorIs(t, inst.VersionErr, context.DeadlineExceeded)
	})
}
