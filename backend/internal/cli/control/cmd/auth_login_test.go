//go:build !windows

package cmd

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/clitest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthLoginSetupHintSharesTheAccountInvitation(t *testing.T) {
	isolateCLIEnv(t)
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth/device-authorization":
			_, _ = fmt.Fprint(w, `{"device_code":"fixture","user_code":"TEST","verification_uri":"https://example.test/authorize","expires_in":60,"interval":1}`)
		case "/oauth/token":
			_, _ = fmt.Fprint(w, `{"access_token":"lmx_a_at_fixture","refresh_token":"lmx_a_rt_fixture","expires_in":3600,"user_id":"user","username":"fixture"}`)
		case "/oauth/revoke":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	for _, claimed := range []bool{false, true} {
		t.Run(fmt.Sprint("already claimed ", claimed), func(t *testing.T) {
			f := clitest.NewSetupTerminal(t)
			if claimed {
				won, err := f.Host.PresentCLISuggestion(f.Context, func() error { return nil })
				require.NoError(t, err)
				require.True(t, won)
			}
			for i := range 2 {
				code, text := f.Run(t, func() int {
					return cli.Execute(f.Context, NewCommand(), []string{"auth", "login", "--device-code", "--hub", srv.URL}, f.Terminal, f.Terminal, f.Terminal)
				})

				require.Equal(t, 0, code, text)
				if i == 0 && !claimed {
					assert.Contains(t, text, "Run leapmux setup")
				} else {
					assert.NotContains(t, text, "Run leapmux setup")
				}
			}
			won, err := f.Host.PresentCLISuggestion(f.Context, func() error { return nil })
			require.NoError(t, err)
			assert.False(t, won)
		})
	}
}

// --with-token refuses a terminal on standard input, so that the token never
// echoes on the screen and the command never waits for input that nobody
// pipes in.
func TestAuthLoginWithTokenRefusesATerminal(t *testing.T) {
	isolateCLIEnv(t)
	f := clitest.NewSetupTerminal(t)
	code, text := f.Run(t, func() int {
		return cli.Execute(f.Context, NewCommand(), []string{"auth", "login", "--with-token", "--hub", "https://hub.example.test"}, f.Terminal, f.Terminal, f.Terminal)
	})
	assert.Equal(t, cli.ExitUsage, code, text)
	assert.Contains(t, text, "--with-token reads the token from standard input, which is a terminal")
}
