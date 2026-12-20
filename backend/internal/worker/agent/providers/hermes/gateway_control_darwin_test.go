package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func launchAgentTestOutput(home, domain string, args []string, pid int) string {
	return fmt.Sprintf("%s/%s = {\n\tpath = %s\n\tstate = running\n\tprogram = /usr/bin/osascript\n\targuments = {\n\t\t%s\n\t}\n\tenvironment = {\n\t\tHERMES_HOME => %s\n\t\tHERMES_SUPERVISED_CHILD => 1\n\t}\n\tpid = %d\n\tkeepalive = {\n\t\tsuccessful exit = false\n\t}\n}", domain, launchAgentKey, launchAgentPath(home), strings.Join(args, "\n\t\t"), home, pid)
}

func matchLaunchAgentFixture(raw, domain, home string, args []string) (int, bool) {
	job, ok := parseLoadedLaunchAgent(raw, domain+"/"+launchAgentKey)
	if !ok {
		return 0, false
	}
	return job.match(domain, home, launchAgentDefinition{
		ProgramArguments:     args,
		EnvironmentVariables: map[string]string{"HERMES_HOME": home, "HERMES_SUPERVISED_CHILD": "1"},
	})
}

func TestGatewaySupervisor(t *testing.T) {
	t.Parallel()
	home := "/Users/test/.hermes"
	args := stockLaunchAgent(home)
	raw := launchAgentTestOutput(home, "gui/501", args, 125)
	pid, ok := matchLaunchAgentFixture(raw, "gui/501", home, args)
	require.True(t, ok)
	assert.Equal(t, 125, pid)
	for _, part := range []string{"successful exit = false", "HERMES_HOME =>", "--external-supervisor", "ai.hermes.gateway.plist", "state = running"} {
		_, ok := matchLaunchAgentFixture(strings.ReplaceAll(raw, part, "unknown"), "gui/501", home, args)
		assert.False(t, ok, part)
	}
	for _, conflict := range []string{"program = /bin/sh", "state = stopped", "path = /different", "keepalive = {\n\t\tsuccessful exit = true\n\t}", "environment = {\n\t\tHERMES_HOME => /different\n\t}", "arguments = {\n\t\t--replace\n\t}"} {
		_, ok := matchLaunchAgentFixture(strings.TrimSuffix(raw, "}")+"\t"+conflict+"\n}", "gui/501", home, args)
		assert.False(t, ok, conflict)
	}
}

func TestGatewaySupervisorInheritedEnvironment(t *testing.T) {
	t.Parallel()
	home := "/Users/test/.hermes"
	args := stockLaunchAgent(home)
	text := "gui/501/ai.hermes.gateway = {\n\tpath = " + launchAgentPath(home) + "\n\tstate = running\n\tprogram = /usr/bin/osascript\n\targuments = {\n\t\t" + strings.Join(args, "\n\t\t") + "\n\t}\n\tinherited environment = {\n\t\tHERMES_HOME => " + home + "\n\t}\n\tenvironment = {\n\t\tHERMES_SUPERVISED_CHILD => 1\n\t}\n\tpid = 125\n\tkeepalive = {\n\t\tsuccessful exit = false\n\t}\n}"
	_, ok := matchLaunchAgentFixture(text, "gui/501", home, args)
	assert.False(t, ok)
}

// The pinned generator emits a JXA wrapper around the gateway and timestamp
// logger. This fixture specifies the loaded argv without calling our verifier's
// expected-argv builder.
func pinnedLaunchAgentFixture(home string) []string {
	script := fmt.Sprintf(`ObjC.import("stdlib"); const status=$.system("exec %[1]s/hermes-agent/.hermes/bin/hermes --run-module hermes_cli.stderr_timestamp --error-log %[1]s/logs/gateway.error.log -- %[1]s/hermes-agent/.hermes/bin/hermes gateway run --external-supervisor >> %[1]s/logs/gateway.log 2>> %[1]s/logs/gateway.error.log"); const signal=status & 127; $.exit(status === -1 ? 1 : signal === 0 ? (status >> 8) & 255 : 128 + signal);`, home)
	return []string{"/usr/bin/osascript", "-l", "JavaScript", "-e", script}
}

