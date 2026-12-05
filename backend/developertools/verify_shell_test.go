package developertools

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNuVerificationChecksTheExternAndExecutable(t *testing.T) {
	nu, err := exec.LookPath("nu")
	if err != nil {
		t.Skip("requires Nushell")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	managed := filepath.Join(home, "leapmux-completion.nu")
	foreign := filepath.Join(home, "foreign.nu")
	const module = "def candidates [place: record] { ['completion'] }\nexport extern lmx [...args: string@candidates]\n"
	for _, path := range []string{managed, foreign} {
		require.NoError(t, os.WriteFile(path, []byte(module), 0600))
	}
	for _, tc := range []struct {
		name, source           string
		shadow, wrongExe, want bool
	}{
		{"managed extern and matching executable", managed, false, false, true},
		{"foreign extern supplies the same completion", foreign, false, false, false},
		{"alias hides the managed extern", managed, true, false, false},
		{"another executable wins on PATH", managed, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			winner := filepath.Join(home, commandFilename("lmx"))
			testutil.WriteExecutable(t, winner, "fixture")
			expected := winner
			if tc.wrongExe {
				expected = filepath.Join(t.TempDir(), commandFilename("lmx"))
				testutil.WriteExecutable(t, expected, "other fixture")
			}
			rc := "use " + strconv.Quote(filepath.ToSlash(tc.source)) + " *\n"
			if tc.shadow {
				rc += "alias lmx = ^nu\n"
			}
			config := filepath.Join(home, "config.nu")
			require.NoError(t, os.WriteFile(config, []byte(rc), 0600))
			cmd := exec.CommandContext(t.Context(), nu, "--config", config, "--interactive", "--commands", checkNu)
			cmd.Env = append(os.Environ(), "PATH="+home+string(os.PathListSeparator)+os.Getenv("PATH"), "LEAPMUX_SETUP_CHECK_NAME=lmx", "LEAPMUX_SETUP_CHECK_EXE="+expected, "LEAPMUX_SETUP_CHECK_MODULE="+managed, "LEAPMUX_SETUP_CHECK_MARK=setup-ok")
			out, err := cmd.CombinedOutput()
			if tc.want {
				require.NoError(t, err, string(out))
				assert.Contains(t, string(out), "setup-ok")
			} else {
				require.Error(t, err, string(out))
				assert.NotContains(t, string(out), "setup-ok")
			}
		})
	}
}

func TestPowerShellVerificationAcceptsCobraSpaceAndRejectsShadowing(t *testing.T) {
	shell, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("requires PowerShell")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	winner := filepath.Join(home, commandFilename("lmx"))
	testutil.WriteExecutable(t, winner, "fixture")
	for _, tc := range []struct {
		name, candidate       string
		alias, wrongExe, want bool
	}{
		{"exact candidate", "completion", false, false, true},
		{"Cobra appends its insertion space", "completion ", false, false, true},
		{"another token shares the prefix", "completion-more", false, false, false},
		{"alias hides the application", "completion ", true, false, false},
		{"a different application wins", "completion ", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expected := winner
			if tc.wrongExe {
				expected = filepath.Join(t.TempDir(), commandFilename("lmx"))
				testutil.WriteExecutable(t, expected, "other fixture")
			}
			input := `Register-ArgumentCompleter -Native -CommandName 'lmx' -ScriptBlock { [System.Management.Automation.CompletionResult]::new($env:QA_CANDIDATE, 'completion', 'ParameterValue', 'test') }` + "\n"
			if tc.alias {
				input += "Set-Alias lmx Get-Date\n"
			}
			cmd := exec.CommandContext(t.Context(), shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", input+checkPwsh)
			cmd.Env = append(os.Environ(), "PATH="+home+string(os.PathListSeparator)+os.Getenv("PATH"), "QA_CANDIDATE="+tc.candidate, "LEAPMUX_SETUP_CHECK_NAME=lmx", "LEAPMUX_SETUP_CHECK_EXE="+expected, "LEAPMUX_SETUP_CHECK_MARK=setup-ok")
			out, err := cmd.CombinedOutput()
			if tc.want {
				require.NoError(t, err, string(out))
				assert.Equal(t, "setup-ok", strings.TrimSpace(string(out)))
			} else {
				require.Error(t, err, string(out))
				assert.NotContains(t, string(out), "setup-ok")
			}
		})
	}
}

