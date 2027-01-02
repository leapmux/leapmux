//go:build linux

package servicelaunch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/lifecycle"
)

// stubbedSystemd records every systemctl argv and unit file.
type stubbedSystemd struct {
	*systemdManager

	mu       sync.Mutex
	commands [][]string
	files    map[string][]byte
}

func newStubbedSystemd() *stubbedSystemd {
	s := &stubbedSystemd{files: map[string][]byte{}}
	s.systemdManager = &systemdManager{
		sessions: sessionMonitorFunc(func(context.Context, AccountRef) ([]Session, error) {
			return []Session{{ID: "desktop", Kind: SessionInteractive}}, nil
		}),
		runSystemctl: func(_ context.Context, args []string, user, escalated bool) ([]byte, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			recorded := append([]string(nil), args...)
			if user {
				recorded = append(recorded, "--user")
			}
			if escalated {
				recorded = append([]string{"SUDO"}, recorded...)
			}
			s.commands = append(s.commands, recorded)
			if args[0] == "show" {
				return []byte("LoadState=loaded\nActiveState=active\nUnitFileState=enabled\nMainPID=0\nNeedDaemonReload=no\n"), nil
			}
			return []byte("active\n"), nil
		},
		readFile: func(path string) ([]byte, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if data, ok := s.files[path]; ok {
				return data, nil
			}
			return nil, os.ErrNotExist
		},
		writeFile: func(_ context.Context, _ LaunchSpec, path string, data []byte) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.files[path] = data
			return nil
		},
		remove: func(_ context.Context, _ LaunchSpec, path string) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			delete(s.files, path)
			return nil
		},
		groupOf: func(string) string { return "staff" },
	}
	return s
}

func (s *stubbedSystemd) flat() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var sb strings.Builder
	for _, cmd := range s.commands {
		sb.WriteString(strings.Join(cmd, " "))
		sb.WriteString("\n")
	}
	return sb.String()
}

// TestSystemdDefinitionArguments pins the generated unit: literal
// arguments with spaces and metacharacters, the selected account in
// boot mode, the graphical-session integration in login mode, and the
// run command -- never start.
func TestSystemdDefinitionArguments(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/home/trustin/My State")
	spec, err := LaunchSpecFromService(testSpec())
	require.NoError(t, err)
	spec.ConfigFile = "/home/trustin/My Config/worker.yaml"
	spec.DataDirectory = "/home/trustin/My Data/worker"
	spec.RuntimeArguments = []string{"--name", "a worker's laptop"}

	unit := string(newStubbedSystemd().definitionUnit(spec))
	assert.Contains(t, unit, `ExecStart=/opt/homebrew/bin/leapmux daemon worker run --data-dir "/home/trustin/My Data/worker"`)
	assert.Contains(t, unit, `--service-spec "`+lifecycle.PathsOf(spec.DataDirectory).ServiceSpec+`"`)
	assert.NotContains(t, unit, "a worker's laptop")
	assert.Contains(t, unit, "After=graphical-session.target", "login mode starts with the graphical session")
	assert.NotContains(t, unit, "PartOf=", "the account-wide supervisor decides final logout")
	assert.Contains(t, unit, "WantedBy=graphical-session.target")
	assert.NotContains(t, unit, "\nstart\n", "the unit never invokes start")
	assert.NotContains(t, unit, "Restart=always", "no automatic restart policy")
	assert.NotContains(t, unit, "User=", "a user service already runs as the account")

	boot := spec
	boot.Startup = "boot"
	bootUnit := string(newStubbedSystemd().definitionUnit(boot))
	assert.Contains(t, bootUnit, "User=trustin\n", "the system unit runs as the selected account")
	assert.Contains(t, bootUnit, "Group=staff\n")
	assert.Contains(t, bootUnit, "WantedBy=multi-user.target")

	// Both startup kinds give the application three minutes after SIGTERM
	// before systemd sends SIGKILL.
	for _, definition := range []string{unit, bootUnit} {
		_, service, found := strings.Cut(definition, "\n[Service]\n")
		require.True(t, found)
		service, _, found = strings.Cut(service, "\n[Install]\n")
		require.True(t, found)
		assert.Contains(t, strings.Split(service, "\n"), "TimeoutStopSec=180", "systemd sends SIGKILL 180 seconds after SIGTERM")
		assert.Contains(t, strings.Split(service, "\n"), "KillMode=mixed", "only LeapMux gets SIGTERM, and it stops its programs in order")
	}
}

