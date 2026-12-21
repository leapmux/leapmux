package service

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/sshworker/mux"
	"github.com/leapmux/leapmux/sshworker/sshtest"
	"github.com/leapmux/leapmux/util/drain"
)

func setupSshTestService(t *testing.T, hubURL string, sshEnabled bool, customize func(*Config)) (*Service, *channel.Dispatcher) {
	t.Helper()
	sqlDB := newServiceTestDB(t)
	var ep *hubtransport.Endpoint
	if hubURL != "" {
		var err error
		ep, err = hubtransport.New(hubURL)
		require.NoError(t, err)
		t.Cleanup(ep.CloseIdleConnections)
	}
	cfg := Config{
		Channels:              channel.NewManager("worker-ssh-test", nil, 0, nil, nil, 0, 0),
		Send:                  func(*leapmuxv1.ConnectRequest) error { return nil },
		DB:                    sqlDB,
		Agents:                agent.NewManager(testRegistry, nil),
		Terminals:             terminal.NewManager(),
		HomeDir:               t.TempDir(),
		DataDir:               t.TempDir(),
		WorkerID:              "worker-ssh-test",
		Name:                  "worker-ssh-test",
		HubEndpoint:           ep,
		SshEnabled:            sshEnabled,
		SeedRegisteredBy:      "user-1",
		PublishTab:            fixturePublishTab,
		ResolveTabPublication: fixtureResolveTabPublication,
		CancelTabPublication:  fixtureCancelTabPublication,
	}
	if customize != nil {
		customize(&cfg)
	}
	svc := New(cfg)
	d := channel.NewDispatcher()
	RegisterAll(d, svc)
	t.Cleanup(func() {
		d.CloseAdmission()
		svc.Shutdown()
		require.True(t, d.WaitHandlers(5*time.Second))
	})
	return svc, d
}

func dispatchSshRPC(t *testing.T, d *channel.Dispatcher, procedure string, req proto.Message) *testResponseWriter {
	t.Helper()
	return dispatchSshRPCAs(t, context.Background(), d, "user-1", procedure, req)
}

func dispatchSshRPCAs(t *testing.T, ctx context.Context, d *channel.Dispatcher, userID, procedure string, req proto.Message) *testResponseWriter {
	t.Helper()
	payload, err := proto.Marshal(req)
	require.NoError(t, err)
	w := newTestWriter()
	d.DispatchWith(ctx, channel.LocalAgentCaller(userid.MustNew(userID)), &leapmuxv1.InnerRpcRequest{
		Method:  procedure,
		Payload: payload,
	}, w)
	return w
}

func TestCanonicalHubScopeURL(t *testing.T) {
	t.Parallel()

	scopeFor := func(raw string) string {
		svc := &Service{DirectHubURL: func(context.Context) string { return raw }}
		return svc.sshHubScopeURL()
	}

	assert.Equal(t, "", scopeFor(""))
	assert.Equal(t, "", scopeFor("   "))
	assert.Equal(t, "unix:/tmp/leapmux/hub.sock", scopeFor("  unix:/tmp/leapmux/hub.sock  "))
	assert.Equal(t, `npipe:\\.\pipe\leapmux-hub`, scopeFor(`npipe:\\.\pipe\leapmux-hub`))
	assert.Equal(t, "https://hub.example.test", scopeFor("HTTPS://Hub.Example.Test:443/"))
	assert.Equal(t, "http://hub.example.test", scopeFor("http://hub.example.test:80"))
	assert.Equal(t, "http://hub.example.test:8080/api", scopeFor("http://HUB.EXAMPLE.TEST:8080/api"))
	assert.Equal(t, "http://hub.example.test:8080/api", scopeFor("http://HUB.EXAMPLE.TEST:8080/api/"))
	assert.Equal(t, "http://[::1]:8080", scopeFor("http://[::1]:8080/"))
	assert.Equal(t, "https://[::1]", scopeFor("https://[::1]:443"))

	ep, err := hubtransport.New("HTTPS://HUB.EXAMPLE.TEST:443/subpath/")
	require.NoError(t, err)
	t.Cleanup(ep.CloseIdleConnections)
	svc := &Service{HubEndpoint: ep}
	assert.Equal(t, "https://hub.example.test/subpath", svc.sshHubScopeURL())
}

func TestSshHostService_CRUDAndEnsureIdempotency(t *testing.T) {
	t.Parallel()

	_, d := setupSshTestService(t, "https://hub.example.test:443", true, nil)

	// Empty list initially.
	w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceListSshHostsProcedure, &leapmuxv1.ListSshHostsRequest{})
	require.Empty(t, w.errors)
	var listResp leapmuxv1.ListSshHostsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &listResp))
	assert.Empty(t, listResp.GetHosts())

	// Create host.
	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{
			Target:      "alice@devbox.internal:2222",
			DisplayName: "Dev Box",
			AutoConnect: true,
		},
	})
	require.Empty(t, w.errors)
	var createResp leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &createResp))
	host := createResp.GetHost()
	require.NotNil(t, host)
	require.NotEmpty(t, host.GetId())
	assert.Equal(t, "Dev Box", host.GetConfig().GetDisplayName())
	assert.Equal(t, leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO, host.GetConfig().GetBinarySource())
	assert.Equal(t, leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO, host.GetConfig().GetTransportMode())
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, host.GetStatus().GetState())

	// Duplicate canonical target returns AlreadyExists.
	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{
			Target: "DEVBOX.INTERNAL",
			User:   "alice",
			Port:   2222,
		},
	})
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.AlreadyExists), w.errors[0].code)

	// Verify ListSshHosts returns the saved host, and ID-based lookup rejects
	// empty and missing IDs.
	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceListSshHostsProcedure, &leapmuxv1.ListSshHostsRequest{})
	require.Empty(t, w.errors)
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &listResp))
	require.Len(t, listResp.GetHosts(), 1)
	assert.Equal(t, host.GetId(), listResp.GetHosts()[0].GetId())

	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
		Id:     "",
		Config: &leapmuxv1.SshHostConfig{Target: "alice@devbox.internal:2222"},
	})
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)

	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
		Id:     "missing-id",
		Config: &leapmuxv1.SshHostConfig{Target: "alice@devbox.internal:2222"},
	})
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.NotFound), w.errors[0].code)

	// UpdateSshHost updates config.
	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
		Id: host.GetId(),
		Config: &leapmuxv1.SshHostConfig{
			Target:      "alice@devbox.internal:2222",
			DisplayName: "Dev Box Renamed",
			AutoConnect: false,
		},
	})
	require.Empty(t, w.errors)
	var updateResp leapmuxv1.UpdateSshHostResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &updateResp))
	assert.Equal(t, "Dev Box Renamed", updateResp.GetHost().GetConfig().GetDisplayName())
	assert.False(t, updateResp.GetHost().GetConfig().GetAutoConnect())

	// EnsureSshHost is idempotent on an existing canonical target (Created=false)
	// and creates a new row for a distinct target (Created=true).
	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, &leapmuxv1.EnsureSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "alice@devbox.internal:2222"},
	})
	require.Empty(t, w.errors)
	var ensureExisting leapmuxv1.EnsureSshHostResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &ensureExisting))
	assert.False(t, ensureExisting.GetCreated())
	assert.Equal(t, host.GetId(), ensureExisting.GetHost().GetId())

	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, &leapmuxv1.EnsureSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "bob@buildbox.internal"},
	})
	require.Empty(t, w.errors)
	var ensureNew leapmuxv1.EnsureSshHostResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &ensureNew))
	assert.True(t, ensureNew.GetCreated())
	assert.NotEqual(t, host.GetId(), ensureNew.GetHost().GetId())

	// Delete both hosts.
	for _, id := range []string{host.GetId(), ensureNew.GetHost().GetId()} {
		w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, &leapmuxv1.DeleteSshHostRequest{Id: id})
		require.Empty(t, w.errors)
	}
	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceListSshHostsProcedure, &leapmuxv1.ListSshHostsRequest{})
	require.Empty(t, w.errors)
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &listResp))
	assert.Empty(t, listResp.GetHosts())
}

func TestSshHostService_DisabledRefusesMutationsAndProbes(t *testing.T) {
	t.Parallel()

	_, d := setupSshTestService(t, "https://hub.example.test", false, nil)

	// Read RPCs remain callable when SSH supervision is disabled.
	w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceListSshHostsProcedure, &leapmuxv1.ListSshHostsRequest{})
	require.Empty(t, w.errors)

	for _, tc := range []struct {
		name      string
		procedure string
		req       proto.Message
	}{
		{"CreateSshHost", leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}}},
		{"UpdateSshHost", leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{Id: "id", Config: &leapmuxv1.SshHostConfig{Target: "devbox"}}},
		{"DeleteSshHost", leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, &leapmuxv1.DeleteSshHostRequest{Id: "id"}},
		{"ConnectSshHost", leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{Id: "id"}},
		{"DisconnectSshHost", leapmuxv1connect.SshHostServiceDisconnectSshHostProcedure, &leapmuxv1.DisconnectSshHostRequest{Id: "id"}},
		{"TestSshHost", leapmuxv1connect.SshHostServiceTestSshHostProcedure, &leapmuxv1.TestSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}}},
		{"TrustSshHostKey", leapmuxv1connect.SshHostServiceTrustSshHostKeyProcedure, &leapmuxv1.TrustSshHostKeyRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}}},
		{"DiscoverSshConfigHosts", leapmuxv1connect.SshHostServiceDiscoverSshConfigHostsProcedure, &leapmuxv1.DiscoverSshConfigHostsRequest{}},
		{"EnsureSshHost", leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, &leapmuxv1.EnsureSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := dispatchSshRPC(t, d, tc.procedure, tc.req)
			require.Len(t, w.errors, 1)
			assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
		})
	}
}

func TestSshHostService_ValidationGuards(t *testing.T) {
	t.Parallel()

	t.Run("trust_host_key requires non-empty fingerprint", func(t *testing.T) {
		t.Parallel()
		_, d := setupSshTestService(t, "https://hub.example.test", true, nil)

		for _, tc := range []struct {
			name      string
			procedure string
			req       proto.Message
		}{
			{"CreateSshHost", leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
				Config:     &leapmuxv1.SshHostConfig{Target: "devbox"},
				ConnectNow: true,
				Options:    &leapmuxv1.SshConnectOptions{TrustHostKey: true},
			}},
			{"ConnectSshHost", leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
				Id:      "ssh-1",
				Options: &leapmuxv1.SshConnectOptions{TrustHostKey: true},
			}},
			{"TestSshHost", leapmuxv1connect.SshHostServiceTestSshHostProcedure, &leapmuxv1.TestSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}, TrustHostKey: true}},
			{"TrustSshHostKey", leapmuxv1connect.SshHostServiceTrustSshHostKeyProcedure, &leapmuxv1.TrustSshHostKeyRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}, Trust: true}},
			{"EnsureSshHost", leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, &leapmuxv1.EnsureSshHostRequest{
				Config:  &leapmuxv1.SshHostConfig{Target: "devbox"},
				Options: &leapmuxv1.SshConnectOptions{TrustHostKey: true},
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := dispatchSshRPC(t, d, tc.procedure, tc.req)
				require.Len(t, w.errors, 1)
				assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
			})
		}
	})

	t.Run("rejects confirmed resets without a target on every mutation", func(t *testing.T) {
		t.Parallel()
		_, d := setupSshTestService(t, "https://hub.example.test", true, nil)
		opts := &leapmuxv1.SshConnectOptions{ResetStaleRegistration: true, RequireResetConfirmation: true, RegistrationKey: "test"}
		cfg := &leapmuxv1.SshHostConfig{Target: "example"}
		for procedure, request := range map[string]proto.Message{
			leapmuxv1connect.SshHostServiceCreateSshHostProcedure:  &leapmuxv1.CreateSshHostRequest{Config: cfg, ConnectNow: true, Options: opts},
			leapmuxv1connect.SshHostServiceUpdateSshHostProcedure:  &leapmuxv1.UpdateSshHostRequest{Config: cfg, Id: "missing", ConnectNow: true, Options: opts},
			leapmuxv1connect.SshHostServiceEnsureSshHostProcedure:  &leapmuxv1.EnsureSshHostRequest{Config: cfg, Options: opts},
			leapmuxv1connect.SshHostServiceConnectSshHostProcedure: &leapmuxv1.ConnectSshHostRequest{Id: "missing", Options: opts},
		} {
			w := dispatchSshRPC(t, d, procedure, request)
			if assert.Len(t, w.errors, 1, procedure) {
				assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code, procedure)
			}
		}
	})

	t.Run("reset_stale_registration requires non-empty registration_key", func(t *testing.T) {
		t.Parallel()
		_, d := setupSshTestService(t, "https://hub.example.test", true, nil)

		w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
			Config:     &leapmuxv1.SshHostConfig{Target: "devbox"},
			ConnectNow: true,
			Options: &leapmuxv1.SshConnectOptions{
				ResetStaleRegistration: true,
				RegistrationKey:        "   ",
			},
		})
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)

		w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
			Id: "ssh-1",
			Options: &leapmuxv1.SshConnectOptions{
				ResetStaleRegistration: true,
				RegistrationKey:        "   ",
			},
		})
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)

		w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, &leapmuxv1.EnsureSshHostRequest{
			Config: &leapmuxv1.SshHostConfig{Target: "devbox"},
			Options: &leapmuxv1.SshConnectOptions{
				ResetStaleRegistration: true,
				RegistrationKey:        "",
			},
		})
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
	})

	t.Run("CreateSshHost rejects non-empty connect options when connect_now is false", func(t *testing.T) {
		t.Parallel()
		_, d := setupSshTestService(t, "https://hub.example.test", true, nil)

		for _, tc := range []struct {
			name string
			opts *leapmuxv1.SshConnectOptions
		}{
			{"trust_host_key", &leapmuxv1.SshConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: "SHA256:abc"}},
			{"expected_host_key_fingerprint", &leapmuxv1.SshConnectOptions{ExpectedHostKeyFingerprint: "SHA256:abc"}},
			{"wait_bootstrapped", &leapmuxv1.SshConnectOptions{WaitBootstrapped: true}},
			{"registration_key", &leapmuxv1.SshConnectOptions{RegistrationKey: "reg-key-1"}},
			{"reset_stale_registration", &leapmuxv1.SshConnectOptions{ResetStaleRegistration: true}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
					Config:     &leapmuxv1.SshHostConfig{Target: "devbox-" + tc.name},
					ConnectNow: false,
					Options:    tc.opts,
				})
				require.Len(t, w.errors, 1)
				assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
				assert.Contains(t, w.errors[0].message, "connect options require connect_now to be true")
			})
		}

		// Empty SshConnectOptions message is equivalent to nil when connect_now is false.
		w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
			Config:     &leapmuxv1.SshHostConfig{Target: "devbox-empty-opts"},
			ConnectNow: false,
			Options:    &leapmuxv1.SshConnectOptions{},
		})
		require.Empty(t, w.errors)
	})

	t.Run("DIRECT mode rejected for invalid or local IPC DirectHubURL", func(t *testing.T) {
		t.Parallel()
		for _, badURL := range []string{"", "http://", "https://", "unix:/tmp/hub.sock", `npipe:\\.\pipe\leapmux-hub`} {
			t.Run("url="+badURL, func(t *testing.T) {
				t.Parallel()
				_, d := setupSshTestService(t, "unix:/tmp/solo-hub.sock", true, func(cfg *Config) {
					cfg.DirectHubURL = func(context.Context) string { return badURL }
				})
				w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
					Config: &leapmuxv1.SshHostConfig{
						Target:        "devbox",
						TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT,
					},
				})
				require.Len(t, w.errors, 1)
				assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
			})
		}

		// Valid http(s) DirectHubURL is accepted.
		_, d := setupSshTestService(t, "unix:/tmp/solo-hub.sock", true, func(cfg *Config) {
			cfg.DirectHubURL = func(context.Context) string { return "https://hub.example.test:8443" }
		})
		w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
			Config: &leapmuxv1.SshHostConfig{
				Target:        "devbox",
				TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT,
			},
		})
		require.Empty(t, w.errors)
	})
}

// Not parallel: overrides HOME / USERPROFILE to verify symlink confinement inside ~/.ssh.
func TestSshHostService_ConfinesIdentityFileAgainstSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink escape test")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	sshDir := filepath.Join(home, ".ssh")
	require.NoError(t, os.MkdirAll(sshDir, 0o700))

	outsideKey := filepath.Join(t.TempDir(), "secret_key")
	require.NoError(t, os.WriteFile(outsideKey, []byte("secret"), 0o600))
	symlinkPath := filepath.Join(sshDir, "escaped_key")
	require.NoError(t, os.Symlink(outsideKey, symlinkPath))

	_, d := setupSshTestService(t, "https://hub.example.test", true, nil)

	w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{
			Target:       "devbox",
			IdentityFile: "~/.ssh/escaped_key",
		},
	})
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
}

