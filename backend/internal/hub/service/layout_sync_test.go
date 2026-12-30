package service

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func sampleLayout(n int) *leapmuxv1.LayoutStateSnapshot {
	s := &leapmuxv1.LayoutStateSnapshot{UserId: "u", Rev: 1, Workspaces: []*leapmuxv1.WorkspaceLayoutSummary{{WorkspaceId: "ws", RootNodeId: "leaf"}}, Nodes: []*leapmuxv1.LayoutNodeRecord{{NodeId: "leaf", WorkspaceId: "ws", Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF}}}
	pos := ""
	for range n {
		pos = lexorank.After(pos)
		s.Tabs = append(s.Tabs, &leapmuxv1.LayoutTabRecord{Tab: &leapmuxv1.TabIdent{TabId: id.Generate(), TabType: leapmuxv1.TabType_TAB_TYPE_FILE}, WorkspaceId: "ws", TileId: "leaf", WorkerId: "worker", Position: pos})
	}
	return s
}

func unpackLayout(t *testing.T, event *leapmuxv1.LayoutSync) *leapmuxv1.LayoutRecords {
	t.Helper()
	if records := event.GetRecords(); records != nil {
		return records
	}
	compressed := event.GetCompressedRecords()
	require.Equal(t, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD, compressed.GetCompression())
	b, err := msgcodec.Decompress(compressed.Data, compressed.Compression)
	require.NoError(t, err)
	var records leapmuxv1.LayoutRecords
	require.NoError(t, proto.Unmarshal(b, &records))
	return &records
}

// applyLayoutSync reconstructs every record from the wire, using the prior
// graph only when the event specifies a patch.
func applyLayoutSync(t *testing.T, before *leapmuxv1.LayoutStateSnapshot, event *leapmuxv1.LayoutSync) *leapmuxv1.LayoutStateSnapshot {
	t.Helper()
	if event.BaseId == "" {
		before = nil
	}
	records := unpackLayout(t, event)
	var tabs []*leapmuxv1.LayoutTabRecord
	for _, group := range records.Groups {
		previous := ""
		require.Len(t, group.SharedPrefixLengths, len(group.Tabs))
		for i, entry := range group.Tabs {
			require.Empty(t, entry.WorkspaceId)
			require.Empty(t, entry.TileId)
			require.Empty(t, entry.WorkerId)
			prefix := group.SharedPrefixLengths[i]
			require.LessOrEqual(t, int(prefix), len(previous))
			tab := proto.CloneOf(entry)
			tab.WorkspaceId, tab.TileId, tab.WorkerId = group.WorkspaceId, group.TileId, group.WorkerId
			tab.Position = previous[:prefix] + entry.Position
			previous = tab.Position
			tabs = append(tabs, tab)
		}
	}
	return &leapmuxv1.LayoutStateSnapshot{
		UserId: event.UserId, Rev: event.Rev,
		Workspaces:      mergeLayoutRecords(before.GetWorkspaces(), records.Workspaces, records.RemovedWorkspaceIds, (*leapmuxv1.WorkspaceLayoutSummary).GetWorkspaceId),
		Nodes:           mergeLayoutRecords(before.GetNodes(), records.Nodes, records.RemovedNodeIds, (*leapmuxv1.LayoutNodeRecord).GetNodeId),
		FloatingWindows: mergeLayoutRecords(before.GetFloatingWindows(), records.FloatingWindows, records.RemovedWindowIds, (*leapmuxv1.LayoutFloatingWindowRecord).GetWindowId),
		Tabs:            mergeLayoutRecords(before.GetTabs(), tabs, records.RemovedTabIds, layoutSyncTabID),
	}
}

func mergeLayoutRecords[T proto.Message](prior, changed []T, removed []string, key func(T) string) []T {
	byID := make(map[string]T)
	for _, row := range prior {
		byID[key(row)] = row
	}
	for _, id := range removed {
		delete(byID, id)
	}
	for _, row := range changed {
		byID[key(row)] = row
	}
	out := make([]T, 0, len(byID))
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		out = append(out, byID[id])
	}
	return out
}

func layoutSyncTabID(tab *leapmuxv1.LayoutTabRecord) string { return tab.GetTab().GetTabId() }

