package service

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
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
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err = w.Write(raw); err != nil {
		return nil, err
	}
	if err = w.Close(); err != nil {
		return nil, err
	}
	plain := event.Body
	plainSize := proto.Size(event)
	event.Body = &leapmuxv1.LayoutSync_GzipRecords{GzipRecords: buf.Bytes()}
	if proto.Size(event)*10 > plainSize*9 {
		event.Body = plain
	}
	return event, nil
}

// Tab IDs appear verbatim in the full protobuf. Each distinct adjacent
// byte pair needs at least one bit even under DEFLATE. A literal introduces
// at most one pair. A back-reference copies all its internal pairs from
// earlier output, so only the pair across its start can be new.
// Stop as soon as the full encoding cannot beat the patch.
func patchFitsWithinTabIDs(tabs []*leapmuxv1.LayoutTabRecord, patchBytes int) bool {
	var seen [1 << 10]uint64 // One bit per possible pair of bytes.
	remaining := patchBytes * 8
	if remaining > len(seen)*64 {
		return false
	}
	for _, tab := range tabs {
		id := tab.GetTab().GetTabId()
		for i := 1; i < len(id); i++ {
			pair := uint16(id[i-1])<<8 | uint16(id[i])
			word, bit := pair>>6, uint64(1)<<(pair&63)
			if seen[word]&bit == 0 {
				seen[word] |= bit
				remaining--
				if remaining == 0 {
					return true
				}
			}
		}
	}
	return false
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
			if size == 0 || patchFitsWithinTabIDs(snapshot.Tabs, proto.Size(patch)) {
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
