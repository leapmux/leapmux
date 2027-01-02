package bootstrap

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"

	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/periodic"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/crossworker"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/internal/worker/hub/fakehubtest"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
	"github.com/leapmux/leapmux/internal/worker/service"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/drain"

	"github.com/leapmux/leapmux/devtools/devtoolstest"
	"github.com/leapmux/leapmux/internal/authscope"
)

// newTestHubClient builds a hub.Client for url. These tests care about the
// wiring around the client, not about its transport, so they state a URL and
// let hubtransport build the endpoint (which opens no connection).
func newTestHubClient(t *testing.T, url string) *hub.Client {
	t.Helper()
	endpoint, err := hubtransport.New(url)
	require.NoError(t, err, "hubtransport.New(%q)", url)
	return hub.New(endpoint)
}

func TestFactoryLeavesDelegationUnsetWhenPinStoreCannotOpen(t *testing.T) {
	blockedStateRoot := filepath.Join(t.TempDir(), "unavailable-state-root")
	require.NoError(t, os.WriteFile(blockedStateRoot, nil, 0o600))
	t.Setenv("XDG_STATE_HOME", blockedStateRoot)
	dataDir := t.TempDir()
	_, handle := setupTestDBWithHandle(t)
	params := Params{
		Ctx: t.Context(), Client: newTestHubClient(t, "http://127.0.0.1:0"), DB: handle,
		WorkerID: "worker-1", DataDir: dataDir,
	}
	siblings := newCrossWorker(params, nil)
	assert.Nil(t, siblings.client, "failed pin setup must leave sibling client unset")
	assert.Nil(t, siblings.delegation, "failed pin setup must leave delegation unset")
	factory := newControlIPCFactory(params, &service.Service{}, nil, t.Context(), siblings)
	t.Cleanup(func() { require.NoError(t, factory.Close()) })
	assert.NotPanics(t, func() { factory.HoldDelegation(userid.MustNew("owner"))() })
	assert.True(t, factory.Delegation == nil, "failed pin setup must leave a nil interface")
}

// testChannelGrant is the grant a channel-open fixture announces.
//
// The Hub sends the opening credential's scopes on the wire, and a worker that
// receives NONE refuses the handshake -- the zero grant reaches nothing, so an
// omitted field denies rather than admits. Every fixture here is about what
// happens AFTER the channel opens, so each announces the ordinary
// non-administrative grant. A test that means to exercise a narrower one says
// so at its own call site.
var testChannelGrant = authscope.ScopesToWire(authscope.NonAdminGrant())

func setupTestDB(t *testing.T) *db.Queries {
	t.Helper()
	queries, _ := setupTestDBWithHandle(t)
	return queries
}

// setupTestDBWithHandle also hands back the raw *sql.DB, for the few tests
// that need to break the schema to exercise a read-failure path.
func setupTestDBWithHandle(t *testing.T) (*db.Queries, *sql.DB) {
	t.Helper()
	sqlDB, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	err = workerdb.Migrate(context.Background(), sqlDB)
	require.NoError(t, err)

	return db.New(sqlDB), sqlDB
}

func TestBuildTabSync_Empty(t *testing.T) {
	queries := setupTestDB(t)
	sync, err := BuildTabSync(t.Context(), queries, userid.MustNew("user-1"), "worker-1")
	require.NoError(t, err)

	require.NotNil(t, sync)
	assert.Empty(t, sync.GetTabs())
}

func TestBuildTabSync_AgentsFromDB(t *testing.T) {
	queries := setupTestDB(t)
	ctx := context.Background()

	// Insert agents directly into the DB (simulating persisted state).
	err := queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         "agent-1",
		WorkingDir: "/tmp",
	})
	require.NoError(t, err)

	err = queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         "agent-2",
		WorkingDir: "/tmp",
	})
	require.NoError(t, err)

	for _, link := range []struct{ id, parent string }{
		{"live-native-child", "agent-1"},
		{"closed-root-native-child", "agent-2"},
		{"closed-root-native-grandchild", "closed-root-native-child"},
	} {
		require.NoError(t, queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
			ID: link.id, ParentAgentID: sql.NullString{String: link.parent, Valid: true},
			WorkingDir: "/tmp", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
	}
	// A durably closed root is absent from the hosting inventory.
	_, err = queries.CloseAgent(ctx, "agent-2")
	require.NoError(t, err)

	sync, err := BuildTabSync(t.Context(), queries, userid.MustNew("user-1"), "worker-1")
	require.NoError(t, err)

	require.NotNil(t, sync)
	assert.Len(t, sync.GetTabs(), 2)

	// Collect tabs into a map for order-independent assertion.
	tabMap := make(map[string]*leapmuxv1.TabIdent)
	for _, tab := range sync.GetTabs() {
		tabMap[tab.GetTabId()] = tab
	}

	agent1Tab := tabMap["agent-1"]
	require.NotNil(t, agent1Tab)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, agent1Tab.GetTabType())

	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, tabMap["live-native-child"].GetTabType())
	assert.NotContains(t, tabMap, "agent-2")
	assert.NotContains(t, tabMap, "closed-root-native-child")
	assert.NotContains(t, tabMap, "closed-root-native-grandchild")
}

// TestBuildTabSync_ReportsBrowserTabs pins BROWSER in the inventory: the Hub
// tombstones every owned tab that the report omits, so a missing kind would
// delete every Browser tab on each reconnect.
func TestBuildTabSync_ReportsBrowserTabs(t *testing.T) {
	queries := setupTestDB(t)
	payload, err := proto.Marshal(&leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{Url: "http://localhost:5173/"}}})
	require.NoError(t, err)
	require.NoError(t, queries.UpsertWorkerTabPayload(t.Context(), db.UpsertWorkerTabPayloadParams{
		UserID:  "user-1",
		TabID:   "browser-1",
		TabType: int64(leapmuxv1.TabType_TAB_TYPE_BROWSER),
		Payload: payload,
	}))

	sync, err := BuildTabSync(t.Context(), queries, userid.MustNew("user-1"), "worker-1")
	require.NoError(t, err)
	require.Len(t, sync.GetTabs(), 1)
	assert.Equal(t, "browser-1", sync.GetTabs()[0].GetTabId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_BROWSER, sync.GetTabs()[0].GetTabType())
}

// The Hub tombstones every owned tab that the report omits. The list of types in
// BuildTabSync is a slice literal, which no linter checks, so this test compares
// the report with the payload types that the database accepts.
func TestBuildTabSync_ReportsEveryPayloadTabType(t *testing.T) {
	t.Parallel()
	queries := setupTestDB(t)
	want := map[string]leapmuxv1.TabType{}
	for ordinal := range leapmuxv1.TabType_name {
		tabType := leapmuxv1.TabType(ordinal)
		if tabType <= leapmuxv1.TabType_TAB_TYPE_TERMINAL {
			continue
		}
		want[tabType.String()] = tabType
		require.NoError(t, queries.InsertWorkerTabPayload(t.Context(), db.InsertWorkerTabPayloadParams{
			UserID: "user-1", TabID: tabType.String(), TabType: int64(tabType), Payload: []byte{},
		}))
	}
	require.Contains(t, want, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP.String())
	sync, err := BuildTabSync(t.Context(), queries, userid.MustNew("user-1"), "worker-1")
	require.NoError(t, err)
	got := map[string]leapmuxv1.TabType{}
	for _, tab := range sync.GetTabs() {
		got[tab.GetTabId()] = tab.GetTabType()
	}
	assert.Equal(t, want, got)
}

func TestBuildTabSync_TerminalsFromDB(t *testing.T) {
	queries := setupTestDB(t)
	ctx := context.Background()

	err := queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:     "term-1",
		Cols:   80,
		Rows:   24,
		Screen: []byte("screen data"),
	})
	require.NoError(t, err)

	sync, err := BuildTabSync(t.Context(), queries, userid.MustNew("user-1"), "worker-1")
	require.NoError(t, err)

	require.NotNil(t, sync)
	assert.Len(t, sync.GetTabs(), 1)

	tab := sync.GetTabs()[0]
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_TERMINAL, tab.GetTabType())
	assert.Equal(t, "term-1", tab.GetTabId())
}

func TestBuildTabSync_ExcludesClosedTerminals(t *testing.T) {
	t.Parallel()
	queries := setupTestDB(t)
	ctx := context.Background()

	require.NoError(t, queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:     "term-open",
		Cols:   80,
		Rows:   24,
		Screen: []byte("open"),
	}))
	require.NoError(t, queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:     "term-closed",
		Cols:   80,
		Rows:   24,
		Screen: []byte("closed"),
	}))
	_, err := queries.CloseTerminal(ctx, "term-closed")
	require.NoError(t, err)

	sync, err := BuildTabSync(t.Context(), queries, userid.MustNew("user-1"), "worker-1")
	require.NoError(t, err)
	require.Len(t, sync.GetTabs(), 1, "soft-closed terminals must not be reported in BuildTabSync")
	assert.Equal(t, "term-open", sync.GetTabs()[0].GetTabId())
}

func TestBuildTabSync_MixedAgentsAndTerminals(t *testing.T) {
	queries := setupTestDB(t)
	ctx := context.Background()

	// Add an agent and a terminal.
	err := queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         "agent-1",
		WorkingDir: "/tmp",
	})
	require.NoError(t, err)

	err = queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:     "term-1",
		Cols:   80,
		Rows:   24,
		Screen: []byte("data"),
	})
	require.NoError(t, err)

	sync, err := BuildTabSync(t.Context(), queries, userid.MustNew("user-1"), "worker-1")
	require.NoError(t, err)

	require.NotNil(t, sync)
	assert.Len(t, sync.GetTabs(), 2)

	// Verify both types are present.
	types := make(map[leapmuxv1.TabType]int)
	for _, tab := range sync.GetTabs() {
		types[tab.GetTabType()]++
	}
	assert.Equal(t, 1, types[leapmuxv1.TabType_TAB_TYPE_AGENT])
	assert.Equal(t, 1, types[leapmuxv1.TabType_TAB_TYPE_TERMINAL])
}

// TestBuildTabSync_ReportsFileTabsScopedToTheOwner pins the completeness of the
// report, not merely that file tabs "appear". The hub tombstones every owned tab
// the report omits, and a file tab's CRDT row carries a worker_id, so it IS in the
// hub's owned list -- omitting the FILE arm deleted the user's open file tabs from
// every session on every single reconnect.
//
// It also pins the OWNER scoping, which is the other half of being correct here.
// This test previously asserted the opposite -- that both owners' rows are
// reported, on the reasoning that "the hub asks a worker for everything it hosts".
// The wire disagrees: the report carries no user axis, so the hub attributes all
// of it to the connecting registrant. A row belonging to a stale second owner
// (ClearState removes state.json, not worker.db, and workers.registered_by is
// never UPDATEd) would therefore be read as the registrant's, and a colliding
// client-minted id -- worker_tab_payloads is PK'd (user_id, tab_id) precisely because
// those ids are unique only within a user -- would suppress a tombstone the real
// owner's tab was due, resurrecting a file tab they closed elsewhere.
func TestBuildTabSync_ReportsFileTabsScopedToTheOwner(t *testing.T) {
	queries := setupTestDB(t)
	ctx := context.Background()

	require.NoError(t, queries.UpsertWorkerTabPayload(ctx, db.UpsertWorkerTabPayloadParams{
		UserID:     "user-1",
		TabID:      "file-1",
		TabType:    int64(leapmuxv1.TabType_TAB_TYPE_FILE),
		Payload:    mustMarshalFilePayload("/tmp/a.go", ""),
		WorkingDir: "",
	}))
	// A stale second owner's row, which must NOT be attributed to user-1.
	require.NoError(t, queries.UpsertWorkerTabPayload(ctx, db.UpsertWorkerTabPayloadParams{
		UserID:     "user-2",
		TabID:      "file-2",
		TabType:    int64(leapmuxv1.TabType_TAB_TYPE_FILE),
		Payload:    mustMarshalFilePayload("/tmp/b.go", ""),
		WorkingDir: "",
	}))

	sync, err := BuildTabSync(t.Context(), queries, userid.MustNew("user-1"), "worker-1")
	require.NoError(t, err)

	reported := make(map[string]leapmuxv1.TabType)
	for _, tab := range sync.GetTabs() {
		reported[tab.GetTabId()] = tab.GetTabType()
	}
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_FILE, reported["file-1"],
		"the connecting owner's file tab must be reported")
	assert.NotContains(t, reported, "file-2",
		"another owner's file tab must not be reported as this registrant's, or it suppresses a tombstone that owner's tab was due")
}

