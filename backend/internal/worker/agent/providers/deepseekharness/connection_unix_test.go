//go:build unix

package deepseekharness

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir/agentdirtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const dshProbeHelperEnv = "LEAPMUX_TEST_DSH_PROBE_SCENARIO"

func TestHelperProcessDeepSeekHarnessProbe(t *testing.T) {
	scenario := os.Getenv(dshProbeHelperEnv)
	if scenario == "" {
		return
	}
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			u, err := url.Parse(server.URL)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			digest := sha256.Sum256([]byte(u.Host))
			http.SetCookie(w, &http.Cookie{
				Name:     "dsh-auth-" + base64.RawURLEncoding.EncodeToString(digest[:]),
				Value:    "private-session",
				Path:     "/",
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
				MaxAge:   100,
			})
			w.Header().Set("Location", "./")
			w.WriteHeader(http.StatusSeeOther)
		case "/api/models/catalog", "/api/permissionPresets/catalog":
			var req struct {
				ID string `json:"rpcId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			var value string
			if r.URL.Path == "/api/permissionPresets/catalog" {
				value = `{"presets":[]}`
			} else {
				switch scenario {
				case "signed-in":
					value = `{"default":{"provider":"deepseek","model":"deepseek-chat"},"groups":[{"id":"deepseek","name":"DeepSeek","models":[{"id":"deepseek-chat","name":"DeepSeek Chat"}]}],"routableProviders":["deepseek"]}`
				case "signed-out":
					value = `{"groups":[],"routableProviders":[]}`
				case "malformed":
					value = `{"groups":7}`
				default:
					value = `{}`
				}
			}
			_, _ = fmt.Fprintf(w, `{"type":"server-response","rpcId":%q,"result":{"ok":true,"value":%s}}`, req.ID, value)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	_, _ = fmt.Fprintf(os.Stdout, "dsh web: %s/?token=%s\n", server.URL, testToken)
	// Wait until stdin closes (the probe stops the process).
	buf := make([]byte, 1)
	for {
		if _, err := os.Stdin.Read(buf); err != nil {
			break
		}
	}
	os.Exit(0)
}

func TestDeepSeekHarnessProbeCatalogSignIn(t *testing.T) {
	for _, tc := range []struct {
		scenario   string
		wantSignIn leapmuxv1.AgentSignInState
		wantErr    bool
	}{
		{scenario: "signed-in", wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN},
		{scenario: "signed-out", wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT, wantErr: true},
		{scenario: "malformed", wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, wantErr: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
				Binary:    "dsh",
				HelperRun: "TestHelperProcessDeepSeekHarnessProbe",
				WantEnv:   dshProbeHelperEnv,
				Env:       []string{dshProbeHelperEnv + "=" + tc.scenario},
			})
			probe, err := ProbeCatalog(testutil.WallClockContext(t), agent.Options{
				AgentID:        "dsh-probe-" + tc.scenario,
				WorkingDir:     t.TempDir(),
				HomeDir:        t.TempDir(),
				Shell:          "/bin/sh",
				StartupTimeout: 30 * time.Second,
				APITimeout:     10 * time.Second,
				AgentDirs:      agentdirtest.NewDirs(t, []agentdir.Spec{*Registration().AgentDir}),
			}, agent.NewProbeProviderServices())
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.NotEmpty(t, probe.OptionGroups)
			}
			assert.Equal(t, tc.wantSignIn, probe.SignIn)
		})
	}
}
