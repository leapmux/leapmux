//go:build linux || darwin

package hermes

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os/user"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

const systemdKey = "hermes-gateway.service"

type systemdCommand struct {
	Path                                                   string
	Args                                                   []string
	IgnoreFailure                                          bool
	Started, StartedMonotonic, Finished, FinishedMonotonic uint64
	PID                                                    uint32
	Code, Status                                           int32
}
type systemdExtendedCommand struct {
	Path                                                   string
	Args, Flags                                            []string
	Started, StartedMonotonic, Finished, FinishedMonotonic uint64
	PID                                                    uint32
	Code, Status                                           int32
}

type exitPolicy struct{ Codes, Signals []int32 }

var emptyUnitLists = []string{
	"OnSuccess", "OnFailure", "DropInPaths", "PropagatesStopTo", "BoundBy", "ConsistsOf", "UnsetEnvironment", "PassEnvironment",
}

var systemdPython = regexp.MustCompile(`^python(w|[0-9]+(\.[0-9]+)*)?$`)

type systemdDeployment struct {
	root, peerExecutable string
	resolveExecutable    func(string) (string, error)
	readLauncher         func(string) ([]byte, error)
}

type systemdManagerIdentity struct {
	bus, owner  string
	unit        dbus.ObjectPath
	environment []string
}

type systemdReader struct {
	busID       func(context.Context) (string, error)
	owner       func(context.Context) (string, error)
	uid         func(context.Context, string) (uint32, error)
	unit        func(context.Context, string, string) (dbus.ObjectPath, error)
	unitByPID   func(context.Context, string, uint32) (dbus.ObjectPath, error)
	properties  func(context.Context, string, dbus.ObjectPath, string) (map[string]dbus.Variant, error)
	environment func(context.Context, string) ([]string, error)
	deployment  func(string, int) (systemdDeployment, error)
}

const systemdService = "org.freedesktop.systemd1"

func (r systemdReader) binding(ctx context.Context, home string, peer controlPeer) (serviceBinding, error) {
	invalid := agent.ErrGatewayUnsupported
	bus, err := r.busID(ctx)
	if err != nil || !gatewayRunID.MatchString(bus) {
		return serviceBinding{}, invalid
	}
	owner, err := r.owner(ctx)
	if err != nil || !strings.HasPrefix(owner, ":") {
		return serviceBinding{}, invalid
	}
	uid, err := r.uid(ctx, owner)
	if err != nil || uid != peer.uid {
		return serviceBinding{}, invalid
	}
	unit, err := r.unit(ctx, owner, systemdKey)
	if err != nil || !unit.IsValid() || unit == "/" {
		return serviceBinding{}, invalid
	}
	manager := systemdManagerIdentity{bus: bus, owner: owner, unit: unit}
	observed := serviceBinding{manager: manager.key()}
	byPID, err := r.unitByPID(ctx, owner, uint32(peer.pid))
	if err != nil || byPID != unit {
		return observed, invalid
	}
	props := map[string]dbus.Variant{}
	for _, iface := range []string{".Unit", ".Service"} {
		values, err := r.properties(ctx, owner, unit, systemdService+iface)
		if err != nil {
			return observed, invalid
		}
		for key, value := range values {
			props[key] = value
		}
	}
	if commands, ok := property[[]systemdCommand](props, "ExecStopPost"); ok && len(commands) > 0 {
		manager.environment, err = r.environment(ctx, owner)
		if err != nil {
			return observed, invalid
		}
	}
	current, err := r.owner(ctx)
	if err != nil || current != owner {
		return observed, agent.ErrGatewayStale
	}
	deployment, err := r.deployment(home, peer.pid)
	if err != nil {
		return observed, invalid
	}
	return verifySystemd(props, home, peer, manager, deployment)
}

func (m systemdManagerIdentity) key() string {
	return m.bus + "\x00" + m.owner + "\x00" + string(m.unit)
}

func property[T any](props map[string]dbus.Variant, key string) (T, bool) {
	var value T
	v, ok := props[key]
	if !ok || v.Signature() != dbus.SignatureOf(value) || v.Store(&value) != nil {
		return value, false
	}
	return value, true
}