// TestBuildTabSync_RefusesWithoutARegisteredOwner pins the fail-closed half: with
// no owner there is no one to attribute the report to, and sending it anyway is
// how foreign rows would be claimed by whoever connects next.
func TestBuildTabSync_RefusesWithoutARegisteredOwner(t *testing.T) {
	queries := setupTestDB(t)
	_, err := BuildTabSync(t.Context(), queries, userid.UserID{}, "worker-1")
	require.Error(t, err, "an unminted owner must refuse rather than report every row on the machine")
}

// TestBuildTabSync_ReadFailureIsAnErrorNotAnEmptyReport pins the other half of
// the completeness contract. An empty report is indistinguishable from "this
// worker hosts nothing", which the hub answers by tombstoning everything it
// believes the worker owns -- so a transient read failure must surface as an
// error and suppress the send, never degrade into a partial inventory.
func TestBuildTabSync_ReadFailureIsAnErrorNotAnEmptyReport(t *testing.T) {
	queries, sqlDB := setupTestDBWithHandle(t)
	ctx := context.Background()

	require.NoError(t, queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         "agent-1",
		WorkingDir: "/tmp",
	}))
	// Drop the terminals table so the middle read fails after the agent read
	// has already succeeded -- the exact shape that produced a truncated,
	// agent-only report.
	_, execErr := sqlDB.Exec(`DROP TABLE terminals`)
	require.NoError(t, execErr)

	sync, err := BuildTabSync(t.Context(), queries, userid.MustNew("user-1"), "worker-1")

	require.Error(t, err, "a failed read must be reported, not swallowed")
	assert.Nil(t, sync, "no partial report may escape")
}

// wireForTest assembles a Wiring against an in-memory DB and an
// unconnected hub client, which is all Wire needs: it registers handlers
// and starts background loops but never dials.
func wireForTest(t *testing.T, mode leapmuxv1.EncryptionMode) (*Wiring, *hub.Client) {
	t.Helper()
	return wireForTestWith(t, mode, func(*Params) {})
}

// wireForTestWith is wireForTest with a hook that adjusts the Params before
// Wire runs, for the tests that care about one specific field.
func wireForTestWith(t *testing.T, mode leapmuxv1.EncryptionMode, adjust func(*Params)) (*Wiring, *hub.Client) {
	t.Helper()
	w, client, _ := wireForTestWithKeypair(t, mode, adjust)
	return w, client
}

// wireForTestWithKeypair is wireForTestWith plus the keypair Wire was given, for
// the tests that compare what the client advertises against its source.
func wireForTestWithKeypair(
	t *testing.T, mode leapmuxv1.EncryptionMode, adjust func(*Params),
) (*Wiring, *hub.Client, *noiseutil.CompositeKeypair) {
	t.Helper()

	sqlDB, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, workerdb.Migrate(context.Background(), sqlDB))

	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)

	client := newTestHubClient(t, "http://127.0.0.1:0")
	var w *Wiring
	t.Cleanup(func() { w.WaitHandlers() })
	t.Cleanup(client.Stop)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	homeDir := t.TempDir()
	params := Params{
		Ctx:                        ctx,
		Client:                     client,
		DB:                         sqlDB,
		CompositeKey:               key,
		EncryptionMode:             mode,
		WorkerID:                   "worker-1",
		Name:                       "test",
		HomeDir:                    homeDir,
		DataDir:                    shortWorkerDataDir(t),
		DisableComputerIPCListener: true,
		SetupAccount: func(context.Context) (devtools.Account, error) {
			return devtoolstest.WithDefaultDataRoot(devtools.Account{
				ID:             "test",
				Name:           "test",
				Home:           homeDir,
				InstallationID: "test",
				LocalData:      homeDir,
				RoamingData:    homeDir,
				Documents:      homeDir,
			}), nil
		},
	}
	adjust(&params)
	w = Wire(params)
	if runtime.GOOS != "windows" {
		factory := w.Service.ControlIPC.(*controlipc.Factory)
		if factory.SocketDir != "" && factory.SocketDir != controlipc.SocketDir(params.DataDir) {
			t.Cleanup(func() { require.NoError(t, os.RemoveAll(factory.SocketDir)) })
		}
	}
	t.Cleanup(w.Shutdown)
	return w, client, key
}

// The Hub requires the complete registered identity. The mode is advertised
// independently so the client can select the handshake before pin resolution.
func TestWire_AdvertisesCompleteIdentityAndMode(t *testing.T) {
	mode := leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM
	_, client, key := wireForTestWithKeypair(t, mode, func(*Params) {})
	slhdsa, err := key.SlhdsaPublicKeyBytes()
	require.NoError(t, err)

	require.NotNil(t, client.PublicKeys)
	assert.Equal(t, key.P521PublicKeyBytes(), client.PublicKeys.GetP521())
	assert.Equal(t, key.MlkemPublicKeyBytes(), client.PublicKeys.GetMlkem())
	assert.Equal(t, slhdsa, client.PublicKeys.GetSlhdsa())
	assert.Len(t, client.PublicKeys.GetP521(), contracts.P521PublicKeySize)
	assert.Len(t, client.PublicKeys.GetMlkem(), contracts.MlkemPublicKeySize)
	assert.Len(t, client.PublicKeys.GetSlhdsa(), contracts.SlhdsaPublicKeySize)
	assert.Equal(t, mode, client.EncryptionMode)
}

// A keypair Wire cannot describe as a complete key set is a wiring mistake, and
// it fails before PrepareAgentDirs or the control IPC factory start anything.
func TestWire_PanicsOnAKeypairWithoutKeys(t *testing.T) {
	assert.Panics(t, func() {
		wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
			p.CompositeKey = &noiseutil.CompositeKeypair{}
		})
	})
}

// TestWire_PerformsEveryStepAWorkerReliesOn pins the wiring steps whose
// omission in one of two old entry points is why this package exists. Each was
// a shipped defect: a missing ControlIPC left `leapmux control` with no
// socket, and an unbound cleanup WaitGroup let Shutdown return while a
// close handler was still writing.
func TestWire_PerformsEveryStepAWorkerReliesOn(t *testing.T) {
	w, client := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)

	require.NotNil(t, w.Service)
	assert.NotNil(t, w.Service.ControlIPC,
		"ControlIPC must be wired; the CLI once shipped without it")
	assert.NotNil(t, client.OnWorkerIdentity,
		"the Hub delivers the owner on connect and is the authority")
	assert.NotNil(t, client.TabSyncProvider, "tab sync must be published")

	// Construction must not have left the always-non-nil fields nil.
	assert.NotNil(t, w.Service.PrivateEvents)
	assert.NotNil(t, w.Service.TabPayloads)
}

// Wire builds the browser manager from Params.Browser and the Worker's data
// directory, and installs the one egress dialer. The manager's probe reads
// the settings back: a missing wiring line leaves the default browser, or a
// download that the flags turned off.
func TestWire_BuildsTheBrowserManagerFromTheBrowserSettings(t *testing.T) {
	t.Run("an explicit executable", func(t *testing.T) {
		absent := filepath.Join(t.TempDir(), "absent-chrome")
		w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
			p.Browser = browser.DefaultSettings()
			p.Browser.Executable = absent
		})

		assert.True(t, w.Service.BrowserEnabled)
		assert.NotNil(t, w.Service.BrowserEgress, "every browser egress path dials through the one dialer")
		require.NotNil(t, w.Service.Browsers)
		availability := w.Service.Browsers.Availability(t.Context())
		assert.False(t, availability.Available)
		assert.Contains(t, availability.Reason, absent, "the manager probes the executable of the settings")
	})

	t.Run("the pinned browser with the download off", func(t *testing.T) {
		if _, ok := browser.HostPin(); !ok {
			t.Skip("Chrome for Testing has no build for this platform")
		}
		t.Setenv("XDG_CACHE_HOME", t.TempDir())
		w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
			p.Browser = browser.DefaultSettings()
			p.Browser.Download = false
		})

		require.NotNil(t, w.Service.Browsers)
		availability := w.Service.Browsers.Availability(t.Context())
		assert.False(t, availability.Available)
		assert.Contains(t, availability.Reason, "--browser-download=false")
		assert.Equal(t, "leapmux daemon worker browser install", availability.InstallCommand, "the manager explains how to install the pinned browser into the cache")
	})

	t.Run("browser tabs turned off", func(t *testing.T) {
		w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
			p.Browser = browser.DefaultSettings()
			p.Browser.Enabled = false
		})

		assert.False(t, w.Service.BrowserEnabled, "--browser-enabled=false refuses every browser tab")
	})
}

// Wire gives the Worker's data directory and the settings to the model catalog, and the catalog to its two users: the
// usage engine and the agent manager.
func TestWire_BuildsTheModelCatalog(t *testing.T) {
	var dataDir string
	w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
		dataDir = p.DataDir
	})
	catalog, status := w.Service.ModelCatalog.Current()
	assert.False(t, status.RefreshEnabled, "the zero value never contacts leapmux.dev")
	assert.NoDirExists(t, filepath.Join(dataDir, "model-catalog"), "a Worker that only reads creates nothing")

	want := catalog.ContextWindow("", "claude-opus-4-6")
	require.Positive(t, want)
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	groups := w.Service.Agents.OptionGroupsForRow("agent", provider, "claude-opus-4-6-high", []*leapmuxv1.AvailableOptionGroup{{
		Id: agent.OptionIDModel, CurrentValue: "claude-opus-4-6-high",
		Options: []*leapmuxv1.AvailableOption{{Id: "claude-opus-4-6-high"}},
	}})
	model := optionids.GroupByID(groups, agent.OptionIDModel)
	require.Len(t, model.GetOptions(), 1)
	assert.Equal(t, want, model.GetOptions()[0].GetContextWindow())
	assert.True(t, model.GetOptions()[0].GetContextWindowEstimated())
	assert.Equal(t, want, w.Service.Usage.Store.ContextWindow(provider, "claude-opus-4-6-high"))
}

// TestWire_InstallsTheAgentExitHandler pins the one call that gives a dead
// process's background-task rows a final status.
//
// It fails silently if dropped, which is why it needs a guard of its own rather
// than a test that calls HandleAgentProcessExit directly: without the handler,
// every in-flight subagent and shell row stays 'running' after a crash, the
// sidebar keeps showing work that is not happening, and the parent tab keeps a
// thinking indicator an active row pins -- with no error anywhere to trace back
// to the missing wiring.
func TestWire_InstallsTheAgentExitHandler(t *testing.T) {
	w, _ := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)

	handler := w.Service.Agents.ExitHandlerForTest()
	require.NotNil(t, handler, "Wire constructs the manager with no exit handler and must install one")

	// A non-nil handler proves only that Wire installed SOME handler. Run it: only
	// the service-aware one gives a running background-task row a final status.
	bg := context.Background()
	require.NoError(t, w.Service.Queries.CreateAgent(bg, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink, sinkErr := w.Service.Output.NewRootSink("agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, sinkErr)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "sub", Kind: bgtask.KindSubagent, Title: "review the diff", Status: bgtask.StatusRunning,
	}))

	handler(agent.ProcessExit{AgentID: "agent-1", Err: errors.New("boom"), Stopped: false, Output: sink})

	rows, err := w.Service.Queries.ListAgentBackgroundTasksNewestFirst(bg, db.ListAgentBackgroundTasksNewestFirstParams{
		OwnerAgentID: "agent-1", Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, bgtask.StatusInterrupted, bgtask.Status(rows[0].Status),
		"a dead agent must be able to give its background-task rows a final status")
}

// TestWiring_ShutdownFlushesTheOutboundQueue pins the pairing that used to be
// stated twice, in prose, in two entry points.
//
// Service.Shutdown broadcasts the terminal disconnect notice, but Client.Send
// only ENQUEUES it: an entry point that tore the stream down straight afterwards
// raced the drain and lost under load, and the loss is silent -- the writer
// discards its queue and logs nothing, so the browser's terminal just stops.
// One entry point cross-referenced the other as documentation, which is exactly
// how a third would ship half of it. Wiring.Shutdown owns both halves now.
func TestWiring_ShutdownFlushesTheOutboundQueue(t *testing.T) {
	w, client := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)

	// A never-connected client has no writer, so FlushSends is a no-op that
	// must still be REACHED -- and must not panic or error on the nil writer,
	// since a worker can be shut down before it ever connects.
	require.NoError(t, client.FlushSends(hub.ShutdownFlushTimeout))

	// Shutdown is the single seam; calling it must not require the caller to
	// remember the flush. Idempotent, because every exit path converges here.
	w.Shutdown()
	w.Shutdown()
}

