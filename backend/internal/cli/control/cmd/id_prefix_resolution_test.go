package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

func TestServerSideIDPrefixResolution_WorkspacesTabsAndWorkers(t *testing.T) {
	t.Run("workspace prefix and id: send ListWorkspaces with IdPrefix and fall back for bare title", func(t *testing.T) {
		wsA := fullTestID("ws-alpha")
		wsB := fullTestID("ws-bravo")
		hub := &recordingHub{
			workspaces: []*leapmuxv1.Workspace{
				{Id: wsA, SealedMeta: fakeSealedTitle("Release")},
				{Id: wsB, SealedMeta: fakeSealedTitle("Scratch")},
			},
		}
		startSpawnIPC(t, hub, nil)

		s, err := openSession(&cli.Invocation{Command: NewCommand(), Context: t.Context()})
		require.NoError(t, err)
		defer s.Close()

		got, err := s.resolveOne(resolve.KindWorkspace, wsA[:8])
		require.NoError(t, err)
		assert.Equal(t, wsA, got.ID)

		got, err = s.resolveOne(resolve.KindWorkspace, "id:"+wsB[:8])
		require.NoError(t, err)
		assert.Equal(t, wsB, got.ID)

		// Each lookup reads the active and the archived workspaces at the same time.
		prefixesOf := func(calls []recordedListCall, procedure string) (prefixes []string) {
			for _, call := range calls {
				if call.procedure == procedure {
					prefixes = append(prefixes, call.idPrefix)
				}
			}
			return prefixes
		}
		for _, procedure := range []string{
			leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, leapmuxv1connect.WorkspaceServiceListArchivedWorkspacesProcedure,
		} {
			assert.Equal(t, []string{wsA[:8], wsB[:8]}, prefixesOf(hub.recordedListCalls(), procedure), procedure)
		}

		// Bare title misses id_prefix, then fetches full list (which populates the
		// session cache so a subsequent prefix lookup needs zero RPCs).
		got, err = s.resolveOne(resolve.KindWorkspace, "Release")
		require.NoError(t, err)
		assert.Equal(t, wsA, got.ID)

		for _, procedure := range []string{
			leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, leapmuxv1connect.WorkspaceServiceListArchivedWorkspacesProcedure,
		} {
			assert.Equal(t, []string{wsA[:8], wsB[:8], "Release", ""}, prefixesOf(hub.recordedListCalls(), procedure), procedure)
		}

		// Now that the session cached the full workspace list, another prefix
		// query filters in memory with zero additional RPCs.
		got, err = s.resolveOne(resolve.KindWorkspace, wsB[:8])
		require.NoError(t, err)
		assert.Equal(t, wsB, got.ID)
		assert.Len(t, hub.recordedListCalls(), 8, "cached full workspace list must satisfy subsequent prefix lookups in memory")
	})

	t.Run("tab prefix sends ListTabs with IdPrefix and respects --workspace scope", func(t *testing.T) {
		wsID := fullTestID("ws-scope")
		tabID := fullTestID("tab-pref")
		hub := &recordingHub{
			workspaces: []*leapmuxv1.Workspace{{Id: wsID, SealedMeta: fakeSealedTitle("Scoped")}},
			tabs: []*leapmuxv1.WorkspaceTab{
				{
					Tab:         &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
					WorkspaceId: wsID,
					TileId:      "tile-1",
					WorkerId:    "worker-A",
				},
			},
			layout: newStateBuilder().workspace(wsID, "tile-1").leafNode("tile-1", "", "a0").st,
		}
		startSpawnIPC(t, hub, nil)

		s, err := openSession(&cli.Invocation{Command: NewCommand(), Context: t.Context()})
		require.NoError(t, err)
		defer s.Close()

		got, err := resolve.Canonical(s.ctx, s.listing(), resolve.KindAgent, tabID[:8])
		require.NoError(t, err)
		assert.Equal(t, tabID, got.ID)
		require.NotNil(t, got.Tab)

		calls := hub.recordedListCalls()
		require.Len(t, calls, 1)
		assert.Equal(t, recordedListCall{
			procedure: leapmuxv1connect.WorkspaceServiceListTabsProcedure,
			idPrefix:  tabID[:8],
		}, calls[0])

		// Scoped prefix query passes workspace_ids alongside id_prefix.
		scopedTabs, err := s.listTabsByIDPrefix(s.ctx, []string{wsID}, tabID[:8])
		require.NoError(t, err)
		require.Len(t, scopedTabs, 1)
		calls = hub.recordedListCalls()
		require.Len(t, calls, 2)
		assert.Equal(t, recordedListCall{
			procedure:    leapmuxv1connect.WorkspaceServiceListTabsProcedure,
			idPrefix:     tabID[:8],
			workspaceIDs: []string{wsID},
		}, calls[1])

		// Prefix lookup must NOT have populated allTabsLoaded; a subsequent full
		// listAllTabs still fetches the full tab list, and after that prefix
		// queries stay in memory with zero RPCs.
		allTabs, err := s.listAllTabs(s.ctx)
		require.NoError(t, err)
		require.Len(t, allTabs, 1)
		assert.Len(t, hub.recordedListCalls(), 3)
		assert.Equal(t, "", hub.recordedListCalls()[2].idPrefix)

		inMem, err := s.listTabsByIDPrefix(s.ctx, []string{wsID}, tabID[:8])
		require.NoError(t, err)
		require.Len(t, inMem, 1)
		assert.Len(t, hub.recordedListCalls(), 3, "cached full tab list must satisfy subsequent prefix lookups in memory")
	})

	t.Run("variadic tab resolution sends one id_prefix RPC for a single or duplicated prefix", func(t *testing.T) {
		wsID := fullTestID("ws-var")
		tabID := fullTestID("tab-var1")
		hub := &recordingHub{
			tabs: []*leapmuxv1.WorkspaceTab{
				{
					Tab:         &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
					WorkspaceId: wsID,
					TileId:      "tile-1",
					WorkerId:    "worker-A",
				},
			},
		}
		startSpawnIPC(t, hub, nil)

		s, err := openSession(&cli.Invocation{Command: NewCommand(), Context: t.Context()})
		require.NoError(t, err)
		defer s.Close()

		targets, err := s.resolveVariadicTabs(resolve.KindAgent, []string{tabID[:8], tabID[:8]}, resolve.Need{})
		require.NoError(t, err)
		require.Len(t, targets, 1)
		assert.Equal(t, tabID, targets[0].ID)

		calls := hub.recordedListCalls()
		require.Len(t, calls, 1, "duplicated single prefix must make one id_prefix RPC")
		assert.Equal(t, recordedListCall{
			procedure: leapmuxv1connect.WorkspaceServiceListTabsProcedure,
			idPrefix:  tabID[:8],
		}, calls[0])
	})

	t.Run("worker prefix sends one ListWorkers page with IdPrefix and prefixResolutionLimit", func(t *testing.T) {
		wrkA := fullTestID("wrk-one1")
		wrkB := fullTestID("wrk-two2")
		hub := &recordingHub{
			listWorkerPages: [][]string{
				{wrkA},
				{wrkB},
			},
		}
		startSpawnIPC(t, hub, nil)

		s, err := openSession(&cli.Invocation{Command: NewCommand(), Context: t.Context()})
		require.NoError(t, err)
		defer s.Close()

		got, err := s.resolveOne(resolve.KindWorker, wrkB[:8])
		require.NoError(t, err)
		assert.Equal(t, wrkB, got.ID)

		calls := hub.recordedListCalls()
		require.Len(t, calls, 1, "worker prefix lookup must issue one RPC, not scan all pages")
		assert.Equal(t, recordedListCall{
			procedure: leapmuxv1connect.WorkerManagementServiceListWorkersProcedure,
			idPrefix:  wrkB[:8],
			limit:     prefixResolutionLimit,
		}, calls[0])
	})
}