func assertLayoutSyncGraph(t *testing.T, expected, actual *leapmuxv1.LayoutStateSnapshot) {
	t.Helper()
	want := proto.CloneOf(expected)
	slices.SortFunc(want.Workspaces, func(a, b *leapmuxv1.WorkspaceLayoutSummary) int { return strings.Compare(a.WorkspaceId, b.WorkspaceId) })
	slices.SortFunc(want.Nodes, func(a, b *leapmuxv1.LayoutNodeRecord) int { return strings.Compare(a.NodeId, b.NodeId) })
	slices.SortFunc(want.FloatingWindows, func(a, b *leapmuxv1.LayoutFloatingWindowRecord) int { return strings.Compare(a.WindowId, b.WindowId) })
	slices.SortFunc(want.Tabs, func(a, b *leapmuxv1.LayoutTabRecord) int {
		return strings.Compare(layoutSyncTabID(a), layoutSyncTabID(b))
	})
	require.True(t, proto.Equal(want, actual), "want %v, got %v", want, actual)
}

func TestLayoutSyncRoundTrip(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, 2000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			t.Parallel()
			s := sampleLayout(n)
			if n == 0 {
				s.Nodes = nil
				s.Workspaces = nil
			}

			if n > 0 {
				s.Workspaces[0].LocationsArranged = true
				s.Nodes = append(s.Nodes, &leapmuxv1.LayoutNodeRecord{NodeId: "second", WorkspaceId: "ws", Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF})
				s.FloatingWindows = []*leapmuxv1.LayoutFloatingWindowRecord{{WindowId: "float", WorkspaceId: "ws", RootNodeId: "second"}}
				s.Workspaces[0].LocationRanks = []*leapmuxv1.SidebarLocationRank{{WorkerId: "worker", LocationId: make([]byte, 32)}, {WorkerId: "other", LocationId: []byte(strings.Repeat("x", 32))}}
				for i, row := range s.Tabs {
					row.CreatedRev = uint64(i + 1)
					row.Pinned = i%3 == 0
					if i%2 == 1 {
						row.TileId = "second"
						row.WorkerId = "other"
					}
				}
			}
			original := proto.CloneOf(s)
			encoded, base, err := encodeLayoutSync(nil, s)
			require.NoError(t, err)
			if n == 2000 {
				assert.NotEmpty(t, encoded.GetCompressedRecords().GetData())
				assert.Less(t, proto.Size(encoded), 180000)
			} else {
				assert.NotNil(t, encoded.GetRecords())
			}
			assert.True(t, proto.Equal(s, original))
			graph := applyLayoutSync(t, nil, encoded)
			assertLayoutSyncGraph(t, s, graph)

			if n > 0 {
				for turn := range 3 {
					next := proto.CloneOf(base.snapshot)
					next.Rev++
					switch turn {
					case 0:
						ranks := next.Workspaces[0].LocationRanks
						ranks[0], ranks[1] = ranks[1], ranks[0]
					case 1:
						next.Workspaces[0].LocationRanks = nil
					}
					update, advanced, err := encodeLayoutSync(base, next)
					require.NoError(t, err)
					records := unpackLayout(t, update)
					if update.BaseId != "" {
						assert.Empty(t, records.Groups)
					}
					if turn == 2 {
						assert.Zero(t, proto.Size(records))
					}
					graph = applyLayoutSync(t, graph, update)
					assertLayoutSyncGraph(t, next, graph)
					base = advanced
				}
			}
			random := rand.New(rand.NewPCG(42, 3))
			for turn := range 10 {
				next := proto.CloneOf(base.snapshot)
				next.Rev++
				if n > 0 {
					switch turn {
					case 0:
						next.FloatingWindows[0].X = 5
						next.Nodes = append(next.Nodes, &leapmuxv1.LayoutNodeRecord{NodeId: "moved", WorkspaceId: "ws", Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF})
						next.FloatingWindows = append(next.FloatingWindows, &leapmuxv1.LayoutFloatingWindowRecord{WindowId: "dest", WorkspaceId: "ws", RootNodeId: "moved"})
					case 5:
						next.Nodes = slices.DeleteFunc(next.Nodes, func(node *leapmuxv1.LayoutNodeRecord) bool { return node.NodeId == "moved" })
						next.FloatingWindows = next.FloatingWindows[:1]
						for _, tab := range next.Tabs {
							if tab.TileId == "moved" {
								tab.TileId = "leaf"
							}
						}
					}
				}
				if len(next.Tabs) > 0 {
					tab := next.Tabs[random.IntN(len(next.Tabs))]
					tab.Pinned = !tab.Pinned
					tab.DisplayMode = new(leapmuxv1.TabDisplayMode(0))
					tab.ParentRev = next.Rev

					if turn == 1 && n > 1 {
						next.Tabs[0].Position = "nnnnnb"
						next.Tabs[1].Position = "nnnnnc"
					}
					if turn == 2 {
						next.Tabs = next.Tabs[1:]
					}
					if turn == 3 {
						tab.TileId = "moved"
						tab.WorkerId = "other"
						tab.NativeRootAgentId = "parent"
					}
				}
				sync, updated, err := encodeLayoutSync(base, next)
				require.NoError(t, err)
				if n == 2000 {
					assert.Equal(t, base.id, sync.BaseId)
					assert.Less(t, proto.Size(sync), 2048)
				}
				graph = applyLayoutSync(t, graph, sync)
				assertLayoutSyncGraph(t, next, graph)
				base = updated
			}
		})
	}
}

