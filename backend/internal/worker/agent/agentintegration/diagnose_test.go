package agentintegration_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

func assertNoLeakInDiagnosis(t *testing.T, res agent.ProviderDiagnosis, forbidden ...string) {
	t.Helper()
	var texts []string
	if res.Environment != nil {
		texts = append(texts, res.Environment.GetShell(), res.Environment.GetError())
		texts = append(texts, res.Environment.GetPath()...)
	}
	if res.Diagnostic != nil {
		d := res.Diagnostic
		texts = append(texts, d.GetCommandOverride(), d.GetVersion(), d.GetVersionError(), d.GetError(), d.GetHint())
		for _, e := range d.GetExecutables() {
			texts = append(texts, e.GetPath())
		}
	}
	for _, needle := range forbidden {
		if needle == "" {
			continue
		}
		for _, text := range texts {
			assert.NotContains(t, text, needle, "diagnostic text leaked forbidden value")
		}
	}
}

func TestDiagnoseProvider_CoreCases(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixtures use POSIX shells")
	}

	t.Run("unknown provider and closed manager return errors", func(t *testing.T) {
		t.Parallel()
		m := agent.NewManager(agenttest.MustNewRegistry(), nil)
		_, err := m.DiagnoseProvider(t.Context(), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.Options{}, false)
		require.Error(t, err)

		reg := agent.Registration{
			Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Plugin:   agent.ProviderDefaults{},
			Locator:  launch.Binaries("missing-codex-bin"),
			Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
				return agent.CatalogProbe{}, nil
			},
		}
		m2 := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
		assert.Empty(t, m2.StopAll(time.Second))
		_, err = m2.DiagnoseProvider(t.Context(), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.Options{}, false)
		require.ErrorIs(t, err, agent.ErrManagerClosed)
	})

	t.Run("missing program returns NOT_FOUND without running probe", func(t *testing.T) {
		t.Parallel()
		var probed atomic.Bool
		reg := agent.Registration{
			Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Plugin:   agent.ProviderDefaults{},
			Locator:  launch.Binaries("definitely-missing-codex-xyz"),
			Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
				probed.Store(true)
				return agent.CatalogProbe{}, nil
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
		res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.Options{Shell: "/bin/sh"}, false)
		require.NoError(t, err)
		assert.False(t, probed.Load())
		assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NOT_FOUND, res.Diagnostic.GetReadiness())
		assert.Empty(t, res.Diagnostic.GetExecutables())
		assert.Contains(t, res.Diagnostic.GetHint(), "Install Codex on this Worker")
	})

	t.Run("missing program with file on PATH reports executable and shell startup hint", func(t *testing.T) {
		// Create a fake binary in a dir on PATH, while a custom shell script handles
		// envprobe with that PATH but makes command lookup fail (`no`).
		// Simpler: use a real file on PATH whose directory is exported in .profile,
		// and use a custom locator? No — non-custom locator runs probeCommands AND
		// ReadEnvironment in the same shell. We can make a shell wrapper where
		// `command -v` returns false for the binary while envprobe sees the PATH!
		binDir := t.TempDir()
		binName := "ghost-codex-bin"
		testutil.WriteExecutable(t, filepath.Join(binDir, binName), "#!/bin/sh\nexit 0\n")
		home := t.TempDir()
		// POSIX login shell reads $HOME/.profile; export PATH with binDir AND define
		// a broken PATH override? Even simpler: override `command`? No, POSIX `command`
		// is built-in. Instead use a wrapper shell script that delegates to /bin/sh
		// for envprobe and injects PATH, while stripping binDir for command lookup!
		// Actually bash supports overriding `command`? Let's test via a wrapper shell
		// named `sh` so shellwrap treats it as POSIX!
		shellDir := t.TempDir()
		fakeSh := filepath.Join(shellDir, "sh")
		script := fmt.Sprintf(`#!/bin/sh
case "$*" in
  *--leapmux-internal-env-probe*)
    PATH=%s:"$PATH" exec /bin/sh "$@"
    ;;
  *)
    exec /bin/sh "$@"
    ;;
esac
`, shellquote.POSIX.Quote(binDir))
		testutil.WriteExecutable(t, fakeSh, script)

		var probed atomic.Bool
		reg := agent.Registration{
			Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Plugin:   agent.ProviderDefaults{},
			Locator:  launch.Binaries(binName),
			Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
				probed.Store(true)
				return agent.CatalogProbe{}, nil
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
		res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.Options{
			Shell:   fakeSh,
			HomeDir: home,
		}, false)
		require.NoError(t, err)
		assert.False(t, probed.Load())
		assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NOT_FOUND, res.Diagnostic.GetReadiness())
		require.Len(t, res.Diagnostic.GetExecutables(), 1)
		assert.Equal(t, filepath.Join(binDir, binName), res.Diagnostic.GetExecutables()[0].GetPath())
		assert.False(t, res.Diagnostic.GetExecutables()[0].GetSelected())
		assert.Contains(t, res.Diagnostic.GetHint(), "The shell of this Worker does not find `"+binName+"`, although ")
		assert.Contains(t, res.Diagnostic.GetHint(), "Check the startup files of the shell.")
	})

	t.Run("two executables selects the first one returned by ProgramPath", func(t *testing.T) {
		dir1 := t.TempDir()
		dir2 := t.TempDir()
		binName := "two-exec-codex"
		testutil.WriteExecutable(t, filepath.Join(dir1, binName), "#!/bin/sh\necho 1.2.3\n")
		testutil.WriteExecutable(t, filepath.Join(dir2, binName), "#!/bin/sh\necho 0.9.0\n")
		t.Setenv("PATH", dir1+":"+dir2+":"+os.Getenv("PATH"))

		reg := agent.Registration{
			Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Plugin:   agent.ProviderDefaults{},
			Locator:  launch.Binaries(binName),
			Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			InspectInstallation: func(context.Context, agent.Options, launch.Lookup) agent.Installation {
				return agent.Installation{Version: "1.2.3"}
			},
			ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
				return agent.CatalogProbe{
					OptionGroups: probeTestGroups("gpt-5.4"),
					SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
				}, nil
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
		res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.Options{Shell: "/bin/sh"}, false)
		require.NoError(t, err)
		assert.Equal(t, string(os.PathListSeparator), res.Environment.GetPathSeparator())
		assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY, res.Diagnostic.GetReadiness())
		assert.Equal(t, "1.2.3", res.Diagnostic.GetVersion())
		assert.False(t, res.Diagnostic.GetShellFunction())
		assert.Empty(t, res.Diagnostic.GetHint())
		require.Len(t, res.Diagnostic.GetExecutables(), 2)
		assert.Equal(t, filepath.Join(dir1, binName), res.Diagnostic.GetExecutables()[0].GetPath())
		assert.True(t, res.Diagnostic.GetExecutables()[0].GetSelected())
		assert.Equal(t, filepath.Join(dir2, binName), res.Diagnostic.GetExecutables()[1].GetPath())
		assert.False(t, res.Diagnostic.GetExecutables()[1].GetSelected())
	})

	t.Run("shell function alone and shadowing an executable selects no executable", func(t *testing.T) {
		bashPath, err := exec.LookPath("bash")
		if err != nil {
			t.Skip("bash is unavailable")
		}
		home := t.TempDir()
		binDir := t.TempDir()
		aliasOnly := "alias-only-agent"
		shadowed := "shadowed-agent"
		testutil.WriteExecutable(t, filepath.Join(binDir, shadowed), "#!/bin/sh\nexit 0\n")
		rc := fmt.Sprintf("export PATH=%s:\"$PATH\"\n%s() { :; }\n%s() { :; }\n",
			shellquote.POSIX.Quote(binDir), aliasOnly, shadowed)
		require.NoError(t, os.WriteFile(filepath.Join(home, ".bash_profile"), []byte(rc), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(home, ".bashrc"), []byte(rc), 0o600))
		t.Setenv("HOME", home)

		for _, tc := range []struct {
			name     string
			cmd      string
			wantExec int
		}{
			{name: "function alone", cmd: aliasOnly, wantExec: 0},
			{name: "function shadows executable", cmd: shadowed, wantExec: 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				reg := agent.Registration{
					Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
					Plugin:   agent.ProviderDefaults{},
					Locator:  launch.Binaries(tc.cmd),
					Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
					ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
						return agent.CatalogProbe{OptionGroups: probeTestGroups("m")}, nil
					},
				}
				m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
				res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.Options{
					Shell:      bashPath,
					LoginShell: true,
					HomeDir:    home,
				}, false)
				require.NoError(t, err)
				assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY, res.Diagnostic.GetReadiness())
				assert.True(t, res.Diagnostic.GetShellFunction())
				require.Len(t, res.Diagnostic.GetExecutables(), tc.wantExec)
				for _, e := range res.Diagnostic.GetExecutables() {
					assert.False(t, e.GetSelected(), "shell function must select no executable")
				}
			})
		}
	})

	t.Run("custom locator with path, with callable, and without command", func(t *testing.T) {
		t.Parallel()
		resolveFound := func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
			return shellwrap.Spec{Program: "/bin/true"}, launch.Found
		}

		t.Run("with path and command", func(t *testing.T) {
			t.Parallel()
			reg := agent.Registration{
				Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
				Plugin:   agent.ProviderDefaults{},
				Locator: launch.CustomWithLookup(resolveFound, func(context.Context, string, bool) launch.Lookup {
					return launch.Lookup{Resolution: launch.Found, Override: "/opt/zcode.cjs", Path: "/opt/zcode.cjs", Command: "zcode"}
				}),
				Start: func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
				InspectInstallation: func(context.Context, agent.Options, launch.Lookup) agent.Installation {
					return agent.Installation{Version: "3.19.0"}
				},
				ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
					return agent.CatalogProbe{OptionGroups: probeTestGroups("glm-5")}, nil
				},
			}
			m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
			res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, agent.Options{Shell: "/bin/sh"}, false)
			require.NoError(t, err)
			assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY, res.Diagnostic.GetReadiness())
			assert.Equal(t, "/opt/zcode.cjs", res.Diagnostic.GetCommandOverride())
			require.Len(t, res.Diagnostic.GetExecutables(), 1)
			assert.Equal(t, "/opt/zcode.cjs", res.Diagnostic.GetExecutables()[0].GetPath())
			assert.True(t, res.Diagnostic.GetExecutables()[0].GetSelected())
			assert.False(t, res.Diagnostic.GetShellFunction())
		})

		t.Run("with shell callable", func(t *testing.T) {
			t.Parallel()
			reg := agent.Registration{
				Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
				Plugin:   agent.ProviderDefaults{},
				Locator: launch.CustomWithLookup(resolveFound, func(context.Context, string, bool) launch.Lookup {
					return launch.Lookup{Resolution: launch.Found, Command: "zcode", ShellCallable: true}
				}),
				Start: func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
				InspectInstallation: func(context.Context, agent.Options, launch.Lookup) agent.Installation {
					return agent.Installation{Version: "3.19.0"}
				},
				ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
					return agent.CatalogProbe{OptionGroups: probeTestGroups("glm-5")}, nil
				},
			}
			m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
			res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, agent.Options{Shell: "/bin/sh"}, false)
			require.NoError(t, err)
			assert.True(t, res.Diagnostic.GetShellFunction())
			assert.Empty(t, res.Diagnostic.GetExecutables())
		})

		t.Run("without command uses bundled hints for SIGNED_OUT, TIMED_OUT, and START_FAILED", func(t *testing.T) {
			t.Parallel()
			for _, tc := range []struct {
				name      string
				probe     agent.CatalogProbe
				probeErr  error
				wantReady leapmuxv1.AgentProviderReadiness
				wantHint  string
			}{
				{
					name:      "signed out",
					probe:     agent.CatalogProbe{SignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT},
					wantReady: leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_SIGNED_OUT,
					wantHint:  "Open ZCode on this Worker, and sign in. Then check again.",
				},
				{
					name:      "timed out",
					probeErr:  context.DeadlineExceeded,
					wantReady: leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_TIMED_OUT,
					wantHint:  "ZCode did not answer in time. Open ZCode on this Worker to see why.",
				},
				{
					name:      "start failed",
					probeErr:  errors.New("boom"),
					wantReady: leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_START_FAILED,
					wantHint:  "The program ended before it was ready. Open ZCode on this Worker to see the full error.",
				},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					reg := agent.Registration{
						Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
						Plugin:   agent.ProviderDefaults{},
						Locator: launch.CustomWithLookup(resolveFound, func(context.Context, string, bool) launch.Lookup {
							return launch.Lookup{Resolution: launch.Found, Path: "/opt/ZCode/resources/glm/zcode.cjs"}
						}),
						Start: func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
						InspectInstallation: func(context.Context, agent.Options, launch.Lookup) agent.Installation {
							return agent.Installation{}
						},
						ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
							return tc.probe, tc.probeErr
						},
					}
					m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
					res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, agent.Options{Shell: "/bin/sh"}, false)
					require.NoError(t, err)
					assert.Equal(t, tc.wantReady, res.Diagnostic.GetReadiness())
					assert.Equal(t, tc.wantHint, res.Diagnostic.GetHint())
				})
			}
		})
	})

	t.Run("broken shell and failed env read with succeeding lookup return UNDETERMINED without probing", func(t *testing.T) {
		t.Parallel()
		brokenShell := filepath.Join(t.TempDir(), "broken-sh")
		testutil.WriteExecutable(t, brokenShell, "#!/bin/sh\nexit 1\n")

		var probed atomic.Bool
		reg := agent.Registration{
			Provider:            leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Plugin:              agent.ProviderDefaults{},
			CredentialVariables: []string{"OPENAI_API_KEY"},
			// Custom locator succeeds even though ReadEnvironment fails on brokenShell.
			Locator: launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
				return shellwrap.Spec{Program: "/bin/true"}, launch.Found
			}),
			Start: func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
				probed.Store(true)
				return agent.CatalogProbe{}, nil
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
		res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.Options{
			Shell:      brokenShell,
			APITimeout: time.Second,
		}, false)
		require.NoError(t, err)
		assert.False(t, probed.Load())
		assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_UNDETERMINED, res.Diagnostic.GetReadiness())
		assert.Equal(t, "The shell of this Worker did not answer.", res.Environment.GetError())
		assert.Equal(t, "The shell of this Worker did not answer. Check the startup files of the shell.", res.Diagnostic.GetHint())

		// RedactProbeError returns the safe fallback when environment read fails.
		redacted := m.RedactProbeError(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.Options{
			Shell:      brokenShell,
			APITimeout: time.Second,
		}, errors.New("secret=sk-1234567890abcdef"))
		assert.Equal(t, "the agent did not start", redacted)
	})

	t.Run("readiness classification for signed out, refused prompt, timeout, and redacted start error", func(t *testing.T) {
		t.Parallel()
		home := filepath.Join(t.TempDir(), "ada")
		require.NoError(t, os.MkdirAll(home, 0o755))
		found := launch.Binaries("sh")

		cases := []struct {
			name         string
			checkSignIn  agent.SignInFunc
			probe        agent.CatalogProbe
			probeErr     error
			wantReady    leapmuxv1.AgentProviderReadiness
			wantSignIn   leapmuxv1.AgentSignInState
			wantHintPart string
		}{
			{
				name: "signed out by state from CheckSignIn",
				checkSignIn: func(context.Context, agent.Options) (leapmuxv1.AgentSignInState, error) {
					return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT, nil
				},
				probe:        agent.CatalogProbe{OptionGroups: probeTestGroups("m")},
				wantReady:    leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_SIGNED_OUT,
				wantSignIn:   leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
				wantHintPart: "Open a terminal on this Worker, run `sh`, and sign in. Then check again.",
			},
			{
				name:         "signed out by probe state with error",
				probe:        agent.CatalogProbe{SignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT},
				probeErr:     errors.New("auth required"),
				wantReady:    leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_SIGNED_OUT,
				wantSignIn:   leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
				wantHintPart: "run `sh`, and sign in",
			},
			{
				name:         "refused control prompt",
				probeErr:     fmt.Errorf("failed: %w", agent.ErrCatalogProbeControlRefused),
				wantReady:    leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NEEDS_APPROVAL,
				wantHintPart: "Codex asks a question before it starts. Open a tab with Codex on this Worker, and answer it.",
			},
			{
				name:         "timeout",
				probeErr:     context.DeadlineExceeded,
				wantReady:    leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_TIMED_OUT,
				wantHintPart: "Codex did not answer in time. Run `sh` in a terminal on this Worker to see why.",
			},
			{
				name:         "start error with token and home dir is redacted",
				probeErr:     fmt.Errorf("failed at %s/cfg with sk-ant-api03-secret123456789", home),
				wantReady:    leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_START_FAILED,
				wantHintPart: "The program ended before it was ready. Open a terminal on this Worker, and run `sh` to see the full error.",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				reg := agent.Registration{
					Provider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
					Plugin:      agent.ProviderDefaults{},
					Locator:     found,
					CheckSignIn: tc.checkSignIn,
					Start:       func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
					ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
						return tc.probe, tc.probeErr
					},
				}
				m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
				res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, agent.Options{
					Shell:   "/bin/sh",
					HomeDir: home,
				}, false)
				require.NoError(t, err)
				assert.Equal(t, tc.wantReady, res.Diagnostic.GetReadiness())
				assert.Equal(t, tc.wantSignIn, res.Diagnostic.GetSignIn())
				assert.Contains(t, res.Diagnostic.GetHint(), tc.wantHintPart)
				assertNoLeakInDiagnosis(t, res, "sk-ant-api03-secret123456789", home)
			})
		}
	})

	t.Run("recovers without refresh after NOT_FOUND and after SIGNED_OUT", func(t *testing.T) {
		binDir := t.TempDir()
		binName := "appearing-agent-bin"
		t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

		var signedIn atomic.Bool
		reg := agent.Registration{
			Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Plugin:   agent.ProviderDefaults{},
			Locator:  launch.Binaries(binName),
			Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
				if !signedIn.Load() {
					return agent.CatalogProbe{SignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT}, nil
				}
				return agent.CatalogProbe{
					OptionGroups: probeTestGroups("gpt-5.4"),
					SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
				}, nil
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
		opts := agent.Options{Shell: "/bin/sh"}

		// 1. NOT_FOUND -> program appears -> READY without refresh.
		res1, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, opts, false)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NOT_FOUND, res1.Diagnostic.GetReadiness())

		testutil.WriteExecutable(t, filepath.Join(binDir, binName), "#!/bin/sh\nexit 0\n")
		// First check after appearing is SIGNED_OUT (by state).
		res2, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, opts, false)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_SIGNED_OUT, res2.Diagnostic.GetReadiness())

		// 2. Signed in -> READY without refresh.
		signedIn.Store(true)
		res3, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, opts, false)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY, res3.Diagnostic.GetReadiness())
	})
}

