package service

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/devtools/devtoolstest"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/internal/worker/wakelock"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/drain"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
)

// Tests in this package call t.Parallel().
//
// Almost everything here is I/O bound rather than CPU bound -- git subprocess
// spawns, PTY startup, SQLite migrations -- so run serially the package idled
// most of its wall time and was the critical path of the whole backend suite.
// Each test owns its state (its own in-memory DB via setupTestService, its own
// git repo via initRepo, its own t.TempDir), so there is nothing to serialize
// them for.
//
// Three files deliberately opt out, and a new test in one of them must NOT add
// t.Parallel():
//
//   - tunnel_test.go assigns the package-level halfClose* knobs and swaps slog's
//     default handler.
//   - options_view_test.go and open_default_effort_test.go call t.Setenv, which
//     panics in a parallel test because the environment is process-wide.
//
// The rule is "parallel unless the test reaches outside itself" -- if a new
// test needs process-global state, move it into one of those files (or give it
// its own opted-out file) rather than dropping t.Parallel from its neighbours.

func TestExpandTilde(t *testing.T) {
	t.Parallel()

	home, err := os.UserHomeDir()
	require.NoError(t, err, "failed to get home dir")

	tests := []struct {
		name string
		in   string
		want string
	}{
		{"bare tilde", "~", home},
		{"tilde slash", "~/Documents", filepath.Join(home, "Documents")},
		{"tilde nested", "~/a/b/c", filepath.Join(home, "a/b/c")},
		{"absolute path unchanged", "/usr/local/bin", "/usr/local/bin"},
		{"relative path unchanged", "some/path", "some/path"},
		{"empty string", "", ""},
		{"double tilde unchanged", "~~", "~~"},
		{"tilde in middle unchanged", "/foo/~/bar", "/foo/~/bar"},
		{"tilde user unchanged", "~user/foo", "~user/foo"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := expandTilde(tt.in)
			assert.Equal(t, tt.want, got, "expandTilde(%q)", tt.in)
		})
	}
}

// dispatchOwnerOnlyProbe runs one request through a handler registered the way the
// machine-scoped families are (ownerOnlyRegistrar), and reports whether the gate
// admitted the caller. It exercises the REAL gate, registered under a real
// machine-scoped procedure, so an owner the Hub clobbered is observed exactly as
// a file/git/tunnel RPC would observe it.
func dispatchOwnerOnlyProbe(svc *Service, userID string) bool {
	d := channel.NewDispatcher()
	admitted := false
	const probe = leapmuxv1connect.WorkerFileServiceStatFileProcedure
	newRegistrar(d, svc).ownerOnly().Register(probe,
		func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {
			admitted = true
		})
	d.DispatchWith(context.Background(), channel.LocalAgentCaller(userid.MustNew(userID)), &leapmuxv1.InnerRpcRequest{Method: probe}, newTestWriter())
	return admitted
}

// An empty owner from the Hub must NOT clobber a good one.
//
// The owner gate refuses an empty owner, so storing "" would make the worker
// deny every machine-scoped RPC to its own legitimate user until the next
// connect -- indistinguishably from a real cross-tenant refusal, which is the
// exact failure the Hub-pushed owner exists to prevent. Keeping the previous
// owner is the only safe direction: the Hub cannot legitimately un-own a live
// worker (that is what deregistration is for).
func TestApplyWorkerIdentityIgnoresEmptyOwner(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	svc.SetRegisteredBy(userid.MustNew("user-1"))

	assert.Equal(t, IdentityRefused, svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{}))

	assert.Equal(t, "user-1", svc.RegisteredBy().String(), "an empty push must not clobber the owner")
	assert.True(t, dispatchOwnerOnlyProbe(svc, "user-1"),
		"the worker must still serve its own owner after an empty push")
}

