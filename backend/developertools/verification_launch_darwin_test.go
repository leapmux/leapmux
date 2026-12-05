package developertools

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(testElvishVerificationModeEnv); mode != "" && filepath.Base(os.Args[0]) == "elvish" {
		os.Exit(runDarwinElvishVerificationFixture(mode))
	}
	if code, handled := RunShellVerificationHelper(os.Args[1:]); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func TestDarwinVerificationReportsAnUnsupportedShellWrapper(t *testing.T) {
	host, account := newTestHost(t)
	executable := filepath.Join(account.Home, "bash")
	testutil.WriteExecutable(t, executable, "#!/bin/sh\nprintf '%s\\n' \"$LEAPMUX_SETUP_CHECK_MARK\"\n")
	target := shellVerification{
		winners: map[string]string{"lmx": "/bin/lmx"},
		profile: &shellProfile{installation: &pb.SetupShellInstallation{
			Shell: pb.SetupShell_SETUP_SHELL_BASH, Executable: executable,
		}},
	}
	err := verifySpelling(t.Context(), host, account, target, "lmx")
	require.ErrorContains(t, err, "signed Mach-O executable")
}

func TestDarwinVerificationUsesTheInstalledShellWithAControllingTerminal(t *testing.T) {
	host, account := newTestHost(t)
	profile := filepath.Join(account.Home, "reviewed bash profile")
	invocation := filepath.Join(account.Home, "reviewed bash")
	require.NoError(t, os.Symlink("/bin/bash", invocation))
	const loader = `
[[ -t 0 ]] && : </dev/tty || exit 1
[[ "$0" == "$HOME/reviewed bash" ]] || exit 1
_init_completion() { return 0; }
__start_leapmux() { COMPREPLY=(completion); }
complete -F __start_leapmux lmx leapmux
`
	require.NoError(t, os.WriteFile(profile, []byte(loader), 0o600))
	target := shellVerification{
		path:    []string{account.Home},
		winners: map[string]string{},
		profile: &shellProfile{
			installation: &pb.SetupShellInstallation{
				Shell: pb.SetupShell_SETUP_SHELL_BASH, Executable: invocation, InteractiveProfile: profile,
			},
			confirmedProfile: &pb.SetupInteractiveProfile{},
		},
	}
	for _, spelling := range []string{"lmx", "leapmux"} {
		winner := filepath.Join(account.Home, spelling)
		testutil.WriteExecutable(t, winner, "#!/bin/sh\nexit 0\n")
		target.winners[spelling] = winner
	}
	for _, spelling := range []string{"lmx", "leapmux"} {
		require.NoError(t, verifySpelling(t.Context(), host, account, target, spelling))
	}
}

func runDarwinElvishVerificationFixture(mode string) int {
	home := os.Getenv("HOME")
	if err := os.WriteFile(filepath.Join(home, "pid"), fmt.Appendf(nil, "%d\n", os.Getpid()), 0o600); err != nil {
		return 2
	}
	input := bufio.NewReader(os.Stdin)
	switch mode {
	case "success", "failure":
		if _, err := input.ReadString('\n'); err != nil {
			return 2
		}
		if _, err := fmt.Fprintf(os.Stdout, "elvish> \n%s\n", os.Getenv("LEAPMUX_SETUP_CHECK_MARK")); err != nil {
			return 2
		}
		if mode == "failure" {
			return 7
		}
		return 0
	case "cancellation":
		ready, err := os.OpenFile(filepath.Join(home, "ready"), os.O_WRONLY, 0)
		if err != nil {
			return 2
		}
		_, err = ready.Write([]byte{1})
		if closeErr := ready.Close(); err != nil || closeErr != nil {
			return 2
		}
		if _, err := input.ReadString('\n'); err != nil {
			return 2
		}
		if _, err := input.ReadString('\n'); err != nil {
			return 2
		}
		return 0
	default:
		return 2
	}
}

func TestDarwinVerificationRefusesADifferentSignedImage(t *testing.T) {
	expected, err := os.Open("/usr/bin/true")
	require.NoError(t, err)
	defer func() { _ = expected.Close() }()
	image, err := inspectDarwinVerificationImage(t.Context(), expected, "")
	require.NoError(t, err)
	discard, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	require.NoError(t, err)
	defer func() { _ = discard.Close() }()
	child, err := image.start(t.Context(), expected, "/usr/bin/false", "", []string{"false"}, nil,
		[]*os.File{discard, discard, discard}, true)
	require.Nil(t, child)
	require.ErrorIs(t, err, ErrReviewChanged)
}

func TestDarwinVerificationUsesNativeShellCompletions(t *testing.T) {
	for _, test := range []struct {
		program string
		family  pb.SetupShell
	}{
		{"fish", pb.SetupShell_SETUP_SHELL_FISH},
		{"nu", pb.SetupShell_SETUP_SHELL_NUSHELL},
		{"elvish", pb.SetupShell_SETUP_SHELL_ELVISH},
	} {
		t.Run(test.program, func(t *testing.T) {
			executable, err := exec.LookPath(test.program)
			if err != nil {
				t.Skip("requires " + test.program)
			}
			host, account := newTestHost(t)
			t.Setenv("XDG_CONFIG_HOME", account.Home)
			t.Setenv("XDG_DATA_HOME", account.Home)
			t.Setenv("TERM", "xterm")
			profile := filepath.Join(account.Home, "reviewed profile")
			profileScript := ""
			switch test.family {
			case pb.SetupShell_SETUP_SHELL_FISH:
				profile = filepath.Join(account.Home, "fish", "config.fish")
				require.NoError(t, os.MkdirAll(filepath.Dir(profile), 0o700))
				profileScript = "complete -c lmx -a completion\ncomplete -c leapmux -a completion\n"
			case pb.SetupShell_SETUP_SHELL_NUSHELL:
				module := filepath.Join(account.Home, completionFileNames(test.family)[0])
				const moduleScript = "def options [place: record] { ['completion'] }\nexport extern lmx [...args: string@options]\nexport extern leapmux [...args: string@options]\n"
				require.NoError(t, os.WriteFile(module, []byte(moduleScript), 0o600))
				profileScript = "use " + strconv.Quote(module) + " *\n"
			case pb.SetupShell_SETUP_SHELL_ELVISH:
				profileScript = "fn fixture {|@words| edit:complex-candidate completion }\nset edit:completion:arg-completer[lmx] = $fixture~\nset edit:completion:arg-completer[leapmux] = $fixture~\n"
			default:
				t.Fatalf("unsupported verification fixture for %s", test.family)
			}
			require.NoError(t, os.WriteFile(profile, []byte(profileScript), 0o600))
			target := shellVerification{
				path:    []string{account.Home, "/usr/bin", "/bin"},
				winners: map[string]string{},
				profile: &shellProfile{
					installation: &pb.SetupShellInstallation{
						Shell: test.family, Executable: executable, InteractiveProfile: profile, ProfileResolved: true,
					},
					scriptDir: account.Home,
				},
			}
			for _, spelling := range []string{"lmx", "leapmux"} {
				winner := filepath.Join(account.Home, spelling)
				testutil.WriteExecutable(t, winner, "#!/bin/sh\nexit 0\n")
				target.winners[spelling] = winner
			}
			for _, spelling := range []string{"lmx", "leapmux"} {
				require.NoError(t, verifySpelling(t.Context(), host, account, target, spelling), spelling)
			}
		})
	}
}