// The Hub can stop this worker for good while the run context of the worker is
// still live. The tab sockets' lifetime must still end before Shutdown closes
// the sockets, so a tunnel session of a tab states that the worker stops
// rather than that its socket closed.
func TestWiring_ShutdownEndsTheLifetimeOfTheTabSockets(t *testing.T) {
	w, _ := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)
	factory := w.Service.ControlIPC.(*controlipc.Factory)
	require.NoError(t, factory.Lifetime.Err(), "the tab sockets live while the worker runs")

	w.Shutdown()

	assert.ErrorIs(t, factory.Lifetime.Err(), context.Canceled,
		"Shutdown must end the lifetime of the tab sockets while the run context is still live")
}

func TestTriggerRelay_ForwardsOnlyOnceBound(t *testing.T) {
	var relay triggerRelay
	relay.Trigger() // Nothing is bound yet, so nothing runs.

	var calls atomic.Int32
	relay.bind(func() { calls.Add(1) })
	relay.Trigger()
	relay.Trigger()

	assert.Equal(t, int32(2), calls.Load())
}

func TestTriggerRelay_BindsWhileItIsTriggered(t *testing.T) {
	var relay triggerRelay
	var calls atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				relay.Trigger()
			}
		})
	}
	relay.bind(func() { calls.Add(1) })
	wg.Wait()

	before := calls.Load()
	relay.Trigger()
	assert.Equal(t, before+1, calls.Load(), "every Trigger after the bind runs the bound function")
}

// A local tab row that the Hub no longer holds makes the Hub refuse every mint
// and renewal that states it, until the orphan reconciler closes the row. The
// delegation store must reach the reconciler, which Wire builds after it.
func TestWire_RunsTheReconcilerOnARefusedTab(t *testing.T) {
	w, _ := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)
	factory := w.Service.ControlIPC.(*controlipc.Factory)
	store, ok := factory.Delegation.(*crossworker.DelegationStore)
	require.True(t, ok, "the factory's delegation is the store, got %T", factory.Delegation)

	require.NotNil(t, store.OnTabRefused, "the store must report a refused tab")
	assert.NotNil(t, w.reconcileNow.target.Load(), "Wire must bind the relay to the reconciler")
}

func TestWire_PropagatesMaxMessageSize(t *testing.T) {
	const configured = 2 << 20
	var workerKey *noiseutil.CompositeKeypair
	w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
		p.MaxMessageSize = configured
		p.WorkerID = "worker-test"
		workerKey = p.CompositeKey
	})
	t.Cleanup(func() { agent.ConfigureMaxMessageSize(0) })

	assert.Equal(t, configured, w.Service.MaxMessageSize,
		"Wire must carry MaxMessageSize into the service producer ceiling")

	slhdsaPub, err := workerKey.SlhdsaPublicKeyBytes()
	require.NoError(t, err)
	_, msg1, err := noiseutil.InitiatorHandshake1("worker-test", leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, workerKey.P521PublicKeyBytes(), workerKey.MlkemPublicKeyBytes(), slhdsaPub)
	require.NoError(t, err)
	resp := w.Service.Channels.HandleOpen(&leapmuxv1.ChannelOpenRequest{
		ChannelId:        "ch-wired-max",
		UserId:           "user-1",
		HandshakePayload: msg1,
		MaxMessageSize:   uint64(4 << 20), // hub larger than worker → worker wins
		GrantedScopes:    testChannelGrant,
		ChannelClass:     leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL,
	})
	require.Empty(t, resp.GetError())
	assert.Equal(t, uint64(configured), resp.GetMaxMessageSize(),
		"channel manager must negotiate with the wired worker budget")
}

// TestLiveTabForMint_SkipsChildAgents verifies the delegation-mint tab picker
// never returns a CHILD agent id: a child is excluded from tab_locations
// (parent_agent_id IS NULL), so the hub 403s it ("tab not owned by calling
// worker") and the mint backoff loops to permanent failure. Only roots are
// worker-owned tabs.
func TestLiveTabForMint_SkipsChildAgents(t *testing.T) {
	queries := setupTestDB(t)
	ctx := context.Background()

	// Root must exist before the child (foreign key on parent_agent_id).
	require.NoError(t, queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         "root-1",
		WorkingDir: "/tmp",
	}))
	require.NoError(t, queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
		ID:            "child-1",
		ParentAgentID: sql.NullString{String: "root-1", Valid: true},
		SpawnSpanID:   "span-1",
		WorkingDir:    "/tmp",
		Title:         "child",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	provider := liveTabForMint(queries)
	id, ok := provider()
	require.True(t, ok)
	assert.Equal(t, "root-1", id, "mint must target a root agent, never a child")
}

// openMintTestAgent creates an open root agent tab.
func openMintTestAgent(t *testing.T, queries *db.Queries, id string) {
	t.Helper()
	require.NoError(t, queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID:            id,
		WorkingDir:    "/tmp",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
}

// archiveMintTestAgent marks the workspace of an open agent tab archived.
func archiveMintTestAgent(t *testing.T, queries *db.Queries, id string) {
	t.Helper()
	changed, err := queries.SetAgentWorkspaceArchived(t.Context(), db.SetAgentWorkspaceArchivedParams{ID: id, WorkspaceArchived: true})
	require.NoError(t, err)
	require.EqualValues(t, 1, changed, "the agent %s must be open to be archived", id)
}

// openMintTestTerminal creates an open terminal tab.
func openMintTestTerminal(t *testing.T, queries *db.Queries, id string) {
	t.Helper()
	require.NoError(t, queries.CreateTerminal(t.Context(), db.CreateTerminalParams{
		ID:         id,
		WorkingDir: "/tmp",
		Screen:     []byte{},
	}))
}

// archiveMintTestTerminal marks the workspace of an open terminal tab archived.
func archiveMintTestTerminal(t *testing.T, queries *db.Queries, id string) {
	t.Helper()
	changed, err := queries.SetTerminalWorkspaceArchived(t.Context(), db.SetTerminalWorkspaceArchivedParams{ID: id, WorkspaceArchived: true})
	require.NoError(t, err)
	require.EqualValues(t, 1, changed, "the terminal %s must be open to be archived", id)
}

// The Hub purges a deleted workspace without telling this Worker, so an
// archived tab can be one that the Hub no longer knows, and a mint that states
// it fails until the orphan reconciler closes the row. The picker prefers a
// tab of a workspace that is not archived.
func TestLiveTabForMint_PrefersAnActiveAgent(t *testing.T) {
	queries := setupTestDB(t)
	// The archived agent sorts first by id, so a picker that ignores the
	// archive state returns it.
	openMintTestAgent(t, queries, "agent-a-archived")
	archiveMintTestAgent(t, queries, "agent-a-archived")
	openMintTestAgent(t, queries, "agent-b-active")

	id, ok := liveTabForMint(queries)()
	require.True(t, ok)
	assert.Equal(t, "agent-b-active", id)
}

func TestLiveTabForMint_PrefersAnActiveTerminal(t *testing.T) {
	queries := setupTestDB(t)
	openMintTestTerminal(t, queries, "term-a-archived")
	archiveMintTestTerminal(t, queries, "term-a-archived")
	openMintTestTerminal(t, queries, "term-b-active")

	id, ok := liveTabForMint(queries)()
	require.True(t, ok)
	assert.Equal(t, "term-b-active", id)
}

// The archive state decides before the tab type: an active terminal is a
// better mint target than an agent that the Hub can have purged.
func TestLiveTabForMint_PrefersAnActiveTerminalOverAnArchivedAgent(t *testing.T) {
	queries := setupTestDB(t)
	openMintTestAgent(t, queries, "agent-archived")
	archiveMintTestAgent(t, queries, "agent-archived")
	openMintTestTerminal(t, queries, "term-active")

	id, ok := liveTabForMint(queries)()
	require.True(t, ok)
	assert.Equal(t, "term-active", id)
}

// Between two active tabs, the picker keeps the order it always had: an agent
// before a terminal.
func TestLiveTabForMint_PrefersAnAgentToATerminal(t *testing.T) {
	queries := setupTestDB(t)
	openMintTestTerminal(t, queries, "a-term-active")
	openMintTestAgent(t, queries, "b-agent-active")

	id, ok := liveTabForMint(queries)()
	require.True(t, ok)
	assert.Equal(t, "b-agent-active", id)
}

// An archived tab can still be one that the Hub knows, so a Worker whose every
// tab is archived still states one rather than none.
func TestLiveTabForMint_FallsBackToAnArchivedTab(t *testing.T) {
	queries := setupTestDB(t)
	openMintTestAgent(t, queries, "agent-archived")
	archiveMintTestAgent(t, queries, "agent-archived")

	id, ok := liveTabForMint(queries)()
	require.True(t, ok)
	assert.Equal(t, "agent-archived", id)
}

// A closed tab stays in its table for the cleanup retention window, and the
// Hub refuses a mint that states it.
func TestLiveTabForMint_SkipsAClosedTab(t *testing.T) {
	queries := setupTestDB(t)
	openMintTestAgent(t, queries, "agent-closed")
	_, err := queries.CloseAgent(t.Context(), "agent-closed")
	require.NoError(t, err)
	openMintTestTerminal(t, queries, "term-a-closed")
	_, err = queries.CloseTerminal(t.Context(), "term-a-closed")
	require.NoError(t, err)
	// The open terminal is archived, so a picker that read the closed rows
	// would prefer them to it.
	openMintTestTerminal(t, queries, "term-b-open")
	archiveMintTestTerminal(t, queries, "term-b-open")

	id, ok := liveTabForMint(queries)()
	require.True(t, ok)
	assert.Equal(t, "term-b-open", id)
}

// openMintTestPayloadTab creates a payload tab of kind, archived or not.
func openMintTestPayloadTab(t *testing.T, queries *db.Queries, id string, kind leapmuxv1.TabType, archived bool) {
	t.Helper()
	require.NoError(t, queries.InsertWorkerTabPayload(t.Context(), db.InsertWorkerTabPayloadParams{
		UserID:     "user-1",
		TabID:      id,
		TabType:    int64(kind),
		Payload:    []byte{},
		WorkingDir: "/tmp",
	}))
	if archived {
		changed, err := queries.SetPayloadTabWorkspaceArchived(t.Context(), db.SetPayloadTabWorkspaceArchivedParams{
			WorkspaceArchived: true, UserID: "user-1", TabID: id,
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, changed)
	}
}

// The picker states an agent, a terminal, or a BROWSER tab only. A FILE or
// IMAGE tab is never a mint target, even when it is the only active tab.
func TestLiveTabForMint_SkipsAPayloadTab(t *testing.T) {
	queries := setupTestDB(t)
	openMintTestPayloadTab(t, queries, "a-file-active", leapmuxv1.TabType_TAB_TYPE_FILE, false)
	openMintTestPayloadTab(t, queries, "a-image-active", leapmuxv1.TabType_TAB_TYPE_IMAGE, false)
	openMintTestAgent(t, queries, "b-agent-archived")
	archiveMintTestAgent(t, queries, "b-agent-archived")

	id, ok := liveTabForMint(queries)()
	require.True(t, ok)
	assert.Equal(t, "b-agent-archived", id)
}

// A Worker whose only tab of the user is a routed BROWSER tab must still mint
// the bearer that the tab's route needs, so a BROWSER tab is a mint target
// after an agent and a terminal, each active before archived. Each BROWSER tab
// id sorts first, so a picker that ignores the order returns it.
func TestLiveTabForMint_FallsBackToABrowserTab(t *testing.T) {
	for name, tc := range map[string]struct {
		open func(t *testing.T, queries *db.Queries)
		want string
	}{
		"only a browser tab": {
			open: func(*testing.T, *db.Queries) {},
			want: "a-browser",
		},
		"an agent and a browser tab": {
			open: func(t *testing.T, queries *db.Queries) { openMintTestAgent(t, queries, "b-agent") },
			want: "b-agent",
		},
		"a terminal and a browser tab": {
			open: func(t *testing.T, queries *db.Queries) { openMintTestTerminal(t, queries, "b-term") },
			want: "b-term",
		},
		"an archived agent and an active browser tab": {
			open: func(t *testing.T, queries *db.Queries) {
				openMintTestAgent(t, queries, "b-agent-archived")
				archiveMintTestAgent(t, queries, "b-agent-archived")
			},
			want: "a-browser",
		},
	} {
		t.Run(name, func(t *testing.T) {
			queries := setupTestDB(t)
			openMintTestPayloadTab(t, queries, "a-browser", leapmuxv1.TabType_TAB_TYPE_BROWSER, false)
			tc.open(t, queries)

			id, ok := liveTabForMint(queries)()
			require.True(t, ok)
			assert.Equal(t, tc.want, id)
		})
	}
}

// An archived BROWSER tab still beats none: an archived tab can be one that
// the Hub knows.
func TestLiveTabForMint_FallsBackToAnArchivedBrowserTab(t *testing.T) {
	queries := setupTestDB(t)
	openMintTestPayloadTab(t, queries, "a-file-active", leapmuxv1.TabType_TAB_TYPE_FILE, false)
	openMintTestPayloadTab(t, queries, "b-browser-archived", leapmuxv1.TabType_TAB_TYPE_BROWSER, true)

	id, ok := liveTabForMint(queries)()
	require.True(t, ok)
	assert.Equal(t, "b-browser-archived", id)
}

// The browser manager's start sweep keeps the directories of the tabs that
// this lists: every BROWSER payload row, of every user, and nothing else.
func TestBrowserLiveTabIDs_ListsEveryBrowserRowAndNoOtherKind(t *testing.T) {
	queries, sqlDB := setupTestDBWithHandle(t)
	for _, row := range []struct {
		user, tab string
		kind      leapmuxv1.TabType
	}{
		{"user-1", "browser-a", leapmuxv1.TabType_TAB_TYPE_BROWSER},
		{"user-2", "browser-b", leapmuxv1.TabType_TAB_TYPE_BROWSER},
		{"user-1", "file-a", leapmuxv1.TabType_TAB_TYPE_FILE},
	} {
		require.NoError(t, queries.InsertWorkerTabPayload(t.Context(), db.InsertWorkerTabPayloadParams{
			UserID: row.user, TabID: row.tab, TabType: int64(row.kind), Payload: []byte{}, WorkingDir: "/tmp",
		}))
	}

	live, err := browserLiveTabIDs(queries)(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]struct{}{"browser-a": {}, "browser-b": {}}, live)

	require.NoError(t, sqlDB.Close())
	_, err = browserLiveTabIDs(queries)(t.Context())
	require.Error(t, err, "a failed read is an error, so the sweep keeps every directory")
}

// A Worker with no BROWSER tab lists none, with no error: its start sweep then
// removes every per-tab directory, which no tab holds any more.
func TestBrowserLiveTabIDs_ListsNothingWithoutABrowserRow(t *testing.T) {
	queries := setupTestDB(t)
	require.NoError(t, queries.InsertWorkerTabPayload(t.Context(), db.InsertWorkerTabPayloadParams{
		UserID: "user-1", TabID: "image-a", TabType: int64(leapmuxv1.TabType_TAB_TYPE_IMAGE), Payload: []byte{}, WorkingDir: "/tmp",
	}))

	live, err := browserLiveTabIDs(queries)(t.Context())
	require.NoError(t, err)
	assert.Empty(t, live)
}

func TestLiveTabForMint_StatesNoTabForAWorkerWithoutTabs(t *testing.T) {
	queries := setupTestDB(t)

	id, ok := liveTabForMint(queries)()
	assert.False(t, ok)
	assert.Empty(t, id)
}

// A read error answers "none", which the mint turns into a failure that its
// backoff retries.
func TestLiveTabForMint_StatesNoTabWhenTheReadFails(t *testing.T) {
	queries, sqlDB := setupTestDBWithHandle(t)
	openMintTestAgent(t, queries, "agent-active")
	require.NoError(t, sqlDB.Close())

	id, ok := liveTabForMint(queries)()
	assert.False(t, ok)
	assert.Empty(t, id)
}

// TestWire_AppliesTheConfiguredStartupConcurrency pins the hop from the loaded
// config to the ONE place that holds it: the agent manager's background permit
// pool. The resume sweep reads it back from there rather than keeping a second
// copy, so this one assertion covers both consumers.
func TestWire_AppliesTheConfiguredStartupConcurrency(t *testing.T) {
	w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
		func(p *Params) { p.AgentStartupConcurrency = 3 })

	assert.Equal(t, 3, w.Service.Agents.StartupConcurrency(),
		"the manager holds the configured cap, and the resume sweep sizes its fan-out from it")
}

