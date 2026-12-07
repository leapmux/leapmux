//go:build setup_e2e && !windows

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	desktop "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/sessioncookie"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNativeSetupInvitationSharesTheCLIAccount(t *testing.T) {
	cli := os.Getenv("LEAPMUX_NATIVE_SETUP_FIXTURE_BINARY")
	if cli == "" {
		t.Skip("an explicit setup_e2e CLI binary is required")
	}
	for _, test := range []string{"terminal first", "desktop first", "configured in desktop"} {
		t.Run(test, func(t *testing.T) {
			inheritedOverride := t.TempDir()
			t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", inheritedOverride)
			home, source := newNativeSetupFixtureAccount(t)
			t.Setenv("CI", "")
			t.Setenv("LEAPMUX_CONTROL_SOCK", "")
			t.Setenv("LEAPMUX_CONTROL_NO_PROMPT", "")
			t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "")
			identity := newFakeLocalWorkerHub(t, "owner", "session")
			login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/oauth/device-authorization":
					_, _ = fmt.Fprint(w, `{"device_code":"fixture","user_code":"TEST","verification_uri":"https://example.test/authorize","expires_in":60,"interval":1}`)
				case "/oauth/token":
					_, _ = fmt.Fprint(w, `{"access_token":"lmx_a_at_fixture","refresh_token":"lmx_a_rt_fixture","expires_in":3600,"user_id":"owner","username":"owner"}`)
				case "/oauth/revoke":
					w.WriteHeader(http.StatusOK)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(login.Close)
			newDesktop := func() *App {
				proxy := mustNewProxy(t, identity.URL)
				proxy.jar.SetCookies(proxy.base, []*http.Cookie{{Name: sessioncookie.Name, Value: "session", Path: "/"}})
				return &App{ctx: t.Context(), setup: developertools.New(developertools.Config{CommandSource: source}), connection: &desktopConnection{ctx: t.Context(), proxy: proxy}}
			}
			app := newDesktop()
			// This must use the native dispatch table, including its request
			// ID and session checks, before reaching the shared invitation.
			claimWithID := func(app *App, id string, frameID uint64) bool {
				t.Helper()
				var out bytes.Buffer
				session := NewRPCSession(app, bytes.NewReader(nil), &out, nil)
				session.dispatch(t.Context(), &desktop.Request{
					Id: frameID, RequestId: id, ExpectedSessionBinding: nativeBinding(app.connection.proxy.jar),
					Method: &desktop.Request_ClaimSetupSuggestion{ClaimSetupSuggestion: &desktop.ClaimSetupSuggestionRequest{}},
				}, nil)
				frame, err := ReadFrame(&out)
				require.NoError(t, err)
				reply := frame.GetResponse()
				require.Empty(t, reply.GetError())
				require.NotNil(t, reply.GetClaimSetupSuggestion())
				return reply.GetClaimSetupSuggestion().GetClaimed()
			}
			claim := func(app *App) bool {
				return claimWithID(app, uuid.NewString(), 1)
			}
			terminalHint := func() bool {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, cli, "auth", "login", "--device-code", "--hub", login.URL)
				cmd.Dir = home
				// Isolate from ambient coding-agent harness markers so SuggestSetup sees an interactive terminal.
				var cleanEnv []string
				for _, kv := range os.Environ() {
					k, _, ok := strings.Cut(kv, "=")
					if !ok {
						continue
					}
					if k == "CI" || k == "LEAPMUX_CONTROL_SOCK" || k == "LEAPMUX_CONTROL_NO_PROMPT" || k == "LEAPMUX_CONTROL_TAB_TYPE" ||
						strings.HasPrefix(k, "ANTIGRAVITY_") || strings.HasPrefix(k, "CLAUDE") || strings.HasPrefix(k, "CODEX_") ||
						strings.HasPrefix(k, "CURSOR_") || strings.HasPrefix(k, "GEMINI_") || strings.HasPrefix(k, "OPENCODE") ||
						strings.HasPrefix(k, "KILO_") || strings.HasPrefix(k, "MIMOCODE") || strings.HasPrefix(k, "PI_") ||
						strings.HasPrefix(k, "GOOSE_") || strings.HasPrefix(k, "ZCODE_") || strings.HasPrefix(k, "CODEWHALE_") ||
						strings.HasPrefix(k, "DEEPSEEK_") || strings.HasPrefix(k, "KIMI_") || strings.HasPrefix(k, "QWEN_") ||
						strings.HasPrefix(k, "GROK_") || strings.HasPrefix(k, "KIRO_") || strings.HasPrefix(k, "AMP_") ||
						strings.HasPrefix(k, "CLINE_") || strings.HasPrefix(k, "REASONIX_") || strings.HasPrefix(k, "COPILOT_") {
						continue
					}
					cleanEnv = append(cleanEnv, kv)
				}
				cmd.Env = cleanEnv
				terminal, err := pty.Start(cmd)
				require.NoError(t, err)
				defer func() { assert.NoError(t, terminal.Close()) }()
				content, err := io.ReadAll(terminal)
				if err != nil {
					require.ErrorIs(t, err, syscall.EIO)
				}
				require.NoError(t, cmd.Wait(), "%s", content)
				unrelated, err := os.ReadDir(inheritedOverride)
				require.NoError(t, err)
				assert.Empty(t, unrelated)
				files, err := filepath.Glob(filepath.Join(home, "config", "leapmux", "control", "credentials", "*.json"))
				require.NoError(t, err)
				require.Len(t, files, 1)
				credential, err := os.ReadFile(files[0])
				require.NoError(t, err)
				assert.Contains(t, string(credential), "lmx_a_at_fixture")
				return bytes.Contains(content, []byte("Run leapmux setup"))
			}
			switch test {
			case "terminal first":
				require.True(t, terminalHint())
				assert.False(t, claim(app))
			case "desktop first":
				id := uuid.NewString()
				require.True(t, claimWithID(app, id, 1))
				require.True(t, claimWithID(app, id, 2), "retry after the first reply is lost")
				assert.False(t, claim(app))
				assert.False(t, terminalHint())
			case "configured in desktop":
				binding := nativeBinding(app.connection.proxy.jar)
				on := true
				reply, err := app.SetDeveloperTools(t.Context(), binding, &pb.SetDeveloperToolsRequest{
					Terminal: &on,
					Agents:   &on,
				})
				require.NoError(t, err)
				require.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, reply.GetStatus().GetAgents().GetState())
				assert.False(t, terminalHint())
				restarted := newDesktop()
				assert.False(t, claim(restarted))
			}
		})
	}
}