// ...and the guard must not be so broad that it pins the first owner forever: a
// genuine re-registration under a different user is the Hub's call, and the worker
// converges on it.
func TestApplyWorkerIdentityAppliesOwnerChange(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	svc.SetRegisteredBy(userid.MustNew("user-1"))

	// The drift path (prev != "" && prev != new) warns and STILL stores: the Hub is
	// the authority, so the warning is a breadcrumb, never a veto.
	assert.Equal(t, IdentityNewOwner, svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-2"}))

	assert.Equal(t, "user-2", svc.RegisteredBy().String())
	assert.True(t, dispatchOwnerOnlyProbe(svc, "user-2"), "the new owner is served")
	assert.False(t, dispatchOwnerOnlyProbe(svc, "user-1"), "the previous owner is not")
}

// SetRegisteredBy answers a zero id the same way ApplyWorkerIdentity answers a
// blank one: keep the existing owner.
//
// The two used to disagree -- this one stored unconditionally, so a zero id
// CLEARED the owner -- and the type change made the difference invisible rather
// than removing it, because both now compile fine either way. If a future edit
// drops the IsZero guard, the owner gate starts refusing the machine's real
// owner after one stray zero set: every owner-only handler (ListDirectory,
// ReadFile, git, tunnel) answers PERMISSION_DENIED to the legitimate user,
// indistinguishably from a real cross-tenant refusal. Nothing pinned that.
func TestSetRegisteredByIgnoresZeroOwner(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	svc.SetRegisteredBy(userid.MustNew("user-1"))

	svc.SetRegisteredBy(userid.UserID{})

	assert.Equal(t, "user-1", svc.RegisteredBy().String(), "a zero id must not clear the owner")
	assert.True(t, dispatchOwnerOnlyProbe(svc, "user-1"),
		"the worker must still serve its own owner after a zero set")
}

// The first delivery on a worker with no seed populates the owner.
func TestApplyWorkerIdentityAppliesFirstOwner(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	require.True(t, svc.RegisteredBy().IsZero(), "no owner before the Hub delivers one")

	assert.Equal(t, IdentityNewOwner, svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1"}),
		"the first owner is a new owner")

	assert.Equal(t, "user-1", svc.RegisteredBy().String())
	assert.True(t, dispatchOwnerOnlyProbe(svc, "user-1"))
}

// A seeded owner is an owner: the Hub's first delivery of that owner is the same
// owner, and a delivery of another owner replaces it.
func TestApplyWorkerIdentityCountsASeededOwnerAsTheOwner(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	svc.SetRegisteredBy(userid.MustNew("user-1"))

	assert.Equal(t, IdentitySameOwner,
		svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"}))
	assert.Equal(t, "alice", svc.OwnerUsername(userid.MustNew("user-1")), "the delivery adds the username the seed lacked")
	assert.Equal(t, IdentityNewOwner,
		svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-2", RegisteredByUsername: "bob"}))
}

// The Hub re-delivers the identity when the owner's account changes, so a
// rename reaches the worker as a new username for the same owner.
func TestApplyWorkerIdentityFollowsARename(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	owner := userid.MustNew("user-1")
	svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})
	require.Equal(t, "alice", svc.OwnerUsername(owner))

	assert.Equal(t, IdentitySameOwner,
		svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice2"}),
		"a rename is the same owner")
	assert.Equal(t, "alice2", svc.OwnerUsername(owner))
	assert.Equal(t, "user-1", svc.RegisteredBy().String(), "a rename keeps the owner")
}

// An empty username means the Hub could not read it. For the same owner the
// worker keeps the name it holds; for a new owner it stores none, so the
// previous owner's name never carries over.
func TestApplyWorkerIdentityTreatsAnEmptyUsernameAsUnknown(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})

	svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1"})
	assert.Equal(t, "alice", svc.OwnerUsername(userid.MustNew("user-1")),
		"a failed read on the Hub must not erase the owner's name")

	svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-2"})
	assert.Empty(t, svc.OwnerUsername(userid.MustNew("user-2")),
		"a new owner must not inherit the previous owner's name")
	assert.Empty(t, svc.OwnerUsername(userid.MustNew("user-1")), "the previous owner is no longer the owner")
}

// An empty owner is ignored as a whole frame: its username belongs to the owner
// it failed to identify.
func TestApplyWorkerIdentityIgnoresTheUsernameOfAnEmptyOwner(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})

	assert.Equal(t, IdentityRefused, svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredByUsername: "mallory"}))
	assert.Equal(t, "alice", svc.OwnerUsername(userid.MustNew("user-1")))
}

// An absent identity states no owner, so it is ignored like an empty one, and
// it must not panic on the connect loop's goroutine.
func TestApplyWorkerIdentityIgnoresAnAbsentIdentity(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})

	assert.NotPanics(t, func() {
		assert.Equal(t, IdentityRefused, svc.ApplyWorkerIdentity(nil))
	})
	assert.Equal(t, "user-1", svc.RegisteredBy().String())
	assert.Equal(t, "alice", svc.OwnerUsername(userid.MustNew("user-1")))
}