func TestDiagnoseProvider_RedactsShellProfileAndWorkerProcessSecrets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixtures use POSIX shells")
	}
	const secretVal = "plain-credential-value"

	t.Run("secret exported only in shell profile is redacted and reported as set", func(t *testing.T) {
		home := t.TempDir()
		require.NoError(t, os.WriteFile(
			filepath.Join(home, ".profile"),
			[]byte("export DEEPSEEK_API_KEY="+secretVal+"\n"),
			0o600,
		))
		t.Setenv("HOME", home)
		t.Setenv("DEEPSEEK_API_KEY", "")

		reg := agent.Registration{
			Provider:            leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS,
			Plugin:              agent.ProviderDefaults{},
			Locator:             launch.Binaries("sh"),
			CredentialVariables: []string{"DEEPSEEK_API_KEY"},
			Start:               func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			InspectInstallation: func(context.Context, agent.Options, launch.Lookup) agent.Installation {
				return agent.Installation{VersionErr: fmt.Errorf("bad version at %s/dsh with %s", home, secretVal)}
			},
			ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
				return agent.CatalogProbe{}, fmt.Errorf("start failed at %s/dsh key %s", home, secretVal)
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
		res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS, agent.Options{
			Shell:      "/bin/sh",
			LoginShell: true,
			HomeDir:    home,
		}, false)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_START_FAILED, res.Diagnostic.GetReadiness())
		require.Len(t, res.Diagnostic.GetVariables(), 1)
		assert.Equal(t, "DEEPSEEK_API_KEY", res.Diagnostic.GetVariables()[0].GetName())
		assert.True(t, res.Diagnostic.GetVariables()[0].GetSet())
		assert.Contains(t, res.Diagnostic.GetVersionError(), "[redacted]")
		assert.Contains(t, res.Diagnostic.GetError(), "[redacted]")
		assertNoLeakInDiagnosis(t, res, secretVal, home)
	})

	t.Run("secret unset in shell profile but present in worker process is redacted and reported as not set", func(t *testing.T) {
		home := t.TempDir()
		require.NoError(t, os.WriteFile(
			filepath.Join(home, ".profile"),
			[]byte("unset DEEPSEEK_API_KEY\n"),
			0o600,
		))
		t.Setenv("HOME", home)
		t.Setenv("DEEPSEEK_API_KEY", secretVal)

		reg := agent.Registration{
			Provider:            leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS,
			Plugin:              agent.ProviderDefaults{},
			Locator:             launch.Binaries("sh"),
			CredentialVariables: []string{"DEEPSEEK_API_KEY"},
			Start:               func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
			InspectInstallation: func(context.Context, agent.Options, launch.Lookup) agent.Installation {
				return agent.Installation{VersionErr: fmt.Errorf("version leak %s", secretVal)}
			},
			ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
				return agent.CatalogProbe{}, fmt.Errorf("probe leak %s", secretVal)
			},
		}
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
		res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS, agent.Options{
			Shell:      "/bin/sh",
			LoginShell: true,
			HomeDir:    home,
		}, false)
		require.NoError(t, err)
		require.Len(t, res.Diagnostic.GetVariables(), 1)
		assert.Equal(t, "DEEPSEEK_API_KEY", res.Diagnostic.GetVariables()[0].GetName())
		assert.False(t, res.Diagnostic.GetVariables()[0].GetSet())
		assert.Contains(t, res.Diagnostic.GetVersionError(), "[redacted]")
		assert.Contains(t, res.Diagnostic.GetError(), "[redacted]")
		assertNoLeakInDiagnosis(t, res, secretVal, home)
	})
}

