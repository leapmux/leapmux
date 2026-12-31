//go:build !windows

package muse

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func installMuseTestHost(t *testing.T) {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	dir := t.TempDir()
	path := filepath.Join(dir, "muse")
	script := "#!/bin/sh\nexec '" + strings.ReplaceAll(executable, "'", "'\\''") + "' -test.run '^TestMuseNativeHostHelper$' -- \"$@\"\n"
	testutil.WriteExecutable(t, path, script)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The shared memory takes the place of the own memory of Muse Code, which is on by default. A
// profile that turns it on has no effect then.
func TestStart_TheOwnMemory(t *testing.T) {
	start := func(shared bool) agent.StartFunc {
		return func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			opts.SharedMemory = shared
			return Start(ctx, opts, sink)
		}
	}
	t.Run("with the shared memory", func(t *testing.T) {
		agenttest.RequireLaunchPins(t, agenttest.LaunchProbe{Binary: "muse", Start: start(true), Pins: []string{ownMemoryOff, "MUSE_NO_AUTO_UPDATE=1"}})
	})
	t.Run("without it", func(t *testing.T) {
		name, _, _ := strings.Cut(ownMemoryOff, "=")
		t.Setenv(name, "of-the-user")
		runs := agenttest.RunLaunch(t, agenttest.LaunchProbe{Binary: "muse", Start: start(false)})
		require.Len(t, runs, 1)
		assert.Equal(t, []string{"of-the-user"}, runs[0].Values(name))
	})
}

func TestMuseInitializationInstallsTransportBeforeCallbacks(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(testutil.WallClockContext(t), executable, "-test.run=^TestMuseInitializationProbe$")
	cmd.Env = append(os.Environ(), "LEAPMUX_MUSE_INITIALIZATION_PROBE=1")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
	assert.Contains(t, string(output), "PASS")
}