// The owner's id and username are stored as one value, so a reader never pairs
// one owner's id with another owner's username, even while the connect loop
// stores a different owner on another goroutine. The race detector also checks
// the accesses when the suite runs with -race.
func TestApplyWorkerIdentityNeverPairsOneOwnersIDWithAnotherOwnersUsername(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	alice := userid.MustNew("user-1")
	bob := userid.MustNew("user-2")
	svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})

	const rounds = 500
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range rounds {
			if i%2 == 0 {
				svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-2", RegisteredByUsername: "bob"})
			} else {
				svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})
			}
		}
	})

	var mismatches atomic.Int64
	for range 4 {
		wg.Go(func() {
			for range rounds {
				// Each answer is the caller's own name or "", never the other one.
				if name := svc.OwnerUsername(alice); name != "" && name != "alice" {
					mismatches.Add(1)
				}
				if name := svc.OwnerUsername(bob); name != "" && name != "bob" {
					mismatches.Add(1)
				}
			}
		})
	}
	wg.Wait()

	assert.Zero(t, mismatches.Load(), "a reader paired one owner's id with another owner's username")
	// The writer's last store holds alice, because rounds is even.
	assert.Equal(t, "alice", svc.OwnerUsername(alice))
	assert.Empty(t, svc.OwnerUsername(bob))
}

// OwnerUsername answers only for the owner. A seeded owner has no username
// yet, and a worker with no owner answers no one, the zero id included.
func TestOwnerUsernameAnswersOnlyTheOwner(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	assert.Empty(t, svc.OwnerUsername(userid.UserID{}), "no owner answers no one, not even the zero id")
	assert.Empty(t, svc.OwnerUsername(userid.MustNew("user-1")))

	svc.SetRegisteredBy(userid.MustNew("user-1"))
	assert.Empty(t, svc.OwnerUsername(userid.MustNew("user-1")), "a seed carries no username")

	svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})
	assert.Equal(t, "alice", svc.OwnerUsername(userid.MustNew("user-1")))
	assert.Empty(t, svc.OwnerUsername(userid.MustNew("user-2")), "another user never sees the owner's name")
	assert.Empty(t, svc.OwnerUsername(userid.UserID{}), "the zero id never matches the owner")
}

// TestLazyProtoJSON_RendersTheSameTextAsProtojson guards the wrapper
// against silently changing the log format it replaced.
func TestLazyProtoJSON_RendersTheSameTextAsProtojson(t *testing.T) {
	t.Parallel()

	msg := &leapmuxv1.AgentEvent{AgentId: "agent-1"}
	assert.Equal(t, protojson.Format(msg), lazyProtoJSON(msg).LogValue().String())
}

// TestLazyProtoJSON_PayloadReachesAnEnabledHandler pins that deferring
// the render costs nothing in fidelity: an enabled record still carries
// the formatted payload.
func TestLazyProtoJSON_PayloadReachesAnEnabledHandler(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	logger.Debug("stream payload", "payload", lazyProtoJSON(&leapmuxv1.AgentEvent{AgentId: "agent-lazy"}))

	assert.Contains(t, buf.String(), "agent-lazy",
		"an enabled Debug record must still carry the rendered payload")
}

// TestNoEagerProtojsonFormatInLogCalls is the guard that actually keeps
// the hot paths cheap.
//
// slog evaluates its arguments eagerly, so `slog.Debug("x", "payload",
// protojson.Format(msg))` runs a full reflection-driven proto->JSON
// render on EVERY call and discards it at the default INFO level. A
// benchmark put that at roughly three quarters of the time and nine
// tenths of the bytes of a broadcast. The failure is silent -- the logs
// stay correct, only the CPU is wasted -- so no behavioural assertion
// catches a regression. Scanning the source does.
//
// protojson.Format belongs in exactly one place of the code that ships:
// protoJSONValue.LogValue, which slog calls only once a record survives the
// level check. A test file and a test-support package link only into a test
// binary, so they are on no hot path, and the walk skips them.
//
// The walk covers the whole worker tree, not just this package. The
// hazard is wherever a proto meets a log call, and the packages next
// door -- channel, controlipc, terminal -- are on the same hot paths; a
// package-local scan would let the pattern reappear one directory over
// while still reading as if it were enforced everywhere.
func TestNoEagerProtojsonFormatInLogCalls(t *testing.T) {
	t.Parallel()

	// This test lives in internal/worker/service; walk from the worker
	// tree root so every sibling package is covered.
	root := filepath.Join("..", "..", "worker")

	var scanned int
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			// Generated code is not hand-written and not ours to police.
			if entry.Name() == "generated" {
				return filepath.SkipDir
			}
			return nil
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		if testutil.IsTestSupportPackage(filepath.Base(filepath.Dir(path))) {
			return nil
		}
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		scanned++
		for i, line := range strings.Split(string(src), "\n") {
			if !strings.Contains(line, "protojson.Format(") {
				continue
			}
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			// The single sanctioned call, inside the deferred LogValue.
			if strings.Contains(line, "return slog.StringValue(protojson.Format(p.msg))") {
				continue
			}
			t.Errorf("%s:%d calls protojson.Format eagerly; wrap the message in lazyProtoJSON instead:\n\t%s",
				path, i+1, strings.TrimSpace(line))
		}
		return nil
	})
	require.NoError(t, err)
	require.Greater(t, scanned, 50, "the walk must actually reach the worker tree")
}