func TestVerificationSourcesConfirmedZshAndPowerShellProfiles(t *testing.T) {
	for _, tc := range []struct {
		shell  string
		family pb.SetupShell
		loader string
	}{
		{
			shell:  "zsh",
			family: pb.SetupShell_SETUP_SHELL_ZSH,
			loader: "typeset -A _comps\n_comps[lmx]=_fixture\n_fixture() { local -a completions; completions=(completion:test); _describe fixture completions; }\n",
		},
		{
			shell:  "pwsh",
			family: pb.SetupShell_SETUP_SHELL_POWERSHELL,
			loader: "Register-ArgumentCompleter -Native -CommandName lmx -ScriptBlock { [System.Management.Automation.CompletionResult]::new('completion') }\n",
		},
	} {
		t.Run(tc.shell, func(t *testing.T) {
			executable, err := exec.LookPath(tc.shell)
			if err != nil {
				t.Skip("requires " + tc.shell)
			}
			h, account := newTestHost(t)
			winner := filepath.Join(account.Home, commandFilename("lmx"))
			testutil.WriteExecutable(t, winner, "fixture executable")
			startup := filepath.Join(account.Home, "reviewed profile.ps1")
			v := shellVerification{
				profile: &shellProfile{
					installation: &pb.SetupShellInstallation{
						Shell: tc.family, Executable: executable, InteractiveProfile: startup, ProfileResolved: true,
					},
					confirmedProfile: &pb.SetupInteractiveProfile{},
				},
				winners:    map[string]string{"lmx": winner},
				path:       []string{account.Home},
				extensions: []string{".exe"},
			}
			require.NoError(t, os.WriteFile(startup, []byte(tc.loader), 0o600))
			require.NoError(t, verifySpelling(t.Context(), h, account, v, "lmx"))
			require.NoError(t, os.WriteFile(startup, []byte("# no registration\n"), 0o600))
			require.Error(t, verifySpelling(t.Context(), h, account, v, "lmx"))
		})
	}
}

func TestBashVerificationUsesTheReviewedStartupScope(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("requires native Bash")
	}
	for _, scope := range []string{"interactive", "login"} {
		t.Run(scope, func(t *testing.T) {
			host, account := newTestHost(t)
			winner := filepath.Join(account.Home, "lmx")
			testutil.WriteExecutable(t, winner, "#!/bin/sh\nexit 0\n")
			const loader = `
if shopt -q login_shell; then scope=login; else scope=interactive; fi
printf '%s\n' "$scope" > "$HOME/bash-scope"
_init_completion() { return 0; }
__start_leapmux() { COMPREPLY=(completion); }
complete -F __start_leapmux lmx
`
			profile := filepath.Join(account.Home, "reviewed bash profile")
			require.NoError(t, os.WriteFile(profile, []byte(loader), 0o600))
			target := shellVerification{
				winners: map[string]string{"lmx": winner},
				path:    []string{account.Home},
				profile: &shellProfile{
					installation: &pb.SetupShellInstallation{
						Executable: bash, Shell: pb.SetupShell_SETUP_SHELL_BASH,
						InteractiveProfile: profile, ProfileScope: scope,
					},
					confirmedProfile: &pb.SetupInteractiveProfile{},
				},
			}
			require.NoError(t, verifySpelling(t.Context(), host, account, target, "lmx"))
			actual, err := os.ReadFile(filepath.Join(account.Home, "bash-scope"))
			require.NoError(t, err)
			assert.Equal(t, scope+"\n", string(actual))
		})
	}
}

func TestBashVerificationDistinguishesScriptLoaderAndCandidateFailures(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("requires native Bash")
	}
	for _, tc := range []struct {
		name     string
		script   bool
		startup  string
		expected error
	}{
		{"missing script", false, "", errBashScriptMissing},
		{"missing loader", true, "", errBashLoaderUnavailable},
		{"missing candidate", true, "_init_completion() { return 0; }\n__start_leapmux() { COMPREPLY=(other); }\ncomplete -F __start_leapmux lmx\n", errBashCandidateMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := newTestHost(t)
			h.config.Getenv = func(key string) string {
				if key == "PATH" {
					return a.Home
				}
				return ""
			}
			cmd := filepath.Join(a.Home, "lmx")
			testutil.WriteExecutable(t, cmd, "fixture")
			completions := filepath.Join(a.Home, "completions")
			require.NoError(t, os.Mkdir(completions, 0o700))
			if tc.script {
				require.NoError(t, os.WriteFile(filepath.Join(completions, "lmx"), []byte("# fixture\n"), 0o600))
			}
			require.NoError(t, os.WriteFile(filepath.Join(a.Home, ".bashrc"), []byte(tc.startup), 0o600))
			v := shellVerification{winners: map[string]string{"lmx": cmd}, profile: &shellProfile{scriptDir: completions, installation: &pb.SetupShellInstallation{Executable: bash, Shell: pb.SetupShell_SETUP_SHELL_BASH, ProfileScope: "interactive"}}}
			assert.ErrorIs(t, verifySpelling(t.Context(), h, a, v, "lmx"), tc.expected)
		})
	}
}