// TestWire_UnsetStartupConcurrencyResolvesTheDefault pins the "0 means auto"
// convention at the boundary that worker.Run actually crosses: it passes the
// loaded value through unchanged, and an unset worker.yaml key arrives as 0.
func TestWire_UnsetStartupConcurrencyResolvesTheDefault(t *testing.T) {
	w, _ := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)

	assert.Equal(t, workerconfig.ResolveStartupConcurrency(0),
		w.Service.Agents.StartupConcurrency())
}

// TestWiring_ShutdownStopsTheResumeSweep pins that the resume sweep is covered
// by the single stopBackgroundLoops slot the reconciler already used.
//
// Both loops share that one field, so wiring a second one is exactly the shape
// in which the first gets overwritten and quietly stops being stopped: a sweep
// left running past Shutdown keeps spawning agent processes and registering
// remote-IPC cleanups while the caller closes the database underneath it.
//
// It asserts on the RESUMER, not merely on Shutdown returning. A stopper that
// dropped the resumer returns just as promptly, so a timing-only check passes
// against the exact regression this test is named for.
func TestWiring_ShutdownStopsTheResumeSweep(t *testing.T) {
	w, _ := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)

	require.NotNil(t, w.Resumer, "Wire must hand the resume sweep back so Shutdown's reach is observable")
	require.False(t, w.Resumer.StoppedForTest(), "the resumer must be live before Shutdown")

	// Shutdown is idempotent and the fixture's cleanup runs it again; this also
	// asserts that it RETURNS -- a stopper that waited on a loop it never started
	// would block here for ever.
	done := make(chan struct{})
	go func() { defer close(done); w.Shutdown() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Shutdown blocked; the composed background-loop stopper did not return")
	}
	assert.True(t, w.Resumer.StoppedForTest(),
		"the composed stopper must reach the resume sweep, not only the reconciler")
}

// blockedLoop is a loop whose first pass returns only after release.
func blockedLoop(release <-chan struct{}) func(context.Context) <-chan struct{} {
	return func(ctx context.Context) <-chan struct{} {
		return periodic.Start(ctx, periodic.Schedule{Interval: time.Hour}, func(context.Context) { <-release })
	}
}

// A canceled loop finishes the pass in progress, and the caller closes the database
// that the pass uses. So the stop must wait for that pass, not only cancel it.
func TestPeriodicLoops_StopWaitsForThePassInProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		loops := newPeriodicLoops(t.Context())
		release := make(chan struct{})
		loops.start("idle", func(ctx context.Context) <-chan struct{} {
			return periodic.Start(ctx, periodic.Schedule{Interval: time.Hour, SkipFirstRun: true}, func(context.Context) {})
		})
		loops.start("blocked", blockedLoop(release))
		synctest.Wait()

		returned := make(chan struct{})
		go func() {
			defer close(returned)
			loops.stop(nil)
		}()
		synctest.Wait()
		select {
		case <-returned:
			require.FailNow(t, "the stop returned while a pass still ran")
		default:
		}

		close(release)
		synctest.Wait()
		select {
		case <-returned:
		default:
			require.FailNow(t, "the stop must return after the pass returns")
		}
	})
}

// A loop that nobody registers writes into the closed database. start registers each loop,
// so the stop waits for all of them, also for one that ends some time after its context.
func TestShutdown_WaitsForEveryLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		loops := newPeriodicLoops(t.Context())
		var ended atomic.Int32
		for i := range 3 {
			loops.start("slow", func(ctx context.Context) <-chan struct{} {
				done := make(chan struct{})
				go func() {
					defer close(done)
					<-ctx.Done()
					time.Sleep(time.Duration(i+1) * 100 * time.Millisecond)
					ended.Add(1)
				}()
				return done
			})
		}
		loops.stop(nil)
		assert.Equal(t, int32(3), ended.Load())
	})
}

// A pass that does not return holds the stop only until the shutdown
// deadline: the stop abandons it then, so the database close starts in time.
func TestPeriodicLoops_StopWaitsOnlyUntilTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = time.Minute
		loops := newPeriodicLoops(t.Context())
		release := make(chan struct{})
		defer close(release)
		loops.start("blocked", blockedLoop(release))
		synctest.Wait()

		// The real clock reads the bubble's fake time.
		deadline := drain.NewDeadline(quartz.NewReal(), budget)
		deadline.Start()
		returned := make(chan struct{})
		go func() {
			defer close(returned)
			loops.stop(deadline)
		}()
		synctest.Wait()
		select {
		case <-returned:
			require.FailNow(t, "the stop returned before the deadline while a pass still ran")
		default:
		}

		time.Sleep(budget)
		synctest.Wait()
		select {
		case <-returned:
		default:
			require.FailNow(t, "the stop must return at the deadline")
		}
		select {
		case <-loops.loops[0].stopped:
			require.FailNow(t, "the pass must still run: the stop abandoned it rather than joined it")
		default:
		}
	})
}

// Wire hands its deadline to the service, so Shutdown, the flush and the
// handler join all end at the one deadline that worker.Run starts.
func TestWire_HandsTheShutdownDeadlineToTheService(t *testing.T) {
	deadline := drain.NewDeadline(quartz.NewReal(), time.Minute)
	w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
		p.ShutdownDeadline = deadline
	})
	assert.Same(t, deadline, w.Service.ShutdownDeadline)
}

// TestWire_WorkerIdentityTriggersAReconcilerPass pins the nudge that keeps the
// resume sweep's retry from taking an hour.
//
// The sweep refuses, without latching, while the worker has no owner. A pass can
// CONVERGE before the owner arrives -- the hub leg needs only the auth token --
// and a converged pass disarms the retry backoff, so the next pass would be the
// hourly tick. Delivering the identity has to wake the reconciler itself.
func TestWire_WorkerIdentityTriggersAReconcilerPass(t *testing.T) {
	w, client := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)

	require.NotNil(t, client.OnWorkerIdentity,
		"the identity handler must survive the background-loop wiring that wraps it")
	client.OnWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})

	// The wrapper must still do the delivery it wrapped.
	testutil.AssertEventually(t, func() bool { return w.Service.RegisteredBy().Matches("user-1") },
		"the identity nudge dropped the delivery it wraps")
	assert.Equal(t, "alice", w.Service.OwnerUsername(userid.MustNew("user-1")),
		"the delivery carries the owner's username to the service")
}