// TestHelperSshBridgeDialPrecedence is a child-process helper invoked by the
// fake ssh script in TestSshHostService_HubBridgeDialTakesStrictPrecedenceOverHubEndpoint
// to open a mux stream to an allowlisted Worker route through BridgeProxy.
func TestHelperSshBridgeDialPrecedence(t *testing.T) {
	t.Parallel()
	if os.Getenv("LEAPMUX_SSH_SERVICE_BRIDGE_HELPER") != "1" {
		return
	}
	reader := bufio.NewReader(os.Stdin)
	if _, err := reader.ReadBytes('\n'); err != nil {
		fmt.Fprintf(os.Stderr, "bridge helper read envelope: %v\n", err)
		os.Exit(1)
	}
	metaBytes, err := json.Marshal(sshworker.BridgeStartupMeta{
		Protocol: 1,
		Version:  "0.4.0",
		HubKey:   "bridge-precedence-test",
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "bridge helper marshal meta: %v\n", err)
		os.Exit(1)
	}
	_, _ = os.Stdout.WriteString(sshworker.MuxSentinel + string(metaBytes) + "\n")

	sess := mux.New(reader, os.Stdout, mux.Config{IsServer: true})
	emitControl := func(ev sshworker.BridgeControlEvent) {
		b, _ := json.Marshal(ev)
		_ = sess.SendControl(b)
	}

	h1Client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return sess.Open(ctx)
			},
		},
	}
	resp, err := h1Client.Post("http://localhost"+leapmuxv1connect.WorkerConnectorServiceRegisterProcedure, "application/proto", nil)
	if err != nil {
		emitControl(sshworker.BridgeControlEvent{
			Event:     sshworker.BridgeEventError,
			ErrorCode: sshworker.BridgeErrorRegistrationFailed,
			Message:   fmt.Sprintf("allowlisted bridge request failed: %v", err),
		})
		_ = sess.Close()
		os.Exit(1)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		emitControl(sshworker.BridgeControlEvent{
			Event:     sshworker.BridgeEventError,
			ErrorCode: sshworker.BridgeErrorRegistrationFailed,
			Message:   fmt.Sprintf("unexpected status %d", resp.StatusCode),
		})
		_ = sess.Close()
		os.Exit(1)
	}

	emitControl(sshworker.BridgeControlEvent{Event: sshworker.BridgeEventRegistered, WorkerID: "wrk-bridge-dial"})
	emitControl(sshworker.BridgeControlEvent{Event: sshworker.BridgeEventWorkerStarted, WorkerID: "wrk-bridge-dial"})
	<-sess.Done()
	os.Exit(0)
}

// Not parallel: overrides PATH and LEAPMUX_SSH_* env vars so newWorkerSshSupervisor's
// real ssh runner invokes the test fake ssh bridge without replacing svc.sshSupervisor.
func TestSshHostService_HubBridgeDialTakesStrictPrecedenceOverHubEndpoint(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script and unix listener")
	}

	// Bind a real unix: listener for HubEndpoint and record any unexpected dial.
	socketURL := locallistentest.UniqueListenURL(t, "ssh-hub-unused")
	ln, err := locallisten.Listen(socketURL)
	require.NoError(t, err)
	var endpointAccepts atomic.Int32
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			endpointAccepts.Add(1)
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-acceptDone
	})

	// Serve the allowlisted Worker route on a separate upstream reached only via HubBridgeDial.
	var bridgeRegisterHits atomic.Int32
	bridgeUpstream := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == leapmuxv1connect.WorkerConnectorServiceRegisterProcedure {
			bridgeRegisterHits.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))

	// Place a fake `ssh` binary on PATH so the real supervisor constructed by
	// newWorkerSshSupervisor runs our minimal fake `_ssh-bridge` helper.
	fakeBinDir := t.TempDir()
	exe, err := os.Executable()
	require.NoError(t, err)
	fakeSSH := filepath.Join(fakeBinDir, "ssh")
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  -G)\n" +
		"    printf 'hostname bridgebox.internal\\nport 22\\nuser alice\\n'\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"  -v)\n" +
		"    printf \"debug1: Authenticating to bridgebox.internal:22 as 'alice'\\ndebug1: Host 'bridgebox.internal' is known and matches the ED25519 host key.\\nPermission denied (publickey).\\n\" >&2\n" +
		"    exit 255\n" +
		"    ;;\n" +
		"esac\n" +
		"case \" $* \" in\n" +
		"  *\" -O exit \"*)\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"esac\n" +
		"case \"$*\" in\n" +
		"  *\"/bin/sh -s\"*)\n" +
		"    printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=bridgebox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n__LEAPMUX_PROBE_END__\\n'\n" +
		"    while IFS= read -r line; do\n" +
		"      case \"$line\" in\n" +
		"        'REVIEWED_BINARY '*) echo REVIEWED_MISS ;;\n" +
		"        'EXEC_BRIDGE '*) LEAPMUX_SSH_SERVICE_BRIDGE_HELPER=1 exec " + shellquote.POSIX.Arg(exe) + " -test.run=^TestHelperSshBridgeDialPrecedence$ ;;\n" +
		"        'PING') printf '__LEAPMUX_PONG__\\n' ;;\n" +
		"        'QUIT') exit 0 ;;\n" +
		"      esac\n" +
		"    done\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"  *_ssh-bridge*)\n" +
		"    LEAPMUX_SSH_SERVICE_BRIDGE_HELPER=1 exec " + shellquote.POSIX.Arg(exe) + " -test.run=^TestHelperSshBridgeDialPrecedence$\n" +
		"    ;;\n" +
		"esac\n" +
		"printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=bridgebox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n'\n" +
		"exit 0\n"
	testutil.WriteExecutable(t, fakeSSH, script)

	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(sshworker.EnvSSHConfig, "")
	t.Setenv(sshworker.EnvSSHKnownHosts, "")
	t.Setenv(sshworker.EnvSSHWorkerBinary, "")

	var bridgeDials atomic.Int32
	svc, d := setupSshTestService(t, socketURL, true, func(cfg *Config) {
		cfg.HubBridgeDial = func(ctx context.Context) (net.Conn, error) {
			bridgeDials.Add(1)
			var dialer net.Dialer
			return dialer.DialContext(ctx, "tcp", bridgeUpstream.Listener.Addr().String())
		}
	})

	assert.Equal(t, socketURL, svc.sshHubScopeURL(),
		"HubEndpoint is still used for canonical SQLite hub_url scoping")
	require.NotNil(t, svc.sshSupervisor,
		"New must succeed when both HubBridgeDial and HubEndpoint are set")

	createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "bridgebox.internal"},
	})
	require.Empty(t, createW.errors)
	var createResp leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &createResp))
	hostID := createResp.GetHost().GetId()

	connW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
		Id:      hostID,
		Options: &leapmuxv1.SshConnectOptions{WaitBootstrapped: true},
	})
	require.Empty(t, connW.errors)
	var connResp leapmuxv1.ConnectSshHostResponse
	require.NoError(t, proto.Unmarshal(connW.responses[0].GetPayload(), &connResp))
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, connResp.GetHost().GetStatus().GetState())
	assert.Equal(t, "wrk-bridge-dial", connResp.GetHost().GetWorkerId())

	assert.Greater(t, bridgeDials.Load(), int32(0), "bridge traffic must dial HubBridgeDial")
	assert.Greater(t, bridgeRegisterHits.Load(), int32(0), "allowlisted Worker route must reach HubBridgeDial upstream")
	assert.Zero(t, endpointAccepts.Load(), "HubEndpoint unix listener must accept 0 connections")
}

func sshPrivateSnapshot(ctx context.Context, svc *Service, owner userid.UserID, domains ...leapmuxv1.WorkerStateDomain) (PrivateSnapshotResult, error) {
	caller := channel.LocalAgentCaller(owner)
	var domMap map[leapmuxv1.WorkerStateDomain]bool
	if len(domains) > 0 {
		domMap = make(map[leapmuxv1.WorkerStateDomain]bool, len(domains))
		for _, d := range domains {
			domMap[d] = true
		}
	}
	opts := PrivateSubscribeOptions{
		Domains: domMap,
		Visible: func(evt *leapmuxv1.WorkerPrivateEvent) bool { return privateEventVisible(caller, evt) },
	}
	return svc.buildPrivateEventsSnapshot(ctx, caller, opts)
}

func sshPrivateSubscribeOpts(owner userid.UserID, domains ...leapmuxv1.WorkerStateDomain) PrivateSubscribeOptions {
	caller := channel.LocalAgentCaller(owner)
	var domMap map[leapmuxv1.WorkerStateDomain]bool
	if len(domains) > 0 {
		domMap = make(map[leapmuxv1.WorkerStateDomain]bool, len(domains))
		for _, d := range domains {
			domMap[d] = true
		}
	}
	return PrivateSubscribeOptions{
		Domains: domMap,
		Visible: func(evt *leapmuxv1.WorkerPrivateEvent) bool { return privateEventVisible(caller, evt) },
	}
}

func TestSshHostService_PrivateEventsBootstrapAndPublishOrdering(t *testing.T) {
	t.Parallel()

	t.Run("SshEnabled=true emits empty SshHostsChanged on bootstrap; SshEnabled=false emits none", func(t *testing.T) {
		t.Parallel()

		owner := userid.MustNew("user-1")
		enabledSvc, _ := setupSshTestService(t, "https://hub.example.test", true, nil)
		snap, err := sshPrivateSnapshot(context.Background(), enabledSvc, owner, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS)
		require.NoError(t, err)
		require.Len(t, snap.Updates, 1)
		require.NotNil(t, snap.Updates[0].GetSshHostsChanged(), "bootstrap must emit SshHostsChanged even when empty")
		assert.Empty(t, snap.Updates[0].GetSshHostsChanged().GetHosts())

		disabledSvc, _ := setupSshTestService(t, "https://hub.example.test", false, nil)
		disabledSnap, err := sshPrivateSnapshot(context.Background(), disabledSvc, owner, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS)
		require.NoError(t, err)
		assert.Empty(t, disabledSnap.Updates,
			"bootstrap must omit SshHostsChanged when SSH supervision is disabled")
	})

	t.Run("SQLite read error omits SshHostsChanged rather than emitting empty list", func(t *testing.T) {
		t.Parallel()

		owner := userid.MustNew("user-1")
		svc, _ := setupSshTestService(t, "https://hub.example.test", true, nil)
		require.NoError(t, svc.DB.Close())
		snap, err := sshPrivateSnapshot(context.Background(), svc, owner, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS)
		require.Error(t, err)
		assert.Empty(t, snap.Updates,
			"DB read error must omit SshHostsChanged so client cache is not wiped")
	})

	t.Run("serialized publish prevents overlapping OnStatusChange from resurrecting deleted host", func(t *testing.T) {
		t.Parallel()

		svc, d := setupSshTestService(t, "https://hub.example.test", true, nil)
		owner := userid.MustNew("user-1")

		w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
			Config: &leapmuxv1.SshHostConfig{Target: "devbox"},
		})
		require.Empty(t, w.errors)
		var created leapmuxv1.CreateSshHostResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &created))
		hostID := created.GetHost().GetId()

		var (
			eventsMu sync.Mutex
			lists    [][]*leapmuxv1.SshHost
		)
		subCtx, cancelSub := context.WithCancel(context.Background())
		subReady := make(chan struct{})
		subDone := make(chan struct{})
		go func() {
			defer close(subDone)
			var once sync.Once
			opts := sshPrivateSubscribeOpts(owner, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS)
			_ = svc.PrivateEvents.SnapshotAndSubscribe(subCtx, owner, opts,
				func(_ context.Context, u userid.UserID) (PrivateSnapshotResult, error) {
					once.Do(func() { close(subReady) })
					return svc.buildPrivateEventsSnapshot(subCtx, channel.LocalAgentCaller(u), opts)
				},
				func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
					if sc := evt.GetStateUpdate().GetSshHostsChanged(); sc != nil {
						eventsMu.Lock()
						lists = append(lists, sc.GetHosts())
						eventsMu.Unlock()
					}
					return nil
				},
			)
		}()
		<-subReady

		// Hold sshPublishMu while firing concurrent status callbacks and DeleteSshHost.
		svc.sshPublishMu.Lock()
		var wg sync.WaitGroup
		wg.Go(func() {
			svc.handleSshStatusChange("user-1", hostID, "wrk-1", &leapmuxv1.SshHostStatus{
				State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING,
			}, 0)
		})
		// Delete commits directly to SQLite while sshPublishMu is held, then queues its own publish.
		wg.Go(func() {
			delW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, &leapmuxv1.DeleteSshHostRequest{Id: hostID})
			assert.Empty(t, delW.errors)
		})
		// Give the delete goroutine time to reach SQLite delete + sshPublishMu.
		require.Eventually(t, func() bool {
			_, err := svc.Queries.GetSshHostByID(context.Background(), db.GetSshHostByIDParams{
				ID:          hostID,
				OwnerUserID: "user-1",
				HubUrl:      "https://hub.example.test",
			})
			return err != nil
		}, 5*time.Second, 5*time.Millisecond)
		svc.sshPublishMu.Unlock()
		wg.Wait()

		require.Eventually(t, func() bool {
			eventsMu.Lock()
			defer eventsMu.Unlock()
			return len(lists) >= 2 && len(lists[len(lists)-1]) == 0
		}, 5*time.Second, 5*time.Millisecond)

		cancelSub()
		<-subDone

		eventsMu.Lock()
		defer eventsMu.Unlock()
		require.NotEmpty(t, lists)
		assert.Empty(t, lists[len(lists)-1], "final SshHostsChanged event must not resurrect the deleted host")
	})
}

func TestSshHostService_OnStatusChangeWorkerDeletedClearsWorkerLink(t *testing.T) {
	t.Parallel()

	svc, d := setupSshTestService(t, "https://hub.example.test", true, nil)

	w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "devbox"},
	})
	require.Empty(t, w.errors)
	var created leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &created))
	hostID := created.GetHost().GetId()

	require.NoError(t, svc.persistSshHostWorkerID(context.Background(), "user-1", hostID, "wrk-linked"))

	row, err := svc.Queries.GetSshHostByID(context.Background(), db.GetSshHostByIDParams{
		ID:          hostID,
		OwnerUserID: "user-1",
		HubUrl:      "https://hub.example.test",
	})
	require.NoError(t, err)
	assert.Equal(t, "wrk-linked", row.WorkerID)
	assert.True(t, row.LastConnectedAt.Valid)

	// Simulate Supervisor.OnStatusChange reporting WORKER_DELETED.
	svc.handleSshStatusChange("user-1", hostID, "", &leapmuxv1.SshHostStatus{
		State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
		Stage: leapmuxv1.SshHostStage_SSH_HOST_STAGE_WORKER_DELETED,
	}, 0)

	row, err = svc.Queries.GetSshHostByID(context.Background(), db.GetSshHostByIDParams{
		ID:          hostID,
		OwnerUserID: "user-1",
		HubUrl:      "https://hub.example.test",
	})
	require.NoError(t, err)
	assert.Empty(t, row.WorkerID, "WORKER_DELETED status change must clear worker_id in SQLite")
}

func TestSshHostService_DeleteAndDisconnectStopRemoteWorker(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}
	t.Parallel()

	invocations := filepath.Join(t.TempDir(), "ssh-calls.log")
	fakeSSH := filepath.Join(t.TempDir(), "fake-ssh")
	testutil.WriteExecutable(t, fakeSSH, "#!/bin/sh\n"+
		"printf '%s\\n' \"$*\" >> '"+invocations+"'\n"+
		"case \"$*\" in\n"+
		"  *_ssh-bridge*)\n"+
		"    cat >> '"+invocations+"'\n"+
		"    printf '\\n' >> '"+invocations+"'\n"+
		"    printf '{\"ok\":true,\"stopped\":true}\\n'\n"+
		"    ;;\n"+
		"  *)\n"+
		"    printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=fake\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/leapmux\\n'\n"+
		"    ;;\n"+
		"esac\n"+
		"exit 0\n")

	svc, d := setupSshTestService(t, "https://hub.example.test", true, nil)
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner: &sshworker.Runner{
			SSHBinary:                   fakeSSH,
			ConfineIdentityFileToSSHDir: true,
		},
		Endpoint:        svc.HubEndpoint,
		PersistWorkerID: svc.persistSshHostWorkerID,
		OnStatusChange:  svc.handleSshStatusChange,
	})
	require.NoError(t, err)
	oldSup := svc.sshSupervisor
	svc.sshSupervisor = sup
	require.NoError(t, oldSup.Shutdown(context.Background()))

	createHost := func(target string) string {
		w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
			Config: &leapmuxv1.SshHostConfig{Target: target},
		})
		require.Empty(t, w.errors)
		var resp leapmuxv1.CreateSshHostResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		return resp.GetHost().GetId()
	}

	// DisconnectSshHost with stop_remote_worker=false does not invoke ssh.
	h1 := createHost("host-one.internal")
	w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDisconnectSshHostProcedure, &leapmuxv1.DisconnectSshHostRequest{
		Id:               h1,
		StopRemoteWorker: false,
	})
	require.Empty(t, w.errors)
	_, statErr := os.Stat(invocations)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "stop_remote_worker=false must not invoke remote stop")

	// DisconnectSshHost with stop_remote_worker=true invokes ssh remote stop.
	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDisconnectSshHostProcedure, &leapmuxv1.DisconnectSshHostRequest{
		Id:               h1,
		StopRemoteWorker: true,
	})
	require.Empty(t, w.errors)
	raw, err := os.ReadFile(invocations)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "host-one.internal")
	assert.Contains(t, string(raw), "_ssh-bridge")
	assert.Contains(t, string(raw), `"stop_worker":true`)

	// DeleteSshHost with stop_remote_worker=false deletes without invoking ssh again.
	require.NoError(t, os.Remove(invocations))
	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, &leapmuxv1.DeleteSshHostRequest{
		Id:               h1,
		StopRemoteWorker: false,
	})
	require.Empty(t, w.errors)
	_, statErr = os.Stat(invocations)
	assert.ErrorIs(t, statErr, os.ErrNotExist)

	// DeleteSshHost with stop_remote_worker=true invokes ssh remote stop before deleting.
	h2 := createHost("host-two.internal")
	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, &leapmuxv1.DeleteSshHostRequest{
		Id:               h2,
		StopRemoteWorker: true,
	})
	require.Empty(t, w.errors)
	raw, err = os.ReadFile(invocations)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "host-two.internal")
	assert.Contains(t, string(raw), "_ssh-bridge")
	assert.Contains(t, string(raw), `"stop_worker":true`)
}