func TestMuseInitializationProbe(t *testing.T) {
	if os.Getenv("LEAPMUX_MUSE_INITIALIZATION_PROBE") != "1" {
		return
	}
	installMuseTestHost(t)
	t.Setenv("LEAPMUX_MUSE_NATIVE_HOST", "early-control")
	sink := &agenttest.Sink{}
	started, err := Start(testutil.WallClockContext(t), agent.Options{AgentID: "native-probe", WorkingDir: t.TempDir(), Shell: "/bin/sh"}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	started.Stop()
	require.NoError(t, started.Wait())
}

func TestMuseProcessCloseRetainsPartialOutput(t *testing.T) {
	installMuseTestHost(t)
	t.Setenv("LEAPMUX_MUSE_NATIVE_HOST", "close-turn")
	sink := &agenttest.Sink{}
	started, err := Start(testutil.WallClockContext(t), agent.Options{AgentID: "native-probe", WorkingDir: t.TempDir(), Shell: "/bin/sh"}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	require.NoError(t, agenttest.SendInput(started, "run", nil))
	require.NoError(t, started.Wait())
	var partials []string
	for _, message := range sink.Messages() {
		if _, text, ended, ok := agenttest.DecodeAssembledMessage(message.Content); ok {
			partials = append(partials, text)
			assert.Equal(t, agent.MessageCompletionError, ended)
			assert.Equal(t, "native-session", message.AgentSessionID)
		}
	}
	assert.Equal(t, []string{"native partial"}, partials)
}

// An untrusted startup settles before session/start replies, so its notice is in the
// transcript before Start returns, ahead of the first prompt.
func TestMuseStartStatesTheWithheldMCPServersBeforeItReturns(t *testing.T) {
	installMuseTestHost(t)
	t.Setenv("LEAPMUX_MUSE_NATIVE_HOST", "mcp-withheld")
	sink := &agenttest.Sink{}
	started, err := Start(testutil.WallClockContext(t), agent.Options{AgentID: "native-mcp-notice", WorkingDir: t.TempDir(), Shell: "/bin/sh"}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	assert.Equal(t, []map[string]any{statusNotice("MCP startup withheld 2 servers: workspace is untrusted.")}, sink.LeapMuxNotifications())
	started.Stop()
	require.NoError(t, started.Wait())
	assert.Len(t, sink.LeapMuxNotifications(), 1, "the stop writes no second notice")
}

func TestMuseStartLoadsLiveSkillsInBackground(t *testing.T) {
	installMuseTestHost(t)
	t.Setenv("LEAPMUX_MUSE_NATIVE_HOST", "skills-catalog")
	sink := &agenttest.Sink{}
	started, err := Start(testutil.WallClockContext(t), agent.Options{AgentID: "native-skills", WorkingDir: t.TempDir(), Shell: "/bin/sh"}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	defer func() {
		started.Stop()
		require.NoError(t, started.Wait())
	}()

	catalog, ok := started.(agent.LiveCommandCatalog)
	require.True(t, ok)
	require.Eventually(t, func() bool {
		entries, ready, _ := catalog.LiveCommands(context.Background())
		return ready && len(entries) == 1 && entries[0].Name == "review"
	}, 2*time.Second, 10*time.Millisecond)
	assert.NotEmpty(t, sink.CommandUpdates())
}

// A managed policy that withholds :auto-review breaks no start: a stored Auto-review starts
// on the default mode, on :ask-me, and the permission group offers no Auto-review.
func TestMuseStartFallsBackFromAWithheldAutoReview(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want string
	}{
		{mode: "profiles-offered", want: museModeAutoReview},
		{mode: "auto-review-withheld", want: contracts.MuseApprovalModeOnRequest},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			installMuseTestHost(t)
			t.Setenv("LEAPMUX_MUSE_NATIVE_HOST", tc.mode)
			sink := &agenttest.Sink{}
			opts := agent.Options{AgentID: "native-profile", WorkingDir: t.TempDir(), Shell: "/bin/sh", Options: optionmap.Map{agent.OptionIDPermissionMode: museModeAutoReview}}
			started, err := Start(testutil.WallClockContext(t), opts, agent.NewProviderServices(sink))
			require.NoError(t, err)
			assert.Equal(t, tc.want, started.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode])
			group := optionids.GroupByID(started.OptionGroups(), agent.OptionIDPermissionMode)
			require.NotNil(t, group)
			offered := slices.ContainsFunc(group.GetOptions(), func(option *leapmuxv1.AvailableOption) bool { return option.GetId() == museModeAutoReview })
			assert.Equal(t, tc.want == museModeAutoReview, offered)
			started.Stop()
			require.NoError(t, started.Wait())
		})
	}
}

// A refused selection of the profile of the mode fails no start. The session keeps its own
// profile, which the permission mode then reports.
func TestMuseStartKeepsASessionWhoseProfileSelectionFails(t *testing.T) {
	installMuseTestHost(t)
	t.Setenv("LEAPMUX_MUSE_NATIVE_HOST", "refuse-profile")
	sink := &agenttest.Sink{}
	opts := agent.Options{AgentID: "native-profile-refusal", WorkingDir: t.TempDir(), Shell: "/bin/sh", Options: optionmap.Map{agent.OptionIDPermissionMode: contracts.MuseApprovalModeOnRequest}}
	started, err := Start(testutil.WallClockContext(t), opts, agent.NewProviderServices(sink))
	require.NoError(t, err)
	assert.Equal(t, museModeAutoReview, started.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode], "the mode reports the profile that runs")
	started.Stop()
	require.NoError(t, started.Wait())
}

func TestStoredSessionPickerRejectsInvalidRequiredDates(t *testing.T) {
	installMuseTestHost(t)
	t.Setenv("LEAPMUX_MUSE_NATIVE_HOST", "session-list")
	for _, field := range []string{"createdAt", "updatedAt", "lastActivityAt"} {
		t.Run(field, func(t *testing.T) {
			t.Setenv("LEAPMUX_MUSE_NATIVE_LIST_INVALID_DATE", field)
			_, err := storedSessions(testutil.WallClockContext(t), agent.StoredSessionQuery{WorkingDir: t.TempDir(), Shell: "/bin/sh"}, nil)
			require.Error(t, err)
		})
	}
}