// The Hub re-delivers the identity on every account change of the owner, such
// as a rename or an elevation, and a re-delivery for the same owner cannot
// unblock the resume sweep. So only a delivery that changes the owner starts a
// reconcile pass; each pass costs a ListOwnedTabsForWorker round trip.
func TestNudgeOnNewOwner_NudgesOnlyWhenTheOwnerChanges(t *testing.T) {
	w, _ := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)
	var nudges int
	deliver := nudgeOnNewOwner(w.Service, func() { nudges++ })

	assert.True(t, deliver(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"}))
	assert.Equal(t, 1, nudges, "the first owner unblocks the resume sweep")

	assert.True(t, deliver(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice2"}),
		"a rename is applied")
	assert.Equal(t, "alice2", w.Service.OwnerUsername(userid.MustNew("user-1")), "a rename still reaches the service")
	assert.True(t, deliver(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice2"}),
		"an unchanged identity is applied")
	assert.True(t, deliver(&leapmuxv1.WorkerIdentity{RegisteredByUsername: "nobody"}),
		"a refused empty owner leaves the worker with its owner")
	assert.Equal(t, 1, nudges, "a rename, an unchanged identity and a refused empty owner keep the owner")

	assert.True(t, deliver(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-2", RegisteredByUsername: "bob"}))
	assert.Equal(t, 2, nudges, "a different owner starts a pass")
}

// An identity with no owner is refused, so it changes nothing and starts no
// pass, even on a worker that holds no owner yet. A zero owner matches no
// owner, the zero owner included, so comparing the owner before and after the
// delivery would read the refusal as a change.
func TestNudgeOnNewOwner_SkipsARefusedEmptyOwnerOnAWorkerWithNoOwner(t *testing.T) {
	w, _ := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)
	var nudges int
	deliver := nudgeOnNewOwner(w.Service, func() { nudges++ })

	assert.False(t, deliver(&leapmuxv1.WorkerIdentity{}), "an empty owner is not applied")
	assert.False(t, deliver(&leapmuxv1.WorkerIdentity{RegisteredByUsername: "nobody"}), "an empty owner is not applied")

	assert.Zero(t, nudges, "a refused identity unblocks nothing")
	assert.True(t, w.Service.RegisteredBy().IsZero(), "a refused identity stores no owner")
}

// A refused identity keeps the owner that the worker holds, and that owner keeps the
// owner gate open. So the handler reports an owner. Otherwise the identity watchdog
// would end the connection after every greeting, and each reconnect would drop every
// browser channel of this worker.
func TestNudgeOnNewOwner_ReportsTheOwnerThatARefusedIdentityLeftInPlace(t *testing.T) {
	refused := &leapmuxv1.WorkerIdentity{RegisteredByUsername: "nobody"}

	t.Run("a seeded owner", func(t *testing.T) {
		w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
			p.SeedRegisteredBy = "user-1"
		})
		var nudges int
		deliver := nudgeOnNewOwner(w.Service, func() { nudges++ })

		assert.True(t, deliver(refused))
		assert.Zero(t, nudges, "a refused identity unblocks nothing")
		assert.True(t, w.Service.RegisteredBy().Matches("user-1"), "the worker keeps its seeded owner")
	})

	t.Run("an owner from an earlier delivery", func(t *testing.T) {
		w, _ := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)
		var nudges int
		deliver := nudgeOnNewOwner(w.Service, func() { nudges++ })
		require.True(t, deliver(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"}))

		assert.True(t, deliver(refused))
		assert.Equal(t, 1, nudges, "a refused identity starts no pass of its own")
		assert.True(t, w.Service.RegisteredBy().Matches("user-1"), "the worker keeps the delivered owner")
		assert.Equal(t, "alice", w.Service.OwnerUsername(userid.MustNew("user-1")),
			"the refused frame's username belongs to no owner")
	})
}

// A worker seeded with its owner already passes the sweep's owner check, so the
// first greeting, which carries the same owner, starts no pass of its own. The
// connect-time WorkerTabInventory reply still starts one on every connect.
func TestNudgeOnNewOwner_SkipsAGreetingForTheSeededOwner(t *testing.T) {
	w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
		p.SeedRegisteredBy = "user-1"
	})
	var nudges int
	deliver := nudgeOnNewOwner(w.Service, func() { nudges++ })

	assert.True(t, deliver(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"}),
		"the greeting is applied, so the identity watchdog stops")

	assert.Zero(t, nudges)
	assert.Equal(t, "alice", w.Service.OwnerUsername(userid.MustNew("user-1")))
}

// The control IPC factory answers Whoami's username from the live service, so
// each spawned process reports the owner the Hub delivered last, and only to
// the owner.
func TestWire_ControlIPCReadsTheOwnerUsernameFromTheService(t *testing.T) {
	w, client := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)

	factory, ok := w.Service.ControlIPC.(*controlipc.Factory)
	require.True(t, ok, "Wire installs the control IPC factory, got %T", w.Service.ControlIPC)
	require.NotNil(t, factory.OwnerUsername, "without the lookup, Whoami reports no username")
	owner := userid.MustNew("user-1")
	assert.Empty(t, factory.OwnerUsername(owner), "no username before the Hub delivers the identity")

	client.OnWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice"})
	assert.Equal(t, "alice", factory.OwnerUsername(owner))
	assert.Empty(t, factory.OwnerUsername(userid.MustNew("user-2")), "another user is never told the owner's name")

	client.OnWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice2"})
	assert.Equal(t, "alice2", factory.OwnerUsername(owner), "a re-delivered identity reaches the factory")
}

// C-M5: the worker sweeps the agent directories that ended workers left when it
// starts, before any agent of their provider starts. A crash then leaves no
// secret, and no daemon, behind until that provider starts again.
func TestWire_SweepsTheAgentDirectoriesOfEndedWorkers(t *testing.T) {
	// The default bases take $XDG_RUNTIME_DIR and the system's temporary
	// directory. Both point into the test, so the sweep finds nothing of the
	// user's own. t.Setenv keeps the test serial.
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv(accountpaths.RuntimeDirEnv, "")
	parent := "leapmux-agents"
	if runtime.GOOS == "windows" {
		temp := t.TempDir()
		t.Setenv("TMP", temp)
		t.Setenv("TEMP", temp)
	} else {
		t.Setenv("TMPDIR", t.TempDir())
		parent += "-" + strconv.Itoa(os.Getuid())
	}
	dataDir := t.TempDir()
	stale := filepath.Join(accountpaths.RuntimeDirForDataDir(dataDir), parent, "hermes-1-1")
	require.NoError(t, atomicfile.MkdirAllPrivate(stale))
	require.NoError(t, os.WriteFile(filepath.Join(stale, "owner.lock"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(stale, "helper.json"), []byte(`{"secret":"s"}`), 0o600))

	wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) { p.DataDir = dataDir })
	assert.Eventually(t, func() bool {
		_, err := os.Stat(stale)
		return errors.Is(err, fs.ErrNotExist)
	}, 30*time.Second, 10*time.Millisecond, "the sweep removed the directory, although no agent started")
}

// --- shutdown admission and the handler join ---

// wiringStubWriter is the smallest ResponseWriter the admission tests need.
type wiringStubWriter struct{}

func (*wiringStubWriter) SendResponse(*leapmuxv1.InnerRpcResponse) error { return nil }
func (*wiringStubWriter) SendError(int32, string) error                  { return nil }
func (*wiringStubWriter) SendErrorWithDetails(int32, string, leapmuxv1.RpcErrorDomain, leapmuxv1.RpcErrorReason) error {
	return nil
}
func (*wiringStubWriter) SendStream(context.Context, *leapmuxv1.InnerStreamMessage) error {
	return nil
}
func (*wiringStubWriter) ChannelID() string     { return "" }
func (*wiringStubWriter) MaxPayloadBudget() int { return 0 }
func (*wiringStubWriter) BindStream(channel.StreamController) (func(), bool) {
	return func() {}, false
}

// A dispatcher admission that is still open after Shutdown returned would let
// a handler write into the closed database.
func TestWiringShutdownClosesDispatchAdmission(t *testing.T) {
	w, _ := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)

	w.Shutdown()

	ran := false
	w.dispatcher.Handle("leapmux.v1.WorkerAgentService/Mutate", channel.Registration{}, func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {
		ran = true
	})
	w.dispatcher.DispatchWith(context.Background(), channel.LocalAgentCaller(userid.MustNew("u")),
		&leapmuxv1.InnerRpcRequest{Method: "leapmux.v1.WorkerAgentService/Mutate"}, &wiringStubWriter{})

	assert.False(t, ran, "a handler dispatched after Shutdown must not run")
}

// WaitHandlers joins an untracked handler: the dispatch the old Cleanup.Wait
// never covered is exactly the one this join exists for.
func TestWiringWaitHandlersJoinsAnUntrackedHandler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, _ := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)
		release := make(chan struct{})
		entered := make(chan struct{})
		w.dispatcher.Handle("plain", channel.Registration{}, func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {
			close(entered)
			<-release
		})

		w.dispatcher.DispatchAsync(context.Background(), channel.LocalAgentCaller(userid.MustNew("u")),
			&leapmuxv1.InnerRpcRequest{Method: "plain"}, &wiringStubWriter{})

		waited := make(chan struct{}, 1)
		go func() {
			w.WaitHandlers()
			close(waited)
		}()
		<-entered
		synctest.Wait()
		select {
		case <-waited:
			t.Fatal("WaitHandlers returned while an untracked handler was parked")
		default:
		}

		close(release)
		select {
		case <-waited:
		case <-time.After(time.Second):
			t.Fatal("WaitHandlers did not return after the release")
		}
	})
}

// A handler that never returns is abandoned at the handler budget, with one
// Warn that reports it.
func TestWiringWaitHandlersWarnsAtTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, _ := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		entered := make(chan struct{})
		w.dispatcher.Handle("stuck", channel.Registration{}, func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {
			close(entered)
			<-release
		})
		w.dispatcher.DispatchAsync(context.Background(), channel.LocalAgentCaller(userid.MustNew("u")),
			&leapmuxv1.InnerRpcRequest{Method: "stuck"}, &wiringStubWriter{})
		<-entered

		previousLogger := slog.Default()
		var warns atomic.Int32
		slog.SetDefault(slog.New(warnCountingHandler{next: slog.NewTextHandler(io.Discard, nil), warns: &warns}))
		t.Cleanup(func() { slog.SetDefault(previousLogger) })

		done := make(chan struct{})
		go func() {
			w.WaitHandlers()
			close(done)
		}()

		// The budget is fake time in the bubble, so the deadline arrives
		// without spending real seconds.
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("WaitHandlers did not return at the deadline")
		}
		assert.Equal(t, int32(1), warns.Load(), "the expiry must surface as exactly one Warn")
	})
}

// warnCountingHandler counts Warn records, so a test can assert the expiry
// logged once.
type warnCountingHandler struct {
	next  slog.Handler
	warns *atomic.Int32
}

func (h warnCountingHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn
}
func (h warnCountingHandler) Handle(_ context.Context, r slog.Record) error {
	if r.Level == slog.LevelWarn {
		h.warns.Add(1)
	}
	return nil
}
func (h warnCountingHandler) WithAttrs(attrs []slog.Attr) slog.Handler { return h }
func (h warnCountingHandler) WithGroup(name string) slog.Handler       { return h }

func TestBuildTabSync_UsesCallerCancellation(t *testing.T) {
	queries := setupTestDB(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	inventory, err := BuildTabSync(ctx, queries, userid.MustNew("user-1"), "worker-1")
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, inventory)
}

func TestWire_FirstIdentityBuildsInventoryWithoutSeed(t *testing.T) {
	reports := make(chan *leapmuxv1.WorkerTabInventory, 1)
	url := fakehubtest.Start(t, func(ctx context.Context, stream *fakehubtest.Stream) {
		if _, err := stream.Receive(ctx); !assert.NoError(t, err) {
			return
		}
		if err := stream.Greet(ctx, "user-1"); !assert.NoError(t, err) {
			return
		}
		report, err := stream.Receive(ctx)
		if !assert.NoError(t, err) {
			return
		}
		reports <- report.GetWorkerTabInventory()
		_ = stream.ReadUntilClosed(ctx)
	})
	var client *hub.Client
	wiring, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
		client = newTestHubClient(t, url)
		p.Client = client
	})
	require.True(t, wiring.Service.RegisteredBy().IsZero())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- client.Connect(ctx, "token") }()
	select {
	case report := <-reports:
		require.NotNil(t, report)
		assert.True(t, report.GetComplete())
	case <-time.After(30 * time.Second):
		t.Fatal("first identity produced no inventory")
	}
	assert.Equal(t, "user-1", wiring.Service.RegisteredBy().String())
	wiring.Shutdown()
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
}

func TestWire_InventoryTransactionAcquisitionIsCancellable(t *testing.T) {
	w, client := wireForTest(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM)
	require.True(t, client.OnWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: "user-1"}))
	w.Service.DB.SetMaxOpenConns(1)
	connection, err := w.Service.DB.Conn(t.Context())
	require.NoError(t, err)
	defer func() { _ = connection.Close() }()
	waits := w.Service.DB.Stats().WaitCount
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		inventory *leapmuxv1.WorkerTabInventory
		err       error
	}
	done := make(chan result, 1)
	go func() { inventory, err := client.TabSyncProvider(ctx); done <- result{inventory, err} }()
	testutil.AssertEventually(t, func() bool { return w.Service.DB.Stats().WaitCount > waits })
	cancel()
	select {
	case got := <-done:
		require.ErrorIs(t, got.err, context.Canceled)
		assert.Nil(t, got.inventory)
	case <-time.After(30 * time.Second):
		t.Fatal("inventory transaction acquisition ignored cancellation")
	}
}