// These stock values affect process identity, stop scope or the exit policy.
var stockSystemdProperties = map[string]any{
	"Id": systemdKey, "DynamicUser": false, "PAMName": "",
	"RootDirectory": "", "RootImage": "", "Restart": "always",
	"SuccessAction": "none", "FailureAction": "none", "StartLimitAction": "none", "KillMode": "mixed",
	"KillSignal": int32(15), "FinalKillSignal": int32(9), "SendSIGKILL": true, "SendSIGHUP": false,
	"RestartUSec": uint64(5_000_000), "StartLimitIntervalUSec": uint64(0),
}

// Newer managers report additional controls. When present, only their
// stock defaults can participate in the reviewed service.
var stockOptionalSystemdProperties = map[string]any{
	"Group": "", "PrivateUsers": false, "PrivateMounts": false, "NoNewPrivileges": false,
	"RestartMode": "normal", "RestartSteps": uint32(0), "ExitType": "main",
	"RootEphemeral": false, "RefuseManualStart": false, "RefuseManualStop": false,
	"StandardOutput": "journal", "StandardError": "journal",
	"TimeoutStopFailureMode": "terminate",
	"RootDirectoryStartOnly": false, "PermissionsStartOnly": false,
	"PrivateNetwork": false, "NetworkNamespacePath": "", "MountNamespacePath": "",
}