func TestDiagnoseProvider_SignedOutCheckSignInDoesNotCacheCatalogProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixtures use POSIX shells")
	}
	binDir := t.TempDir()
	const binName = "fake-signin-cache-cli"
	testutil.WriteExecutable(t, filepath.Join(binDir, binName), "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

	var signedIn atomic.Bool
	var probeCalls atomic.Int32
	reg := agent.Registration{
		Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE,
		Plugin:   agent.ProviderDefaults{},
		Locator:  launch.Binaries(binName),
		Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
		CheckSignIn: func(context.Context, agent.Options) (leapmuxv1.AgentSignInState, error) {
			if signedIn.Load() {
				return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, nil
			}
			return leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT, nil
		},
		ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
			probeCalls.Add(1)
			model := "signed-out-model"
			if signedIn.Load() {
				model = "signed-in-model"
			}
			return agent.CatalogProbe{
				OptionGroups: probeTestGroups(model),
				SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED,
			}, nil
		},
	}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
	opts := agent.Options{Shell: "/bin/sh"}

	res1, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE, opts, false)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_SIGNED_OUT, res1.Diagnostic.GetReadiness())

	signedIn.Store(true)
	res2, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE, opts, false)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY, res2.Diagnostic.GetReadiness())
	assert.False(t, res2.ProbeCached, "a probe run while CheckSignIn reported SIGNED_OUT must not stay cached")
	assert.Equal(t, int32(2), probeCalls.Load())
	assert.Equal(t, "signed-in-model", optionids.GroupByID(res2.OptionGroups, agent.OptionIDModel).GetDefaultValue())
}