func TestWire_ShutdownJoinsInventoryBeforeFlush(t *testing.T) {
	url := fakehubtest.Start(t, func(ctx context.Context, stream *fakehubtest.Stream) {
		if _, err := stream.Receive(ctx); err != nil {
			return
		}
		if err := stream.Greet(ctx, "user-1"); err != nil {
			return
		}
		_ = stream.ReadUntilClosed(ctx)
	})
	var client *hub.Client
	w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) { client = newTestHubClient(t, url); p.Client = client })
	t.Cleanup(client.Stop)
	started, joined := make(chan struct{}), make(chan struct{})
	client.TabSyncProvider = func(ctx context.Context) (*leapmuxv1.WorkerTabInventory, error) {
		close(started)
		<-ctx.Done()
		close(joined)
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- client.Connect(ctx, "token") }()
	select {
	case <-started:
	case <-time.After(30 * time.Second):
		t.Fatal("inventory producer did not start")
	}
	w.Shutdown()
	select {
	case <-joined:
	default:
		t.Error("shutdown returned before the inventory producer stopped")
	}
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
}

func TestNewControlIPCFactory_PlacesSocketsInRuntimeDir(t *testing.T) {
	var dataDir string
	w, _, _ := wireForTestWithKeypair(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) { dataDir = p.DataDir })
	factory, ok := w.Service.ControlIPC.(*controlipc.Factory)
	require.True(t, ok)
	assert.Equal(t, controlipc.SocketDir(dataDir), factory.SocketDir)
}

// shortWorkerDataDir keeps tests of the preferred socket location below native
// socket limits. A test of fallback selection explicitly supplies a deep path.
func shortWorkerDataDir(t *testing.T) string {
	t.Helper()
	// Match preparation's canonical spelling, including /private/tmp on macOS.
	canonical, err := filepath.EvalSymlinks(testutil.ShortTempDir(t, "lw-"))
	require.NoError(t, err)
	return canonical
}

type captureResponseWriter struct {
	wiringStubWriter
	mu        sync.Mutex
	responses []*leapmuxv1.InnerRpcResponse
	errCode   int32
	errMsg    string
}

func (w *captureResponseWriter) SendResponse(resp *leapmuxv1.InnerRpcResponse) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.responses = append(w.responses, resp)
	return nil
}

func (w *captureResponseWriter) SendError(code int32, msg string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.errCode = code
	w.errMsg = msg
	return nil
}

// Not parallel: overrides PATH and LEAPMUX_SSH_* env vars so the wired SSH
// supervisor invokes the fake ssh executable and captures BootstrapEnvelope.
func TestWire_ForwardsEncryptionModeToSshSupervisor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}

	fakeBinDir := t.TempDir()
	envelopeFile := filepath.Join(t.TempDir(), "envelope.json")
	fakeSSH := filepath.Join(fakeBinDir, "ssh")
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  -G)\n" +
		"    printf 'hostname modebox.internal\\nport 22\\nuser alice\\n'\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"  -v)\n" +
		"    printf \"debug1: Authenticating to modebox.internal:22 as 'alice'\\ndebug1: Host 'modebox.internal' is known and matches the ED25519 host key.\\nPermission denied (publickey).\\n\" >&2\n" +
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
		"    printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=modebox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n__LEAPMUX_PROBE_END__\\n'\n" +
		"    while IFS= read -r line; do\n" +
		"      case \"$line\" in\n" +
		"        'REVIEWED_BINARY '*) echo REVIEWED_MISS ;;\n" +
		"        'EXEC_BRIDGE '*)\n" +
		"          IFS= read -r envline\n" +
		"          printf '%s\\n' \"$envline\" > '" + envelopeFile + "'\n" +
		"          exit 1\n" +
		"          ;;\n" +
		"        'PING') printf '__LEAPMUX_PONG__\\n' ;;\n" +
		"        'QUIT') exit 0 ;;\n" +
		"      esac\n" +
		"    done\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"  *_ssh-bridge*)\n" +
		"    IFS= read -r line\n" +
		"    printf '%s\\n' \"$line\" > '" + envelopeFile + "'\n" +
		"    exit 1\n" +
		"    ;;\n" +
		"esac\n" +
		"printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=modebox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.leapmux\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/fake-leapmux\\n'\n" +
		"exit 0\n"
	testutil.WriteExecutable(t, fakeSSH, script)

	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(sshworker.EnvSSHConfig, "")
	t.Setenv(sshworker.EnvSSHKnownHosts, "")
	t.Setenv(sshworker.EnvSSHWorkerBinary, "")

	w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
		p.SshEnabled = true
		p.SeedRegisteredBy = "user-1"
	})

	createPayload, err := proto.Marshal(&leapmuxv1.CreateSshHostRequest{
		Config: &leapmuxv1.SshHostConfig{Target: "modebox.internal"},
	})
	require.NoError(t, err)
	createW := &captureResponseWriter{}
	w.dispatcher.DispatchWith(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.SshHostServiceCreateSshHostProcedure,
		Payload: createPayload,
	}, createW)
	require.Zero(t, createW.errCode, "CreateSshHost error: %s", createW.errMsg)
	var createResp leapmuxv1.CreateSshHostResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &createResp))

	connPayload, err := proto.Marshal(&leapmuxv1.ConnectSshHostRequest{
		Id:      createResp.GetHost().GetId(),
		Options: &leapmuxv1.SshConnectOptions{WaitBootstrapped: true},
	})
	require.NoError(t, err)
	connW := &captureResponseWriter{}
	w.dispatcher.DispatchWith(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.SshHostServiceConnectSshHostProcedure,
		Payload: connPayload,
	}, connW)

	rawEnv, err := os.ReadFile(envelopeFile)
	require.NoError(t, err, "fake ssh bridge must receive BootstrapEnvelope on stdin")
	var env sshworker.BootstrapEnvelope
	require.NoError(t, json.Unmarshal(rawEnv, &env))
	assert.Equal(t, "post-quantum", env.EncryptionMode)
}

func TestWire_InventoryContinuesAfterFencedCreationWhileLocalTeardownWaits(t *testing.T) {
	for _, rejected := range []bool{false, true} {
		name := "confirmed cancellation"
		if rejected {
			name = "rejected publication"
		}
		t.Run(name, func(t *testing.T) {
			ctx := testutil.DeadlineContext(t)
			const owner, worker, fencedID, survivingID = "user-1", "worker-1", "fenced-tab", "surviving-tab"
			reports := make(chan *leapmuxv1.WorkerTabInventory, 1)
			url := fakehubtest.Start(t, func(ctx context.Context, stream *fakehubtest.Stream) {
				if _, err := stream.Receive(ctx); !assert.NoError(t, err) {
					return
				}
				if err := stream.Greet(ctx, owner); !assert.NoError(t, err) {
					return
				}
				message, err := stream.Receive(ctx)
				if !assert.NoError(t, err) {
					return
				}
				reports <- message.GetWorkerTabInventory()
				_ = stream.ReadUntilClosed(ctx)
			})
			client := newTestHubClient(t, url)
			wiring, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
				p.Client = client
			})
			svc := wiring.Service
			const fileType = leapmuxv1.TabType_TAB_TYPE_FILE
			for _, id := range []string{fencedID, survivingID} {
				dir := t.TempDir()
				require.NoError(t, svc.Queries.UpsertWorkerTabPayload(ctx, db.UpsertWorkerTabPayloadParams{
					UserID: owner, TabID: id, TabType: int64(fileType), WorkingDir: dir, Payload: mustMarshalFilePayload(filepath.Join(dir, "test.txt"), dir),
				}))
			}
			publication := &leapmuxv1.TabPublication{
				TabType: fileType, Creation: &leapmuxv1.TabCreation{TabId: fencedID},
			}
			payload, err := proto.Marshal(publication)
			require.NoError(t, err)
			state := int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_CANCEL_REQUESTED)
			if rejected {
				state = int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_REJECTED)
			}
			require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
				UserID: owner, WorkerID: worker, TabID: fencedID, TabType: int64(fileType),
				RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: payload,
				RuntimePayload: []byte{}, PublicationResult: []byte{}, State: state,
			}))
			if rejected {
				receipt, marshalErr := proto.Marshal(&leapmuxv1.PublishTabResponse{
					Outcome: &leapmuxv1.PublishTabResponse_Rejected{Rejected: &leapmuxv1.RejectedTabPublication{}},
				})
				require.NoError(t, marshalErr)
				_, err = svc.DB.ExecContext(ctx,
					"UPDATE tab_creations SET teardown_pending = TRUE, publication_result = ? WHERE tab_id = ?", receipt, fencedID)
			} else {
				_, err = svc.DB.ExecContext(ctx, "UPDATE tab_creations SET cancel_mode = ?, cancel_action = ? WHERE tab_id = ?",
					int64(leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE),
					int64(leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP), fencedID)
			}
			require.NoError(t, err)
			_, err = svc.DB.ExecContext(ctx, "CREATE TRIGGER hold_fenced_payload BEFORE DELETE ON worker_tab_payloads WHEN OLD.tab_id = 'fenced-tab' BEGIN SELECT RAISE(ABORT, 'local cleanup held'); END")
			require.NoError(t, err)
			t.Cleanup(func() { _, _ = svc.DB.Exec("DROP TRIGGER IF EXISTS hold_fenced_payload") })
			fenceRequested := make(chan *leapmuxv1.TabPublication, 8)
			releaseFence := make(chan struct{})
			allowFence := sync.OnceFunc(func() { close(releaseFence) })
			defer allowFence()
			svc.CancelTabPublication = func(ctx context.Context, got *leapmuxv1.TabPublication, mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
				select {
				case fenceRequested <- got:
				default:
				}
				if mode != leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE {
					return 0, errors.New("unexpected cancellation mode")
				}
				select {
				case <-releaseFence:
					return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
				case <-ctx.Done():
					return 0, ctx.Err()
				}
			}
			connectCtx, cancelConnect := context.WithCancel(ctx)
			defer cancelConnect()
			connected := make(chan error, 1)
			go func() { connected <- client.Connect(connectCtx, "token") }()
			if !rejected {
				select {
				case got := <-fenceRequested:
					require.True(t, proto.Equal(publication, got))
				case <-ctx.Done():
					t.Fatal("inventory did not request the exact fence")
				}
				select {
				case <-reports:
					t.Fatal("inventory completed before the Hub admitted the cancellation")
				default:
				}
			}
			allowFence()
			select {
			case report := <-reports:
				require.NotNil(t, report)
				assert.True(t, report.GetComplete())
				require.Len(t, report.GetTabs(), 1)
				assert.Equal(t, survivingID, report.GetTabs()[0].GetTabId())
			case <-ctx.Done():
				t.Fatal("the held local teardown prevented inventory upload")
			}
			_, err = svc.TabPayloads.Get(ctx, owner, fencedID)
			require.NoError(t, err, "the local teardown was still held when the inventory reached the Hub")
			_, err = svc.DB.ExecContext(ctx, "DROP TRIGGER hold_fenced_payload")
			require.NoError(t, err)
			ticker := time.NewTicker(25 * time.Millisecond)
			defer ticker.Stop()
			for {
				var rows int
				require.NoError(t, svc.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM worker_tab_payloads WHERE tab_id = ?", fencedID).Scan(&rows))
				if rows == 0 {
					break
				}
				if rejected {
					_ = svc.DrainPendingTabTeardowns(ctx)
				}
				select {
				case <-ctx.Done():
					t.Fatal("teardown did not finish after releasing the local fault")
				case <-ticker.C:
				}
			}
			cancelConnect()
			require.ErrorIs(t, <-connected, context.Canceled)
		})
	}
}

type bootOwnedTabsConnector struct {
	leapmuxv1connect.UnimplementedWorkerConnectorServiceHandler
	owner string
	tab   *leapmuxv1.TabIdent
}

func (c bootOwnedTabsConnector) ListOwnedTabsForWorker(context.Context, *leapmuxv1.ListOwnedTabsForWorkerRequest) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
	return &leapmuxv1.ListOwnedTabsForWorkerResponse{
		OwnerUserId: c.owner,
		TabStates: []*leapmuxv1.WorkerTabState{{
			Tab: c.tab, ArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
		}},
	}, nil
}

type bootRecoveryIPC struct {
	minted chan service.AgentSpawnInfo
}

func (i bootRecoveryIPC) AgentSpawning(info service.AgentSpawnInfo) ([]string, func(), error) {
	i.minted <- info
	return nil, nil, nil
}