func verifySystemd(props map[string]dbus.Variant, home string, peer controlPeer, manager systemdManagerIdentity, deployment systemdDeployment) (serviceBinding, error) {
	invalid := agent.ErrGatewayUnsupported
	binding := serviceBinding{service: systemdUser, uid: peer.uid, home: home, domain: manager.owner, manager: manager.key(), key: systemdKey}
	binding.definition, _ = property[string](props, "FragmentPath")
	launcher := systemdLauncher{}
	if commands, ok := property[[]systemdCommand](props, "ExecStart"); ok && len(commands) == 1 &&
		commands[0].Path == filepath.Join(deployment.root, ".hermes/bin/hermes") {
		launcher = verifySystemdLauncher(commands[0].Path, deployment)
	}
	binding.configuration = systemdConfigurationDigest(props, deployment, manager, launcher)
	fragment := filepath.Join(filepath.Dir(home), ".config/systemd/user", systemdKey)
	for key, want := range stockSystemdProperties {
		if props[key].Value() != want {
			return binding, invalid
		}
	}
	for _, key := range []string{"SupplementaryGroups", "BindPaths", "BindReadOnlyPaths", "TemporaryFileSystem", "MountImages", "ExtensionImages", "ExtensionDirectories", "ExecSearchPath"} {
		if value, exists := props[key]; exists {
			items := reflect.ValueOf(value.Value())
			if items.Kind() != reflect.Slice || items.Len() != 0 {
				return binding, invalid
			}
		}
	}
	// Manager versions report either the configured override (zero) or
	// the effective SIGTERM inherited from KillSignal.
	if signal, exists := props["RestartKillSignal"]; exists && signal.Value() != int32(0) && signal.Value() != int32(15) {
		return binding, invalid
	}
	if capabilities, exists := props["AmbientCapabilities"]; exists && capabilities.Value() != uint64(0) {
		return binding, invalid
	}
	for key, want := range stockOptionalSystemdProperties {
		if value, exists := props[key]; exists && value.Value() != want {
			return binding, invalid
		}
	}
	for key, want := range map[string]any{
		"MainPID": uint32(peer.pid), "ActiveState": "active", "LoadState": "loaded", "SubState": "running",
		"FragmentPath": fragment, "NeedDaemonReload": false, "WorkingDirectory": home,
	} {
		if props[key].Value() != want {
			return binding, invalid
		}
	}
	serviceType, hasType := property[string](props, "Type")
	watchdog, hasWatchdog := property[uint64](props, "WatchdogUSec")
	stopTimeout, hasStopTimeout := property[uint64](props, "TimeoutStopUSec")
	validType := serviceType == "simple" && watchdog == 0 ||
		serviceType == "notify" && watchdog > 0 && props["NotifyAccess"].Value() == "main"
	if !hasType || !hasWatchdog || !hasStopTimeout || !validType || stopTimeout == 0 || stopTimeout == ^uint64(0) {
		return binding, invalid
	}
	username, ok := property[string](props, "User")
	if !ok {
		return binding, invalid
	}
	if username != "" && username != strconv.Itoa(int(peer.uid)) {
		account, err := user.Lookup(username)
		if err != nil || account.Uid != strconv.Itoa(int(peer.uid)) {
			return binding, invalid
		}
	}
	for _, key := range emptyUnitLists {
		if entries, ok := property[[]string](props, key); !ok || len(entries) != 0 {
			return binding, invalid
		}
	}
	files, ok := property[[]struct {
		File   string
		Ignore bool
	}](props, "EnvironmentFiles")
	if !ok || len(files) != 0 {
		return binding, invalid
	}
	env, ok := property[[]string](props, "Environment")
	if !ok || !slices.Contains(env, "HERMES_HOME="+home) || !slices.Contains(env, "HERMES_SUPERVISED_CHILD=1") {
		return binding, invalid
	}
	unitEnvironment, valid := systemdEnvironment(env)
	if !valid {
		return binding, invalid
	}
	for key, code := range map[string]int32{"SuccessExitStatus": 75, "RestartForceExitStatus": 75, "RestartPreventExitStatus": 78} {
		policy, ok := property[exitPolicy](props, key)
		if !ok || len(policy.Signals) != 0 || !slices.Equal(policy.Codes, []int32{code}) {
			return binding, invalid
		}
	}
	for _, key := range []string{"ExecCondition", "ExecStartPre", "ExecStartPost"} {
		commands, ok := property[[]systemdCommand](props, key)
		extended, extendedOK := property[[]systemdExtendedCommand](props, key+"Ex")
		if !ok || !extendedOK || len(commands) != 0 || len(extended) != 0 {
			return binding, invalid
		}
	}
	var executable string
	shared := false
	for _, key := range []string{"ExecStart", "ExecStop", "ExecStopPost"} {
		commands, ok := property[[]systemdCommand](props, key)
		if !ok || len(commands) > 1 {
			return binding, invalid
		}
		if len(commands) == 0 && key != "ExecStart" {
			if extended, ok := property[[]systemdExtendedCommand](props, key+"Ex"); !ok || len(extended) != 0 {
				return binding, invalid
			}
			continue
		}
		if len(commands) != 1 {
			return binding, invalid
		}
		cmd := commands[0]
		root := deployment.root
		// The installed unit ignores failures only for its two cleanup commands.
		extended, ok := property[[]systemdExtendedCommand](props, key+"Ex")
		if !ok || len(extended) != 1 || extended[0].Path != cmd.Path || !slices.Equal(extended[0].Args, cmd.Args) ||
			cmd.IgnoreFailure != (key != "ExecStart") || !filepath.IsAbs(cmd.Path) || len(cmd.Args) == 0 || cmd.Args[0] != cmd.Path {
			return binding, invalid
		}
		var flags []string
		if cmd.IgnoreFailure {
			flags = []string{"ignore-failure"}
		}
		if !slices.Equal(extended[0].Flags, flags) {
			return binding, invalid
		}
		var args []string
		module := "hermes_cli.main"
		switch key {
		case "ExecStart":
			args = []string{"gateway", "run"}
		case "ExecStop":
			module = "gateway.systemd_stop_mark"
		case "ExecStopPost":
			module = "gateway.cgroup_cleanup"
			shared = true
		}
		expected := []string{cmd.Path}
		if cmd.Path == filepath.Join(root, ".hermes/bin/hermes") {
			if !launcher.verified {
				return binding, invalid
			}
			if module != "hermes_cli.main" {
				expected = append(expected, "--run-module", module)
			}
		} else if systemdPython.MatchString(filepath.Base(cmd.Path)) && !strings.ContainsAny(home+root, "'\\$%\r\n") {
			interpreter, err := deployment.resolveExecutable(cmd.Path)
			if err != nil || interpreter != deployment.peerExecutable {
				return binding, invalid
			}
			boot := "import os, sys, runpy; os.environ.pop('PYTHONHOME', None); os.environ.pop('PYTHONPATH', None); os.environ.pop('VIRTUAL_ENV', None); sys.path.insert(0, '" + root + "'); os.environ['HERMES_HOME'] = os.environ.get('HERMES_HOME') or '" + home + "'; import hermes_bootstrap; runpy.run_module('" + module + "', run_name='__main__', alter_sys=True)"
			expected = append(expected, "-I", "-c", boot)
		} else {
			return binding, invalid
		}
		if !slices.Equal(cmd.Args, append(expected, args...)) || executable != "" && executable != cmd.Path {
			return binding, invalid
		}
		executable = cmd.Path
	}
	if shared && !systemdCleanupUsesLocalManager(manager.environment, unitEnvironment, peer.uid) {
		return binding, invalid
	}
	binding.sharedCleanup = shared
	return binding, nil
}

