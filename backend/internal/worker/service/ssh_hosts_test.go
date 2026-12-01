package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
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
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/sshworker/mux"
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
	payload, err := proto.Marshal(req)
	require.NoError(t, err)
	w := newTestWriter()
	d.DispatchWith(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method:  procedure,
		Payload: payload,
	}, w)
	return w
}

func TestCanonicalHubScopeURL(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", canonicalHubScopeURL(""))
	assert.Equal(t, "unix:/tmp/leapmux/hub.sock", canonicalHubScopeURL("  unix:/tmp/leapmux/hub.sock  "))
	assert.Equal(t, `npipe:\\.\pipe\leapmux-hub`, canonicalHubScopeURL(`npipe:\\.\pipe\leapmux-hub`))
	assert.Equal(t, "https://hub.example.test", canonicalHubScopeURL("HTTPS://Hub.Example.Test:443/"))
	assert.Equal(t, "http://hub.example.test", canonicalHubScopeURL("http://hub.example.test:80"))
	assert.Equal(t, "http://hub.example.test:8080", canonicalHubScopeURL("http://HUB.EXAMPLE.TEST:8080/api"))
	assert.Equal(t, "http://[::1]:8080", canonicalHubScopeURL("http://[::1]:8080/"))
	assert.Equal(t, "https://[::1]", canonicalHubScopeURL("https://[::1]:443"))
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

	// GetSshHost returns the saved host; empty id returns InvalidArgument; missing id returns NotFound.
	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceGetSshHostProcedure, &leapmuxv1.GetSshHostRequest{Id: host.GetId()})
	require.Empty(t, w.errors)
	var getResp leapmuxv1.GetSshHostResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &getResp))
	assert.Equal(t, host.GetId(), getResp.GetHost().GetId())

	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceGetSshHostProcedure, &leapmuxv1.GetSshHostRequest{Id: ""})
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)

	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceGetSshHostProcedure, &leapmuxv1.GetSshHostRequest{Id: "missing-id"})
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

	w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceGetSshHostProcedure, &leapmuxv1.GetSshHostRequest{Id: "missing"})
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.NotFound), w.errors[0].code)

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
			{"CreateSshHost", leapmuxv1connect.SshHostServiceCreateSshHostProcedure, &leapmuxv1.CreateSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}, TrustHostKey: true}},
			{"ConnectSshHost", leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{Id: "ssh-1", TrustHostKey: true}},
			{"TestSshHost", leapmuxv1connect.SshHostServiceTestSshHostProcedure, &leapmuxv1.TestSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}, TrustHostKey: true}},
			{"TrustSshHostKey", leapmuxv1connect.SshHostServiceTrustSshHostKeyProcedure, &leapmuxv1.TrustSshHostKeyRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}, Trust: true}},
			{"EnsureSshHost", leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, &leapmuxv1.EnsureSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}, TrustHostKey: true}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := dispatchSshRPC(t, d, tc.procedure, tc.req)
				require.Len(t, w.errors, 1)
				assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
			})
		}
	})

	t.Run("reset_stale_registration requires non-empty registration_key", func(t *testing.T) {
		t.Parallel()
		_, d := setupSshTestService(t, "https://hub.example.test", true, nil)

		w := dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, &leapmuxv1.ConnectSshHostRequest{
			Id:                     "ssh-1",
			ResetStaleRegistration: true,
			RegistrationKey:        "   ",
		})
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)

		w = dispatchSshRPC(t, d, leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, &leapmuxv1.EnsureSshHostRequest{
			Config:                 &leapmuxv1.SshHostConfig{Target: "devbox"},
			ResetStaleRegistration: true,
			RegistrationKey:        "",
		})
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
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
			Event:     "error",
			ErrorCode: "registration_failed",
			Message:   fmt.Sprintf("allowlisted bridge request failed: %v", err),
		})
		_ = sess.Close()
		os.Exit(1)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		emitControl(sshworker.BridgeControlEvent{
			Event:     "error",
			ErrorCode: "registration_failed",
			Message:   fmt.Sprintf("unexpected status %d", resp.StatusCode),
		})
		_ = sess.Close()
		os.Exit(1)
	}

	emitControl(sshworker.BridgeControlEvent{Event: "registered", WorkerID: "wrk-bridge-dial"})
	emitControl(sshworker.BridgeControlEvent{Event: "worker_started", WorkerID: "wrk-bridge-dial"})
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
		Id:               hostID,
		WaitBootstrapped: true,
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

func TestSshHostService_PrivateEventsBootstrapAndPublishOrdering(t *testing.T) {
	t.Parallel()

	t.Run("SshEnabled=true emits empty SshHostsChanged on bootstrap; SshEnabled=false emits none", func(t *testing.T) {
		t.Parallel()

		owner := userid.MustNew("user-1")
		enabledSvc, _ := setupSshTestService(t, "https://hub.example.test", true, nil)
		events := enabledSvc.privateEventsSnapshot(context.Background(), owner)
		require.Len(t, events, 1)
		require.NotNil(t, events[0].GetSshHostsChanged(), "bootstrap must emit SshHostsChanged even when empty")
		assert.Empty(t, events[0].GetSshHostsChanged().GetHosts())

		disabledSvc, _ := setupSshTestService(t, "https://hub.example.test", false, nil)
		assert.Empty(t, disabledSvc.privateEventsSnapshot(context.Background(), owner),
			"bootstrap must omit SshHostsChanged when SSH supervision is disabled")
	})

	t.Run("SQLite read error omits SshHostsChanged rather than emitting empty list", func(t *testing.T) {
		t.Parallel()

		owner := userid.MustNew("user-1")
		svc, _ := setupSshTestService(t, "https://hub.example.test", true, nil)
		require.NoError(t, svc.DB.Close())
		assert.Empty(t, svc.privateEventsSnapshot(context.Background(), owner),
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
			_ = svc.PrivateEvents.SnapshotAndSubscribe(subCtx, owner,
				func(u userid.UserID) []*leapmuxv1.WorkerPrivateEvent {
					once.Do(func() { close(subReady) })
					return svc.privateEventsSnapshot(subCtx, u)
				},
				func(evt *leapmuxv1.WorkerPrivateEvent) error {
					if sc := evt.GetSshHostsChanged(); sc != nil {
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