func TestSshHostService_ApplyWorkerIdentityAutoConnectsOncePerOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}
	t.Parallel()

	invocations := filepath.Join(t.TempDir(), "autoconnect.log")
	fakeSSH := filepath.Join(t.TempDir(), "fake-ssh")
	testutil.WriteExecutable(t, fakeSSH, "#!/bin/sh\nprintf 'called\\n' >> '"+invocations+"'\nexit 1\n")

	svc, d := setupSshTestService(t, "https://hub.example.test", true, nil)
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner: &sshworker.Runner{
			SSHBinary:                   fakeSSH,
			ConfineIdentityFileToSSHDir: true,
		},
		Endpoint:        svc.HubEndpoint,
		PersistWorkerID: svc.persistSshHostWorkerID,
		OnStatusChange:  svc.handleSshStatusChange,
	})
	require.NoError(t, err)
	oldSup := svc.sshSupervisor
	svc.sshSupervisor = sup
	require.NoError(t, oldSup.Shutdown(context.Background()))

	w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "auto.internal", AutoConnect: true},
	})
	require.Empty(t, w.errors)
	var created leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &created))
	hostID := created.GetHost().GetId()
	require.NotEmpty(t, hostID)

	// First ApplyWorkerIdentity triggers auto-connect; wait for it to settle to
	// ERROR (Generation == 1) before invoking ApplyWorkerIdentity a second time
	// so Supervisor.Connect single-flight cannot hide a missing once-per-owner return.
	svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})

	require.Eventually(t, func() bool {
		st := svc.sshSupervisor.Status(hostID)
		return st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR && st.GetGeneration() == 1
	}, 5*time.Second, 10*time.Millisecond)

	raw, err := os.ReadFile(invocations)
	require.NoError(t, err)
	assert.Len(t, strings.Split(strings.TrimSpace(string(raw)), "\n"), 1,
		"first auto-connect attempt must invoke ssh once")

	// Second ApplyWorkerIdentity for user-1 after the first attempt settled must
	// not start another attempt or bump Generation.
	svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})

	stAfter := svc.sshSupervisor.Status(hostID)
	assert.Equal(t, uint64(1), stAfter.GetGeneration(), "repeated ApplyWorkerIdentity must not bump Generation")
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR, stAfter.GetState())

	raw, err = os.ReadFile(invocations)
	require.NoError(t, err)
	assert.Len(t, strings.Split(strings.TrimSpace(string(raw)), "\n"), 1,
		"repeated ApplyWorkerIdentity must not invoke ssh a second time")

	_, loaded := svc.sshAutoConnectedOwners.Load("user-1")
	assert.True(t, loaded)

	// Disabled service never triggers auto-connect.
	disabledSvc, _ := setupSshTestService(t, "https://hub.example.test", false, nil)
	disabledSvc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})
	_, disabledLoaded := disabledSvc.sshAutoConnectedOwners.Load("user-1")
	assert.False(t, disabledLoaded)
}

func TestSshHostService_ErrorsNeverReturnUnavailable(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		err      error
		wantCode codes.Code
	}{
		{"canceled", context.Canceled, codes.Canceled},
		{"deadline", context.DeadlineExceeded, codes.DeadlineExceeded},
		{"draining", sshworker.ErrSupervisorDraining, codes.FailedPrecondition},
		{"generic", errors.New("ssh exited 255"), codes.Internal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newTestWriter()
			sendSshError(w, tc.err)
			require.Len(t, w.errors, 1)
			assert.Equal(t, int32(tc.wantCode), w.errors[0].code)
			assert.NotEqual(t, int32(codes.Unavailable), w.errors[0].code)
		})
	}
}

func TestSshHostService_ShutdownCapsSupervisorViaShutdownDeadline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}
	t.Parallel()

	started := filepath.Join(t.TempDir(), "started")
	fakeSSH := filepath.Join(t.TempDir(), "slow-ssh")
	// Signal launch and block briefly so Shutdown encounters an active attempt.
	testutil.WriteExecutable(t, fakeSSH, "#!/bin/sh\ntouch '"+started+"'\nsleep 30\n")

	clk := quartz.NewMock(t)
	deadline := drain.NewDeadline(clk, 50*time.Millisecond)

	svc, d := setupSshTestService(t, "https://hub.example.test", true, func(cfg *Config) {
		cfg.Clock = clk
		cfg.ShutdownDeadline = deadline
	})
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner: &sshworker.Runner{
			SSHBinary:                   fakeSSH,
			ConfineIdentityFileToSSHDir: true,
		},
		Endpoint:        svc.HubEndpoint,
		Clock:           clk,
		PersistWorkerID: svc.persistSshHostWorkerID,
		OnStatusChange:  svc.handleSshStatusChange,
	})
	require.NoError(t, err)
	oldSup := svc.sshSupervisor
	svc.sshSupervisor = sup
	require.NoError(t, oldSup.Shutdown(context.Background()))

	w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config:     &leapmuxv1.SshHostConfig{Target: "slow.internal"},
		ConnectNow: true,
	})
	require.Empty(t, w.errors)

	require.Eventually(t, func() bool {
		_, err := os.Stat(started)
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)

	// Start and expire the deadline before Shutdown runs so Cap returns 0.
	deadline.Start()
	clk.Advance(50 * time.Millisecond).MustWait(context.Background())

	start := time.Now()
	svc.Shutdown()
	elapsed := time.Since(start)
	assert.Less(t, elapsed, 3*time.Second,
		"Service.Shutdown must cap sshSupervisor.Shutdown via ShutdownDeadline rather than waiting out the full 10s timeout")
}

// TestHelperSshUpdateBridge is a child-process helper invoked by the fake ssh
// scripts in TestSshHostService_UpdateConnectionFieldsClearsStaleWorkerID and
// TestSshHostService_ConnectForceReconnect.
func TestHelperSshUpdateBridge(t *testing.T) {
	t.Parallel()
	mode := os.Getenv("LEAPMUX_SSH_UPDATE_BRIDGE_MODE")
	if mode == "" {
		return
	}
	reader := bufio.NewReader(os.Stdin)
	envelopeLine, err := reader.ReadBytes('\n')
	if err != nil {
		os.Exit(1)
	}
	if capturePath := os.Getenv("LEAPMUX_SSH_CAPTURE_ENVELOPE"); capturePath != "" {
		if writeErr := os.WriteFile(capturePath, envelopeLine, 0o600); writeErr != nil {
			os.Exit(1)
		}
	}
	var env sshworker.BootstrapEnvelope
	if err := json.Unmarshal(envelopeLine, &env); err != nil {
		os.Exit(1)
	}
	if env.StopWorker {
		if err := json.NewEncoder(os.Stdout).Encode(sshworker.BridgeSingleShotReply{OK: true, Stopped: true}); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	metaBytes, err := json.Marshal(sshworker.BridgeStartupMeta{
		Protocol: 1,
		Version:  "0.4.0",
		HubKey:   "update-test",
	})
	if err != nil {
		os.Exit(1)
	}
	_, _ = os.Stdout.WriteString(sshworker.MuxSentinel + string(metaBytes) + "\n")

	sess := mux.New(reader, os.Stdout, mux.Config{IsServer: true})
	emit := func(ev sshworker.BridgeControlEvent) {
		b, _ := json.Marshal(ev)
		_ = sess.SendControl(b)
	}
	switch mode {
	case "connect":
		emit(sshworker.BridgeControlEvent{Event: sshworker.BridgeEventRegistered, WorkerID: "wrk-old-a"})
		emit(sshworker.BridgeControlEvent{Event: sshworker.BridgeEventWorkerStarted, WorkerID: "wrk-old-a"})
		<-sess.Done()
	case "reg_required":
		emit(sshworker.BridgeControlEvent{
			Event:         sshworker.BridgeEventError,
			ErrorCode:     sshworker.BridgeErrorRegistrationRequired,
			Message:       "registration key required on new host",
			AwaitingRetry: true,
		})
		<-sess.Done()
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func TestSshHostService_UpdateConnectionFieldsClearsStaleWorkerID(t *testing.T) {
	t.Parallel()

	t.Run("disconnected host clears worker_id when connection fields change and preserves it otherwise", func(t *testing.T) {
		t.Parallel()

		svc, d := setupSshTestService(t, "https://hub.example.test", true, nil)

		createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
			Config: &leapmuxv1.SshHostConfig{
				Target:        "server-a.internal",
				User:          "alice",
				Port:          22,
				RemoteDataDir: "/var/lib/a",
				DisplayName:   "Server A",
			},
		})
		require.Empty(t, createW.errors)
		var created leapmuxv1.CreateSshHostResponse
		require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &created))
		hostID := created.GetHost().GetId()

		require.NoError(t, svc.persistSshHostWorkerID(context.Background(), "user-1", hostID, "wrk-old"))

		// Updating a non-connection field preserves worker_id.
		updSame := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
			Id: hostID,
			Config: &leapmuxv1.SshHostConfig{
				Target:        "server-a.internal",
				User:          "alice",
				Port:          22,
				RemoteDataDir: "/var/lib/a",
				DisplayName:   "Server A Renamed",
			},
		})
		require.Empty(t, updSame.errors)
		var sameResp leapmuxv1.UpdateSshHostResponse
		require.NoError(t, proto.Unmarshal(updSame.responses[0].GetPayload(), &sameResp))
		assert.Equal(t, "wrk-old", sameResp.GetHost().GetWorkerId())

		// Updating a connection-identifying field clears worker_id in both response and SQLite.
		updChanged := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
			Id: hostID,
			Config: &leapmuxv1.SshHostConfig{
				Target:        "server-b.internal",
				User:          "alice",
				Port:          22,
				RemoteDataDir: "/var/lib/a",
				DisplayName:   "Server B",
			},
		})
		require.Empty(t, updChanged.errors)
		var changedResp leapmuxv1.UpdateSshHostResponse
		require.NoError(t, proto.Unmarshal(updChanged.responses[0].GetPayload(), &changedResp))
		assert.Empty(t, changedResp.GetHost().GetWorkerId(),
			"UpdateSshHost response must clear worker_id when Target changes")

		row, err := svc.Queries.GetSshHostByID(context.Background(), db.GetSshHostByIDParams{
			ID:          hostID,
			OwnerUserID: "user-1",
			HubUrl:      "https://hub.example.test",
		})
		require.NoError(t, err)
		assert.Empty(t, row.WorkerID, "SQLite worker_id must be cleared when connection fields change")
	})

	t.Run("connected host clears old worker_id before keyless reconnect to new target", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX fake ssh script")
		}
		t.Parallel()

		exe, err := os.Executable()
		require.NoError(t, err)
		fakeSSH := filepath.Join(t.TempDir(), "fake-ssh")
		script := "#!/bin/sh\n" +
			"case \"$1\" in\n" +
			"  -G)\n" +
			"    case \"$*\" in\n" +
			"      *server-b.internal*) printf 'hostname server-b.internal\\nport 22\\nuser alice\\n' ;;\n" +
			"      *) printf 'hostname server-a.internal\\nport 22\\nuser alice\\n' ;;\n" +
			"    esac\n" +
			"    exit 0\n" +
			"    ;;\n" +
			"  -v)\n" +
			"    case \"$*\" in\n" +
			"      *server-b.internal*) printf \"debug1: Host 'server-b.internal' is known and matches the ED25519 host key.\\nPermission denied (publickey).\\n\" >&2 ;;\n" +
			"      *) printf \"debug1: Host 'server-a.internal' is known and matches the ED25519 host key.\\nPermission denied (publickey).\\n\" >&2 ;;\n" +
			"    esac\n" +
			"    exit 255\n" +
			"    ;;\n" +
			"esac\n" +
			"case \" $* \" in\n" +
			"  *\" -O exit \"*) exit 0 ;;\n" +
			"esac\n" +
			"case \"$*\" in\n" +
			"  *\"/bin/sh -s\"*)\n" +
			"    printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=box\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n__LEAPMUX_PROBE_END__\\n'\n" +
			"    while IFS= read -r line; do\n" +
			"      case \"$line\" in\n" +
			"        'REVIEWED_BINARY '*) echo REVIEWED_MISS ;;\n" +
			"        'EXEC_BRIDGE '*)\n" +
			"          case \"$*\" in\n" +
			"            *server-b.internal*) LEAPMUX_SSH_UPDATE_BRIDGE_MODE=reg_required exec " + shellquote.POSIX.Arg(exe) + " -test.run=^TestHelperSshUpdateBridge$ ;;\n" +
			"            *) LEAPMUX_SSH_UPDATE_BRIDGE_MODE=connect exec " + shellquote.POSIX.Arg(exe) + " -test.run=^TestHelperSshUpdateBridge$ ;;\n" +
			"          esac\n" +
			"          ;;\n" +
			"        'PING') printf '__LEAPMUX_PONG__\\n' ;;\n" +
			"        'QUIT') exit 0 ;;\n" +
			"      esac\n" +
			"    done\n" +
			"    exit 0\n" +
			"    ;;\n" +
			"  *_ssh-bridge*)\n" +
			"    case \"$*\" in\n" +
			"      *server-b.internal*)\n" +
			"        LEAPMUX_SSH_UPDATE_BRIDGE_MODE=reg_required exec " + shellquote.POSIX.Arg(exe) + " -test.run=^TestHelperSshUpdateBridge$\n" +
			"        ;;\n" +
			"      *)\n" +
			"        LEAPMUX_SSH_UPDATE_BRIDGE_MODE=connect exec " + shellquote.POSIX.Arg(exe) + " -test.run=^TestHelperSshUpdateBridge$\n" +
			"        ;;\n" +
			"    esac\n" +
			"    ;;\n" +
			"esac\n" +
			"printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=box\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n'\n" +
			"exit 0\n"
		testutil.WriteExecutable(t, fakeSSH, script)

		hubSrv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		svc, d := setupSshTestService(t, hubSrv.URL, true, nil)
		sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
			Runner: &sshworker.Runner{
				SSHBinary:                   fakeSSH,
				ConfineIdentityFileToSSHDir: true,
			},
			Endpoint:        svc.HubEndpoint,
			PersistWorkerID: svc.persistSshHostWorkerID,
			OnStatusChange:  svc.handleSshStatusChange,
		})
		require.NoError(t, err)
		oldSup := svc.sshSupervisor
		svc.sshSupervisor = sup
		require.NoError(t, oldSup.Shutdown(context.Background()))

		createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
			Config: &leapmuxv1.SshHostConfig{
				Target:        "server-a.internal",
				TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
			},
		})
		require.Empty(t, createW.errors)
		var created leapmuxv1.CreateSshHostResponse
		require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &created))
		hostID := created.GetHost().GetId()

		connW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
			Id:      hostID,
			Options: &leapmuxv1.SshConnectOptions{WaitBootstrapped: true},
		})
		require.Empty(t, connW.errors)
		var connResp leapmuxv1.ConnectSshHostResponse
		require.NoError(t, proto.Unmarshal(connW.responses[0].GetPayload(), &connResp))
		require.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, connResp.GetHost().GetStatus().GetState())
		require.Equal(t, "wrk-old-a", connResp.GetHost().GetWorkerId())

		// Update Target to server-b.internal while connected: must clear old
		// worker_id immediately and never keep wrk-old-a after keyless reconnect
		// fails with REGISTRATION_REQUIRED.
		updW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
			Id: hostID,
			Config: &leapmuxv1.SshHostConfig{
				Target:        "server-b.internal",
				TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
			},
		})
		require.Empty(t, updW.errors)
		var updResp leapmuxv1.UpdateSshHostResponse
		require.NoError(t, proto.Unmarshal(updW.responses[0].GetPayload(), &updResp))
		assert.Empty(t, updResp.GetHost().GetWorkerId(),
			"UpdateSshHost response must not retain old server's worker_id")

		require.Eventually(t, func() bool {
			st := svc.sshSupervisor.Status(hostID)
			return st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR &&
				st.GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED
		}, 10*time.Second, 10*time.Millisecond)

		liveWorkerID, _, _ := svc.sshSupervisor.Snapshot(hostID)
		assert.Empty(t, liveWorkerID, "supervisor snapshot must not retain old server's worker_id")

		listW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceListSshHostsProcedure, &leapmuxv1.ListSshHostsRequest{})
		require.Empty(t, listW.errors)
		var listResp leapmuxv1.ListSshHostsResponse
		require.NoError(t, proto.Unmarshal(listW.responses[0].GetPayload(), &listResp))
		require.Len(t, listResp.GetHosts(), 1)
		assert.Equal(t, hostID, listResp.GetHosts()[0].GetId())
		assert.Empty(t, listResp.GetHosts()[0].GetWorkerId(), "ListSshHosts must not retain old server's worker_id")
	})
}

// Not parallel: overrides PATH and LEAPMUX_SSH_* env vars so newWorkerSshSupervisor's
// real ssh runner hits NewBridgeProxy with a local-IPC HubEndpoint and nil HubBridgeDial.
func TestSshHostService_RejectsLocalIPCHubEndpointWithoutHubBridgeDial(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script and unix listener")
	}

	socketURL := locallistentest.UniqueListenURL(t, "ssh-hub-local-reject")
	ln, err := locallisten.Listen(socketURL)
	require.NoError(t, err)
	var endpointAccepts atomic.Int32
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			endpointAccepts.Add(1)
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-acceptDone
	})

	fakeBinDir := t.TempDir()
	fakeSSH := filepath.Join(fakeBinDir, "ssh")
	metaJSON := `{"protocol":1,"version":"0.4.0","hub_key":"local-reject"}`
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  -G)\n" +
		"    printf 'hostname localbox.internal\\nport 22\\nuser alice\\n'\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"  -v)\n" +
		"    printf \"debug1: Host 'localbox.internal' is known and matches the ED25519 host key.\\nPermission denied (publickey).\\n\" >&2\n" +
		"    exit 255\n" +
		"    ;;\n" +
		"esac\n" +
		"case \" $* \" in\n" +
		"  *\" -O exit \"*) exit 0 ;;\n" +
		"esac\n" +
		"case \"$*\" in\n" +
		"  *\"/bin/sh -s\"*)\n" +
		"    printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=localbox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n__LEAPMUX_PROBE_END__\\n'\n" +
		"    while IFS= read -r line; do\n" +
		"      case \"$line\" in\n" +
		"        'REVIEWED_BINARY '*) echo REVIEWED_MISS ;;\n" +
		"        'EXEC_BRIDGE '*)\n" +
		"          IFS= read -r _\n" +
		"          printf '%s%s\\n' '" + sshworker.MuxSentinel + "' '" + metaJSON + "'\n" +
		"          cat >/dev/null\n" +
		"          exit 0\n" +
		"          ;;\n" +
		"        'PING') printf '__LEAPMUX_PONG__\\n' ;;\n" +
		"        'QUIT') exit 0 ;;\n" +
		"      esac\n" +
		"    done\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"  *_ssh-bridge*)\n" +
		"    IFS= read -r _\n" +
		"    printf '%s%s\\n' '" + sshworker.MuxSentinel + "' '" + metaJSON + "'\n" +
		"    cat >/dev/null\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"esac\n" +
		"printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=localbox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n'\n" +
		"exit 0\n"
	testutil.WriteExecutable(t, fakeSSH, script)

	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(sshworker.EnvSSHConfig, "")
	t.Setenv(sshworker.EnvSSHKnownHosts, "")
	t.Setenv(sshworker.EnvSSHWorkerBinary, "")

	svc, d := setupSshTestService(t, socketURL, true, nil)

	createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{
			Target:        "localbox.internal",
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		},
	})
	require.Empty(t, createW.errors)
	var created leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &created))
	hostID := created.GetHost().GetId()

	connW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
		Id:      hostID,
		Options: &leapmuxv1.SshConnectOptions{WaitBootstrapped: true},
	})
	require.Len(t, connW.errors, 1, "local IPC HubEndpoint without HubBridgeDial must fail cleanly")
	assert.Equal(t, int32(codes.Internal), connW.errors[0].code)
	assert.Contains(t, connW.errors[0].message, "local IPC endpoint")
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR, svc.sshSupervisor.Status(hostID).GetState())
	assert.Zero(t, endpointAccepts.Load(), "local IPC listener must never be dialed by SSH bridge proxy")
}