func systemdConfigurationDigest(props map[string]dbus.Variant, deployment systemdDeployment, manager systemdManagerIdentity, launcher systemdLauncher) [32]byte {
	// GetAll includes runtime counters and unclassified fields. Compare the
	// configuration this verifier understands. Preserve only its digest.
	configuration := make(map[string]any)
	copyProperty := func(key string) {
		if v, ok := props[key]; ok {
			configuration[key] = v.Value()
		}
	}
	for key := range stockSystemdProperties {
		copyProperty(key)
	}
	for key := range stockOptionalSystemdProperties {
		copyProperty(key)
	}
	for _, key := range []string{"User", "WorkingDirectory", "EnvironmentFiles", "Type", "NotifyAccess", "WatchdogUSec", "TimeoutStopUSec", "TimeoutStopFailureMode", "TimeoutAbortUSec", "StartLimitBurst", "RestartKillSignal", "AmbientCapabilities", "SupplementaryGroups", "BindPaths", "BindReadOnlyPaths", "TemporaryFileSystem", "MountImages", "ExtensionImages", "ExtensionDirectories", "ExecSearchPath"} {
		copyProperty(key)
	}
	for _, key := range append(slices.Clone(emptyUnitLists), "Environment") {
		if values, ok := property[[]string](props, key); ok {
			configuration[key] = sortedCopy(values)
		}
	}
	for _, key := range []string{"SuccessExitStatus", "RestartForceExitStatus", "RestartPreventExitStatus"} {
		if policy, ok := property[exitPolicy](props, key); ok {
			configuration[key] = exitPolicy{Codes: sortedCopy(policy.Codes), Signals: sortedCopy(policy.Signals)}
		}
	}
	type configuredCommand struct {
		Path        string
		Args, Flags []string
	}
	for _, key := range []string{"ExecStart", "ExecStop", "ExecStopPost", "ExecCondition", "ExecStartPre", "ExecStartPost"} {
		if commands, ok := property[[]systemdCommand](props, key); ok {
			configured := make([]configuredCommand, 0, len(commands))
			for _, command := range commands {
				var flags []string
				if command.IgnoreFailure {
					flags = []string{"ignore-failure"}
				}
				configured = append(configured, configuredCommand{command.Path, command.Args, flags})
			}
			configuration[key] = configured
		}
		if commands, ok := property[[]systemdExtendedCommand](props, key+"Ex"); ok {
			configured := make([]configuredCommand, 0, len(commands))
			for _, command := range commands {
				configured = append(configured, configuredCommand{command.Path, command.Args, sortedCopy(command.Flags)})
			}
			configuration[key+"Ex"] = configured
		}
	}
	configuration["deployment"] = []string{deployment.root, deployment.peerExecutable, launcher.path, launcher.interpreter}
	configuration["launcherVerified"] = launcher.verified
	for _, entry := range manager.environment {
		key, value, _ := strings.Cut(entry, "=")
		switch key {
		case "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS":
			configuration["managerEnvironment:"+key] = value
		}
	}
	digest, _ := gatewayConfigurationDigest(configuration)
	return digest
}

