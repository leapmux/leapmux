package service

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/userid"
	"google.golang.org/protobuf/proto"
)

var errLayoutRecordsTooLarge = errors.New("layout records exceed the message limit")

// A baseline is immutable. Only successful queue admission advances the stream.
type layoutBaseline struct {
	id       string
	snapshot *leapmuxv1.LayoutStateSnapshot
	size     int
}

func diffRecords[T proto.Message](before, after []T, key func(T) string) ([]T, []string) {
	prior := make(map[string]T, len(before))
	for _, row := range before {
		prior[key(row)] = row
	}
	var changed []T
	for _, row := range after {
		k := key(row)
		if old, ok := prior[k]; !ok || !proto.Equal(old, row) {
			changed = append(changed, row)
		}
		delete(prior, k)
	}
	return changed, slices.Sorted(maps.Keys(prior))
}

func changedLayoutRecords[T proto.Message](before, after []T, key func(T) string) ([]T, []string) {
	changed, removed := diffRecords(before, after, key)
	slices.SortFunc(changed, func(a, b T) int { return strings.Compare(key(a), key(b)) })
	return changed, removed
}

func diffLayout(before, after *leapmuxv1.LayoutStateSnapshot) *leapmuxv1.LayoutRecords {
	records := &leapmuxv1.LayoutRecords{}
	records.Workspaces, records.RemovedWorkspaceIds = changedLayoutRecords(before.GetWorkspaces(), after.Workspaces, (*leapmuxv1.WorkspaceLayoutSummary).GetWorkspaceId)
	records.Nodes, records.RemovedNodeIds = changedLayoutRecords(before.GetNodes(), after.Nodes, (*leapmuxv1.LayoutNodeRecord).GetNodeId)
	records.FloatingWindows, records.RemovedWindowIds = changedLayoutRecords(before.GetFloatingWindows(), after.FloatingWindows, (*leapmuxv1.LayoutFloatingWindowRecord).GetWindowId)
	tabs, removed := diffRecords(before.GetTabs(), after.Tabs, func(t *leapmuxv1.LayoutTabRecord) string { return t.GetTab().GetTabId() })
	records.RemovedTabIds = removed
	records.Groups = groupLayoutTabs(tabs)
	return records
}

// Report replacements only when the subscriber could see the retired tab in
// its previous snapshot and can see the live successor in the next snapshot.
func replacedLayoutTabs(ctx context.Context, ls store.LayoutStore, owner userid.UserID, before, after *leapmuxv1.LayoutStateSnapshot) ([]*leapmuxv1.LayoutTabChange, error) {
	const agent = leapmuxv1.TabType_TAB_TYPE_AGENT
	live := make(map[string]*leapmuxv1.LayoutTabRecord, len(after.Tabs))
	for _, row := range after.Tabs {
		live[row.GetTab().GetTabId()] = row
	}
	type replacementChain struct {
		index     int
		row       *leapmuxv1.LayoutTabRecord
		currentID string
	}
	var active []replacementChain
	for _, row := range before.Tabs {
		tab := row.GetTab()
		if tab.GetTabType() != agent || row.GetNativeRootAgentId() != "" || live[tab.GetTabId()] != nil {
			continue
		}
		active = append(active, replacementChain{
			index:     len(active),
			row:       row,
			currentID: tab.GetTabId(),
		})
	}
	if len(active) == 0 {
		return nil, nil
	}

	resolved := make([]*leapmuxv1.LayoutTabChange, len(active))
	// A notification can observe several committed replacements at once.
	for range 16 {
		if len(active) == 0 {
			break
		}
		seen := make(map[string]struct{}, len(active))
		batch := make([]string, 0, len(active))
		for _, chain := range active {
			if _, ok := seen[chain.currentID]; !ok {
				seen[chain.currentID] = struct{}{}
				batch = append(batch, chain.currentID)
			}
		}
		links, err := ls.ListTabReplacementsByOldIDs(ctx, owner, batch)
		if err != nil {
			return nil, err
		}
		next := active[:0]
		for _, chain := range active {
			link, ok := links[chain.currentID]
			if !ok || link.WorkerID != chain.row.WorkerId {
				continue
			}
			chain.currentID = link.NewTabID
			successor := live[chain.currentID]
			if successor == nil {
				next = append(next, chain)
				continue
			}
			if successor.GetTab().GetTabType() == agent && successor.GetNativeRootAgentId() == "" && successor.WorkerId == chain.row.WorkerId {
				fact := layout.TabClosedFact(store.LayoutTab{
					TabID: chain.row.GetTab().GetTabId(), TabType: agent, WorkspaceID: chain.row.WorkspaceId, TileID: chain.row.TileId, WorkerID: chain.row.WorkerId,
				}).GetTab()
				fact.ReplacementTab = successor.GetTab()
				resolved[chain.index] = fact
			}
		}
		active = next
	}

	var changes []*leapmuxv1.LayoutTabChange
	for _, fact := range resolved {
		if fact != nil {
			changes = append(changes, fact)
		}
	}
	return changes, nil
}

