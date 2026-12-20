package hermes

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const gatewayIdentityFixture = `{"protocol":1,"kind":"hermes-gateway","pid":123,"hermes_home":"/account/.hermes","launch_supervisor":"systemd","supervisor":"systemd","instance_id":"1234567890abcdef1234567890abcdef","state":"ready","runtime_protocol":1,"authority_epoch":2,"api_origin":"http://127.0.0.1:5432","capabilities":["session-authority-v1"],"served_profiles":[{"profile_id":"/account/.hermes","home":"/account/.hermes"}]}`

func TestGatewayControl(t *testing.T) {
	t.Parallel()
	peer := controlPeer{pid: 123}
	id, err := readGatewayIdentity([]byte(gatewayIdentityFixture), peer, "/account/.hermes")
	require.NoError(t, err)
	assert.Equal(t, "default", id.profiles[0].Label)
	for _, pair := range [][2]string{{"1234567890abcdef1234567890abcdef", "bad"}, {"127.0.0.1", "external"}, {"ready", "draining"}, {"session-authority-v1", "missing"}, {`"pid":123`, `"pid":9`}, {`"protocol":1`, `"protocol":1,"sessions_only":true`}, {`"authority_epoch":2`, `"authority_epoch":0`}, {`"pid":123`, `"pid":0,"pid":123`}} {
		_, err := readGatewayIdentity([]byte(strings.Replace(gatewayIdentityFixture, pair[0], pair[1], 1)), peer, "/account/.hermes")
		assert.Error(t, err)
	}
	for _, raw := range []string{`{}`, `{"pid":123,"active_agents":0}`, `{"pid":123,"active_agents":0,"active_work":null}`, `{"pid":123,"active_agents":-1,"active_work":[]}`, `{"pid":123,"active_agents":0,"profile":"only","active_work":[]}`, `{"pid":12,"active_agents":0,"active_work":[]}`} {
		_, err := readGatewayActivity([]byte(raw), peer)
		assert.Error(t, err)
	}
	busy, err := readGatewayActivity([]byte(`{"pid":123,"active_agents":0,"active_work":[{}]}`), peer)
	require.NoError(t, err)
	assert.True(t, busy)
}

func TestGatewayControlFraming(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"valid":           "{\"protocol\":1,\"id\":1,\"ok\":true,\"result\":{}}\n",
		"wrong id":        "{\"protocol\":1,\"id\":3,\"ok\":true,\"result\":{}}\n",
		"wrong id casing": "{\"protocol\":1,\"id\":3,\"ID\":1,\"ok\":true,\"result\":{}}\n",
		"no newline":      "{\"protocol\":1,\"id\":1,\"ok\":true,\"result\":{}}",
		"truncated":       "{\"protocol\":1,\n",
		"wrong type":      "{\"protocol\":true,\"id\":1,\"ok\":true,\"result\":{}}\n",
		"oversized":       strings.Repeat(" ", maxGatewayReply) + "{}\n",
		"cancelled":       "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan struct{})
			dial := gatewayControl(func(context.Context, string) (net.Conn, controlPeer, error) {
				client, server := net.Pipe()
				go func() {
					defer close(done)
					defer func() { _ = server.Close() }()
					var request map[string]any
					if err := json.NewDecoder(server).Decode(&request); err != nil {
						t.Error(err)
						return
					}
					assert.Equal(t, map[string]any{"protocol": float64(1), "verb": "active-work", "id": float64(1)}, request)
					if name == "cancelled" {
						cancel()
						return
					}
					_, _ = io.WriteString(server, body)
				}()
				return client, controlPeer{pid: 123}, nil
			})
			result, _, err := dial.query(ctx, "/fixture", "active-work", time.Minute)
			<-done
			if name == "valid" {
				require.NoError(t, err)
				assert.JSONEq(t, "{}", string(result))
			} else {
				require.Error(t, err)
				assert.Empty(t, result)
			}
		})
	}
}

func TestGatewayControlProfileProof(t *testing.T) {
	t.Parallel()
	const home = "/account/.hermes"
	const first = `{"profile_id":"/account/.hermes","home":"/account/.hermes"}`
	const second = `{"profile_id":"/account/.hermes/profiles/ops","home":"/account/.hermes/profiles/ops"}`
	peer := controlPeer{pid: 123}
	for name, profiles := range map[string]string{
		"complete":      second + "," + first,
		"missing owner": second,
		"duplicated":    first + "," + first,
		"conflicting":   first + "," + strings.Replace(second, "ops", "other", 1),
		"empty":         "",
		"unsafe":        first + "," + strings.ReplaceAll(second, "ops", `a\nb`),
		"outside":       first + "," + strings.ReplaceAll(second, "profiles/ops", "other/ops"),
		"unclean":       first + "," + strings.ReplaceAll(second, "profiles/ops", "profiles/./ops"),
		"backslash":     first + "," + strings.ReplaceAll(second, "ops", `ops\\work`),
		"dot-prefixed":  first + "," + strings.ReplaceAll(second, "ops", ".ops"),
		"ambiguous":     first + "," + strings.ReplaceAll(second, "ops", "default"),
	} {
		r, err := readGatewayIdentity([]byte(strings.Replace(gatewayIdentityFixture, first, profiles, 1)), peer, home)
		if name == "complete" {
			require.NoError(t, err)
			require.Len(t, r.profiles, 2)
			assert.Equal(t, "default", r.profiles[0].Label)
			assert.Equal(t, "ops", r.profiles[1].Label)
		} else {
			assert.Error(t, err, name)
		}
	}
	for _, raw := range []string{
		strings.Replace(gatewayIdentityFixture, `"pid":123`, `"pid":124,"PID":123`, 1),
		strings.Replace(gatewayIdentityFixture, "systemd", "manual", 1),
		strings.Replace(gatewayIdentityFixture, "ready", "draining", 1),
	} {
		_, err := readGatewayIdentity([]byte(raw), peer, home)
		assert.Error(t, err)
	}
	busy, err := readGatewayActivity([]byte(`{"pid":123,"active_agents":1,"ACTIVE_AGENTS":0,"active_work":[]}`), peer)
	require.NoError(t, err)
	assert.True(t, busy, "an unrelated property cannot erase busy evidence")
}

func TestGatewayOptionalIdentityTypes(t *testing.T) {
	t.Parallel()
	peer := controlPeer{pid: 123}
	const home = "/account/.hermes"
	for _, raw := range []string{
		strings.Replace(gatewayIdentityFixture, `"launch_supervisor":"systemd"`, `"launch_supervisor":null`, 1),
		strings.Replace(gatewayIdentityFixture, `"launch_supervisor":"systemd"`, `"launch_supervisor":false`, 1),
		strings.Replace(gatewayIdentityFixture, `"protocol":1`, `"protocol":1,"sessions_only":null`, 1),
		strings.Replace(gatewayIdentityFixture, `"protocol":1`, `"protocol":1,"sessions_only":"false"`, 1),
	} {
		_, err := readGatewayIdentity([]byte(raw), peer, home)
		assert.Error(t, err, raw)
	}
	legacy := strings.Replace(gatewayIdentityFixture, `"launch_supervisor":"systemd",`, "", 1)
	_, err := readGatewayIdentity([]byte(legacy), peer, home)
	require.NoError(t, err)
}