func (bootRecoveryIPC) TerminalSpawning(service.TerminalSpawnInfo) ([]string, func(), error) {
	return nil, nil, nil
}

func (bootRecoveryIPC) HoldDelegation(userid.UserID) func() { return func() {} }

func (bootRecoveryIPC) RewriteCallingAgent(userid.UserID, string, string, channel.CallingAgent) {}

type bootRecoveryAgent struct {
	agent.Agent
	input chan<- string
}

func (a bootRecoveryAgent) SendInput(input agent.Input) (agent.InputDelivery, error) {
	content, attachments := input.Text, input.Attachments
	receipt, err := a.Agent.SendInput(agent.Input{Text: content, Attachments: attachments})
	if err == nil {
		a.input <- content
	}
	return receipt, err
}

func TestStartBackgroundLoops_ResumesHostedQueueWhileUnrelatedTabTeardownWaits(t *testing.T) {
	ctx := testutil.WallClockContext(t)
	const owner, worker, liveID, retiredID = "user-1", "worker-1", "live-agent", "retired-agent"
	tabType := leapmuxv1.TabType_TAB_TYPE_AGENT
	liveTab := &leapmuxv1.TabIdent{TabType: tabType, TabId: liveID}
	mux := http.NewServeMux()
	connectServer := connect.NewServer()
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(connectServer, bootOwnedTabsConnector{owner: owner, tab: liveTab})
	connecthttp.Mount(mux, connectServer)
	server := hubtransporttest.NewHTTP1Server(t, mux)
	client := newTestHubClient(t, server.URL)
	connectCtx, cancelConnect := context.WithCancel(ctx)
	cancelConnect()
	require.ErrorIs(t, client.Connect(connectCtx, "worker-token"), context.Canceled)

	queries, sqlDB := setupTestDBWithHandle(t)
	for _, id := range []string{liveID, retiredID} {
		require.NoError(t, queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: id, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		payload, err := proto.Marshal(&leapmuxv1.TabPublication{
			TabType: tabType, Creation: &leapmuxv1.TabCreation{TabId: id},
		})
		require.NoError(t, err)
		require.NoError(t, queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
			UserID: owner, WorkerID: worker, TabID: id, TabType: int64(tabType), RequestHash: make([]byte, 32),
			RequestPayload: []byte{}, PublicationPayload: payload, RuntimePayload: []byte{}, PublicationResult: []byte{},
			State: int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_COMMITTED),
		}))
	}
	_, err := queries.CloseAgent(ctx, retiredID)
	require.NoError(t, err)
	_, err = queries.SetTabTeardownPending(ctx, db.SetTabTeardownPendingParams{UserID: owner, WorkerID: worker, TabID: retiredID, TabType: int64(tabType)})
	require.NoError(t, err)
	const queued = "recover this hosted input"
	_, err = inputqueue.NewStore(sqlDB, nil).Enqueue(ctx, inputqueue.NewItem{
		ID: "queued-input", AgentID: liveID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: queued,
	})
	require.NoError(t, err)

	nativeCleanupEntered := make(chan struct{})
	releaseNativeCleanup := make(chan struct{})
	allowCleanup := sync.OnceFunc(func() { close(releaseNativeCleanup) })
	startedCleanup := sync.OnceFunc(func() { close(nativeCleanupEntered) })
	registration := claude.Registration()
	delivery := make(chan string, 4)
	registration.Start = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
		running, err := claudetest.StartEcho(ctx, opts, sink)
		if err != nil {
			return nil, err
		}
		return bootRecoveryAgent{Agent: running, input: delivery}, nil
	}
	registry, err := agent.NewRegistry(registration)
	require.NoError(t, err)
	keys, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	channels := channel.NewManager(worker, keys, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, client.Send, nil, 0, 0)
	t.Cleanup(channels.CloseAll)
	svc := service.New(service.Config{
		DB: sqlDB, WorkerID: worker, SeedRegisteredBy: owner, DataDir: t.TempDir(),
		Channels: channels, Send: client.Send, Agents: agent.NewManager(registry, nil), Terminals: terminal.NewManager(),
		PublishTab: func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
			return nil, errors.New("the boot fixture has no pending publication")
		},
		CancelTabPublication: func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
			return 0, errors.New("the boot fixture has no pending cancellation")
		},
		ResolveTabPublication: func(_ context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
			if publication.GetCreation().GetTabId() != liveID {
				return nil, errors.New("only the live tab has a hosting receipt")
			}
			return &leapmuxv1.ResolveTabPublicationResponse{
				Receipt: &leapmuxv1.PublishTabResponse{Outcome: &leapmuxv1.PublishTabResponse_Published{
					Published: &leapmuxv1.PublishedTab{Tab: liveTab},
				}},
				Presence:     leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_HOSTED,
				ArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
			}, nil
		},
		CheckTabRetirement: func(_ context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
			if len(tabs) == 1 && tabs[0].GetTabId() == retiredID {
				return tabs, nil
			}
			return nil, errors.New("unexpected retirement proof request")
		},
		RetireNativeAgentTabs: func(ctx context.Context, _ *leapmuxv1.TabIdent) error {
			startedCleanup()
			select {
			case <-releaseNativeCleanup:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	})
	t.Cleanup(svc.Shutdown)
	defer allowCleanup()
	require.NoError(t, svc.InputQueue.RecoverState(ctx, nil))
	ipc := bootRecoveryIPC{minted: make(chan service.AgentSpawnInfo, 2)}
	svc.ControlIPC = ipc
	params := Params{Ctx: ctx, Client: client, DB: sqlDB, WorkerID: worker, DataDir: svc.DataDir}
	svc.SetUpAccountStore(service.AccountStoreParams{Hub: client, Sealer: accountstore.NewSealer(keys), Connected: client.Connected})
	startBackgroundLoops(params, svc, &triggerRelay{})

	select {
	case <-nativeCleanupEntered:
	case <-ctx.Done():
		t.Fatal("the unrelated teardown did not reach the held native sweep")
	}
	select {
	case info := <-ipc.minted:
		assert.Equal(t, liveID, info.TabID)
		assert.Equal(t, owner, info.UserID.String())
		assert.Equal(t, worker, info.WorkerID)
	case <-ctx.Done():
		t.Fatal("unrelated teardown withheld IPC admission for the hosted agent")
	}
	select {
	case data := <-delivery:
		assert.Equal(t, queued, data)
	case <-ctx.Done():
		t.Fatal("unrelated teardown withheld the recovered queue")
	}
	pending, err := queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: owner, WorkerID: worker, TabID: retiredID})
	require.NoError(t, err)
	assert.True(t, pending.TeardownPending)
}

func TestLifecycleInventoryTransaction(t *testing.T) {
	t.Parallel()
	q, database := setupTestDBWithHandle(t)
	owner := userid.MustNew("owner")
	const worker = "worker"
	const kind = leapmuxv1.TabType_TAB_TYPE_TERMINAL
	ctx := t.Context()
	for _, id := range []string{"own", "foreign"} {
		require.NoError(t, q.UpsertTerminal(ctx, db.UpsertTerminalParams{ID: id, Cols: 80, Rows: 24, Screen: []byte{}}))
		user := owner.String()
		if id == "foreign" {
			user = "other"
		}
		require.NoError(t, q.InsertTabCreation(ctx, db.InsertTabCreationParams{UserID: user, WorkerID: worker, TabID: id, TabType: int64(kind), RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{}, RuntimePayload: []byte{}, PublicationResult: []byte{}, State: int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_COMMITTED)}))
	}
	review := func() (*service.LifecycleInventory, error) {
		var evidence service.LifecycleInventory
		all, err := loadTabInventory(ctx, database, owner, worker, &evidence)
		if err == nil {
			require.NotContains(t, evidence.Tabs, &leapmuxv1.TabIdent{TabType: kind, TabId: "foreign"})
			require.Contains(t, all.Tabs, &leapmuxv1.TabIdent{TabType: kind, TabId: "foreign"})
		}
		return &evidence, err
	}
	all, err := loadTabInventory(ctx, database, owner, worker, nil)
	require.NoError(t, err)
	require.Len(t, all.Tabs, 2)
	onlyMine, err := review()
	require.NoError(t, err)
	require.Len(t, onlyMine.Tabs, 1)
	require.Equal(t, "own", onlyMine.Tabs[0].TabId)
	_, err = database.ExecContext(ctx, "UPDATE terminals SET closed_at = CURRENT_TIMESTAMP WHERE id = 'own'")
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, "UPDATE tab_creations SET teardown_pending = TRUE WHERE tab_id = 'own'")
	require.NoError(t, err)
	_, err = review()
	require.Error(t, err)
	_, err = q.FinishTabTeardown(ctx, db.FinishTabTeardownParams{UserID: owner.String(), WorkerID: worker, TabID: "own", TabType: int64(kind)})
	require.NoError(t, err)
	empty, err := review()
	require.NoError(t, err)
	require.Empty(t, empty.Tabs)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = loadTabInventory(canceled, database, owner, worker, new(service.LifecycleInventory))
	require.ErrorIs(t, err, context.Canceled)
}

type lifecycleReviewWriter struct{ captureResponseWriter }

func (w *lifecycleReviewWriter) SendErrorWithDetails(code int32, message string, _ leapmuxv1.RpcErrorDomain, _ leapmuxv1.RpcErrorReason) error {
	return w.SendError(code, message)
}

func TestWire_SshLaunchOrigin(t *testing.T) {
	t.Parallel()
	w, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
		p.SeedRegisteredBy = "owner"
		p.WorkerControl = lifecycle.WorkerControl{LaunchKind: leapmuxv1.WorkerLaunchKind_WORKER_LAUNCH_KIND_SSH, SshManaged: true}
	})
	out := &lifecycleReviewWriter{}
	c := channel.LocalAgentCaller(userid.MustNew("owner"))
	w.dispatcher.DispatchWith(t.Context(), c, &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure}, out)
	require.Zero(t, out.errCode, out.errMsg)
	require.Len(t, out.responses, 1)
	var info leapmuxv1.GetWorkerSystemInfoResponse
	require.NoError(t, proto.Unmarshal(out.responses[0].GetPayload(), &info))
	require.True(t, info.SshManaged)
	require.Equal(t, leapmuxv1.WorkerLaunchKind_WORKER_LAUNCH_KIND_SSH, info.LaunchKind)
}