func TestSshHostService_AutoConnectRunsAsyncAndBatchesStartupPublishes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}
	t.Parallel()

	t.Run("zero subscribers skips all list queries during startup auto-connect", func(t *testing.T) {
		t.Parallel()

		fakeSSH := filepath.Join(t.TempDir(), "slow-ssh")
		testutil.WriteExecutable(t, fakeSSH, "#!/bin/sh\nexec sleep 30\n")

		svc, d := setupSshTestService(t, "https://hub.example.test", true, nil)
		sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
			Runner: &sshworker.Runner{
				SSHBinary:                   fakeSSH,
				ConfineIdentityFileToSSHDir: true,
			},
			Endpoint:        svc.HubEndpoint,
			PersistWorkerID: svc.persistSshHostWorkerID,
			OnStatusChange:  svc.handleSshStatusChange,
		})
		require.NoError(t, err)
		oldSup := svc.sshSupervisor
		svc.sshSupervisor = sup
		require.NoError(t, oldSup.Shutdown(context.Background()))

		var hostIDs []string
		for i := range 4 {
			w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
				Config: &leapmuxv1.SshHostConfig{
					Target:      fmt.Sprintf("auto-%d.internal", i),
					AutoConnect: true,
				},
			})
			require.Empty(t, w.errors)
			var resp leapmuxv1.CreateSshHostResponse
			require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
			hostIDs = append(hostIDs, resp.GetHost().GetId())
		}

		assert.Zero(t, svc.sshHostsCache.loads.Load(), "creating hosts with 0 subscribers must not query ListSshHostsByOwnerHub")

		svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})

		require.Eventually(t, func() bool {
			for _, id := range hostIDs {
				if svc.sshSupervisor.Status(id).GetState() != leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING {
					return false
				}
			}
			return true
		}, 5*time.Second, 10*time.Millisecond)

		assert.Zero(t, svc.sshHostsCache.loads.Load(),
			"auto-connect with 0 subscribers must skip publishSshHosts and execute 0 ListSshHostsByOwnerHub queries")
	})

	t.Run("active subscriber receives one consolidated startup snapshot instead of N partial snapshots", func(t *testing.T) {
		t.Parallel()

		fakeSSH := filepath.Join(t.TempDir(), "slow-ssh")
		testutil.WriteExecutable(t, fakeSSH, "#!/bin/sh\nexec sleep 30\n")

		svc, d := setupSshTestService(t, "https://hub.example.test", true, nil)
		sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
			Runner: &sshworker.Runner{
				SSHBinary:                   fakeSSH,
				ConfineIdentityFileToSSHDir: true,
			},
			Endpoint:        svc.HubEndpoint,
			PersistWorkerID: svc.persistSshHostWorkerID,
			OnStatusChange:  svc.handleSshStatusChange,
		})
		require.NoError(t, err)
		oldSup := svc.sshSupervisor
		svc.sshSupervisor = sup
		require.NoError(t, oldSup.Shutdown(context.Background()))

		for i := range 4 {
			w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
				Config: &leapmuxv1.SshHostConfig{
					Target:      fmt.Sprintf("batch-%d.internal", i),
					AutoConnect: true,
				},
			})
			require.Empty(t, w.errors)
		}

		owner := userid.MustNew("user-1")
		var (
			eventsMu sync.Mutex
			lists    [][]*leapmuxv1.SshHost
		)
		subCtx, cancelSub := context.WithCancel(context.Background())
		subReady := make(chan struct{})
		subDone := make(chan struct{})
		go func() {
			defer close(subDone)
			var once sync.Once
			opts := sshPrivateSubscribeOpts(owner, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS)
			_ = svc.PrivateEvents.SnapshotAndSubscribe(subCtx, owner, opts,
				func(_ context.Context, u userid.UserID) (PrivateSnapshotResult, error) {
					evts, err := svc.buildPrivateEventsSnapshot(subCtx, channel.LocalAgentCaller(u), opts)
					once.Do(func() { close(subReady) })
					return evts, err
				},
				func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
					if sc := evt.GetStateUpdate().GetSshHostsChanged(); sc != nil {
						eventsMu.Lock()
						lists = append(lists, sc.GetHosts())
						eventsMu.Unlock()
					}
					return nil
				},
			)
		}()
		<-subReady
		// Wait for the initial bootstrap snapshot to be recorded.
		require.Eventually(t, func() bool {
			eventsMu.Lock()
			defer eventsMu.Unlock()
			return len(lists) >= 1
		}, 5*time.Second, 5*time.Millisecond)
		loadsAfterBootstrap := svc.sshHostsCache.loads.Load()
		assert.Equal(t, int64(1), loadsAfterBootstrap, "bootstrap snapshot loads SQLite once")

		svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})

		// Wait until a live snapshot shows all 4 hosts CONNECTING.
		require.Eventually(t, func() bool {
			eventsMu.Lock()
			defer eventsMu.Unlock()
			if len(lists) < 2 {
				return false
			}
			last := lists[len(lists)-1]
			if len(last) != 4 {
				return false
			}
			for _, h := range last {
				if h.GetStatus().GetState() != leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING {
					return false
				}
			}
			return true
		}, 5*time.Second, 10*time.Millisecond)

		cancelSub()
		<-subDone

		eventsMu.Lock()
		defer eventsMu.Unlock()
		// The first post-bootstrap event must already have all 4 hosts in
		// CONNECTING state (never partial 1/4, 2/4, 3/4 snapshots).
		require.GreaterOrEqual(t, len(lists), 2)
		firstLive := lists[1]
		require.Len(t, firstLive, 4)
		for _, h := range firstLive {
			assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING, h.GetStatus().GetState(),
				"batched startup auto-connect must emit all auto-connect hosts together rather than partial O(N^2) snapshots")
		}
		assert.Equal(t, loadsAfterBootstrap, svc.sshHostsCache.loads.Load(),
			"startup auto-connect publishes must serve host rows from the decoded cache without re-querying SQLite")
	})
}

func TestSshHostService_CacheAndPublishDeduplication(t *testing.T) {
	t.Parallel()

	t.Run("progress ticks serve from cache and skip SQLite when unsubscribed", func(t *testing.T) {
		t.Parallel()

		svc, d := setupSshTestService(t, "https://hub.example.test", true, nil)
		owner := userid.MustNew("user-1")

		w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
			Config: &leapmuxv1.SshHostConfig{Target: "tickbox.internal", DisplayName: "Tick Box"},
		})
		require.Empty(t, w.errors)
		var created leapmuxv1.CreateSshHostResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &created))
		hostID := created.GetHost().GetId()

		// With 0 subscribers, 10 progress ticks perform 0 SQLite list loads.
		for pct := int32(5); pct <= 50; pct += 5 {
			svc.handleSshStatusChange("user-1", hostID, "", &leapmuxv1.SshHostStatus{
				State:           leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING,
				Stage:           leapmuxv1.SshHostStage_SSH_HOST_STAGE_UPLOADING_BINARY,
				ProgressPercent: pct,
			}, 0)
		}
		assert.Zero(t, svc.sshHostsCache.loads.Load(),
			"status ticks with 0 subscribers must never query SQLite")

		// Subscribe and let bootstrap populate the decoded cache once.
		var (
			receivedMu      sync.Mutex
			received        int
			lastDisplayName string
		)
		subCtx, cancelSub := context.WithCancel(context.Background())
		subReady := make(chan struct{})
		subDone := make(chan struct{})
		go func() {
			defer close(subDone)
			var once sync.Once
			opts := sshPrivateSubscribeOpts(owner, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS)
			_ = svc.PrivateEvents.SnapshotAndSubscribe(subCtx, owner, opts,
				func(_ context.Context, u userid.UserID) (PrivateSnapshotResult, error) {
					return svc.buildPrivateEventsSnapshot(subCtx, channel.LocalAgentCaller(u), opts)
				},
				func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
					if evt.GetStateUpdate().GetBootstrapComplete() != nil {
						once.Do(func() { close(subReady) })
					}
					if sc := evt.GetStateUpdate().GetSshHostsChanged(); sc != nil {
						receivedMu.Lock()
						received++
						if len(sc.GetHosts()) == 1 {
							lastDisplayName = sc.GetHosts()[0].GetConfig().GetDisplayName()
						}
						receivedMu.Unlock()
					}
					return nil
				},
			)
		}()
		<-subReady
		require.Eventually(t, func() bool {
			receivedMu.Lock()
			defer receivedMu.Unlock()
			return received >= 1
		}, 5*time.Second, 5*time.Millisecond)
		assert.Equal(t, int64(1), svc.sshHostsCache.loads.Load(), "cold bootstrap loads SQLite once")

		receivedMu.Lock()
		beforeTicks := received
		receivedMu.Unlock()
		// 10 progress ticks with an active subscriber reuse the cache (0 additional DB loads).
		for pct := int32(55); pct <= 100; pct += 5 {
			svc.handleSshStatusChange("user-1", hostID, "", &leapmuxv1.SshHostStatus{
				State:           leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING,
				Stage:           leapmuxv1.SshHostStage_SSH_HOST_STAGE_UPLOADING_BINARY,
				ProgressPercent: pct,
			}, 0)
		}
		require.Eventually(t, func() bool {
			receivedMu.Lock()
			defer receivedMu.Unlock()
			return received > beforeTicks
		}, 5*time.Second, 5*time.Millisecond)
		assert.Equal(t, int64(1), svc.sshHostsCache.loads.Load(),
			"progress ticks must serve decoded rows from cache without re-querying SQLite")

		// Updating the host invalidates the cache so the next publish reloads SQLite once.
		updW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
			Id: hostID,
			Config: &leapmuxv1.SshHostConfig{
				Target:      "tickbox.internal",
				DisplayName: "Tick Box Updated",
			},
		})
		require.Empty(t, updW.errors)
		require.Eventually(t, func() bool {
			receivedMu.Lock()
			defer receivedMu.Unlock()
			return lastDisplayName == "Tick Box Updated"
		}, 5*time.Second, 5*time.Millisecond)
		assert.Equal(t, int64(2), svc.sshHostsCache.loads.Load(),
			"DB mutation must invalidate cache and reload SQLite once")

		cancelSub()
		<-subDone
	})

	t.Run("mutations emit a single broadcast without intermediate supervisor duplicates", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX fake ssh script")
		}
		t.Parallel()

		probingMarker := filepath.Join(t.TempDir(), "probing")
		fakeSSH := filepath.Join(t.TempDir(), "fake-ssh")
		testutil.WriteExecutable(t, fakeSSH, "#!/bin/sh\n"+
			"case \"$*\" in\n"+
			"  *_ssh-bridge*)\n"+
			"    printf '{\"ok\":true,\"stopped\":true}\\n'\n"+
			"    exit 0\n"+
			"    ;;\n"+
			"esac\n"+
			"touch '"+probingMarker+"'\n"+
			"exec sleep 30\n")

		svc, d := setupSshTestService(t, "https://hub.example.test", true, nil)
		sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
			Runner: &sshworker.Runner{
				SSHBinary:                   fakeSSH,
				ConfineIdentityFileToSSHDir: true,
			},
			Endpoint:        svc.HubEndpoint,
			PersistWorkerID: svc.persistSshHostWorkerID,
			OnStatusChange:  svc.handleSshStatusChange,
		})
		require.NoError(t, err)
		oldSup := svc.sshSupervisor
		svc.sshSupervisor = sup
		require.NoError(t, oldSup.Shutdown(context.Background()))

		owner := userid.MustNew("user-1")
		subEvents := make(chan *leapmuxv1.WorkerPrivateEvent, 64)
		subCtx, cancelSub := context.WithCancel(context.Background())
		subReady := make(chan struct{})
		subDone := make(chan struct{})
		go func() {
			defer close(subDone)
			var once sync.Once
			opts := sshPrivateSubscribeOpts(owner, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
			_ = svc.PrivateEvents.SnapshotAndSubscribe(subCtx, owner, opts,
				func(_ context.Context, u userid.UserID) (PrivateSnapshotResult, error) {
					evts, err := svc.buildPrivateEventsSnapshot(subCtx, channel.LocalAgentCaller(u), opts)
					once.Do(func() { close(subReady) })
					return evts, err
				},
				func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
					subEvents <- evt
					return nil
				},
			)
		}()
		<-subReady

		// flushEvents publishes a barrier event through PrivateEventsBus and
		// returns every SshHostsChanged snapshot delivered before the barrier.
		var barrierSeq int
		flushEvents := func() [][]*leapmuxv1.SshHost {
			t.Helper()
			barrierSeq++
			marker := fmt.Sprintf("barrier-%d", barrierSeq)
			svc.PrivateEvents.PublishTabRevealCommand(owner, leapmuxv1.TabType_TAB_TYPE_AGENT, marker)
			var lists [][]*leapmuxv1.SshHost
			deadline := time.After(5 * time.Second)
			for {
				select {
				case evt := <-subEvents:
					if rev := evt.GetCommand().GetTabRevealCommand(); rev != nil && rev.GetTabId() == marker {
						return lists
					}
					if sc := evt.GetStateUpdate().GetSshHostsChanged(); sc != nil {
						lists = append(lists, sc.GetHosts())
					}
				case <-deadline:
					t.Fatalf("timed out waiting for private-event barrier %s", marker)
				}
			}
		}

		// waitForProbeStarted waits until fakeSSH creates probingMarker, which
		// happens strictly after Supervisor's synchronous "Probing remote host"
		// notifyStatus callback has returned.
		waitForProbeStarted := func() {
			t.Helper()
			require.Eventually(t, func() bool {
				_, statErr := os.Stat(probingMarker)
				return statErr == nil
			}, 5*time.Second, 5*time.Millisecond)
		}

		// Drain bootstrap event.
		bootstrapLists := flushEvents()
		require.Len(t, bootstrapLists, 1)
		assert.Empty(t, bootstrapLists[0])

		// 1. CreateSshHost with ConnectNow=true must coalesce create and connect
		// into CONNECTING directly (never emitting a DISCONNECTED broadcast first).
		createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
			Config:     &leapmuxv1.SshHostConfig{Target: "dedup-a.internal"},
			ConnectNow: true,
		})
		require.Empty(t, createW.errors)
		var created leapmuxv1.CreateSshHostResponse
		require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &created))
		hostID := created.GetHost().GetId()

		waitForProbeStarted()
		afterCreate := flushEvents()
		require.GreaterOrEqual(t, len(afterCreate), 1)
		require.LessOrEqual(t, len(afterCreate), 2, "CreateSshHost(ConnectNow=true) must not emit separate create + connect + probe broadcasts")
		for _, list := range afterCreate {
			require.Len(t, list, 1)
			assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING, list[0].GetStatus().GetState(),
				"CreateSshHost(ConnectNow=true) must never emit an intermediate DISCONNECTED broadcast")
		}

		// 2. DisconnectSshHost must emit exactly 1 DISCONNECTED broadcast (not 2).
		discW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDisconnectSshHostProcedure, &leapmuxv1.DisconnectSshHostRequest{
			Id: hostID,
		})
		require.Empty(t, discW.errors)
		afterDisc := flushEvents()
		require.Len(t, afterDisc, 1, "DisconnectSshHost must emit exactly 1 broadcast")
		require.Len(t, afterDisc[0], 1)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, afterDisc[0][0].GetStatus().GetState())

		// 3. Re-connect async, then UpdateSshHost changing Target: must emit
		// CONNECTING directly for the new target without an intermediate DISCONNECTED event.
		require.NoError(t, os.Remove(probingMarker))
		connW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
			Id: hostID,
		})
		require.Empty(t, connW.errors)
		waitForProbeStarted()
		_ = flushEvents()

		require.NoError(t, os.Remove(probingMarker))
		updW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
			Id:     hostID,
			Config: &leapmuxv1.SshHostConfig{Target: "dedup-b.internal"},
		})
		require.Empty(t, updW.errors)
		waitForProbeStarted()
		afterUpd := flushEvents()
		require.GreaterOrEqual(t, len(afterUpd), 1)
		require.LessOrEqual(t, len(afterUpd), 2, "UpdateSshHost must not emit 3 broadcasts")
		for _, list := range afterUpd {
			require.Len(t, list, 1)
			assert.Equal(t, "dedup-b.internal", list[0].GetConfig().GetTarget())
			assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING, list[0].GetStatus().GetState(),
				"UpdateSshHost on an active host must not emit an intermediate DISCONNECTED broadcast")
		}

		// 4. DeleteSshHost with StopRemoteWorker=true must emit exactly 1 empty-list
		// broadcast (suppressing the intermediate Disconnect broadcast).
		delW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, &leapmuxv1.DeleteSshHostRequest{
			Id:               hostID,
			StopRemoteWorker: true,
		})
		require.Empty(t, delW.errors)
		afterDel := flushEvents()
		require.Len(t, afterDel, 1, "DeleteSshHost(StopRemoteWorker=true) must emit exactly 1 broadcast")
		assert.Empty(t, afterDel[0], "DeleteSshHost(StopRemoteWorker=true) must emit deleted snapshot without intermediate DISCONNECTED event")

		// 5. EnsureSshHost creating a new host with WaitBootstrapped=false must
		// emit CONNECTING directly without an intermediate DISCONNECTED broadcast.
		require.NoError(t, os.Remove(probingMarker))
		ensW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, &leapmuxv1.EnsureSshHostRequest{
			Config: &leapmuxv1.SshHostConfig{Target: "dedup-c.internal"},
		})
		require.Empty(t, ensW.errors)
		waitForProbeStarted()
		afterEns := flushEvents()
		require.GreaterOrEqual(t, len(afterEns), 1)
		require.LessOrEqual(t, len(afterEns), 2, "EnsureSshHost(created=true, async) must not emit separate create + connect + probe broadcasts")
		for _, list := range afterEns {
			require.Len(t, list, 1)
			assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING, list[0].GetStatus().GetState(),
				"EnsureSshHost(created=true, async) must coalesce create and connect into CONNECTING")
		}

		cancelSub()
		<-subDone
	})
}

