package layout

import (
	"context"
	"crypto/rand"
	"fmt"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// RetainedLayoutEvents is the maximum number of layout event entries kept per
// account in layout_event_entries.
const RetainedLayoutEvents = 32_768

// NewLayoutEventHead generates a fresh journal ID and 32-byte cursor HMAC key.
func NewLayoutEventHead() (string, []byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", nil, fmt.Errorf("create layout journal key: %w", err)
	}
	return id.Generate(), key, nil
}

// EnsureLayoutEventHead guarantees the owner has a layout event head row.
func EnsureLayoutEventHead(ctx context.Context, events store.LayoutEventStore, owner userid.UserID) error {
	journalID, key, err := NewLayoutEventHead()
	if err != nil {
		return err
	}
	return events.EnsureHead(ctx, owner, journalID, key)
}

// MarshalLayoutFacts serializes layout event facts for storage in layout_event_entries.
func MarshalLayoutFacts(facts []*leapmuxv1.LayoutEventFact) ([][]byte, error) {
	payloads := make([][]byte, len(facts))
	for i, fact := range facts {
		payload, err := proto.Marshal(fact)
		if err != nil {
			return nil, fmt.Errorf("encode a layout event: %w", err)
		}
		payloads[i] = payload
	}
	return payloads, nil
}

// AppendLayoutEvents writes marshaled layout event payloads through the
// caller's active SQL transaction.
func AppendLayoutEvents(ctx context.Context, events store.LayoutEventStore, owner userid.UserID, observed int64, payloads [][]byte, closedWorkspace string) error {
	if len(payloads) == 0 {
		return nil
	}
	_, err := events.Append(ctx, store.AppendLayoutEventsParams{
		Owner:              owner,
		ObservedUnixMillis: observed,
		Facts:              payloads,
		ClosedWorkspaceID:  closedWorkspace,
		RetainCount:        RetainedLayoutEvents,
		NewHead:            NewLayoutEventHead,
	})
	return err
}

// WorkspaceLayoutFact builds a workspace lifecycle layout event fact.
func WorkspaceLayoutFact(workspaceID string, op leapmuxv1.WorkspaceLifecycleOp) *leapmuxv1.LayoutEventFact {
	return &leapmuxv1.LayoutEventFact{
		Event: &leapmuxv1.LayoutEventFact_Workspace{
			Workspace: &leapmuxv1.LayoutWorkspaceChange{
				WorkspaceId: workspaceID,
				Operation:   op,
			},
		},
	}
}

// TabPlacementProto builds a LayoutTabPlacement for a stored LayoutTab.
func TabPlacementProto(tab store.LayoutTab) *leapmuxv1.LayoutTabPlacement {
	return &leapmuxv1.LayoutTabPlacement{
		WorkspaceId: tab.WorkspaceID,
		TileId:      tab.TileID,
		WorkerId:    tab.WorkerID,
	}
}

// TabOpenedFact builds a LAYOUT_TAB_CHANGE_KIND_OPENED fact.
func TabOpenedFact(tab store.LayoutTab) *leapmuxv1.LayoutEventFact {
	return &leapmuxv1.LayoutEventFact{
		Event: &leapmuxv1.LayoutEventFact_Tab{
			Tab: &leapmuxv1.LayoutTabChange{
				Tab:   &leapmuxv1.TabIdent{TabType: tab.TabType, TabId: tab.TabID},
				Kind:  leapmuxv1.LayoutTabChangeKind_LAYOUT_TAB_CHANGE_KIND_OPENED,
				After: TabPlacementProto(tab),
			},
		},
	}
}

// TabClosedFact builds a LAYOUT_TAB_CHANGE_KIND_CLOSED fact.
func TabClosedFact(tab store.LayoutTab) *leapmuxv1.LayoutEventFact {
	return &leapmuxv1.LayoutEventFact{
		Event: &leapmuxv1.LayoutEventFact_Tab{
			Tab: &leapmuxv1.LayoutTabChange{
				Tab:    &leapmuxv1.TabIdent{TabType: tab.TabType, TabId: tab.TabID},
				Kind:   leapmuxv1.LayoutTabChangeKind_LAYOUT_TAB_CHANGE_KIND_CLOSED,
				Before: TabPlacementProto(tab),
			},
		},
	}
}

func tabReplacedFact(before store.LayoutTab, replacement *leapmuxv1.TabIdent) *leapmuxv1.LayoutEventFact {
	fact := TabClosedFact(before)
	fact.GetTab().ReplacementTab = replacement
	return fact
}

// TabMovedFact builds a LAYOUT_TAB_CHANGE_KIND_MOVED fact.
func TabMovedFact(before, after store.LayoutTab) *leapmuxv1.LayoutEventFact {
	return &leapmuxv1.LayoutEventFact{
		Event: &leapmuxv1.LayoutEventFact_Tab{
			Tab: &leapmuxv1.LayoutTabChange{
				Tab:    &leapmuxv1.TabIdent{TabType: after.TabType, TabId: after.TabID},
				Kind:   leapmuxv1.LayoutTabChangeKind_LAYOUT_TAB_CHANGE_KIND_MOVED,
				Before: TabPlacementProto(before),
				After:  TabPlacementProto(after),
			},
		},
	}
}