func TestMuseStartPreservesNativeRefusalAndOwnedCleanupFailures(t *testing.T) {
	for _, tc := range []struct {
		label  string
		mode   string
		resume string
		cause  string
	}{
		{label: "session start", mode: "refuse-session-open", cause: "The native session cannot open"},
		{label: "session resume", mode: "refuse-session-open", resume: "stored-session", cause: "The native session cannot open"},
		{label: "model catalog", mode: "refuse-model-catalog", cause: "The native model catalog is unavailable"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			installMuseTestHost(t)
			t.Setenv("LEAPMUX_MUSE_NATIVE_HOST", tc.mode)
			t.Setenv("LEAPMUX_MUSE_NATIVE_CLOSE_CODE", "7")
			closed := filepath.Join(t.TempDir(), "owned-host-close.txt")
			t.Setenv("LEAPMUX_MUSE_NATIVE_CLOSE_RECORD", closed)
			sink := &agenttest.Sink{}
			started, err := Start(testutil.WallClockContext(t), agent.Options{AgentID: "native-refusal", WorkingDir: t.TempDir(), Shell: "/bin/sh", Session: agent.ResumeSession(tc.resume)}, agent.NewProviderServices(sink))
			require.Nil(t, started)
			require.ErrorContains(t, err, tc.cause)
			var refusal *providerkit.JSONRPCResponseError
			if assert.ErrorAs(t, err, &refusal) {
				assert.Equal(t, -32000, refusal.Code)
				assert.Equal(t, tc.cause, refusal.Message)
			}
			var nativeExit *exec.ExitError
			if assert.ErrorAs(t, err, &nativeExit) {
				assert.Equal(t, 7, nativeExit.ExitCode())
			}
			if tc.resume != "" {
				assert.ErrorContains(t, err, `could not resume session "stored-session"`)
			}
			raw, readErr := os.ReadFile(closed)
			require.NoError(t, readErr)
			assert.Equal(t, "7", string(raw))
		})
	}
}