func pinnedQuotedLaunchAgentFixture(home string) []string {
	script := fmt.Sprintf(`ObjC.import("stdlib"); const status=$.system("exec '%[1]s/hermes-agent/.hermes/bin/hermes' --run-module hermes_cli.stderr_timestamp --error-log '%[1]s/logs/gateway.error.log' -- '%[1]s/hermes-agent/.hermes/bin/hermes' gateway run --external-supervisor >> '%[1]s/logs/gateway.log' 2>> '%[1]s/logs/gateway.error.log'"); const signal=status & 127; $.exit(status === -1 ? 1 : signal === 0 ? (status >> 8) & 255 : 128 + signal);`, home)
	return []string{"/usr/bin/osascript", "-l", "JavaScript", "-e", script}
}

func TestGatewayStockLaunchAgent(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"stock", "changed launcher", "quoted path", "unquoted path", "temporary", "group writable", "other writable", "no respawn", "null plist policy", "conflicting plist program", "configured account", "configured root", "ambiguous", "failed domains", "unrelated child"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			baseHome, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			if scenario == "quoted path" || scenario == "unquoted path" {
				baseHome = filepath.Join(baseHome, "Account's $data & é")
			}
			home := filepath.Join(baseHome, ".hermes")
			root := filepath.Join(home, "hermes-agent")
			launcher := filepath.Join(root, ".hermes/bin/hermes")
			require.NoError(t, os.MkdirAll(filepath.Dir(launcher), 0700))
			writeLauncher := func(version string) {
				interpreter := filepath.Join(t.TempDir(), version)
				testutil.WriteExecutable(t, interpreter, "#!/bin/sh\nexit 1\n")
				data := stockSystemdLauncherFixture(t, "/fixture/checkout", hermesShellQuote(interpreter))
				testutil.WriteExecutable(t, launcher, strings.ReplaceAll(string(data), launcherRootLiteral("/fixture/checkout"), launcherRootLiteral(root)))
			}
			writeLauncher("python3")
			path := launchAgentPath(home)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
			permission := os.FileMode(0644)
			switch scenario {
			case "group writable":
				permission = 0664
			case "other writable":
				permission = 0646
			}
			require.NoError(t, os.WriteFile(path, []byte("disposable plist"), 0644))
			require.NoError(t, os.Chmod(path, permission))
			op, fixture := newOperatorFixture(t)
			fixture.home, fixture.supervisor, fixture.uid = home, "launchd", uint32(os.Geteuid())
			args := pinnedLaunchAgentFixture(home)
			if scenario == "quoted path" {
				args = pinnedQuotedLaunchAgentFixture(strings.NewReplacer("\x27", "\x27\\\"\x27\\\"\x27", "é", "\\u00e9").Replace(home))
			}
			gui, user := fmt.Sprintf("gui/%d", fixture.uid), fmt.Sprintf("user/%d", fixture.uid)
			job := map[string]any{
				"Label": launchAgentKey, "WorkingDirectory": home, "ProgramArguments": args,
				"EnvironmentVariables":   map[string]string{"HERMES_HOME": home, "HERMES_SUPERVISED_CHILD": "1"},
				"KeepAlive":              map[string]bool{"SuccessfulExit": false},
				"LimitLoadToSessionType": []string{"Aqua", "Background"}, "RunAtLoad": true,
				"ThrottleInterval": 30, "ExitTimeOut": 60,
				"StandardOutPath": filepath.Join(home, "logs/gateway.log"), "StandardErrorPath": filepath.Join(home, "logs/gateway.error.log"),
			}
			switch scenario {
			case "null plist policy":
				job["KeepAlive"] = map[string]any{"SuccessfulExit": nil}
			case "conflicting plist program":
				job["Program"] = "/bin/sh"
			case "configured account":
				job["UserName"] = "someone"
			case "configured root":
				job["RootDirectory"] = "/other"
			}
			var printed []string
			var parents []int
			r := launchAgentReader{
				plistJSON: func(_ context.Context, data []byte) ([]byte, error) {
					assert.Equal(t, "disposable plist", string(data))
					return json.Marshal(job)
				},
				printJob: func(_ context.Context, target string) ([]byte, error) {
					printed = append(printed, target)
					// A domain-independent list could report a PID, but it
					// cannot prove the loaded job or KeepAlive policy.
					if scenario == "failed domains" {
						if target == gui+"/"+launchAgentKey || target == user+"/"+launchAgentKey {
							return nil, errors.New("domain print unavailable")
						}
						return []byte("125 0 ai.hermes.gateway"), nil
					}
					domain := strings.TrimSuffix(target, "/"+launchAgentKey)
					pid := 121 + fixture.signals
					if scenario == "ambiguous" && domain == user {
						pid = 175
					}
					text := launchAgentTestOutput(home, domain, args, pid)
					switch scenario {
					case "temporary":
						text = strings.Replace(text, path, "/tmp/temporary.plist", 1)
					case "no respawn":
						text = strings.Replace(text, "successful exit = false", "successful exit = true", 1)
					}
					return []byte(text), nil
				},
				parent: func(pid int, uid uint32) (int, error) {
					assert.Equal(t, fixture.uid, uid)
					parents = append(parents, pid)
					if scenario == "unrelated child" {
						return pid + 1, nil
					}
					return pid - 1, nil
				},
			}
			op.service = r.binding
			review, submit := newGatewayRPCFixture(t, baseHome, op)
			receipt := review()
			probes := []string{gui + "/" + launchAgentKey, user + "/" + launchAgentKey}
			assert.Zero(t, fixture.signals)
			switch scenario {
			case "changed launcher":
				require.NotNil(t, receipt.GetReviewed())
				writeLauncher("python3.14")
				assert.Equal(t, leapmuxv1.GatewayRestartOutcome_GATEWAY_RESTART_OUTCOME_STALE, submit(receipt.GetReviewed().GetReviewId()))
				assert.Zero(t, fixture.signals)
			case "stock", "quoted path":
				require.NotNil(t, receipt.GetReviewed())
				require.NotEmpty(t, receipt.GetReviewed().GetReviewId())
				assert.NotEmpty(t, receipt.GetReviewed().GetInstanceKey())
				assert.False(t, receipt.GetReviewed().GetHasSharedCleanup())
				assert.Equal(t, probes, printed)
				assert.Equal(t, []int{123, 122}, parents)
				require.Equal(t, leapmuxv1.GatewayRestartOutcome_GATEWAY_RESTART_OUTCOME_READY, submit(receipt.GetReviewed().GetReviewId()))
				assert.Equal(t, 1, fixture.signals)
				assert.Equal(t, []int{123, 122, 123, 122, 123, 122, 124, 123}, parents)
				assert.Equal(t, slices.Repeat(probes, 4), printed)
			default:
				require.Equal(t, leapmuxv1.GatewayReviewRefusal_GATEWAY_REVIEW_REFUSAL_UNSUPPORTED, receipt.GetRefusal())
				assert.Empty(t, receipt.GetReviewed().GetReviewId())
				assert.Empty(t, receipt.GetReviewed().GetInstanceKey())
				assert.Zero(t, fixture.signals)
				switch scenario {
				case "temporary", "no respawn":
					assert.Equal(t, probes[:1], printed)
				case "ambiguous", "unrelated child", "failed domains":
					assert.Equal(t, probes, printed)
				default:
					assert.Empty(t, printed)
				}
			}
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, "disposable plist", string(data))
		})
	}
}