func TestSystemdDefinitionCarriesEveryLaunchField(t *testing.T) {
	manager := newStubbedSystemd()
	for _, startup := range []lifecycle.StartupKind{lifecycle.StartupLogin, lifecycle.StartupBoot} {
		t.Run(string(startup), func(t *testing.T) {
			base, err := LaunchSpecFromService(testSpec())
			require.NoError(t, err)
			base.Startup = startup
			render := func(spec LaunchSpec) []byte {
				path, err := manager.definitionPath(spec)
				require.NoError(t, err)
				return append([]byte(path+"\n"), manager.definitionUnit(spec)...)
			}
			assertDefinitionCarries(t, base, render, fieldsCarriedBy(map[string]bool{
				"InstanceID": true,
				"Mode":       true,
				"Startup":    true,
				// The instance identity derives from AccountID, so another
				// account changes the unit name. managedRun refuses a saved
				// AccountID that is not the running account.
				"AccountID": false,
				// A system service sets User= to the account. A user service
				// runs as the account whose service manager loads it, and
				// managedRun refuses a saved AccountName that is not the
				// running account.
				"AccountName":      startup == lifecycle.StartupBoot,
				"Executable":       true,
				"WorkingDirectory": true,
				"DataDirectory":    true,
			}))
		})
	}
}

func TestSystemdDefinitionDoesNotExposeEnvironment(t *testing.T) {
	spec, err := LaunchSpecFromService(testSpec())
	require.NoError(t, err)
	spec.RuntimeEnvironment = map[string]string{"API_TOKEN": "private-secret-value"}
	path := "/private/runtime.yaml"
	spec.EnvironmentFile = &path
	definition := string(newStubbedSystemd().definitionUnit(spec))
	assert.NotContains(t, definition, "private-secret-value")
	assert.NotContains(t, definition, "EnvironmentFile=")
	assert.Contains(t, definition, "--service-spec")
}

func TestSystemdInspectionReconcilesNativeProcessWithoutDefinitionFile(t *testing.T) {
	for _, scenario := range []string{"failed", "missing file", "missing everywhere"} {
		t.Run(scenario, func(t *testing.T) {
			manager := newStubbedSystemd()
			spec, err := LaunchSpecFromService(testSpec())
			require.NoError(t, err)
			definition, err := manager.definitionPath(spec)
			require.NoError(t, err)
			if scenario == "failed" {
				manager.files[definition] = manager.definitionUnit(spec)
			}
			manager.runSystemctl = func(_ context.Context, args []string, user, elevated bool) ([]byte, error) {
				assert.False(t, elevated, "native inspection must not request authorization")
				assert.Contains(t, args, "--property=Result")
				assert.Contains(t, args, "--property=ExecMainStatus")
				switch scenario {
				case "failed":
					return []byte("LoadState=loaded\nActiveState=failed\nUnitFileState=enabled\nMainPID=0\nFragmentPath=" + definition + "\nNeedDaemonReload=no\nResult=exit-code\nExecMainCode=1\nExecMainStatus=203\n"), nil
				case "missing file":
					return []byte("LoadState=loaded\nActiveState=active\nUnitFileState=enabled\nMainPID=2357\nFragmentPath=" + definition + "\nNeedDaemonReload=no\nResult=success\n"), nil
				default:
					return []byte("LoadState=not-found\nActiveState=inactive\nUnitFileState=\nMainPID=0\n"), nil
				}
			}
			status, err := manager.Inspect(t.Context(), spec)
			require.NoError(t, err)
			assert.Equal(t, scenario == "failed", status.Installed)
			assert.Equal(t, scenario == "failed", status.DefinitionMatches)
			assert.Equal(t, scenario == "missing file", status.Running)
			if scenario == "failed" {
				assert.Contains(t, status.Failure, "203")
			} else {
				assert.Empty(t, status.Failure)
			}
		})
	}
}

// The operations preserve these behaviors:
//   - Install enables without --now.
//   - Start starts.
//   - Stop preserves the enabled definition.
func TestSystemdInstallStartStop(t *testing.T) {
	spec, err := LaunchSpecFromService(testSpec())
	require.NoError(t, err)
	s := newStubbedSystemd()
	ctx := context.Background()

	require.NoError(t, s.Install(ctx, spec))
	enableLine := firstCommandContaining(s.flat(), "enable")
	require.NotNil(t, enableLine, "enable runs")
	assert.NotContains(t, *enableLine, "--now", "enable never starts the service")

	require.NoError(t, s.Start(ctx, spec))
	assert.Contains(t, s.flat(), "start leapmux-worker-")

	require.NoError(t, s.Stop(ctx, spec))
	assert.Contains(t, s.flat(), "stop leapmux-worker-")
	// disable never ran: the definition stays armed for the next login.
	assert.NotContains(t, s.flat(), "disable")
}

func firstCommandContaining(flat, fragment string) *string {
	for line := range strings.SplitSeq(flat, "\n") {
		if strings.Contains(line, fragment) {
			return &line
		}
	}
	return nil
}