// The slice belongs to diffLayout. Its records still belong to the SQL snapshot.
func groupLayoutTabs(tabs []*leapmuxv1.LayoutTabRecord) []*leapmuxv1.LayoutTabGroup {
	slices.SortFunc(tabs, func(a, b *leapmuxv1.LayoutTabRecord) int {
		if order := cmp.Or(strings.Compare(a.WorkspaceId, b.WorkspaceId), strings.Compare(a.TileId, b.TileId), strings.Compare(a.WorkerId, b.WorkerId)); order != 0 {
			return order
		}
		if a.Pinned != b.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		return cmp.Or(strings.Compare(a.Position, b.Position), strings.Compare(a.GetTab().GetTabId(), b.GetTab().GetTabId()))
	})
	var groups []*leapmuxv1.LayoutTabGroup
	var group *leapmuxv1.LayoutTabGroup
	var previous string
	for _, tab := range tabs {
		if group == nil || group.WorkspaceId != tab.WorkspaceId || group.TileId != tab.TileId || group.WorkerId != tab.WorkerId {
			group = &leapmuxv1.LayoutTabGroup{WorkspaceId: tab.WorkspaceId, TileId: tab.TileId, WorkerId: tab.WorkerId}
			groups = append(groups, group)
			previous = ""
		}
		n := 0
		for n < len(previous) && n < len(tab.Position) && previous[n] == tab.Position[n] {
			n++
		}
		entry := proto.CloneOf(tab)
		entry.WorkspaceId, entry.TileId, entry.WorkerId = "", "", ""
		entry.Position = tab.Position[n:]
		group.Tabs = append(group.Tabs, entry)
		group.SharedPrefixLengths = append(group.SharedPrefixLengths, uint32(n))
		previous = tab.Position
	}
	return groups
}

func encodeLayoutRecords(next *layoutBaseline, base string, records *leapmuxv1.LayoutRecords) (*leapmuxv1.LayoutSync, error) {
	size := proto.Size(records)
	if size > contracts.MaxMessageSize {
		return nil, errLayoutRecordsTooLarge
	}
	event := &leapmuxv1.LayoutSync{UserId: next.snapshot.UserId, Rev: next.snapshot.Rev, BaseId: base, SnapshotId: next.id, Body: &leapmuxv1.LayoutSync_Records{Records: records}}
	if size < 16<<10 {
		return event, nil
	}
	raw, err := proto.Marshal(records)
	if err != nil {
		return nil, err
	}
	data, compression := msgcodec.Compress(raw)
	plain := event.Body
	plainSize := proto.Size(event)
	event.Body = &leapmuxv1.LayoutSync_CompressedRecords{CompressedRecords: &leapmuxv1.CompressedLayoutRecords{
		Compression: compression,
		Data:        data,
	}}
	if proto.Size(event)*10 > plainSize*9 {
		event.Body = plain
	}
	return event, nil
}

func encodeLayoutSync(prev *layoutBaseline, snapshot *leapmuxv1.LayoutStateSnapshot) (*leapmuxv1.LayoutSync, *layoutBaseline, error) {
	remaining := contracts.MaxMessageSize
	for _, tab := range snapshot.Tabs {
		remaining -= len(tab.Position)
		if remaining < 0 {
			return nil, nil, errors.New("layout positions exceed the message limit")
		}
	}
	next := &layoutBaseline{id: id.Generate(), snapshot: snapshot, size: proto.Size(snapshot)}
	var patch *leapmuxv1.LayoutSync
	if prev != nil && prev.snapshot.UserId == snapshot.UserId {
		records := diffLayout(prev.snapshot, snapshot)
		if size := proto.Size(records); size <= contracts.MaxMessageSize {
			var err error
			patch, err = encodeLayoutRecords(next, prev.id, records)
			if err != nil {
				return nil, nil, err
			}
			if size == 0 {
				return patch, next, nil
			}
		}
	}
	full, err := encodeLayoutRecords(next, "", diffLayout(nil, snapshot))
	if err != nil {
		if patch != nil && errors.Is(err, errLayoutRecordsTooLarge) {
			return patch, next, nil
		}
		return nil, nil, err
	}
	if patch != nil && proto.Size(patch) <= proto.Size(full) {
		return patch, next, nil
	}
	return full, next, nil
}