func TestLayoutSyncLimitsAndRemovals(t *testing.T) {
	t.Parallel()
	before := sampleLayout(1)
	before.FloatingWindows = []*leapmuxv1.LayoutFloatingWindowRecord{{WindowId: "window"}}
	removed := diffLayout(before, &leapmuxv1.LayoutStateSnapshot{})
	assert.Equal(t, []string{"ws"}, removed.RemovedWorkspaceIds)
	assert.Equal(t, []string{"window"}, removed.RemovedWindowIds)
	assert.Equal(t, []string{"leaf"}, removed.RemovedNodeIds)
	assert.Equal(t, []string{before.Tabs[0].Tab.TabId}, removed.RemovedTabIds)
	next := proto.CloneOf(before)
	next.FloatingWindows[0].X = 1.5
	next.Workspaces[0].Pins = []*leapmuxv1.CheckoutPinRecord{{PinId: "pin", WorkerId: "worker"}}
	next.Nodes[0].GridRows = 2
	diff := diffLayout(before, next)
	assert.Len(t, diff.Workspaces, 1)
	assert.Len(t, diff.FloatingWindows, 1)
	assert.Len(t, diff.Nodes, 1)
	assert.Empty(t, diff.Groups)

	next.Workspaces[0].LocationsArranged = true
	next.Workspaces[0].LocationRanks = []*leapmuxv1.SidebarLocationRank{{WorkerId: "worker", LocationId: make([]byte, 32)}}
	empty := proto.CloneOf(next)
	empty.Workspaces[0].LocationRanks = nil
	patch := diffLayout(next, empty)
	require.Len(t, patch.Workspaces, 1)
	assert.True(t, patch.Workspaces[0].LocationsArranged)
	assert.Empty(t, patch.Workspaces[0].LocationRanks)
	assert.Empty(t, patch.Groups)
	before.Tabs[0].Position = strings.Repeat("z", contracts.MaxMessageSize+1)
	_, _, err := encodeLayoutSync(nil, before)
	require.Error(t, err)
}

func BenchmarkLayoutSync(b *testing.B) {
	for _, n := range []int{0, 1, 2000, 10000} {
		for _, shape := range []string{"random", "repeated", "long"} {
			snapshot := sampleLayout(n)
			for i, row := range snapshot.Tabs {
				if shape == "repeated" {
					row.Tab.TabId = fmt.Sprintf("%048d", i)
				}
				if shape == "long" {
					row.Position = strings.Repeat("z", 128) + row.Position
				}
			}
			prev := &layoutBaseline{id: id.Generate(), snapshot: proto.CloneOf(snapshot)}
			snapshot.Rev++
			if n > 0 {
				snapshot.Tabs[0].Pinned = true
			}
			for _, patch := range []bool{false, true} {
				b.Run(fmt.Sprintf("%d/%s/patch=%t", n, shape, patch), func(b *testing.B) {
					var baseline *layoutBaseline
					if patch {
						baseline = prev
					}
					var size int
					for b.Loop() {
						event, _, err := encodeLayoutSync(baseline, snapshot)
						if err != nil {
							b.Fatal(err)
						}
						size = proto.Size(event)
					}
					b.ReportMetric(float64(size), "wire-B")
					b.ReportMetric(float64(proto.Size(diffLayout(nil, snapshot))), "full-raw-B")
				})
			}
		}
	}
}