func TestDiagnoseProvider_MissingCustomLocatorReportsCommandOverride(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixtures use POSIX shells")
	}
	home := t.TempDir()
	badOverride := filepath.Join(home, "missing", "zcode.cjs")
	reg := agent.Registration{
		Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
		Plugin:   agent.ProviderDefaults{},
		Locator: launch.CustomWithLookup(
			func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
				return shellwrap.Spec{}, launch.Missing
			},
			func(context.Context, string, bool) launch.Lookup {
				return launch.Lookup{Resolution: launch.Missing, Override: badOverride}
			},
		),
		Start: func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
		InspectInstallation: func(context.Context, agent.Options, launch.Lookup) agent.Installation {
			t.Fatal("InspectInstallation must not run when lookup is Missing")
			return agent.Installation{}
		},
		ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
			t.Fatal("ProbeCatalog must not run when lookup is Missing")
			return agent.CatalogProbe{}, nil
		},
	}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
	res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, agent.Options{
		Shell:   "/bin/sh",
		HomeDir: home,
	}, false)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NOT_FOUND, res.Diagnostic.GetReadiness())
	assert.Equal(t, "~/missing/zcode.cjs", res.Diagnostic.GetCommandOverride())
	assert.Contains(t, res.Diagnostic.GetHint(), "~/missing/zcode.cjs")
}