// TestNew_CarriesEveryConfigField pins that Config is wired through
// rather than partially applied. No test of worker.Run reads these fields
// back, so a field silently dropped here would only surface as a
// mysterious runtime default.
//
// Service embeds Config, so the copy is structural and cannot drop a
// field. What this test still buys is the other half: it walks Config by
// reflection and fails if the literal below leaves any field zero, so
// adding a field to Config forces someone to decide what it means here
// instead of it arriving untested.
func TestNew_CarriesEveryConfigField(t *testing.T) {
	t.Parallel()

	sqlDB := newServiceTestDB(t)

	hubEndpoint, err := hubtransport.New("https://hub.example.test")
	require.NoError(t, err)
	t.Cleanup(hubEndpoint.CloseIdleConnections)

	setupAccount := devtoolstest.WithDefaultDataRoot(devtools.Account{ID: "local-account", Home: t.TempDir(), InstallationID: "installation"})
	cfg := Config{
		WorkerControl: lifecycle.WorkerControl{LaunchKind: leapmuxv1.WorkerLaunchKind_WORKER_LAUNCH_KIND_EPHEMERAL, AttemptID: "attempt", EphemeralSetup: true, SshManaged: true},
		LifecycleInventory: func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
			return &LifecycleInventory{}, nil
		},
		SetupAccount:          func(context.Context) (devtools.Account, error) { return setupAccount, nil },
		SetupCommandSource:    "/opt/leapmux/bin/leapmux",
		Channels:              channel.NewManager("worker-test", nil, 0, nil, nil, 0, 0),
		Send:                  func(*leapmuxv1.ConnectRequest) error { return nil },
		DB:                    sqlDB,
		Agents:                agent.NewManager(testRegistry, nil),
		Terminals:             terminal.NewManager(),
		HomeDir:               "/home/x",
		DataDir:               "/data/x",
		WorkerID:              "worker-1",
		Name:                  "display-name",
		Icon:                  "os:linux",
		Color:                 leapmuxv1.WorkerColor_WORKER_COLOR_BLUE,
		ControlCLI:            "/usr/local/bin/leapmux",
		HubEndpoint:           hubEndpoint,
		HubAuthorityID:        "hub-auth-1",
		EncryptionMode:        "classic",
		SshEnabled:            true,
		SshAuthBroker:         newRecordingServiceAuthBroker(),
		BrowserEnabled:        true,
		ModelCatalogSettings:  modelcatalog.DefaultSettings(),
		HubBridgeDial:         func(context.Context) (net.Conn, error) { return nil, nil },
		DirectHubURL:          func(context.Context) string { return "https://hub.example.test" },
		SeedRegisteredBy:      "user-1",
		AgentStartupTimeout:   11 * time.Second,
		APITimeout:            7 * time.Second,
		UseLoginShell:         true,
		WakeLock:              wakelock.NewActivityTracker(quartz.NewReal()),
		MaxMessageSize:        32 << 20,
		Clock:                 quartz.NewReal(),
		ShutdownDeadline:      drain.NewDeadline(quartz.NewReal(), time.Minute),
		PublishTab:            fixturePublishTab,
		ResolveTabPublication: fixtureResolveTabPublication,
		CancelTabPublication:  fixtureCancelTabPublication,
		ReplacePublishedTab: func(context.Context, *leapmuxv1.ReplacePublishedTabRequest) (*leapmuxv1.ReplacePublishedTabResponse, error) {
			return &leapmuxv1.ReplacePublishedTabResponse{}, nil
		},
		ReserveCheckoutPin: func(context.Context) (*leapmuxv1.ReserveCheckoutPinResponse, error) {
			return &leapmuxv1.ReserveCheckoutPinResponse{OwnerUserId: "user-1"}, nil
		},
		CheckPinRetirement: func(context.Context, []string) (*leapmuxv1.CheckPinRetirementResponse, error) {
			return &leapmuxv1.CheckPinRetirementResponse{OwnerUserId: "user-1"}, nil
		},
		CheckTabRetirement:         fixtureRetiredTabs,
		PlaceNativeAgentTab:        fixturePlaceNativeAgentTab,
		RetireNativeAgentTabs:      fixtureRetireNativeTabs,
		CheckNotificationWorkspace: func(context.Context, string) error { return nil },
		CreateAutomationWorkspace:  func(context.Context, string) error { return nil },
		DeleteAutomationWorkspace:  func(context.Context, string) error { return nil },
		ListAutomationWorkspaces: func(context.Context, []string) ([]*leapmuxv1.AutomationWorkspace, error) {
			return nil, nil
		},
		ListOwnedTabs: func(context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
			return &leapmuxv1.ListOwnedTabsForWorkerResponse{}, nil
		},
		HubConnected: func() bool { return false },
	}

	v := reflect.ValueOf(cfg)
	for i := 0; i < v.NumField(); i++ {
		name := v.Type().Field(i).Name
		assert.Falsef(t, v.Field(i).IsZero(),
			"Config.%s is zero in this test; every field must be exercised so a "+
				"newly added one cannot reach production untested", name)
	}

	svc := New(cfg)
	t.Cleanup(svc.Shutdown)

	assert.Same(t, sqlDB, svc.DB)
	assert.Same(t, cfg.Agents, svc.Agents)
	assert.Same(t, cfg.Terminals, svc.Terminals)
	assert.Same(t, cfg.Channels, svc.Channels)
	assert.Same(t, cfg.WakeLock, svc.WakeLock)
	assert.Equal(t, cfg.Clock, svc.Clock)
	assert.Same(t, cfg.ShutdownDeadline, svc.ShutdownDeadline)
	assert.Equal(t, "/home/x", svc.HomeDir)
	assert.Equal(t, "/data/x", svc.DataDir)
	assert.Equal(t, "worker-1", svc.WorkerID)
	assert.Equal(t, "display-name", svc.Name)
	gotName, gotIcon, gotColor := svc.Identity()
	assert.Equal(t, "display-name", gotName)
	assert.Equal(t, "os:linux", gotIcon)
	assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_BLUE, gotColor)
	assert.Equal(t, "/usr/local/bin/leapmux", svc.ControlCLI)
	assert.True(t, svc.WorkerControl.EphemeralSetup)
	assert.Equal(t, cfg.WorkerControl.LaunchKind, svc.WorkerControl.LaunchKind)
	assert.Equal(t, cfg.WorkerControl.AttemptID, svc.WorkerControl.AttemptID)
	assert.NotNil(t, svc.LifecycleInventory)
	assert.False(t, svc.canReviewWorker(stopWorker))
	require.NotNil(t, svc.SetupAccount)
	actualAccount, err := svc.SetupAccount(t.Context())
	require.NoError(t, err)
	assert.Equal(t, setupAccount, actualAccount)
	assert.Equal(t, "/opt/leapmux/bin/leapmux", svc.SetupCommandSource)
	assert.Same(t, hubEndpoint, svc.HubEndpoint)
	assert.Equal(t, "hub-auth-1", svc.HubAuthorityID)
	assert.NotNil(t, svc.ReplacePublishedTab)
	assert.Equal(t, "classic", svc.EncryptionMode)
	assert.True(t, svc.SshEnabled)
	assert.True(t, svc.WorkerControl.SshManaged)
	assert.Same(t, cfg.SshAuthBroker, svc.SshAuthBroker)
	assert.True(t, svc.BrowserEnabled)
	assert.NotNil(t, svc.HubBridgeDial)
	assert.NotNil(t, svc.DirectHubURL)
	assert.NotNil(t, svc.sshSupervisor)
	assert.Equal(t, 11*time.Second, svc.AgentStartupTimeout)
	assert.Equal(t, 7*time.Second, svc.APITimeout)
	assert.True(t, svc.UseLoginShell)
	assert.Equal(t, 32<<20, svc.MaxMessageSize)
	assert.NotNil(t, svc.Send, "Send must be carried over")

	// The one field New still translates by hand: the seed becomes the
	// atomic the Hub later overwrites.
	assert.Equal(t, "user-1", svc.RegisteredBy().String(), "SeedRegisteredBy seeds the owner")

	// Derived state New is responsible for building.
	assert.NotNil(t, svc.Queries)
	assert.NotNil(t, svc.Watchers)
	assert.NotNil(t, svc.Output)
	assert.NotNil(t, svc.AgentStartup)
	assert.NotNil(t, svc.TerminalStartup)
	assert.NotNil(t, svc.PrivateEvents)
	assert.NotNil(t, svc.TabPayloads)
}