func TestLayoutSyncCompressionThreshold(t *testing.T) {
	t.Parallel()
	next := &layoutBaseline{id: id.Generate(), snapshot: sampleLayout(0)}
	records := &leapmuxv1.LayoutRecords{}
	// Each 62-byte ID adds one tag and one length byte to the body.
	for i := range 256 {
		records.RemovedTabIds = append(records.RemovedTabIds, fmt.Sprintf("%062d", i))
	}
	base := id.Generate()
	require.Equal(t, 16<<10, proto.Size(records))
	compressed, err := encodeLayoutRecords(next, base, records)
	require.NoError(t, err)
	require.NotEmpty(t, compressed.GetCompressedRecords().GetData())
	require.True(t, proto.Equal(records, unpackLayout(t, compressed)))

	records.RemovedTabIds[0] = records.RemovedTabIds[0][1:]
	require.Equal(t, (16<<10)-1, proto.Size(records))
	plain, err := encodeLayoutRecords(next, base, records)
	require.NoError(t, err)
	require.True(t, proto.Equal(records, plain.GetRecords()))
	require.Less(t, proto.Size(compressed), proto.Size(plain))
}

func TestLayoutSyncReplacesAnExpensiveRemovalPatch(t *testing.T) {
	t.Parallel()
	before := sampleLayout(64)
	_, base, err := encodeLayoutSync(nil, before)
	require.NoError(t, err)
	after := proto.CloneOf(before)
	after.Rev++
	after.Tabs = after.Tabs[:1]

	replacement, next, err := encodeLayoutSync(base, after)
	require.NoError(t, err)
	require.Empty(t, replacement.BaseId)
	require.NotEqual(t, base.id, replacement.SnapshotId)
	require.True(t, proto.Equal(diffLayout(nil, after), unpackLayout(t, replacement)))

	// The next patch must start at the replacement, never the discarded graph.
	unchanged := proto.CloneOf(after)
	unchanged.Rev++
	patch, _, err := encodeLayoutSync(next, unchanged)
	require.NoError(t, err)
	require.Equal(t, replacement.SnapshotId, patch.BaseId)
	require.Equal(t, unchanged.Rev, patch.Rev)
	require.NotNil(t, patch.GetRecords())
	require.Zero(t, proto.Size(patch.GetRecords()))
}

func TestLayoutSyncUsesPatchWhenFullRecordsExceedLimit(t *testing.T) {
	t.Parallel()
	before := sampleLayout(1)
	before.Tabs[0].Position = strings.Repeat("n", contracts.MaxMessageSize)
	excess := proto.Size(diffLayout(nil, before)) - contracts.MaxMessageSize
	require.Positive(t, excess)
	before.Tabs[0].Position = before.Tabs[0].Position[:contracts.MaxMessageSize-excess]
	_, base, err := encodeLayoutSync(nil, before)
	require.NoError(t, err)

	after := proto.CloneOf(before)
	after.Rev++
	added := sampleLayout(1).Tabs[0]
	added.Position = "z"
	after.Tabs = append(after.Tabs, added)
	require.LessOrEqual(t, len(before.Tabs[0].Position)+len(added.Position), contracts.MaxMessageSize)
	require.Greater(t, proto.Size(diffLayout(nil, after)), contracts.MaxMessageSize)

	patch, next, err := encodeLayoutSync(base, after)
	require.NoError(t, err)
	assert.Equal(t, base.id, patch.BaseId)
	assert.Equal(t, patch.SnapshotId, next.id)
	assert.True(t, proto.Equal(diffLayout(before, after), unpackLayout(t, patch)))
}

func TestLayoutSyncChoosesSmallerEncoding(t *testing.T) {
	t.Parallel()
	for _, repeated := range []bool{true, false} {
		snapshot := sampleLayout(2000)
		if repeated {
			for i, tab := range snapshot.Tabs {
				tab.Tab.TabId = fmt.Sprintf("%048d", i)
			}
		}
		base := &layoutBaseline{id: id.Generate(), snapshot: snapshot}
		for _, count := range []int{1, 500, 2000} {
			after := proto.CloneOf(snapshot)
			after.Rev++
			for _, tab := range after.Tabs[:count] {
				tab.Pinned = true
			}
			chosen, next, err := encodeLayoutSync(base, after)
			require.NoError(t, err)
			full, err := encodeLayoutRecords(next, "", diffLayout(nil, after))
			require.NoError(t, err)
			patch, err := encodeLayoutRecords(next, base.id, diffLayout(snapshot, after))
			require.NoError(t, err)
			assert.Equal(t, min(proto.Size(full), proto.Size(patch)), proto.Size(chosen))
		}
	}
}