func TestRedactProbeError_SkipsShellProbeWhenNoCredentialVariables(t *testing.T) {
	t.Parallel()
	reg := agent.Registration{
		Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
		Plugin:   agent.ProviderDefaults{},
		Locator:  launch.Binaries("devin"),
		Start:    func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
	}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
	home := t.TempDir()
	got := m.RedactProbeError(t.Context(), leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, agent.Options{
		Shell:   filepath.Join(t.TempDir(), "nonexistent-shell"),
		HomeDir: home,
	}, fmt.Errorf("failed in %s with Bearer secret-token-1234567890", home))
	assert.Contains(t, got, "failed in ~")
	assert.Contains(t, got, "[redacted]")
	assert.NotContains(t, got, "secret-token-1234567890")
	assert.NotEqual(t, "the agent did not start", got)
}

func TestDiagnoseProvider_RedactsRedactVariablesCloudSecretsAndProxyPasswords(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixtures use POSIX shells")
	}
	home := t.TempDir()
	const (
		zcodeSecret   = "0123456789abcdef0123456789abcdef"
		awsSecret     = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
		proxyPassword = "proxy-only-password-999"
	)
	require.NoError(t, os.WriteFile(
		filepath.Join(home, ".profile"),
		[]byte("export ZCODE_CREDENTIAL_SECRET="+zcodeSecret+"\nexport AWS_SECRET_ACCESS_KEY="+awsSecret+"\nexport HTTPS_PROXY=http://alice:"+proxyPassword+"@proxy.corp:8080\nexport HTTP_PROXY=http://plain-proxy.corp:3128\n"),
		0o600,
	))
	t.Setenv("HOME", home)
	t.Setenv("ZCODE_CREDENTIAL_SECRET", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("HTTP_PROXY", "")

	reg := agent.Registration{
		Provider:        leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
		Plugin:          agent.ProviderDefaults{},
		Locator:         launch.Binaries("sh"),
		RedactVariables: []string{"ZCODE_CREDENTIAL_SECRET"},
		Start:           func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return nil, nil },
		ProbeCatalog: func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
			return agent.CatalogProbe{}, fmt.Errorf("zcode=%s aws=%s proxypw=%s plain=%s", zcodeSecret, awsSecret, proxyPassword, "http://plain-proxy.corp:3128")
		},
	}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
	res, err := m.DiagnoseProvider(testutil.WallClockContext(t), leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, agent.Options{
		Shell:      "/bin/sh",
		LoginShell: true,
		HomeDir:    home,
	}, false)
	require.NoError(t, err)
	assert.Empty(t, res.Diagnostic.GetVariables(), "RedactVariables and shared cloud vars must not be exposed in UI Variables")
	assert.Contains(t, res.Diagnostic.GetError(), "http://plain-proxy.corp:3128", "credential-free proxy host must stay visible")
	assertNoLeakInDiagnosis(t, res, zcodeSecret, awsSecret, proxyPassword)
}