func TestNew_RequiresPublicationCallbacks(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"PublishTab", "ResolveTabPublication", "CancelTabPublication"} {
		t.Run(field, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			cfg := svc.Config
			reflect.ValueOf(&cfg).Elem().FieldByName(field).SetZero()
			assert.PanicsWithValue(t, "service.New: "+field+" must be set", func() {
				unexpected := New(cfg)
				unexpected.Shutdown()
			})
		})
	}
}

// TestNew_EmptyRegisteredByLeavesOwnerUnset pins that omitting the field
// means "the Hub is the authority", not "the owner is the empty string"
// -- the owner gate refuses "" outright, so this must fail closed.
func TestNew_EmptyRegisteredByLeavesOwnerUnset(t *testing.T) {
	t.Parallel()

	sqlDB := newServiceTestDB(t)

	svc := newMinimalService(t, sqlDB)

	assert.True(t, svc.RegisteredBy().IsZero())
}

// TestNew_PanicsOnMissingRequiredConfig pins the backstop for an empty
// or partially-filled Config: a Service that cannot answer an RPC must
// fail at the line that built it, not on the first request. Validating in
// New rather than a follow-up Init leaves no second call to forget.
func TestNew_PanicsOnMissingRequiredConfig(t *testing.T) {
	t.Parallel()

	sqlDB := newServiceTestDB(t)

	t.Run("missing Channels", func(t *testing.T) {
		assert.PanicsWithValue(t, "service.New: Channels must be set", func() {
			New(Config{DB: sqlDB, Send: func(*leapmuxv1.ConnectRequest) error { return nil }})
		})
	})

	t.Run("missing Send", func(t *testing.T) {
		assert.PanicsWithValue(t, "service.New: Send must be set", func() {
			New(Config{DB: sqlDB, Channels: channel.NewManager("worker-test", nil, 0, nil, nil, 0, 0)})
		})
	})

	t.Run("missing Agents", func(t *testing.T) {
		assert.PanicsWithValue(t, "service.New: Agents must be set", func() {
			New(Config{
				DB:       sqlDB,
				Channels: channel.NewManager("worker-test", nil, 0, nil, nil, 0, 0),
				Send:     func(*leapmuxv1.ConnectRequest) error { return nil },
			})
		})
	})
}