func TestMuseNativeHostHelper(t *testing.T) {
	mode := os.Getenv("LEAPMUX_MUSE_NATIVE_HOST")
	if mode == "" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	var initializeID json.RawMessage
	write := func(value any) {
		raw, err := json.Marshal(value)
		if err != nil {
			os.Exit(2)
		}
		fmt.Println(string(raw))
	}
	reply := func(id json.RawMessage, result any) {
		write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			os.Exit(3)
		}
		switch request.Method {
		case methodInitialize:
			if mode == "early-control" {
				initializeID = request.ID
				write(map[string]any{"jsonrpc": "2.0", "id": "early", "method": "userInput/request", "params": map[string]any{"sessionId": "not-open", "userInputId": "early"}})
				continue
			}
			reply(request.ID, map[string]any{"serverInfo": map[string]any{"name": "muse", "version": "test"}, "schema": map[string]any{"version": 1, "fingerprint": "sha256:" + strings.Repeat("0", 64)}})
		case "":
			if string(request.ID) == `"early"` && initializeID != nil {
				reply(initializeID, map[string]any{"serverInfo": map[string]any{"name": "muse", "version": "test"}, "schema": map[string]any{"version": 1, "fingerprint": "sha256:" + strings.Repeat("0", 64)}})
			}
		case methodInitialized:
		case methodSessionStart, methodSessionResume:
			if mode == "refuse-session-open" {
				write(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32000, "message": "The native session cannot open"}})
				continue
			}
			profile, _ := request.Params["permissionProfile"].(string)
			if profile == "" {
				profile = museProfileAskMe
			}
			if mode == "refuse-profile" {
				// The session runs the profile that the Muse settings chose, as a resumed session can.
				profile = museProfileAutoReview
			}
			session := map[string]any{"sessionId": "native-session", "activeTurnId": nil, "modelId": nil, "permissionState": map[string]any{"profileId": profile}}
			if approval, _ := request.Params["approvalMode"].(string); approval != "" {
				session["approvalMode"] = map[string]any{"mode": approval}
			}
			reply(request.ID, map[string]any{"session": session, "viewCursor": "zero"})
		case methodProfileList:
			profiles := museProfileListReply
			if mode == "auto-review-withheld" {
				profiles = strings.Replace(profiles, `{"available": true, "description": "Same access as Ask me`, `{"available": false, "unavailableReasons": ["managedExcluded"], "description": "Same access as Ask me`, 1)
			}
			reply(request.ID, json.RawMessage(profiles))
		case methodSetProfile:
			if mode == "refuse-profile" {
				write(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32030, "message": "command rejected: the profile is unavailable"}})
				continue
			}
			reply(request.ID, map[string]any{"commandId": request.Params["commandId"], "status": "accepted", "applyOutcome": "completed", "permissionState": map[string]any{"profileId": request.Params["profileId"]}})
		case methodMCPStartupNotices:
			result := json.RawMessage(museMCPQuietReply)
			if mode == "mcp-withheld" {
				result = json.RawMessage(museMCPWithheldReply)
			}
			reply(request.ID, result)
		case methodModelList:
			if mode == "refuse-model-catalog" {
				write(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32000, "message": "The native model catalog is unavailable"}})
				continue
			}
			if mode == "probe-signed-in" {
				reply(request.ID, map[string]any{"models": []any{map[string]any{"modelId": "muse-1", "displayLabel": "Muse 1", "isDefault": true}}})
				continue
			}
			reply(request.ID, map[string]any{"models": []any{}})
		case methodAccountRead:
			switch mode {
			case "probe-signed-in":
				reply(request.ID, map[string]any{"account": map[string]any{"accountId": "acct-1", "email": "ada@example.com"}})
			case "probe-signed-out":
				reply(request.ID, map[string]any{"state": "loggedOut", "credentialRequired": true})
			case "probe-malformed-account":
				reply(request.ID, "not-an-object")
			default:
				reply(request.ID, map[string]any{})
			}
		case methodSessionList:
			session := map[string]any{"sessionId": "native-session", "kind": "root", "modelId": nil, "activeTurnId": nil, "createdAt": "2026-10-08T00:00:00Z", "updatedAt": "2026-10-08T00:00:01Z", "lastActivityAt": "2026-10-08T00:00:01Z"}
			if field := os.Getenv("LEAPMUX_MUSE_NATIVE_LIST_INVALID_DATE"); field != "" {
				session[field] = "invalid-native-date"
			}
			reply(request.ID, map[string]any{"sessions": []any{session}, "nextCursor": nil})
		case museMethodSkillList:
			if mode == "skills-catalog" {
				reply(request.ID, map[string]any{"skills": []any{
					map[string]any{"name": "review", "description": "Review code", "path": "/repo/.muse/skills/review/SKILL.md", "scope": "project", "enabled": true},
				}})
				continue
			}
			write(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})
		case methodTurnStart:
			reply(request.ID, map[string]any{"commandId": request.Params["commandId"], "status": "accepted", "turnId": "native-turn", "disposition": "started"})
			write(map[string]any{"jsonrpc": "2.0", "method": "item/started", "params": map[string]any{"sessionId": "native-session", "viewCursor": "one", "item": map[string]any{"itemId": "native-text", "kind": "agentMessage", "turnId": "native-turn", "revision": 1, "status": "inProgress"}}})
			write(map[string]any{"jsonrpc": "2.0", "method": "item/delta", "params": map[string]any{"sessionId": "native-session", "viewCursor": "two", "itemId": "native-text", "delta": "native partial"}})
			os.Exit(0)
		default:
			os.Exit(4)
		}
	}
	closeCode := 0
	if value := os.Getenv("LEAPMUX_MUSE_NATIVE_CLOSE_CODE"); value != "" {
		var err error
		closeCode, err = strconv.Atoi(value)
		if err != nil {
			os.Exit(5)
		}
	}
	if path := os.Getenv("LEAPMUX_MUSE_NATIVE_CLOSE_RECORD"); path != "" {
		if os.WriteFile(path, []byte(strconv.Itoa(closeCode)), 0o600) != nil {
			os.Exit(6)
		}
	}
	os.Exit(closeCode)
}