func TestPreparedSystemdStart(t *testing.T) {
	t.Parallel()
	for _, passwordFree := range []bool{false, true} {
		for _, scenario := range []string{"boot", "login", "repair", "to login", "to boot"} {
			t.Run(fmt.Sprintf("%s/password-free=%t", scenario, passwordFree), func(t *testing.T) {
				t.Parallel()
				m := newStubbedSystemd()
				spec := LaunchSpec(testSpec())
				spec.DataDirectory = t.TempDir()
				if scenario != "login" && scenario != "to login" {
					spec.Startup = lifecycle.StartupBoot
				}
				spec = localUnixLaunchPaths(t, spec)
				old := spec
				if scenario == "to login" {
					old.Startup = lifecycle.StartupBoot
				}
				if scenario == "to boot" {
					old.Startup = lifecycle.StartupLogin
				}
				configure := scenario == "repair" || old.Startup != spec.Startup
				var checks, runs [][]string
				prompts, probes := 0, 0
				m.sudo = func(_ context.Context, args []string) ([]byte, error) {
					if args[0] == "-v" {
						prompts++
						return nil, nil
					}
					require.Equal(t, "-n", args[0])
					if slices.Equal(args, passwordFreeProbe) {
						probes++
						if passwordFree {
							return nil, nil
						}
						return []byte("sudo: a password is required"), errors.New("exit status 1")
					}
					if args[1] == "-l" {
						require.Equal(t, "--", args[2])
						checks = append(checks, args[3:])
					} else {
						require.Equal(t, "--", args[1])
						runs = append(runs, args[2:])
					}
					return nil, nil
				}

				prepared, err := m.PrepareStart(t.Context(), StartPreparation{Previous: &old, Desired: spec, Configure: configure, Running: true})
				require.NoError(t, err)
				defer func() { require.NoError(t, prepared.Close()) }()
				assert.Empty(t, runs)
				if old.Startup != spec.Startup {
					require.NoError(t, prepared.Remove(t.Context(), old))
				}
				if configure {
					require.NoError(t, prepared.Install(t.Context(), spec))
				}
				require.NoError(t, prepared.Start(t.Context(), spec))
				assert.Equal(t, checks, runs)
				if scenario == "login" {
					assert.Zero(t, probes, "login startup needs no sudo")
					assert.Zero(t, prompts)
					assert.Empty(t, runs)
				} else {
					assert.Equal(t, 1, probes)
					if passwordFree {
						assert.Zero(t, prompts, "sudo needs no password, so nothing asks for one")
					} else {
						assert.Equal(t, 1, prompts)
					}
					assert.NotEmpty(t, runs)
				}
			})
		}
	}
}

func TestPreparedSystemdExistingLogin(t *testing.T) {
	t.Parallel()
	m := newStubbedSystemd()
	spec := localUnixLaunchPaths(t, LaunchSpec(testSpec()))
	m.runSystemctl = func(context.Context, []string, bool, bool) ([]byte, error) {
		return []byte("LoadState=loaded\nActiveState=inactive\n"), nil
	}
	plan := StartPreparation{Previous: &spec, Desired: spec}
	prepared, err := m.PrepareStart(t.Context(), plan)
	require.NoError(t, err)
	require.NoError(t, prepared.Close())
	m.sessions = sessionMonitorFunc(func(context.Context, AccountRef) ([]Session, error) { return nil, nil })
	_, err = m.PrepareStart(t.Context(), plan)
	require.ErrorContains(t, err, "active desktop session")
	plan.Configure = true
	_, err = m.PrepareStart(t.Context(), plan)
	require.ErrorContains(t, err, "graphical-session.target")
}

// CheckLoginStartup and the check of an installation are one check: the start
// question offers only what the installation accepts.
func TestSystemdLoginStartupNeedsAGraphicalSession(t *testing.T) {
	t.Parallel()
	spec := LaunchSpec(testSpec())
	busFailure := "Failed to connect to bus: No medium found\n"
	for _, test := range []struct {
		name    string
		output  string
		runErr  error
		want    string
		refused bool
	}{
		{name: "desktop", output: "LoadState=loaded\nActiveState=active\n"},
		{name: "server", output: "LoadState=loaded\nActiveState=inactive\n", want: "graphical-session.target is not active", refused: true},
		{name: "no target", output: "LoadState=not-found\nActiveState=inactive\n", want: "graphical-session.target is not active", refused: true},
		{name: "no user manager", output: busFailure, runErr: systemctlFailure([]string{"show"}, true, busFailure, errors.New("exit status 1")), want: "Failed to connect to bus", refused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			m := newStubbedSystemd()
			m.runSystemctl = func(_ context.Context, args []string, user, elevated bool) ([]byte, error) {
				assert.True(t, user)
				assert.False(t, elevated)
				assert.Contains(t, args, "graphical-session.target")
				return []byte(test.output), test.runErr
			}
			checked := m.CheckLoginStartup(t.Context())
			installed := m.checkPrerequisites(t.Context(), spec)
			if !test.refused {
				require.NoError(t, checked)
				require.NoError(t, installed)
				return
			}
			require.ErrorIs(t, checked, ErrLoginStartupUnavailable)
			assert.ErrorContains(t, checked, test.want)
			assert.ErrorContains(t, checked, "choose boot startup for headless use")
			assert.Contains(t, cliHints(checked)[0], "--startup=boot")
			require.Error(t, installed)
			assert.Equal(t, checked.Error(), installed.Error())
		})
	}
	t.Run("interrupt", func(t *testing.T) {
		m := newStubbedSystemd()
		ctx, cancel := context.WithCancel(t.Context())
		m.runSystemctl = func(context.Context, []string, bool, bool) ([]byte, error) {
			cancel()
			return nil, errors.New("signal: interrupt")
		}
		err := m.CheckLoginStartup(ctx)
		require.ErrorIs(t, err, context.Canceled)
		require.NotErrorIs(t, err, ErrLoginStartupUnavailable)
	})
}