// newServiceTestDB opens a migrated in-memory worker DB for the tests
// above, which need a real *sql.DB but none of setupTestService's
// dispatcher/channel scaffolding.
func newServiceTestDB(t *testing.T) *sql.DB {
	t.Helper()
	sqlDB, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, workerdb.Migrate(context.Background(), sqlDB))
	return sqlDB
}

// TestRegisterAll_BindsTheCleanupDrain pins the invariant that replaced
// a forgotten wiring call. RegisterAll takes both the dispatcher and the
// service, so it binds svc.Cleanup itself: there is no second call an
// entry point can omit, and one did -- shipping a worker whose Shutdown
// waited on an always-zero WaitGroup while tracked close handlers were
// still mutating the DB teardown was about to close.
//
// Asserted positively, through a real tracked dispatch, rather than by
// checking a flag: what matters is that Wait actually blocks.
func TestRegisterAll_BindsTheCleanupDrain(t *testing.T) {
	t.Parallel()

	sqlDB := newServiceTestDB(t)
	svc := newMinimalService(t, sqlDB)

	d := channel.NewDispatcher()
	RegisterAll(d, svc)

	release := make(chan struct{})
	entered := make(chan struct{})
	d.Handle("test.Tracked", channel.Registration{Tracked: true}, func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {
		close(entered)
		<-release
	})

	d.DispatchAsync(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")),
		&leapmuxv1.InnerRpcRequest{Method: "test.Tracked"}, newTestWriter())

	<-entered
	waited := make(chan struct{})
	go func() { defer close(waited); <-svc.Cleanup.DoneChan() }()

	select {
	case <-waited:
		t.Fatal("Cleanup.Wait returned while a tracked handler was still running")
	case <-time.After(100 * time.Millisecond):
	}

	close(release)
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("Cleanup.Wait never returned after the handler finished")
	}
}