func TestWire_LifecycleReviewDuringOwnerReconciliation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	ctx := testutil.WallClockContext(t)
	const attempt = "reviewable-instance"
	const former = "former-owner"
	const current = "current-owner"
	const terminalKind = leapmuxv1.TabType_TAB_TYPE_TERMINAL
	const fileKind = leapmuxv1.TabType_TAB_TYPE_FILE
	const stop = leapmuxv1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_STOP

	w, client := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
		p.SeedRegisteredBy = former
		p.WorkerControl = lifecycle.WorkerControl{LaunchKind: leapmuxv1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, AttemptID: attempt}
	})
	svc := w.Service
	var recovery, publication atomic.Int32
	svc.CancelTabPublication = func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		recovery.Add(1)
		return 0, errors.New("fixture holds cancellation")
	}
	svc.ResolveTabPublication = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
		recovery.Add(1)
		return nil, errors.New("fixture holds resolution")
	}
	svc.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		publication.Add(1)
		return nil, errors.New("fixture holds publication")
	}
	addTerminal := func(owner, id string) {
		t.Helper()
		require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{ID: id, Cols: 80, Rows: 24, Screen: []byte{}}))
		require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
			UserID: owner, WorkerID: svc.WorkerID, TabID: id, TabType: int64(terminalKind), RequestHash: make([]byte, 32),
			RequestPayload: []byte{}, PublicationPayload: []byte{}, RuntimePayload: []byte{}, PublicationResult: []byte{},
			State: int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_COMMITTED),
		}))
	}
	startShell := func(id string) {
		t.Helper()
		dir := t.TempDir()
		require.NoError(t, svc.Terminals.StartTerminal(ctx, terminal.Options{
			ID: id, Shell: "/bin/sh", WorkingDir: dir, ShellStartDir: dir, Cols: 80, Rows: 24,
		}, func(terminal.Output) {}, nil))
	}
	addTerminal(former, "old-terminal")
	addTerminal(current, "current-terminal")
	review := func(owner string) *lifecycleReviewWriter {
		t.Helper()
		c := channel.LocalAgentCaller(userid.MustNew(owner))
		c.ChannelLifetime = channel.NewChannelLifetime(ctx)
		data, err := proto.Marshal(&leapmuxv1.ReviewWorkerLifecycleRequest{Action: stop, AttemptId: attempt})
		require.NoError(t, err)
		out := &lifecycleReviewWriter{}
		w.dispatcher.DispatchWith(ctx, c, &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerSystemServiceReviewWorkerLifecycleProcedure, Payload: data,
		}, out)
		return out
	}
	decode := func(out *lifecycleReviewWriter) *leapmuxv1.ReviewWorkerLifecycleResponse {
		t.Helper()
		require.Zero(t, out.errCode, out.errMsg)
		require.Len(t, out.responses, 1)
		resp := &leapmuxv1.ReviewWorkerLifecycleResponse{}
		require.NoError(t, proto.Unmarshal(out.responses[0].GetPayload(), resp))
		return resp
	}
	old := decode(review(former))
	require.Equal(t, "old-terminal", old.Tabs[0].GetTab().GetTabId())
	pass := svc.BeginTabReconciliation()
	defer pass.Done()
	svc.SetRegisteredBy(userid.MustNew(current))
	_, err := svc.AdmitWorkerLifecycle(ctx, old.ReviewId, "", stop, func() error {
		t.Error("a former owner's review reached admission")
		return nil
	})
	require.Error(t, err)
	require.EqualValues(t, connect.CodePermissionDenied, review(former).errCode)
	both, err := client.TabSyncProvider(ctx)
	require.NoError(t, err)
	require.Len(t, both.Tabs, 2)
	startShell("old-terminal")
	require.EqualValues(t, connect.CodeFailedPrecondition, review(current).errCode)
	svc.Terminals.RemoveTerminal("old-terminal")
	startShell("unknown-terminal")
	require.EqualValues(t, connect.CodeFailedPrecondition, review(current).errCode)
	svc.Terminals.RemoveTerminal("unknown-terminal")
	startShell("current-terminal")
	quake, created := svc.QuakeTerminals.RegisterOrAdopt(service.QuakeTerminal{ID: "quake", OwnerID: userid.MustNew(current), WorkingDir: t.TempDir()})
	require.True(t, created)
	startShell(quake.ID)
	resp := decode(review(current))
	require.Len(t, resp.Tabs, 2)
	require.Equal(t, "current-terminal", resp.Tabs[0].GetTab().GetTabId())
	require.Equal(t, "quake", resp.Tabs[1].GetTab().GetTabId())
	for _, tab := range resp.Tabs {
		require.True(t, tab.Live)
	}

	const pending = "pending-file"
	pub := &leapmuxv1.TabPublication{TabType: fileKind, Creation: &leapmuxv1.TabCreation{TabId: pending}}
	data, err := proto.Marshal(pub)
	require.NoError(t, err)
	require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
		UserID: current, WorkerID: svc.WorkerID, TabID: pending, TabType: int64(fileKind), RequestHash: make([]byte, 32),
		RequestPayload: []byte{}, PublicationPayload: data, RuntimePayload: []byte{}, PublicationResult: []byte{},
		State: int64(leapmuxv1.TabCreationState_TAB_CREATION_STATE_CANCEL_REQUESTED),
	}))
	_, err = svc.DB.ExecContext(ctx, "UPDATE tab_creations SET cancel_mode = ?, cancel_action = ? WHERE tab_id = ?",
		int64(leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE),
		int64(leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP), pending)
	require.NoError(t, err)
	require.EqualValues(t, connect.CodeFailedPrecondition, review(current).errCode)
	require.Zero(t, recovery.Load())
	require.Zero(t, publication.Load())
	_, _ = client.TabSyncProvider(ctx)
	testutil.AssertEventually(t, func() bool { return recovery.Load() > 0 }, "only publication should enter cancellation recovery")
	require.Zero(t, publication.Load())
}

type accountStoreHub struct {
	leapmuxv1connect.UnimplementedWorkerConnectorServiceHandler
	tokens chan string
}

func (h *accountStoreHub) SyncAccountStore(ctx context.Context, _ *leapmuxv1.SyncAccountStoreRequest) (*leapmuxv1.SyncAccountStoreResponse, error) {
	info, _ := connect.CallInfoForServerContext(ctx)
	h.tokens <- info.RequestHeader().Get("Authorization")
	return &leapmuxv1.SyncAccountStoreResponse{HubTime: timestamppb.Now(), Step: &leapmuxv1.SyncAccountStoreResponse_Changes{Changes: &leapmuxv1.AccountChanges{}}}, nil
}

// A new connection and a nudge of the Hub each make the worker synchronize the account store,
// with its own token. The level then says that the store is ready.
func TestWire_SynchronizesTheAccountStoreOnAConnectionAndOnANudge(t *testing.T) {
	handler := &accountStoreHub{tokens: make(chan string, 8)}
	mux := http.NewServeMux()
	server := connect.NewServer()
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(server, handler)
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))
	nudge := make(chan struct{})
	url := fakehubtest.StartOnMux(t, mux, "", func(ctx context.Context, stream *fakehubtest.Stream) {
		if _, err := stream.Receive(ctx); !assert.NoError(t, err) {
			return
		}
		if err := stream.Greet(ctx, "user-1"); !assert.NoError(t, err) {
			return
		}
		select {
		case <-nudge:
		case <-ctx.Done():
			return
		}
		assert.NoError(t, stream.Send(ctx, &leapmuxv1.ConnectResponse{Payload: &leapmuxv1.ConnectResponse_AccountStoreNudge{AccountStoreNudge: &leapmuxv1.AccountStoreNudge{}}}))
		_ = stream.ReadUntilClosed(ctx)
	})
	var client *hub.Client
	wiring, _ := wireForTestWith(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, func(p *Params) {
		client = newTestHubClient(t, url)
		p.Client = client
	})
	assert.False(t, client.Connected())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- client.Connect(ctx, "worker-token") }()
	assert.Equal(t, "Bearer worker-token", testutil.Receive(t, handler.tokens, "the pass of a connection"))
	testutil.RequireEventually(t, func() bool {
		return wiring.Service.AccountStore.Level(t.Context()).GetStatus() == leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY
	}, "the store must be ready")
	assert.True(t, client.Connected())
	close(nudge)
	testutil.Receive(t, handler.tokens, "the pass of a nudge")
	wiring.Shutdown()
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
	assert.False(t, client.Connected())
}

// Wire shares one mediarecord.Recorder between the browser manager and the Computer
// manager. The start keeps the recordings of both, and it deletes the directories of tabs
// that no longer exist.
func TestWire_BrowserAndComputerShareOneRecorderThatKeepsItsRecordings(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dataDir := shortWorkerDataDir(t)
	sqlDB, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, workerdb.Migrate(ctx, sqlDB))
	q := db.New(sqlDB)

	// Seed one live Browser tab and one live Computer tab in worker_tab_payloads.
	bBlob, err := proto.Marshal(&leapmuxv1.TabPayload{
		Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{Url: "http://localhost:3000/"}},
	})
	require.NoError(t, err)
	cBlob, err := proto.Marshal(&leapmuxv1.TabPayload{
		Kind: &leapmuxv1.TabPayload_Computer{Computer: &leapmuxv1.ComputerTabPayload{Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL}},
	})
	require.NoError(t, err)
	require.NoError(t, q.InsertWorkerTabPayload(ctx, db.InsertWorkerTabPayloadParams{
		UserID: "user-1", TabID: "b-live", TabType: int64(leapmuxv1.TabType_TAB_TYPE_BROWSER), Payload: bBlob, WorkingDir: "",
	}))
	require.NoError(t, q.InsertWorkerTabPayload(ctx, db.InsertWorkerTabPayloadParams{
		UserID: "user-1", TabID: "c-live", TabType: int64(leapmuxv1.TabType_TAB_TYPE_COMPUTER), Payload: cBlob, WorkingDir: "",
	}))

	// Pre-populate existing recordings on disk under the shared recordings root for
	// b-live, c-live, and an orphaned tab dead-tab before bootstrap.Wire starts.
	recRoot := filepath.Join(dataDir, "recordings")
	clk := quartz.NewMock(t)
	seedRec := mediarecord.NewRecorder(mediarecord.Config{RootDir: recRoot, Clock: clk})
	rBrowser, err := seedRec.Start(mediarecord.StartOptions{Kind: mediarecord.BrowserKind, TabID: "b-live", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(recRoot, "browser", "b-live", rBrowser.ID()), rBrowser.Dir())
	seedRec.AppendMJPEGFrame(rBrowser, make([]byte, 4096), clk.Now().UnixMilli())
	seedRec.Stop(rBrowser, "done")
	clk.Advance(2 * time.Second).MustWait(ctx)
	rComp, err := seedRec.Start(mediarecord.StartOptions{Kind: mediarecord.ComputerKind, TabID: "c-live", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(recRoot, "computer", "c-live", rComp.ID()), rComp.Dir())
	seedRec.AppendMJPEGFrame(rComp, make([]byte, 4096), clk.Now().UnixMilli())
	seedRec.Stop(rComp, "done")
	clk.Advance(2 * time.Second).MustWait(ctx)
	rOrphan, err := seedRec.Start(mediarecord.StartOptions{Kind: mediarecord.BrowserKind, TabID: "dead-tab", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG})
	require.NoError(t, err)
	seedRec.AppendMJPEGFrame(rOrphan, make([]byte, 2048), clk.Now().UnixMilli())
	seedRec.Stop(rOrphan, "done")
	seededBrowser, seededComputer := seedRec.List(mediarecord.BrowserKind, "b-live"), seedRec.List(mediarecord.ComputerKind, "c-live")
	require.Len(t, seededBrowser, 1)
	require.Len(t, seededComputer, 1)

	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	client := newTestHubClient(t, "http://127.0.0.1:0")
	t.Cleanup(client.Stop)
	homeDir := t.TempDir()
	w := Wire(Params{
		Ctx:                        ctx,
		Client:                     client,
		DB:                         sqlDB,
		CompositeKey:               key,
		EncryptionMode:             leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
		WorkerID:                   "worker-1",
		Name:                       "test",
		HomeDir:                    homeDir,
		DataDir:                    dataDir,
		DisableComputerIPCListener: true,
	})
	t.Cleanup(func() {
		w.Shutdown()
		w.WaitHandlers()
	})

	bm := w.browserMgr
	require.NotNil(t, bm)
	require.NotNil(t, w.Service.Computer)

	// 1. Both Browser and Computer MUST share one mediarecord.Recorder instance: a recording
	// that starts in the store of Browser is in the list of Computer.
	shared := bm.MediaRecorder()
	require.NotNil(t, shared)
	_, err = w.Service.Queries.UpsertComputerLocalOptIn(ctx, db.UpsertComputerLocalOptInParams{
		LocalOptInCeiling: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE,
		PolicyMode:        leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE,
		UpdatedAt:         sqltime.NewSQLiteTime(clk.Now()),
	})
	require.NoError(t, err)
	_, _, err = w.Service.Computer.ReloadPolicy(ctx)
	require.NoError(t, err)
	computerRecordings := func() []string {
		t.Helper()
		listed, err := w.Service.Computer.Recordings("c-live")
		require.NoError(t, err)
		var ids []string
		for _, recording := range listed {
			ids = append(ids, recording.GetRecordingId())
		}
		return ids
	}
	require.Contains(t, computerRecordings(), rComp.ID())

	// 2. Startup must preserve both live Browser & Computer recordings, and reap dead-tab.
	assert.NoDirExists(t, filepath.Join(recRoot, "browser", "dead-tab"), "orphaned recording dir must be reaped")
	assert.Equal(t, seededBrowser, shared.List(mediarecord.BrowserKind, "b-live"), "live Browser recording must survive startup")
	assert.Equal(t, seededComputer, shared.List(mediarecord.ComputerKind, "c-live"), "live Computer recording must survive startup")

	// 3. A new recording joins the loaded ones.
	rNewComp, err := shared.Start(mediarecord.StartOptions{Kind: mediarecord.ComputerKind, TabID: "c-live", ByUser: true, Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG})
	require.NoError(t, err)
	shared.AppendMJPEGFrame(rNewComp, make([]byte, 4096), clk.Now().UnixMilli())
	shared.Stop(rNewComp, "done")
	assert.Contains(t, computerRecordings(), rNewComp.ID())
}