func TestSshHostService_ResolveDirectHubURLFallback(t *testing.T) {
	t.Parallel()

	t.Run("falls back to HTTP(S) HubEndpoint when DirectHubURL is nil", func(t *testing.T) {
		t.Parallel()
		svc, _ := setupSshTestService(t, "https://hub.example.test:8443", true, nil)
		assert.Equal(t, "https://hub.example.test:8443", svc.resolveDirectHubURL(context.Background()))
	})

	t.Run("returns empty for local IPC HubEndpoint when DirectHubURL is nil", func(t *testing.T) {
		t.Parallel()
		svc, _ := setupSshTestService(t, "unix:/tmp/solo-hub.sock", true, nil)
		assert.Empty(t, svc.resolveDirectHubURL(context.Background()))
	})

	t.Run("respects explicit DirectHubURL returning empty even with HTTPS HubEndpoint", func(t *testing.T) {
		t.Parallel()
		svc, _ := setupSshTestService(t, "https://hub.example.test", true, func(cfg *Config) {
			cfg.DirectHubURL = func(context.Context) string { return "" }
		})
		assert.Empty(t, svc.resolveDirectHubURL(context.Background()))
	})
}

type sshResetTestCapture struct {
	broker       *recordingServiceAuthBroker
	snapshotDB   *sql.DB
	envelopePath string
}

func setupForceHost(t *testing.T, capture *sshResetTestCapture, onStatus func(*leapmuxv1.SshHostStatus)) (*Service, *channel.Dispatcher, string, func() int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}

	exe, err := os.Executable()
	require.NoError(t, err)
	launchesFile := filepath.Join(t.TempDir(), "launches.log")
	fakeSSH := filepath.Join(t.TempDir(), "fake-ssh")
	bridgeEnv := "LEAPMUX_SSH_UPDATE_BRIDGE_MODE=connect"
	if capture != nil {
		capture.envelopePath = filepath.Join(t.TempDir(), "envelope.json")
		bridgeEnv += " LEAPMUX_SSH_CAPTURE_ENVELOPE=" + shellquote.POSIX.Arg(capture.envelopePath)
	}
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  -G)\n" +
		"    printf 'hostname forcebox.internal\\nport 22\\nuser alice\\n'\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"  -v)\n" +
		"    printf \"debug1: Host 'forcebox.internal' is known and matches the ED25519 host key.\\nPermission denied (publickey).\\n\" >&2\n" +
		"    exit 255\n" +
		"    ;;\n" +
		"esac\n" +
		"case \" $* \" in\n" +
		"  *\" -O exit \"*) exit 0 ;;\n" +
		"esac\n" +
		"case \"$*\" in\n" +
		"  *\"/bin/sh -s\"*)\n" +
		"    printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=forcebox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n__LEAPMUX_PROBE_END__\\n'\n" +
		"    while IFS= read -r line; do\n" +
		"      case \"$line\" in\n" +
		"        'REVIEWED_BINARY '*) echo REVIEWED_MISS ;;\n" +
		"        'EXEC_BRIDGE '*)\n" +
		"          printf 'launch\\n' >> " + shellquote.POSIX.Arg(launchesFile) + "\n" +
		"          " + bridgeEnv + " exec " + shellquote.POSIX.Arg(exe) + " -test.run=^TestHelperSshUpdateBridge$\n" +
		"          ;;\n" +
		"        'PING') printf '__LEAPMUX_PONG__\\n' ;;\n" +
		"        'QUIT') exit 0 ;;\n" +
		"      esac\n" +
		"    done\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"  *_ssh-bridge*)\n" +
		"    printf 'launch\\n' >> " + shellquote.POSIX.Arg(launchesFile) + "\n" +
		"    " + bridgeEnv + " exec " + shellquote.POSIX.Arg(exe) + " -test.run=^TestHelperSshUpdateBridge$\n" +
		"    ;;\n" +
		"esac\n" +
		"printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=forcebox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n'\n" +
		"exit 0\n"
	testutil.WriteExecutable(t, fakeSSH, script)

	launchCount := func() int {
		t.Helper()
		raw, readErr := os.ReadFile(launchesFile)
		if errors.Is(readErr, os.ErrNotExist) {
			return 0
		}
		require.NoError(t, readErr)
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" {
			return 0
		}
		return len(strings.Split(trimmed, "\n"))
	}

	hubSrv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	svc, d := setupSshTestService(t, hubSrv.URL, true, func(cfg *Config) {
		if capture == nil {
			return
		}
		// A read transaction on a separate WAL connection can hold the
		// original row while the other RPC runs a real write transaction.
		dbPath := filepath.Join(t.TempDir(), "worker.db")
		store, err := workerdb.Open(dbPath, sqlitedb.Config{})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, store.Close()) })
		require.NoError(t, workerdb.Migrate(t.Context(), store))
		cfg.DB = store
		cfg.SshAuthBroker = capture.broker
		capture.snapshotDB, err = sqlitedb.OpenReadOnly(t.Context(), dbPath)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, capture.snapshotDB.Close()) })
	})
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner: &sshworker.Runner{
			SSHBinary:                   fakeSSH,
			ConfineIdentityFileToSSHDir: true,
		},
		Endpoint:        svc.HubEndpoint,
		GatewayWorkerID: svc.WorkerID,
		HubScope:        svc.sshHubScopeURL(),
		AuthBroker:      svc.SshAuthBroker,
		PersistWorkerID: svc.persistSshHostWorkerID,
		OnStatusChange: func(owner, id, workerID string, status *leapmuxv1.SshHostStatus, last int64) {
			if onStatus != nil {
				onStatus(status)
			}
			svc.handleSshStatusChange(owner, id, workerID, status, last)
		},
	})
	require.NoError(t, err)
	oldSup := svc.sshSupervisor
	svc.sshSupervisor = sup
	require.NoError(t, oldSup.Shutdown(context.Background()))

	createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{
			Target:        "forcebox.internal",
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		},
	})
	require.Empty(t, createW.errors)
	var created leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &created))
	hostID := created.GetHost().GetId()

	return svc, d, hostID, launchCount
}

func TestSshHostService_AdmittedGeneration(t *testing.T) {
	t.Parallel()
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	svc, d, id, _ := setupForceHost(t, nil, func(st *leapmuxv1.SshHostStatus) {
		if st.GetGeneration() == 1 {
			select {
			case <-entered:
			default:
				close(entered)
				<-release
			}
		}
	})
	require.NoError(t, svc.persistSshHostWorkerID(t.Context(), "user-1", id, "saved"))
	saved, err := svc.getOwnedSshHost(t.Context(), userid.MustNew("user-1"), id)
	require.NoError(t, err)
	require.True(t, saved.LastConnectedAt.Valid)
	call := func(force bool) <-chan *testResponseWriter {
		done := make(chan *testResponseWriter, 1)
		go func() {
			w := newTestWriter()
			svc.handleConnectSshHost(t.Context(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.ConnectSshHostRequest{
				Id: id, ForceReconnect: force,
			}, w)
			done <- w
		}()
		return done
	}
	first := call(false)
	<-entered
	joined := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{Id: id})
	require.Empty(t, joined.errors)
	second := call(true)
	require.Eventually(t, func() bool { return svc.sshSupervisor.Status(id).GetGeneration() > 1 }, 10*time.Second, time.Millisecond)
	unblock()
	read := func(w *testResponseWriter) *leapmuxv1.SshHost {
		require.Empty(t, w.errors)
		var res leapmuxv1.ConnectSshHostResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &res))
		return res.GetHost()
	}
	a, b := read(<-first), read(<-second)
	assert.EqualValues(t, 1, a.GetStatus().GetGeneration())
	assert.Equal(t, "saved", a.GetWorkerId())
	assert.Equal(t, saved.LastConnectedAt.Time.UnixMilli(), a.GetLastConnectedAtMs())
	assert.Greater(t, b.GetStatus().GetGeneration(), a.GetStatus().GetGeneration())
	assert.Equal(t, b.GetStatus().GetGeneration(), svc.sshSupervisor.Status(id).GetGeneration())
}

func TestSshHostService_ResetPolicy(t *testing.T) {
	t.Parallel()
	for _, confirm := range []bool{true, false} {
		t.Run(fmt.Sprintf("confirm=%t", confirm), func(t *testing.T) {
			t.Parallel()
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			var held atomic.Bool
			svc, d, id, _ := setupForceHost(t, nil, func(*leapmuxv1.SshHostStatus) {
				if held.CompareAndSwap(false, true) {
					close(entered)
					<-release
				}
			})
			request := &leapmuxv1.ConnectSshHostRequest{Id: id, Options: &leapmuxv1.SshConnectOptions{RequireResetConfirmation: confirm}}
			first := newTestWriter()
			done := make(chan struct{})
			go func() {
				defer close(done)
				svc.handleConnectSshHost(t.Context(), channel.LocalAgentCaller(userid.MustNew("user-1")), request, first)
			}()
			<-entered
			join := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, request)
			require.Empty(t, join.errors)
			other := proto.CloneOf(request)
			other.Options.RequireResetConfirmation = !confirm
			mixed := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, other)
			unblock()
			<-done
			require.Empty(t, first.errors)
			require.Len(t, mixed.errors, 1)
			assert.Equal(t, int32(codes.FailedPrecondition), mixed.errors[0].code)
			other.ForceReconnect = true
			replacement := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, other)
			require.Empty(t, replacement.errors)
		})
	}
}

type sshHostLookupBarrierKey struct{}

type sshHostLookupBarrier struct {
	tx      *sql.Tx
	loaded  chan error
	release chan struct{}
}

type heldSshHostLookup struct{ db.DBTX }

func (d heldSshHostLookup) QueryRowContext(ctx context.Context, query string, arguments ...any) *sql.Row {
	barrier, ok := ctx.Value(sshHostLookupBarrierKey{}).(*sshHostLookupBarrier)
	if !ok || !strings.Contains(query, "-- name: GetSshHostByID :one") {
		return d.DBTX.QueryRowContext(ctx, query, arguments...)
	}
	// Establish the snapshot by executing the same lookup before the edit
	// can write, then return the saved row from that snapshot.
	rows, err := barrier.tx.QueryContext(ctx, query, arguments...)
	if err == nil {
		if !rows.Next() {
			err = rows.Err()
			if err == nil {
				err = sql.ErrNoRows
			}
		}
		err = errors.Join(err, rows.Close())
	}
	barrier.loaded <- err
	<-barrier.release
	return barrier.tx.QueryRowContext(ctx, query, arguments...)
}

func holdSshLookup(t *testing.T, capture *sshResetTestCapture, d *channel.Dispatcher, procedure string, req proto.Message) (func(), <-chan *testResponseWriter) {
	t.Helper()
	ctx := testutil.DeadlineContext(t)
	tx, err := capture.snapshotDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	require.NoError(t, err)
	barrier := &sshHostLookupBarrier{tx: tx, loaded: make(chan error, 1), release: make(chan struct{})}
	unblock := sync.OnceFunc(func() { close(barrier.release) })
	t.Cleanup(func() {
		unblock()
		_ = tx.Rollback()
	})
	response := make(chan *testResponseWriter, 1)
	go func() {
		result := dispatchSshRPCAs(t, context.WithValue(ctx, sshHostLookupBarrierKey{}, barrier), d, "user-1", procedure, req)
		_ = tx.Rollback()
		response <- result
	}()
	select {
	case loadErr := <-barrier.loaded:
		require.NoError(t, loadErr)
	case <-ctx.Done():
		t.Fatal("the SSH host lookup did not reach its barrier")
	}
	return unblock, response
}

func TestSshHostService_AdmissionDuringMutation(t *testing.T) {
	t.Parallel()
	for _, stop := range []bool{false, true} {
		t.Run(fmt.Sprintf("stop=%t", stop), func(t *testing.T) {
			t.Parallel()
			capture := sshResetTestCapture{broker: newRecordingServiceAuthBroker()}
			svc, d, id, launches := setupForceHost(t, &capture, nil)
			svc.Queries = db.New(heldSshHostLookup{svc.DB})
			force := &leapmuxv1.ConnectSshHostRequest{Id: id, ForceReconnect: true}
			const connect = leapmuxv1connect.SshHostServiceConnectSshHostProcedure
			var result *testResponseWriter
			if stop {
				release, done := holdSshLookup(t, &capture, d, leapmuxv1connect.SshHostServiceDisconnectSshHostProcedure, &leapmuxv1.DisconnectSshHostRequest{Id: id, StopRemoteWorker: true})
				result = dispatchSshRPC(t, d, connect, force)
				release()
				require.Empty(t, (<-done).errors)
				assert.Equal(t, 1, launches(), "only the remote stop should launch")
			} else {
				release, done := holdSshLookup(t, &capture, d, connect, force)
				removed := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, &leapmuxv1.DeleteSshHostRequest{Id: id})
				release()
				require.Empty(t, removed.errors)
				result = <-done
				assert.Zero(t, launches())
			}
			require.Len(t, result.errors, 1)
			assert.Equal(t, int32(codes.FailedPrecondition), result.errors[0].code)
			assert.Empty(t, svc.sshSupervisor.Status(id).GetRuntimeId())
		})
	}
}