// newMinimalService builds the smallest Service New will accept: a real
// DB plus the dependencies it requires.
//
// The stand-ins are deliberate. Channels is an empty manager, so no dispatched
// handler finds a session -- which is what a test about local-IPC routing or
// handler registration wants. Send discards, because none of those tests reads
// the Hub.
func newMinimalService(t *testing.T, sqlDB *sql.DB) *Service {
	t.Helper()
	return New(Config{
		PublishTab:            fixturePublishTab,
		ResolveTabPublication: fixtureResolveTabPublication,
		CancelTabPublication:  fixtureCancelTabPublication,
		ReplacePublishedTab: func(context.Context, *leapmuxv1.ReplacePublishedTabRequest) (*leapmuxv1.ReplacePublishedTabResponse, error) {
			return &leapmuxv1.ReplacePublishedTabResponse{}, nil
		},
		DB:       sqlDB,
		Channels: channel.NewManager("worker-test", nil, 0, nil, nil, 0, 0),
		Send:     func(*leapmuxv1.ConnectRequest) error { return nil },
		Agents:   agent.NewManager(testRegistry, nil),
	})
}

// TestNew_WiresTheOutputHandlerSeams pins the wiring that used to live in
// a separate Init step.
//
// Both seams fail silently if dropped: without scheduleAutoRetry a provider's
// retry request is logged and lost, so an agent that should resume after a
// usage limit just stops; without agentStartingFunc,
// PersistSettingsRefresh cannot tell it is inside the startup window and
// clobbers a settings change made mid-startup. Neither shows up as an
// error anywhere, which is exactly why folding them into the constructor
// needs a guard.
func TestNew_WiresTheOutputHandlerSeams(t *testing.T) {
	t.Parallel()

	svc := newMinimalService(t, newServiceTestDB(t))

	assert.NotNil(t, svc.Output.scheduleAutoRetry,
		"providers must be able to schedule automatic retries")
	assert.NotNil(t, svc.Output.cancelAutoRetry,
		"providers must be able to cancel automatic retries")
	assert.NotNil(t, svc.Output.cancelAllAutoRetry,
		"lifecycle cleanup must be able to cancel every automatic retry")
	assert.NotNil(t, svc.Output.agentStarting,
		"PersistSettingsRefresh must be able to detect the startup window")
}

// TestConfigFieldsDoNotShadowServiceMethods makes the embedding hazard
// mechanical instead of remembered.
//
// Service embeds Config, so a Config field and a *Service method share one
// namespace. Most collisions are caught by the compiler, but one is not:
// when a caller sets Config.Foo while every reader calls a same-named
// accessor, the configured value is simply ignored and nothing fails.
// That is exactly why the owner seed had to be named SeedRegisteredBy --
// RegisteredBy() already existed. Today that rename is enforced only by a
// comment, which the next field to collide will not read.
func TestConfigFieldsDoNotShadowServiceMethods(t *testing.T) {
	t.Parallel()

	methods := make(map[string]struct{})
	svcType := reflect.TypeFor[*Service]()
	for method := range svcType.Methods() {
		methods[method.Name] = struct{}{}
	}

	cfgType := reflect.TypeFor[Config]()
	for field := range cfgType.Fields() {
		name := field.Name
		_, collides := methods[name]
		assert.False(t, collides,
			"Config.%s collides with (*Service).%s: the promoted field and the method "+
				"share a name, so a caller setting the field while readers call the "+
				"method loses the value silently. Rename the field (see SeedRegisteredBy).",
			name, name)
	}
}

// rejectingWriter refuses SendResponse the way the channel does when a
// payload is over the size cap, and records what came next.
type rejectingWriter struct {
	testResponseWriter
	reject bool
}

func (w *rejectingWriter) SendResponse(r *leapmuxv1.InnerRpcResponse) error {
	if w.reject {
		return fmt.Errorf("message too large: %w", channel.ErrMessageRejected)
	}
	return w.testResponseWriter.SendResponse(r)
}