// A shell from sudo or su reaches no user service. Every command of a login
// service fails there, and systemctl names only the bus.
func TestSystemctlFailureExplainsAShellWithoutALogin(t *testing.T) {
	t.Parallel()
	cause := errors.New("exit status 1")
	for _, output := range []string{
		"Failed to connect to bus: No medium found\n",
		"Failed to connect to bus: $DBUS_SESSION_BUS_ADDRESS and $XDG_RUNTIME_DIR not defined\n",
		"Failed to connect to user scope bus via local transport: $DBUS_SESSION_BUS_ADDRESS and $XDG_RUNTIME_DIR not defined\n",
	} {
		err := systemctlFailure([]string{"show", "unit"}, true, output, cause)
		require.ErrorIs(t, err, cause)
		assert.ErrorContains(t, err, strings.TrimSpace(output))
		require.Len(t, cliHints(err), 1)
		assert.Contains(t, cliHints(err)[0], "ssh")
		assert.Empty(t, cliHints(systemctlFailure([]string{"show", "unit"}, false, output, cause)), "a system service needs no login")
	}
	assert.Empty(t, cliHints(systemctlFailure([]string{"show", "unit"}, true, "Unit not found.\n", cause)))
}

func TestSystemdRemovedFailedUnitAndBootExecFailure(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name, load, active, file, result, code, status string
		boot, help                                     bool
	}{
		{"removed failed unit", "not-found", "failed", "", "exit-code", "1", "203", true, false},
		{"boot exec", "loaded", "failed", "enabled", "exit-code", "1", "203", true, true},
		{"login exec", "loaded", "failed", "enabled", "exit-code", "1", "203", false, false},
		{"other status", "loaded", "failed", "enabled", "exit-code", "1", "1", true, false},
		{"signal", "loaded", "failed", "enabled", "signal", "2", "203", true, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			m := newStubbedSystemd()
			spec, err := LaunchSpecFromService(testSpec())
			require.NoError(t, err)
			if scenario.boot {
				spec.Startup = lifecycle.StartupBoot
			}
			m.runSystemctl = func(context.Context, []string, bool, bool) ([]byte, error) {
				return fmt.Appendf(nil, "LoadState=%s\nActiveState=%s\nUnitFileState=%s\nResult=%s\nExecMainCode=%s\nExecMainStatus=%s\n", scenario.load, scenario.active, scenario.file, scenario.result, scenario.code, scenario.status), nil
			}
			status, err := m.Inspect(t.Context(), spec)
			require.NoError(t, err)
			if scenario.load == "not-found" {
				assert.Equal(t, "not installed", status.State)
				assert.Empty(t, status.Failure)
			}
			if scenario.help {
				assert.Contains(t, status.Failure, "SELinux")
				assert.Contains(t, status.Failure, "/usr/local/bin/leapmux")
			} else {
				assert.NotContains(t, status.Failure, "SELinux")
			}
		})
	}
}

func TestBootServiceInstallationHint(t *testing.T) {
	t.Parallel()
	script := bootInstallHint("/home/jo/.local/bin/leapmux")
	require.Contains(t, script, "sudo env LEAPMUX_INSTALL_DIR=/usr/local/bin sh")
	require.NotContains(t, script, "sudo install ")
	require.NotContains(t, script, "restorecon")
	brew := bootInstallHint("/home/linuxbrew/.linuxbrew/bin/leapmux")
	require.Contains(t, brew, "sudo install -o root -g root -m 0755 /home/linuxbrew/.linuxbrew/bin/leapmux /usr/local/bin/leapmux")
	require.Contains(t, brew, "each Homebrew upgrade")
}