func TestSshHostService_ResetTarget(t *testing.T) {
	t.Parallel()
	capture := sshResetTestCapture{broker: newRecordingServiceAuthBroker()}
	svc, d, id, launches := setupForceHost(t, &capture, nil)
	svc.Queries = db.New(heldSshHostLookup{svc.DB})
	holdLookup := func(procedure string, req proto.Message) (func(), <-chan *testResponseWriter) {
		return holdSshLookup(t, &capture, d, procedure, req)
	}
	connect := func(req *leapmuxv1.ConnectSshHostRequest) *testResponseWriter {
		return dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, req)
	}
	w := connect(&leapmuxv1.ConnectSshHostRequest{Id: id, Options: &leapmuxv1.SshConnectOptions{WaitBootstrapped: true}})
	require.Empty(t, w.errors)
	var res leapmuxv1.ConnectSshHostResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &res))
	host := res.GetHost()
	require.NotEmpty(t, host.GetWorkerId())
	reset := &leapmuxv1.ConnectSshHostRequest{
		Id: id, ForceReconnect: true,
		Options: &leapmuxv1.SshConnectOptions{RequireResetConfirmation: true, ResetStaleRegistration: true, RegistrationKey: "key"},
		ExpectedResetTarget: &leapmuxv1.SshRegistrationResetTarget{
			Config: host.GetConfig(), WorkerId: host.GetWorkerId(), Generation: host.GetStatus().GetGeneration(), RuntimeId: host.GetStatus().GetRuntimeId(),
		},
	}
	require.NotEmpty(t, reset.ExpectedResetTarget.RuntimeId)
	for _, mutate := range []func(*leapmuxv1.ConnectSshHostRequest){
		func(r *leapmuxv1.ConnectSshHostRequest) { r.ExpectedResetTarget = nil },
		func(r *leapmuxv1.ConnectSshHostRequest) { r.ExpectedResetTarget.Config = nil },
		func(r *leapmuxv1.ConnectSshHostRequest) { r.ExpectedResetTarget.RuntimeId = " " },
		func(r *leapmuxv1.ConnectSshHostRequest) { r.ExpectedResetTarget.Generation = 0 },
		func(r *leapmuxv1.ConnectSshHostRequest) { r.ExpectedResetTarget.WorkerId = "" },
		func(r *leapmuxv1.ConnectSshHostRequest) { r.Options.WaitBootstrapped = true },
		func(r *leapmuxv1.ConnectSshHostRequest) { r.Options.RequireResetConfirmation = false },
		func(r *leapmuxv1.ConnectSshHostRequest) { r.Options.ResetStaleRegistration = false },
		func(r *leapmuxv1.ConnectSshHostRequest) { r.Options.ExpectedHostKeyFingerprint = "untrusted" },
		func(r *leapmuxv1.ConnectSshHostRequest) { r.ForceReconnect = false },
	} {
		bad := proto.CloneOf(reset)
		mutate(bad)
		refusal := connect(bad)
		require.Len(t, refusal.errors, 1)
		assert.Equal(t, int32(codes.InvalidArgument), refusal.errors[0].code)
	}
	for _, mutate := range []func(*leapmuxv1.SshRegistrationResetTarget){
		func(target *leapmuxv1.SshRegistrationResetTarget) { target.Generation++ },
		func(target *leapmuxv1.SshRegistrationResetTarget) { target.WorkerId = "other" },
		func(target *leapmuxv1.SshRegistrationResetTarget) { target.RuntimeId = "old" },
		func(target *leapmuxv1.SshRegistrationResetTarget) { target.Config.Target = "old" },
	} {
		bad := proto.CloneOf(reset)
		mutate(bad.ExpectedResetTarget)
		refusal := connect(bad)
		require.Len(t, refusal.errors, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), refusal.errors[0].code)
	}
	assertCode := func(w *testResponseWriter, code codes.Code) {
		t.Helper()
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(code), w.errors[0].code)
		assert.Empty(t, w.responses)
	}
	addGrant := func(grantID string) {
		capture.broker.AddGrant(sshworker.ClaimedGrant{
			GrantID:         grantID,
			GatewayWorkerID: svc.WorkerID,
			HostID:          id,
			Action:          sshworker.SignInActionConnect,
		})
	}
	assertGrantCalls := func(expected ...string) {
		t.Helper()
		capture.broker.mu.Lock()
		defer capture.broker.mu.Unlock()
		require.Len(t, capture.broker.consumeCalls, len(expected))
		for i, grantID := range expected {
			assert.Equal(t, grantID, capture.broker.consumeCalls[i].grantID)
			assert.NotContains(t, capture.broker.grants, grantID)
		}
	}
	readEnvelope := func() sshworker.BootstrapEnvelope {
		t.Helper()
		raw, err := os.ReadFile(capture.envelopePath)
		require.NoError(t, err)
		var envelope sshworker.BootstrapEnvelope
		require.NoError(t, json.Unmarshal(raw, &envelope))
		return envelope
	}
	assertConnected := func() {
		t.Helper()
		require.Eventually(t, func() bool {
			return svc.sshSupervisor.Status(id).GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED
		}, 10*time.Second, time.Millisecond)
	}

	const connectProcedure = leapmuxv1connect.SshHostServiceConnectSshHostProcedure
	const updateProcedure = leapmuxv1connect.SshHostServiceUpdateSshHostProcedure
	otherHostConfig := &leapmuxv1.SshHostConfig{
		Target:        "independent.internal",
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
	}
	created := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: otherHostConfig,
	})
	require.Empty(t, created.errors)
	require.Len(t, created.responses, 1)
	var createdHost leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(created.responses[0].GetPayload(), &createdHost))
	otherHostID := createdHost.GetHost().GetId()
	require.NotEmpty(t, otherHostID)
	require.NotEqual(t, id, otherHostID)

	edit := proto.CloneOf(host.GetConfig())
	edit.RemoteDataDir = "/tmp/.leapmux-other"
	update := &leapmuxv1.UpdateSshHostRequest{Id: id, Config: edit}
	reset.Options.DesktopAuthGrantId = "grant-reset"
	addGrant(reset.Options.DesktopAuthGrantId)

	// A reset that reaches the row first must already hold the claim. A
	// load-before-claim implementation would let this real edit commit.
	releaseReset, resetResult := holdLookup(connectProcedure, reset)
	assertCode(dispatchSshRPCAs(t, t.Context(), d, "foreign", connectProcedure, reset), codes.PermissionDenied)
	assertCode(dispatchSshRPCAs(t, t.Context(), d, "foreign", updateProcedure, update), codes.PermissionDenied)
	assertCode(dispatchSshRPC(t, d, updateProcedure, update), codes.FailedPrecondition)
	assertCode(dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, &leapmuxv1.DeleteSshHostRequest{Id: id}), codes.FailedPrecondition)
	otherHostEdit := proto.CloneOf(createdHost.GetHost().GetConfig())
	otherHostEdit.RemoteDataDir = "/tmp/.leapmux-independent"
	otherHostUpdate := dispatchSshRPC(t, d, updateProcedure, &leapmuxv1.UpdateSshHostRequest{
		Id: otherHostID, Config: otherHostEdit,
	})
	require.Empty(t, otherHostUpdate.errors)
	otherHostRow, err := svc.getOwnedSshHost(t.Context(), userid.MustNew("user-1"), otherHostID)
	require.NoError(t, err)
	assert.Equal(t, otherHostEdit.GetRemoteDataDir(), sshRowToConfig(&otherHostRow).GetRemoteDataDir())
	assertGrantCalls()
	require.Equal(t, 1, launches())
	assert.False(t, readEnvelope().ResetStaleRegistration)
	releaseReset()
	require.Empty(t, (<-resetResult).errors)
	assertConnected()
	require.Equal(t, 2, launches())
	envelope := readEnvelope()
	assert.True(t, envelope.ResetStaleRegistration)
	assert.Equal(t, reset.ExpectedResetTarget.WorkerId, envelope.ExpectedResetWorkerID)
	assert.Equal(t, reset.Options.RegistrationKey, envelope.RegistrationKey)
	assertGrantCalls(reset.Options.DesktopAuthGrantId)

	// When the edit wins, it excludes the reset before the reset can launch
	// or consume credentials. Retrying the old confirmation after the edit
	// still fails, even with the replacement's latest generation.
	staleReset := proto.CloneOf(reset)
	staleReset.ExpectedResetTarget.Generation = svc.sshSupervisor.Status(id).GetGeneration()
	staleReset.Options.DesktopAuthGrantId = "grant-stale"
	addGrant(staleReset.Options.DesktopAuthGrantId)
	releaseEdit, editResult := holdLookup(updateProcedure, update)
	assertCode(connect(staleReset), codes.FailedPrecondition)
	require.Equal(t, 2, launches())
	assertGrantCalls(reset.Options.DesktopAuthGrantId)
	releaseEdit()
	require.Empty(t, (<-editResult).errors)
	assertConnected()
	saved, err := svc.getOwnedSshHost(t.Context(), userid.MustNew("user-1"), id)
	require.NoError(t, err)
	assert.Equal(t, edit.GetRemoteDataDir(), sshRowToConfig(&saved).GetRemoteDataDir())
	staleReset.ExpectedResetTarget.Generation = svc.sshSupervisor.Status(id).GetGeneration()
	assertCode(connect(staleReset), codes.FailedPrecondition)
	require.Equal(t, 3, launches())
	envelope = readEnvelope()
	assert.False(t, envelope.ResetStaleRegistration)
	assert.Empty(t, envelope.RegistrationKey)
	assert.Equal(t, edit.GetRemoteDataDir(), envelope.RemoteDataDir)
	assertGrantCalls(reset.Options.DesktopAuthGrantId)
	assert.True(t, capture.broker.HasValidGrant(staleReset.Options.DesktopAuthGrantId, svc.WorkerID, id, edit, []sshworker.SignInAction{sshworker.SignInActionConnect}))
	require.NoError(t, svc.sshSupervisor.Disconnect(t.Context(), id, false))
	assertCode(connect(reset), codes.FailedPrecondition)
	removed := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, &leapmuxv1.DeleteSshHostRequest{Id: id})
	require.Empty(t, removed.errors)
	missing := connect(reset)
	require.Len(t, missing.errors, 1)
	assert.Equal(t, int32(codes.NotFound), missing.errors[0].code)
}

func TestSshHostService_ConnectForceReconnect(t *testing.T) {
	t.Parallel()
	svc, d, hostID, launchCount := setupForceHost(t, nil, nil)

	// Initial connect reaches CONNECTED at generation gen1.
	connW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
		Id:      hostID,
		Options: &leapmuxv1.SshConnectOptions{WaitBootstrapped: true},
	})
	require.Empty(t, connW.errors)
	var connResp leapmuxv1.ConnectSshHostResponse
	require.NoError(t, proto.Unmarshal(connW.responses[0].GetPayload(), &connResp))
	require.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, connResp.GetHost().GetStatus().GetState())
	gen1 := connResp.GetHost().GetStatus().GetGeneration()
	require.Greater(t, gen1, uint64(0))
	require.Equal(t, 1, launchCount())

	owner := userid.MustNew("user-1")
	subEvents := make(chan *leapmuxv1.WorkerPrivateEvent, 64)
	subCtx, cancelSub := context.WithCancel(context.Background())
	subReady := make(chan struct{})
	subDone := make(chan struct{})
	go func() {
		defer close(subDone)
		var once sync.Once
		opts := sshPrivateSubscribeOpts(owner, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
		_ = svc.PrivateEvents.SnapshotAndSubscribe(subCtx, owner, opts,
			func(_ context.Context, u userid.UserID) (PrivateSnapshotResult, error) {
				evts, err := svc.buildPrivateEventsSnapshot(subCtx, channel.LocalAgentCaller(u), opts)
				once.Do(func() { close(subReady) })
				return evts, err
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				select {
				case subEvents <- evt:
					return nil
				case <-subCtx.Done():
					return subCtx.Err()
				}
			},
		)
	}()
	t.Cleanup(func() {
		cancelSub()
		<-subDone
	})
	<-subReady

	var barrierSeq int
	flushEvents := func() [][]*leapmuxv1.SshHost {
		t.Helper()
		barrierSeq++
		marker := fmt.Sprintf("force-reconnect-barrier-%d", barrierSeq)
		svc.PrivateEvents.PublishTabRevealCommand(owner, leapmuxv1.TabType_TAB_TYPE_AGENT, marker)
		var lists [][]*leapmuxv1.SshHost
		deadline := time.After(30 * time.Second)
		for {
			select {
			case evt := <-subEvents:
				if rev := evt.GetCommand().GetTabRevealCommand(); rev != nil && rev.GetTabId() == marker {
					return lists
				}
				if sc := evt.GetStateUpdate().GetSshHostsChanged(); sc != nil {
					lists = append(lists, sc.GetHosts())
				}
			case <-deadline:
				t.Fatalf("timed out waiting for private-event barrier %s", marker)
			}
		}
	}

	// Drain initial bootstrap snapshot.
	bootstrapLists := flushEvents()
	require.Len(t, bootstrapLists, 1)
	require.Len(t, bootstrapLists[0], 1)
	assert.Equal(t, gen1, bootstrapLists[0][0].GetStatus().GetGeneration())

	// Plain ConnectSshHost (ForceReconnect=false) against an already-connected host
	// keeps the existing bridge and generation.
	noopW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
		Id:      hostID,
		Options: &leapmuxv1.SshConnectOptions{WaitBootstrapped: true},
	})
	require.Empty(t, noopW.errors)
	var noopResp leapmuxv1.ConnectSshHostResponse
	require.NoError(t, proto.Unmarshal(noopW.responses[0].GetPayload(), &noopResp))
	assert.Equal(t, gen1, noopResp.GetHost().GetStatus().GetGeneration())
	assert.Equal(t, 1, launchCount())
	assert.Empty(t, flushEvents())

	// ConnectSshHost with ForceReconnect=true (WaitBootstrapped=true) advances the
	// host generation and launches a fresh bridge without emitting DISCONNECTED.
	forceW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
		Id:             hostID,
		Options:        &leapmuxv1.SshConnectOptions{WaitBootstrapped: true},
		ForceReconnect: true,
	})
	require.Empty(t, forceW.errors)
	var forceResp leapmuxv1.ConnectSshHostResponse
	require.NoError(t, proto.Unmarshal(forceW.responses[0].GetPayload(), &forceResp))
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, forceResp.GetHost().GetStatus().GetState())
	gen2 := forceResp.GetHost().GetStatus().GetGeneration()
	assert.Greater(t, gen2, gen1, "ConnectSshHost(ForceReconnect=true) must advance host generation")
	assert.Equal(t, 2, launchCount(), "ConnectSshHost(ForceReconnect=true) must launch a fresh bridge")

	afterForce := flushEvents()
	require.NotEmpty(t, afterForce, "ConnectSshHost(ForceReconnect=true) must publish updated host snapshots")
	for _, list := range afterForce {
		require.Len(t, list, 1)
		assert.NotEqual(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, list[0].GetStatus().GetState(),
			"ConnectSshHost(ForceReconnect=true) must not emit SSH_HOST_STATE_DISCONNECTED")
	}
	finalForce := afterForce[len(afterForce)-1][0]
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, finalForce.GetStatus().GetState())
	assert.Equal(t, gen2, finalForce.GetStatus().GetGeneration())

	// ConnectSshHost with ForceReconnect=true (WaitBootstrapped=false / async)
	// also advances generation immediately and converges without emitting DISCONNECTED.
	asyncW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
		Id:             hostID,
		ForceReconnect: true,
	})
	require.Empty(t, asyncW.errors)
	var asyncResp leapmuxv1.ConnectSshHostResponse
	require.NoError(t, proto.Unmarshal(asyncW.responses[0].GetPayload(), &asyncResp))
	gen3 := asyncResp.GetHost().GetStatus().GetGeneration()
	assert.Greater(t, gen3, gen2, "async ConnectSshHost(ForceReconnect=true) must advance host generation")
	assert.NotEqual(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, asyncResp.GetHost().GetStatus().GetState())

	deadline := time.After(30 * time.Second)
	var reachedGen3 bool
	for !reachedGen3 {
		select {
		case evt := <-subEvents:
			sc := evt.GetStateUpdate().GetSshHostsChanged()
			if sc == nil {
				continue
			}
			require.Len(t, sc.GetHosts(), 1)
			st := sc.GetHosts()[0].GetStatus()
			assert.NotEqual(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, st.GetState(),
				"async ConnectSshHost(ForceReconnect=true) must not emit SSH_HOST_STATE_DISCONNECTED")
			if st.GetGeneration() == gen3 && st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED {
				reachedGen3 = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for async ForceReconnect generation %d to reach CONNECTED", gen3)
		}
	}
	for _, list := range flushEvents() {
		require.Len(t, list, 1)
		assert.NotEqual(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, list[0].GetStatus().GetState())
	}
	assert.Equal(t, 3, launchCount())
}

func TestSshHostService_CreateConnectNowHonorsConnectOptions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}
	t.Parallel()

	exe, err := os.Executable()
	require.NoError(t, err)
	envelopeFile := filepath.Join(t.TempDir(), "envelope.json")
	fakeSSH := filepath.Join(t.TempDir(), "fake-ssh")
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  -G)\n" +
		"    printf 'hostname createbox.internal\\nport 22\\nuser alice\\n'\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"  -v)\n" +
		"    printf \"debug1: Host 'createbox.internal' is known and matches the ED25519 host key.\\nPermission denied (publickey).\\n\" >&2\n" +
		"    exit 255\n" +
		"    ;;\n" +
		"esac\n" +
		"case \" $* \" in\n" +
		"  *\" -O exit \"*) exit 0 ;;\n" +
		"esac\n" +
		"case \"$*\" in\n" +
		"  *\"/bin/sh -s\"*)\n" +
		"    printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=createbox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n__LEAPMUX_PROBE_END__\\n'\n" +
		"    while IFS= read -r line; do\n" +
		"      case \"$line\" in\n" +
		"        'REVIEWED_BINARY '*) echo REVIEWED_MISS ;;\n" +
		"        'EXEC_BRIDGE '*)\n" +
		"          LEAPMUX_SSH_UPDATE_BRIDGE_MODE=connect LEAPMUX_SSH_CAPTURE_ENVELOPE=" + shellquote.POSIX.Arg(envelopeFile) + " exec " + shellquote.POSIX.Arg(exe) + " -test.run=^TestHelperSshUpdateBridge$\n" +
		"          ;;\n" +
		"        'PING') printf '__LEAPMUX_PONG__\\n' ;;\n" +
		"        'QUIT') exit 0 ;;\n" +
		"      esac\n" +
		"    done\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"  *_ssh-bridge*)\n" +
		"    LEAPMUX_SSH_UPDATE_BRIDGE_MODE=connect LEAPMUX_SSH_CAPTURE_ENVELOPE=" + shellquote.POSIX.Arg(envelopeFile) + " exec " + shellquote.POSIX.Arg(exe) + " -test.run=^TestHelperSshUpdateBridge$\n" +
		"    ;;\n" +
		"esac\n" +
		"printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=createbox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n'\n" +
		"exit 0\n"
	testutil.WriteExecutable(t, fakeSSH, script)

	hubSrv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	svc, d := setupSshTestService(t, hubSrv.URL, true, nil)
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner: &sshworker.Runner{
			SSHBinary:                   fakeSSH,
			ConfineIdentityFileToSSHDir: true,
		},
		Endpoint:        svc.HubEndpoint,
		PersistWorkerID: svc.persistSshHostWorkerID,
		OnStatusChange:  svc.handleSshStatusChange,
	})
	require.NoError(t, err)
	oldSup := svc.sshSupervisor
	svc.sshSupervisor = sup
	require.NoError(t, oldSup.Shutdown(context.Background()))

	createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{
			Target:        "createbox.internal",
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		},
		ConnectNow: true,
		Options: &leapmuxv1.SshConnectOptions{
			WaitBootstrapped:       true,
			ResetStaleRegistration: true,
			RegistrationKey:        "  reg-key-create  ",
		},
	})
	require.Empty(t, createW.errors)
	var createResp leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &createResp))
	host := createResp.GetHost()
	require.NotNil(t, host)
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, host.GetStatus().GetState())
	assert.Equal(t, "wrk-old-a", host.GetWorkerId())
	assert.Greater(t, host.GetLastConnectedAtMs(), int64(0))

	rawEnvelope, err := os.ReadFile(envelopeFile)
	require.NoError(t, err)
	var env sshworker.BootstrapEnvelope
	require.NoError(t, json.Unmarshal(rawEnvelope, &env))
	assert.Equal(t, "reg-key-create", env.RegistrationKey)
	assert.True(t, env.ResetStaleRegistration)
}

type recordedConsumeCall struct {
	grantID         string
	gatewayWorkerID string
	hostID          string
	allowedActions  []sshworker.SignInAction
}

type recordedPrepareCall struct {
	hostRowID             string
	ownerUserID           string
	hubScope              string
	claimedGrantID        string
	claimedAction         sshworker.SignInAction
	allowSilentVaultReuse bool
}

type recordingServiceAuthBroker struct {
	mu           sync.Mutex
	grants       map[string]sshworker.ClaimedGrant
	consumeCalls []recordedConsumeCall
	prepareCalls []recordedPrepareCall
	forgetCalls  []string
	forgetHook   func(ctx context.Context, hostRowID string) error
}

func newRecordingServiceAuthBroker() *recordingServiceAuthBroker {
	return &recordingServiceAuthBroker{
		grants: make(map[string]sshworker.ClaimedGrant),
	}
}

func (b *recordingServiceAuthBroker) AddGrant(g sshworker.ClaimedGrant) {
	b.mu.Lock()
	b.grants[g.GrantID] = g
	b.mu.Unlock()
}

func (b *recordingServiceAuthBroker) HasValidGrant(grantID, gatewayWorkerID, hostID string, _ *leapmuxv1.SshHostConfig, allowedActions []sshworker.SignInAction) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	g, ok := b.grants[grantID]
	if !ok || g.GatewayWorkerID != gatewayWorkerID {
		return false
	}
	if g.HostID != "" && g.HostID != hostID {
		return false
	}
	for _, a := range allowedActions {
		if a == g.Action {
			return true
		}
	}
	return false
}