func systemdRuntimeDir(uid uint32) string {
	return fmt.Sprintf("/run/user/%d", uid)
}

func systemdBusAddress(runtimeDir string) string {
	return "unix:path=" + filepath.Join(runtimeDir, "bus")
}

func systemdEnvironment(entries []string) (map[string]string, bool) {
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			return nil, false
		}
		if _, exists := values[key]; exists {
			return nil, false
		}
		values[key] = value
	}
	return values, true
}

func systemdCleanupUsesLocalManager(inherited []string, unit map[string]string, uid uint32) bool {
	env, ok := systemdEnvironment(inherited)
	if !ok {
		return false
	}
	runtimeDir := systemdRuntimeDir(uid)
	for key, verified := range map[string]string{
		"XDG_RUNTIME_DIR":          runtimeDir,
		"DBUS_SESSION_BUS_ADDRESS": systemdBusAddress(runtimeDir),
	} {
		value, configured := unit[key]
		if !configured {
			value = env[key]
		}
		// Hermes derives the default address from the verified runtime socket.
		// A private alternate XDG runtime directory can select a different bus.
		if value != "" && value != verified {
			return false
		}
	}
	return true
}

type systemdLauncher struct {
	path, interpreter string
	verified          bool
}

// This digest identifies the exact POSIX launcher minted by the pinned
// Hermes commit 364f6582025d4c9c85690e1030924699f175b02d. The test fixture
// uses /fixture/bin/python3 and /fixture/checkout as the only substitutions.
const stockSystemdLauncherDigest = "9ec20bf8848ddd52f21ef6da058b4f377aa66aa4c322fa85378769587aefd057"

func verifySystemdLauncher(path string, deployment systemdDeployment) systemdLauncher {
	resolved, err := deployment.resolveExecutable(path)
	launcher := systemdLauncher{path: resolved}
	if err != nil || resolved != path {
		return launcher
	}
	data, err := deployment.readLauncher(resolved)
	const prefix = "#!/bin/sh\nexec "
	if err != nil || !strings.HasPrefix(string(data), prefix) {
		return launcher
	}
	word, script, ok := strings.Cut(string(data[len(prefix):]), " -I -c ")
	if !ok {
		return launcher
	}
	interpreter := word
	if len(word) >= 2 && strings.HasPrefix(word, "'") && strings.HasSuffix(word, "'") {
		interpreter = strings.ReplaceAll(word[1:len(word)-1], "'\"'\"'", "'")
	}
	if !filepath.IsAbs(interpreter) || hermesShellQuote(interpreter) != word {
		return launcher
	}
	launcher.interpreter = interpreter
	resolvedInterpreter, err := deployment.resolveExecutable(interpreter)
	if err != nil || resolvedInterpreter != deployment.peerExecutable {
		return launcher
	}
	root := deployment.root
	if !utf8.ValidString(root) || strings.IndexFunc(root, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return launcher
	}
	// The pinned script embeds repr(root) four times inside one shell word.
	// Require every occurrence before normalizing the complete literals.
	literal := launcherRootLiteral(root)
	if strings.Count(script, literal) != 4 {
		return launcher
	}
	script = strings.ReplaceAll(script, literal, launcherRootLiteral("/fixture/checkout"))
	normalized := prefix + "/fixture/bin/python3 -I -c " + script
	launcher.verified = fmt.Sprintf("%x", sha256.Sum256([]byte(normalized))) == stockSystemdLauncherDigest
	return launcher
}

func launcherRootLiteral(root string) string {
	quote := "'"
	if strings.Contains(root, "'") && !strings.Contains(root, `"`) {
		quote = `"`
	}
	escaped := strings.NewReplacer(`\`, `\\`, quote, `\`+quote).Replace(root)
	return strings.ReplaceAll(quote+escaped+quote, "'", `'"'"'`)
}