// TestSendProtoResponse_AnswersWhenTheChannelRefusesTheReply covers the
// unary half of the size cap.
//
// A rejected message means the channel refused THIS payload on its own
// terms -- the transport is fine, so a small reply still gets through.
// Discarding the error left the caller with nothing at all on the wire,
// waiting out its request timeout, and every oversize response looked
// exactly like a hung worker.
func TestSendProtoResponse_AnswersWhenTheChannelRefusesTheReply(t *testing.T) {
	t.Parallel()

	t.Run("a rejected reply becomes RESOURCE_EXHAUSTED", func(t *testing.T) {
		w := &rejectingWriter{channelID: testChannelID, reject: true}

		sendProtoResponse(w, &leapmuxv1.ReadFileResponse{Path: "/tmp/x"})

		require.Len(t, w.errors, 1, "the caller must be told something")
		assert.Equal(t, int32(codes.ResourceExhausted), w.errors[0].code)
		assert.Empty(t, w.responses, "the oversize payload itself must not be retried")
	})

	t.Run("an accepted reply sends nothing extra", func(t *testing.T) {
		w := &rejectingWriter{channelID: testChannelID}

		sendProtoResponse(w, &leapmuxv1.ReadFileResponse{Path: "/tmp/x"})

		require.Len(t, w.responses, 1)
		assert.Empty(t, w.errors, "a successful send must not also report an error")
	})
}

// TestShutdown_StopsBackgroundLoopsBeforeDraining pins the ordering that keeps a
// convergence pass from writing into a closing database.
//
// The orphan reconciler's teardowns are NOT registered with svc.Cleanup -- only
// the dispatcher's tracked handlers are -- and a deregistered worker calls
// Shutdown BEFORE the context the reconciler is bound to ends. So without
// this hook a nudge-triggered pass could still be running its DB writes and
// remote-IPC teardown when the caller closed the DB. Stop() blocks until the
// in-flight pass returns, so it has to run first, ahead of the drains.
func TestShutdown_StopsBackgroundLoopsBeforeDraining(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)

	// The one tracked cleanup item is released by the stop hook itself, which
	// turns the ordering into something Shutdown either satisfies or hangs on:
	// drain-before-stop waits forever on an item only the stop hook can
	// release. Completing at all IS the guarantee.
	//
	// The earlier shape appended two labels -- one from the hook, one from a
	// bare goroutine -- and compared order[0]. Nothing sequenced those
	// appends, so it was a data race that happened to land the right way often
	// enough to look green, and a real regression could equally have landed
	// green. This version cannot.
	stopped := make(chan struct{})
	svc.Cleanup.Add()
	svc.SetStopBackgroundLoops(func(*drain.Deadline) {
		close(stopped)
		svc.Cleanup.Done()
	})

	done := make(chan struct{})
	go func() { defer close(done); svc.Shutdown() }()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Shutdown blocked: it drained before stopping the background loops, so a convergence pass can outlive the drain and write into a closing DB")
	}
	select {
	case <-stopped:
	default:
		t.Fatal("the registered stop hook was never called by Shutdown")
	}
}

// TestShutdown_WithoutABackgroundLoopHookIsANoop covers the shape every test that
// never starts the loops takes: an unset hook must be skipped, not panic.
func TestShutdown_WithoutABackgroundLoopHookIsANoop(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	assert.NotPanics(t, svc.Shutdown, "an unwired stop hook must be skipped")
}

func TestShutdown_StopsTheInputQueue(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	svc.Shutdown()

	_, err := svc.InputQueue.Snapshot(context.Background(), "agent-1")
	assert.ErrorIs(t, err, inputqueue.ErrManagerStopped)
}

func TestConcurrentShutdownCallersJoinOneCleanup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, dispatcher, _ := setupTestService(t)
		dispatcher.CloseAdmission()
		entered, release := make(chan struct{}), make(chan struct{})
		announce := sync.OnceFunc(func() { close(entered) })
		finish := sync.OnceFunc(func() { close(release) })
		defer finish()
		var calls atomic.Int32
		svc.SetStopBackgroundLoops(func(*drain.Deadline) { calls.Add(1); announce(); <-release })
		first, second := make(chan struct{}), make(chan struct{})
		go func() { defer close(first); svc.Shutdown() }()
		<-entered
		go func() { defer close(second); svc.Shutdown() }()
		synctest.Wait()
		assert.Equal(t, int32(1), calls.Load(), "concurrent shutdown must execute resource cleanup once")
		select {
		case <-first:
			t.Error("cleanup owner returned before release")
		default:
		}
		select {
		case <-second:
			t.Error("second shutdown returned before cleanup completed")
		default:
		}
		finish()
		<-first
		<-second
		svc.Shutdown()
		assert.Equal(t, int32(1), calls.Load(), "later shutdown must join the completed cleanup")
	})
}