func (b *recordingServiceAuthBroker) ConsumeGrant(grantID, gatewayWorkerID, hostID string, cfg *leapmuxv1.SshHostConfig, allowedActions []sshworker.SignInAction) (*sshworker.ClaimedGrant, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.consumeCalls = append(b.consumeCalls, recordedConsumeCall{
		grantID:         grantID,
		gatewayWorkerID: gatewayWorkerID,
		hostID:          hostID,
		allowedActions:  append([]sshworker.SignInAction(nil), allowedActions...),
	})
	_ = cfg
	g, ok := b.grants[grantID]
	if !ok || g.GatewayWorkerID != gatewayWorkerID {
		return nil, false
	}
	if g.HostID != "" && g.HostID != hostID {
		return nil, false
	}
	matched := false
	for _, a := range allowedActions {
		if a == g.Action {
			matched = true
			break
		}
	}
	if !matched {
		return nil, false
	}
	delete(b.grants, grantID)
	cp := g
	return &cp, true
}

func (b *recordingServiceAuthBroker) PrepareAttempt(ctx context.Context, req sshworker.PrepareAttemptRequest) (*sshworker.AttemptHandle, error) {
	rec := recordedPrepareCall{
		hostRowID:             req.HostRowID,
		ownerUserID:           req.OwnerUserID,
		hubScope:              req.HubScope,
		allowSilentVaultReuse: req.AllowSilentVaultReuse,
	}
	if req.ClaimedGrant != nil {
		rec.claimedGrantID = req.ClaimedGrant.GrantID
		rec.claimedAction = req.ClaimedGrant.Action
	}
	b.mu.Lock()
	b.prepareCalls = append(b.prepareCalls, rec)
	b.mu.Unlock()
	return &sshworker.AttemptHandle{
		AttemptCtx:              ctx,
		InteractiveEligible:     true,
		VerifiedHopFingerprints: "fp-test",
		UsedKeyIDs:              func() []string { return nil },
		CommitPendingSaves:      func(context.Context) error { return nil },
		OnAuthFailed:            func() {},
		Close:                   func() {},
	}, nil
}

func (b *recordingServiceAuthBroker) AcquireBridgeUse(...string) {}
func (b *recordingServiceAuthBroker) ReleaseBridgeUse(...string) {}

func (b *recordingServiceAuthBroker) ForgetHostCredentials(ctx context.Context, hostRowID string) error {
	b.mu.Lock()
	b.forgetCalls = append(b.forgetCalls, hostRowID)
	hook := b.forgetHook
	b.mu.Unlock()
	if hook != nil {
		return hook(ctx, hostRowID)
	}
	return nil
}

func (b *recordingServiceAuthBroker) ResolveVerifiedHopFingerprints(context.Context, *sshworker.Runner, *leapmuxv1.SshHostConfig) string {
	return "fp-test"
}

func (b *recordingServiceAuthBroker) RegisterParkedTestCanceller(func(string) bool, func()) func() {
	return func() {}
}

func writeFakeSingleSessionSSH(t *testing.T, launchesFile, quitFile string) string {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	fakeSSH := filepath.Join(t.TempDir(), "fake-ssh")
	logLaunch := ""
	if launchesFile != "" {
		logLaunch = "printf 'launch\\n' >> " + shellquote.POSIX.Arg(launchesFile) + "\n"
	}
	logQuit := ""
	if quitFile != "" {
		logQuit = "printf 'quit\\n' >> " + shellquote.POSIX.Arg(quitFile) + "\n"
	}
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  -G)\n" +
		"    printf 'hostname testbox.internal\\nport 22\\nuser alice\\n'\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"  -v)\n" +
		"    printf \"debug1: Host 'testbox.internal' is known and matches the ED25519 host key.\\nPermission denied (publickey).\\n\" >&2\n" +
		"    exit 255\n" +
		"    ;;\n" +
		"esac\n" +
		"case \"$*\" in\n" +
		"  *\"/bin/sh -s\"*)\n" +
		"    " + logLaunch +
		"    printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=testbox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n__LEAPMUX_PROBE_END__\\n'\n" +
		"    while IFS= read -r line; do\n" +
		"      case \"$line\" in\n" +
		"        'REVIEWED_BINARY '*) echo REVIEWED_MISS ;;\n" +
		"        'EXEC_BRIDGE '*) LEAPMUX_SSH_UPDATE_BRIDGE_MODE=connect exec " + shellquote.POSIX.Arg(exe) + " -test.run=^TestHelperSshUpdateBridge$ ;;\n" +
		"        'PING') printf '__LEAPMUX_PONG__\\n' ;;\n" +
		"        'QUIT') " + logQuit + " exit 0 ;;\n" +
		"      esac\n" +
		"    done\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"esac\n" +
		"exit 0\n"
	testutil.WriteExecutable(t, fakeSSH, script)
	return fakeSSH
}

func TestHandleConnectAndTestForwardDesktopAuthGrant(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}
	t.Parallel()

	// 1. hasAnySshConnectOption & parseSshConnectOptions forward grant ID and never set AllowSilentVaultReuse.
	assert.True(t, hasAnySshConnectOption(&leapmuxv1.SshConnectOptions{DesktopAuthGrantId: "grant-1"}))
	wCheck := newTestWriter()
	parsed, ok := parseSshConnectOptions(&leapmuxv1.SshConnectOptions{DesktopAuthGrantId: "  grant-1  "}, nil, wCheck)
	require.True(t, ok)
	assert.Equal(t, "grant-1", parsed.DesktopAuthGrantID)
	assert.False(t, parsed.AllowSilentVaultReuse, "external RPCs must never set AllowSilentVaultReuse")

	broker := newRecordingServiceAuthBroker()
	hubSrv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	svc, d := setupSshTestService(t, hubSrv.URL, true, func(cfg *Config) {
		cfg.SshAuthBroker = broker
	})
	fakeSSH := writeFakeSingleSessionSSH(t, "", "")
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner:          &sshworker.Runner{SSHBinary: fakeSSH, ConfineIdentityFileToSSHDir: true},
		GatewayWorkerID: svc.WorkerID,
		HubScope:        svc.sshHubScopeURL(),
		AuthBroker:      broker,
		Endpoint:        svc.HubEndpoint,
		PersistWorkerID: svc.persistSshHostWorkerID,
		OnStatusChange:  svc.handleSshStatusChange,
	})
	require.NoError(t, err)
	oldSup := svc.sshSupervisor
	svc.sshSupervisor = sup
	require.NoError(t, oldSup.Shutdown(context.Background()))

	// CreateSshHost with connect_now=false rejects desktop_auth_grant_id.
	badCreate := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config:     &leapmuxv1.SshHostConfig{Target: "rejectbox.internal"},
		ConnectNow: false,
		Options:    &leapmuxv1.SshConnectOptions{DesktopAuthGrantId: "grant-reject"},
	})
	require.Len(t, badCreate.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), badCreate.errors[0].code)

	// 2. TestSshHost forwards grant, owner, and hub scope, and parks session.
	broker.AddGrant(sshworker.ClaimedGrant{
		GrantID:         "grant-test-1",
		GatewayWorkerID: svc.WorkerID,
		Action:          sshworker.SignInActionTest,
	})
	testW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceTestSshHostProcedure, &leapmuxv1.TestSshHostRequest{
		Config:             &leapmuxv1.SshHostConfig{Target: "testbox.internal"},
		DesktopAuthGrantId: "  grant-test-1  ",
	})
	require.Empty(t, testW.errors)
	var testResp leapmuxv1.TestSshHostResponse
	require.NoError(t, proto.Unmarshal(testW.responses[0].GetPayload(), &testResp))
	assert.True(t, testResp.GetResult().GetReachable())
	assert.True(t, testResp.GetResult().GetParkedSessionReady())

	broker.mu.Lock()
	require.Len(t, broker.consumeCalls, 1)
	assert.Equal(t, "grant-test-1", broker.consumeCalls[0].grantID)
	assert.Equal(t, svc.WorkerID, broker.consumeCalls[0].gatewayWorkerID)
	assert.Equal(t, []sshworker.SignInAction{sshworker.SignInActionTest}, broker.consumeCalls[0].allowedActions)
	require.Len(t, broker.prepareCalls, 1)
	assert.Equal(t, "user-1", broker.prepareCalls[0].ownerUserID)
	assert.Equal(t, svc.sshHubScopeURL(), broker.prepareCalls[0].hubScope)
	assert.Equal(t, "grant-test-1", broker.prepareCalls[0].claimedGrantID)
	assert.False(t, broker.prepareCalls[0].allowSilentVaultReuse)
	broker.mu.Unlock()

	// 3. ConnectSshHost forwards grant and never sets AllowSilentVaultReuse.
	createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{
			Target:        "connbox.internal",
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
			AutoConnect:   true,
		},
	})
	require.Empty(t, createW.errors)
	var createResp leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &createResp))
	hostID := createResp.GetHost().GetId()

	broker.AddGrant(sshworker.ClaimedGrant{
		GrantID:         "grant-conn-1",
		GatewayWorkerID: svc.WorkerID,
		HostID:          hostID,
		Action:          sshworker.SignInActionConnect,
	})
	connW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
		Id: hostID,
		Options: &leapmuxv1.SshConnectOptions{
			WaitBootstrapped:   true,
			DesktopAuthGrantId: "grant-conn-1",
		},
	})
	require.Empty(t, connW.errors)

	broker.mu.Lock()
	require.Len(t, broker.consumeCalls, 2)
	assert.Equal(t, "grant-conn-1", broker.consumeCalls[1].grantID)
	assert.Equal(t, []sshworker.SignInAction{sshworker.SignInActionConnect, sshworker.SignInActionAdoptTest}, broker.consumeCalls[1].allowedActions)
	require.Len(t, broker.prepareCalls, 2)
	assert.Equal(t, "grant-conn-1", broker.prepareCalls[1].claimedGrantID)
	assert.Equal(t, svc.sshHubScopeURL(), broker.prepareCalls[1].hubScope)
	assert.False(t, broker.prepareCalls[1].allowSilentVaultReuse)
	broker.mu.Unlock()

	// 4. Internal runSshAutoConnect sets AllowSilentVaultReuse=true with no grant.
	require.NoError(t, svc.sshSupervisor.Disconnect(context.Background(), hostID, false))
	svc.runSshAutoConnect(context.Background(), userid.MustNew("user-1"), svc.sshHubScopeURL())
	require.Eventually(t, func() bool {
		broker.mu.Lock()
		defer broker.mu.Unlock()
		return len(broker.prepareCalls) >= 3
	}, 5*time.Second, 20*time.Millisecond)

	broker.mu.Lock()
	autoCall := broker.prepareCalls[len(broker.prepareCalls)-1]
	broker.mu.Unlock()
	assert.True(t, autoCall.allowSilentVaultReuse, "runSshAutoConnect must enable silent vault reuse")
	assert.Empty(t, autoCall.claimedGrantID)
}

func TestHandleUpdateSshHostConnectNowAdoptTestAndSelectiveParkInvalidation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}
	t.Parallel()

	broker := newRecordingServiceAuthBroker()
	hubSrv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	svc, d := setupSshTestService(t, hubSrv.URL, true, func(cfg *Config) {
		cfg.SshAuthBroker = broker
	})
	launchesFile := filepath.Join(t.TempDir(), "launches.log")
	envelopeFile := filepath.Join(t.TempDir(), "envelope.json")
	exe, err := os.Executable()
	require.NoError(t, err)
	fakeSSH := filepath.Join(t.TempDir(), "fake-ssh")
	testutil.WriteExecutable(t, fakeSSH, "#!/bin/sh\n"+
		"case \"$1\" in\n"+
		"  -G) printf 'hostname box.internal\\nport 22\\nuser alice\\n'; exit 0 ;;\n"+
		"esac\n"+
		"echo launch >> "+shellquote.POSIX.Arg(launchesFile)+"\n"+
		"case \"$*\" in\n"+
		"  *\"/bin/sh -s\"*)\n"+
		"    printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=box\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n__LEAPMUX_PROBE_END__\\n'\n"+
		"    while IFS= read -r line; do\n"+
		"      case \"$line\" in\n"+
		"        'REVIEWED_BINARY '*) echo REVIEWED_MISS ;;\n"+
		"        'EXEC_BRIDGE '*) LEAPMUX_SSH_UPDATE_BRIDGE_MODE=connect LEAPMUX_SSH_CAPTURE_ENVELOPE="+shellquote.POSIX.Arg(envelopeFile)+" exec "+shellquote.POSIX.Arg(exe)+" -test.run=^TestHelperSshUpdateBridge$ ;;\n"+
		"        'PING') printf '__LEAPMUX_PONG__\\n' ;;\n"+
		"        'QUIT') exit 0 ;;\n"+
		"      esac\n"+
		"    done\n"+
		"    exit 0\n"+
		"    ;;\n"+
		"esac\n"+
		"exit 0\n")
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner:          &sshworker.Runner{SSHBinary: fakeSSH, ConfineIdentityFileToSSHDir: true},
		GatewayWorkerID: svc.WorkerID,
		HubScope:        svc.sshHubScopeURL(),
		AuthBroker:      broker,
		Endpoint:        svc.HubEndpoint,
		PersistWorkerID: svc.persistSshHostWorkerID,
		OnStatusChange:  svc.handleSshStatusChange,
	})
	require.NoError(t, err)
	oldSup := svc.sshSupervisor
	svc.sshSupervisor = sup
	require.NoError(t, oldSup.Shutdown(context.Background()))

	launchCount := func() int {
		raw, readErr := os.ReadFile(launchesFile)
		if errors.Is(readErr, os.ErrNotExist) {
			return 0
		}
		require.NoError(t, readErr)
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" {
			return 0
		}
		return len(strings.Split(trimmed, "\n"))
	}

	// Create and connect host on old target so wasActive is true.
	oldCfg := &leapmuxv1.SshHostConfig{
		Target:        "old.internal",
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
	}
	createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config:     oldCfg,
		ConnectNow: true,
		Options:    &leapmuxv1.SshConnectOptions{WaitBootstrapped: true},
	})
	require.Empty(t, createW.errors)
	var createResp leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &createResp))
	hostID := createResp.GetHost().GetId()
	require.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, createResp.GetHost().GetStatus().GetState())
	genBeforeUpdate := createResp.GetHost().GetStatus().GetGeneration()
	require.Equal(t, uint64(1), genBeforeUpdate)

	newCfg := &leapmuxv1.SshHostConfig{
		Target:        "new.internal",
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
	}

	// (a) connect_now=false with non-empty options must be rejected with InvalidArgument before touching DB.
	for _, tc := range []struct {
		name string
		opts *leapmuxv1.SshConnectOptions
	}{
		{"registration_key", &leapmuxv1.SshConnectOptions{RegistrationKey: "stray-key"}},
		{"desktop_auth_grant_id", &leapmuxv1.SshConnectOptions{DesktopAuthGrantId: "grant-stray"}},
		{"trust_host_key", &leapmuxv1.SshConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: "SHA256:abc"}},
		{"wait_bootstrapped", &leapmuxv1.SshConnectOptions{WaitBootstrapped: true}},
	} {
		badOptsW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
			Id:         hostID,
			Config:     newCfg,
			ConnectNow: false,
			Options:    tc.opts,
		})
		require.Len(t, badOptsW.errors, 1, "connect_now=false with %s must fail", tc.name)
		assert.Equal(t, int32(codes.InvalidArgument), badOptsW.errors[0].code, "connect_now=false with %s", tc.name)
	}

	// connect_now=true with invalid options must also fail InvalidArgument before touching DB.
	badTrustW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
		Id:         hostID,
		Config:     newCfg,
		ConnectNow: true,
		Options:    &leapmuxv1.SshConnectOptions{TrustHostKey: true},
	})
	require.Len(t, badTrustW.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), badTrustW.errors[0].code)

	badResetW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
		Id:         hostID,
		Config:     newCfg,
		ConnectNow: true,
		Options:    &leapmuxv1.SshConnectOptions{ResetStaleRegistration: true},
	})
	require.Len(t, badResetW.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), badResetW.errors[0].code)

	// Confirm neither rejected request modified the stored host config.
	unchangedRow, err := svc.getOwnedSshHost(context.Background(), userid.MustNew("user-1"), hostID)
	require.NoError(t, err)
	assert.Equal(t, "old.internal", sshRowToConfig(&unchangedRow).GetTarget())

	// Park three Test sessions: old config, new config (fresh edit-mode Test), and unrelated config.
	otherCfg := &leapmuxv1.SshHostConfig{
		Target:        "other.internal",
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
	}
	for _, tc := range []struct {
		grantID string
		cfg     *leapmuxv1.SshHostConfig
	}{
		{"grant-park-old", oldCfg},
		{"grant-park-new", newCfg},
		{"grant-park-other", otherCfg},
	} {
		broker.AddGrant(sshworker.ClaimedGrant{
			GrantID:         tc.grantID,
			GatewayWorkerID: svc.WorkerID,
			Action:          sshworker.SignInActionTest,
		})
		tw := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceTestSshHostProcedure, &leapmuxv1.TestSshHostRequest{
			Config:             tc.cfg,
			DesktopAuthGrantId: tc.grantID,
		})
		require.Empty(t, tw.errors)
		var tr leapmuxv1.TestSshHostResponse
		require.NoError(t, proto.Unmarshal(tw.responses[0].GetPayload(), &tr))
		require.True(t, tr.GetResult().GetParkedSessionReady())
	}

	// Subscribe to private events to assert zero intermediate DISCONNECTED broadcasts.
	owner := userid.MustNew("user-1")
	subEvents := make(chan *leapmuxv1.WorkerPrivateEvent, 64)
	subCtx, cancelSub := context.WithCancel(context.Background())
	subReady := make(chan struct{})
	subDone := make(chan struct{})
	go func() {
		defer close(subDone)
		var once sync.Once
		opts := sshPrivateSubscribeOpts(owner, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_SSH_HOSTS, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
		_ = svc.PrivateEvents.SnapshotAndSubscribe(subCtx, owner, opts,
			func(_ context.Context, u userid.UserID) (PrivateSnapshotResult, error) {
				evts, err := svc.buildPrivateEventsSnapshot(subCtx, channel.LocalAgentCaller(u), opts)
				once.Do(func() { close(subReady) })
				return evts, err
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				subEvents <- evt
				return nil
			},
		)
	}()
	<-subReady
	// Drain bootstrap events through BootstrapComplete.
	for {
		evt := <-subEvents
		if evt.GetStateUpdate().GetBootstrapComplete() != nil {
			break
		}
	}

	launchesBeforeUpdate := launchCount()

	// (b) Atomic UpdateSshHost with ConnectNow=true + ADOPT_TEST + RegistrationKey
	// connects in ONE RPC without an intermediate DISCONNECTED broadcast or extra SSH launch.
	broker.AddGrant(sshworker.ClaimedGrant{
		GrantID:           "grant-adopt-new",
		GatewayWorkerID:   svc.WorkerID,
		HostID:            hostID,
		Action:            sshworker.SignInActionAdoptTest,
		LinkedTestGrantID: "grant-park-new",
	})
	updW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
		Id:         hostID,
		Config:     newCfg,
		ConnectNow: true,
		Options: &leapmuxv1.SshConnectOptions{
			WaitBootstrapped:   true,
			RegistrationKey:    "reg-atomic-update",
			DesktopAuthGrantId: "grant-adopt-new",
		},
	})
	require.Empty(t, updW.errors)
	var updResp leapmuxv1.UpdateSshHostResponse
	require.NoError(t, proto.Unmarshal(updW.responses[0].GetPayload(), &updResp))
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, updResp.GetHost().GetStatus().GetState())
	genAfterAtomic := updResp.GetHost().GetStatus().GetGeneration()
	assert.Greater(t, genAfterAtomic, genBeforeUpdate, "atomic UpdateSshHost(ConnectNow=true) must keep generation strictly monotonic")
	assert.Equal(t, launchesBeforeUpdate, launchCount(), "ADOPT_TEST in atomic UpdateSshHost must reuse freshly parked Test session without opening a new SSH process")

	rawEnv, err := os.ReadFile(envelopeFile)
	require.NoError(t, err)
	var capturedEnv sshworker.BootstrapEnvelope
	require.NoError(t, json.Unmarshal(rawEnv, &capturedEnv))
	assert.Equal(t, "reg-atomic-update", capturedEnv.RegistrationKey, "UpdateSshHost(ConnectNow=true) must forward options.registration_key")

	// Flush private events and verify zero intermediate DISCONNECTED broadcasts.
	svc.PrivateEvents.PublishTabRevealCommand(owner, leapmuxv1.TabType_TAB_TYPE_AGENT, "barrier-atomic-update")
	deadline := time.After(30 * time.Second)
	var seenLists [][]*leapmuxv1.SshHost
	for {
		select {
		case evt := <-subEvents:
			if rev := evt.GetCommand().GetTabRevealCommand(); rev != nil && rev.GetTabId() == "barrier-atomic-update" {
				goto doneDrain
			}
			if sc := evt.GetStateUpdate().GetSshHostsChanged(); sc != nil {
				seenLists = append(seenLists, sc.GetHosts())
			}
		case <-deadline:
			t.Fatal("timed out waiting for private-event barrier")
		}
	}
doneDrain:
	require.NotEmpty(t, seenLists)
	for _, list := range seenLists {
		require.Len(t, list, 1)
		assert.NotEqual(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, list[0].GetStatus().GetState(),
			"atomic UpdateSshHost(ConnectNow=true) must never broadcast intermediate DISCONNECTED")
	}

	// Old parked session must already have been cancelled; unrelated host's parked session must survive.
	oldNorm, _, err := sshworker.NormalizeAndValidateConfig(oldCfg)
	require.NoError(t, err)
	otherNorm, _, err := sshworker.NormalizeAndValidateConfig(otherCfg)
	require.NoError(t, err)
	assert.Zero(t, svc.sshSupervisor.CancelParkedTestByConfigHash("user-1", svc.sshHubScopeURL(), sshworker.ParkedTestConfigHash(oldNorm)),
		"old config parked session must have been invalidated on UpdateSshHost")
	assert.Equal(t, 1, svc.sshSupervisor.CancelParkedTestByConfigHash("user-1", svc.sshHubScopeURL(), sshworker.ParkedTestConfigHash(otherNorm)),
		"unrelated host's parked session must not be affected by UpdateSshHost")

	// Non-connection field edit with ConnectNow=true on an active host forces reconnect with monotonic generation.
	renamedCfg := proto.CloneOf(newCfg)
	renamedCfg.DisplayName = "New Box Renamed"
	updSameConnW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
		Id:         hostID,
		Config:     renamedCfg,
		ConnectNow: true,
		Options:    &leapmuxv1.SshConnectOptions{WaitBootstrapped: true},
	})
	require.Empty(t, updSameConnW.errors)
	var updSameConnResp leapmuxv1.UpdateSshHostResponse
	require.NoError(t, proto.Unmarshal(updSameConnW.responses[0].GetPayload(), &updSameConnResp))
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, updSameConnResp.GetHost().GetStatus().GetState())
	assert.Greater(t, updSameConnResp.GetHost().GetStatus().GetGeneration(), genAfterAtomic,
		"UpdateSshHost(ConnectNow=true) on active host without connection change must force reconnect and advance generation")

	cancelSub()
	<-subDone
}

func TestHandleUpdateSshHostReconnectEnablesSilentVaultReuse(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}
	t.Parallel()

	broker := newRecordingServiceAuthBroker()
	hubSrv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	svc, d := setupSshTestService(t, hubSrv.URL, true, func(cfg *Config) {
		cfg.SshAuthBroker = broker
	})
	fakeSSH := writeFakeSingleSessionSSH(t, "", "")
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner:          &sshworker.Runner{SSHBinary: fakeSSH, ConfineIdentityFileToSSHDir: true},
		GatewayWorkerID: svc.WorkerID,
		HubScope:        svc.sshHubScopeURL(),
		AuthBroker:      broker,
		Endpoint:        svc.HubEndpoint,
		PersistWorkerID: svc.persistSshHostWorkerID,
		OnStatusChange:  svc.handleSshStatusChange,
	})
	require.NoError(t, err)
	oldSup := svc.sshSupervisor
	svc.sshSupervisor = sup
	require.NoError(t, oldSup.Shutdown(context.Background()))

	// Create and connect host so wasActive is true before UpdateSshHost.
	createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{
			Target:        "update-old.internal",
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		},
		ConnectNow: true,
		Options:    &leapmuxv1.SshConnectOptions{WaitBootstrapped: true},
	})
	require.Empty(t, createW.errors)
	var createResp leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &createResp))
	hostID := createResp.GetHost().GetId()
	require.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, createResp.GetHost().GetStatus().GetState())
	genBefore := createResp.GetHost().GetStatus().GetGeneration()

	broker.mu.Lock()
	callsBeforeUpdate := len(broker.prepareCalls)
	broker.mu.Unlock()

	// (c) Update connection target with ConnectNow=false -> background reconnect
	// must enable AllowSilentVaultReuse=true and keep generation strictly monotonic.
	updW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
		Id: hostID,
		Config: &leapmuxv1.SshHostConfig{
			Target:        "update-new.internal",
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		},
		ConnectNow: false,
	})
	require.Empty(t, updW.errors)
	var updResp leapmuxv1.UpdateSshHostResponse
	require.NoError(t, proto.Unmarshal(updW.responses[0].GetPayload(), &updResp))
	assert.Greater(t, updResp.GetHost().GetStatus().GetGeneration(), genBefore,
		"UpdateSshHost background reconnect must advance generation monotonically")

	require.Eventually(t, func() bool {
		broker.mu.Lock()
		defer broker.mu.Unlock()
		return len(broker.prepareCalls) > callsBeforeUpdate
	}, 30*time.Second, 20*time.Millisecond)

	broker.mu.Lock()
	reconnectCall := broker.prepareCalls[len(broker.prepareCalls)-1]
	broker.mu.Unlock()
	assert.True(t, reconnectCall.allowSilentVaultReuse, "UpdateSshHost automatic reconnect must enable AllowSilentVaultReuse")
	assert.Empty(t, reconnectCall.claimedGrantID)
}

func TestHandleUpdateSshHostInactiveConnectionChangeKeepsMonotonicGeneration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}
	t.Parallel()

	hubSrv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	svc, d := setupSshTestService(t, hubSrv.URL, true, nil)
	launchesFile := filepath.Join(t.TempDir(), "launches.log")
	fakeSSH := writeFakeSingleSessionSSH(t, launchesFile, "")
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner:          &sshworker.Runner{SSHBinary: fakeSSH, ConfineIdentityFileToSSHDir: true},
		GatewayWorkerID: svc.WorkerID,
		HubScope:        svc.sshHubScopeURL(),
		Endpoint:        svc.HubEndpoint,
		PersistWorkerID: svc.persistSshHostWorkerID,
		OnStatusChange:  svc.handleSshStatusChange,
	})
	require.NoError(t, err)
	oldSup := svc.sshSupervisor
	svc.sshSupervisor = sup
	require.NoError(t, oldSup.Shutdown(context.Background()))

	// Connect then disconnect so the host is inactive (wasActive=false) with generation > 0.
	createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{
			Target:        "inactive-old.internal",
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		},
		ConnectNow: true,
		Options:    &leapmuxv1.SshConnectOptions{WaitBootstrapped: true},
	})
	require.Empty(t, createW.errors)
	var createResp leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &createResp))
	hostID := createResp.GetHost().GetId()

	discW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDisconnectSshHostProcedure, &leapmuxv1.DisconnectSshHostRequest{
		Id: hostID,
	})
	require.Empty(t, discW.errors)
	var discResp leapmuxv1.DisconnectSshHostResponse
	require.NoError(t, proto.Unmarshal(discW.responses[0].GetPayload(), &discResp))
	genAfterDisc := discResp.GetHost().GetStatus().GetGeneration()
	require.GreaterOrEqual(t, genAfterDisc, uint64(2))

	launchesBefore, err := os.ReadFile(launchesFile)
	require.NoError(t, err)

	// (d) connect_now=false + connChanged + !wasActive leaves DISCONNECTED with strictly monotonic generation.
	updW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
		Id: hostID,
		Config: &leapmuxv1.SshHostConfig{
			Target:        "inactive-new.internal",
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		},
		ConnectNow: false,
	})
	require.Empty(t, updW.errors)
	var updResp leapmuxv1.UpdateSshHostResponse
	require.NoError(t, proto.Unmarshal(updW.responses[0].GetPayload(), &updResp))
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, updResp.GetHost().GetStatus().GetState())
	assert.Empty(t, updResp.GetHost().GetWorkerId())
	assert.Greater(t, updResp.GetHost().GetStatus().GetGeneration(), genAfterDisc,
		"inactive connection-field update must keep generation strictly monotonic instead of dropping to 0")

	launchesAfter, err := os.ReadFile(launchesFile)
	require.NoError(t, err)
	assert.Equal(t, string(launchesBefore), string(launchesAfter), "inactive host update with connect_now=false must not launch SSH")
}

func TestHandleUpdateSshHostConnectNowTrustHostKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}
	t.Parallel()

	hubSrv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	svc, d := setupSshTestService(t, hubSrv.URL, true, nil)

	srv, err := sshtest.New(sshtest.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	cfgDir := t.TempDir()
	sshCfgPath, _, khPath, err := srv.WriteSSHConfig(cfgDir, "trustupd")
	require.NoError(t, err)
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner: &sshworker.Runner{
			SSHConfigPath:               sshCfgPath,
			KnownHostsPath:              khPath,
			ConfineIdentityFileToSSHDir: true,
		},
		GatewayWorkerID: svc.WorkerID,
		HubScope:        svc.sshHubScopeURL(),
		Endpoint:        svc.HubEndpoint,
		PersistWorkerID: svc.persistSshHostWorkerID,
		OnStatusChange:  svc.handleSshStatusChange,
	})
	require.NoError(t, err)
	oldSup := svc.sshSupervisor
	svc.sshSupervisor = sup
	require.NoError(t, oldSup.Shutdown(context.Background()))

	createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "old-trust.internal"},
	})
	require.Empty(t, createW.errors)
	var createResp leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &createResp))
	hostID := createResp.GetHost().GetId()

	// UpdateSshHost with ConnectNow=true and trust_host_key=true + wrong fingerprint
	// verifies the host key in the same RPC and records HOST_KEY_CHANGED cleanly.
	updW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, &leapmuxv1.UpdateSshHostRequest{
		Id:         hostID,
		Config:     &leapmuxv1.SshHostConfig{Target: "trustupd"},
		ConnectNow: true,
		Options: &leapmuxv1.SshConnectOptions{
			WaitBootstrapped:           true,
			TrustHostKey:               true,
			ExpectedHostKeyFingerprint: "SHA256:mismatched-fingerprint",
		},
	})
	require.Empty(t, updW.errors)
	var updResp leapmuxv1.UpdateSshHostResponse
	require.NoError(t, proto.Unmarshal(updW.responses[0].GetPayload(), &updResp))
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR, updResp.GetHost().GetStatus().GetState())
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, updResp.GetHost().GetStatus().GetErrorCode())
	assert.Equal(t, uint64(1), updResp.GetHost().GetStatus().GetGeneration())
}

func TestHandleDeleteSshHostForgetsHostCredentialsAndClearsParkedTests(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}
	t.Parallel()

	broker := newRecordingServiceAuthBroker()
	hubSrv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	svc, d := setupSshTestService(t, hubSrv.URL, true, func(cfg *Config) {
		cfg.SshAuthBroker = broker
	})
	fakeSSH := writeFakeSingleSessionSSH(t, "", "")
	sup, err := sshworker.NewSupervisor(sshworker.SupervisorConfig{
		Runner:          &sshworker.Runner{SSHBinary: fakeSSH, ConfineIdentityFileToSSHDir: true},
		GatewayWorkerID: svc.WorkerID,
		HubScope:        svc.sshHubScopeURL(),
		AuthBroker:      broker,
		Endpoint:        svc.HubEndpoint,
		PersistWorkerID: svc.persistSshHostWorkerID,
		OnStatusChange:  svc.handleSshStatusChange,
	})
	require.NoError(t, err)
	oldSup := svc.sshSupervisor
	svc.sshSupervisor = sup
	require.NoError(t, oldSup.Shutdown(context.Background()))

	delCfg := &leapmuxv1.SshHostConfig{Target: "delete-me.internal"}
	keepCfg := &leapmuxv1.SshHostConfig{Target: "keep-me.internal"}
	createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: delCfg,
	})
	require.Empty(t, createW.errors)
	var createResp leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &createResp))
	hostID := createResp.GetHost().GetId()

	// Park sessions for both the deleted host and an unrelated host.
	for _, tc := range []struct {
		grantID string
		cfg     *leapmuxv1.SshHostConfig
	}{
		{"grant-del-park", delCfg},
		{"grant-keep-park", keepCfg},
	} {
		broker.AddGrant(sshworker.ClaimedGrant{
			GrantID:         tc.grantID,
			GatewayWorkerID: svc.WorkerID,
			Action:          sshworker.SignInActionTest,
		})
		tw := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceTestSshHostProcedure, &leapmuxv1.TestSshHostRequest{
			Config:             tc.cfg,
			DesktopAuthGrantId: tc.grantID,
		})
		require.Empty(t, tw.errors)
	}

	// Verify ForgetHostCredentials runs strictly AFTER DeleteSshHost commits, and
	// that a keyring warning does not fail the DeleteSshHost RPC.
	var rowGoneWhenForgetRan bool
	broker.forgetHook = func(ctx context.Context, forgetID string) error {
		_, getErr := svc.Queries.GetSshHostByID(ctx, db.GetSshHostByIDParams{
			ID:          forgetID,
			OwnerUserID: "user-1",
			HubUrl:      svc.sshHubScopeURL(),
		})
		rowGoneWhenForgetRan = errors.Is(getErr, sql.ErrNoRows)
		return errors.New("simulated keyring unavailable")
	}

	delW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, &leapmuxv1.DeleteSshHostRequest{
		Id: hostID,
	})
	require.Empty(t, delW.errors, "keyring forget error must be logged as warning, not fail DeleteSshHost")
	assert.True(t, rowGoneWhenForgetRan, "ForgetHostCredentials must run strictly after SQLite delete commits")

	broker.mu.Lock()
	assert.Equal(t, []string{hostID}, broker.forgetCalls)
	broker.mu.Unlock()

	delNorm, _, err := sshworker.NormalizeAndValidateConfig(delCfg)
	require.NoError(t, err)
	keepNorm, _, err := sshworker.NormalizeAndValidateConfig(keepCfg)
	require.NoError(t, err)
	assert.Zero(t, svc.sshSupervisor.CancelParkedTestByConfigHash("user-1", svc.sshHubScopeURL(), sshworker.ParkedTestConfigHash(delNorm)),
		"deleted host's parked session must be cleared on DeleteSshHost")
	assert.Equal(t, 1, svc.sshSupervisor.CancelParkedTestByConfigHash("user-1", svc.sshHubScopeURL(), sshworker.ParkedTestConfigHash(keepNorm)),
		"unrelated host's parked session must remain untouched")
}

func TestHandleConnectSshHost_RestartValidation(t *testing.T) {
	t.Parallel()

	hubSrv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	_, d := setupSshTestService(t, hubSrv.URL, true, nil)

	createW := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "restart-val.internal"},
	})
	require.Empty(t, createW.errors)
	var createResp leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &createResp))
	hostID := createResp.GetHost().GetId()

	// Reject restart_worker without force_reconnect on ConnectSshHost.
	noForce := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
		Id:            hostID,
		RestartWorker: true,
	})
	require.Len(t, noForce.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), noForce.errors[0].code)

	// Reject refresh_binary without force_reconnect on ConnectSshHost.
	noForceRefresh := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
		Id:            hostID,
		RefreshBinary: true,
	})
	require.Len(t, noForceRefresh.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), noForceRefresh.errors[0].code)

	// Reject restart_worker combined with reset_stale_registration.
	withReset := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
		Id:             hostID,
		ForceReconnect: true,
		RestartWorker:  true,
		Options: &leapmuxv1.SshConnectOptions{
			ResetStaleRegistration: true,
			RegistrationKey:        "key-1",
		},
	})
	require.Len(t, withReset.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), withReset.errors[0].code)
}
