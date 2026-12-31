package service

import (
	"context"
	"maps"
	"slices"
	"time"

	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// AccountStoreParams are the parts of the account store that the Service does not have.
type AccountStoreParams struct {
	Hub    accountstore.Hub
	Sealer accountstore.Sealer
	// Keys are the public keys of this Worker.
	Keys *leapmuxv1.WorkerPublicKeys
	// Pins is nil when the file of the pins is out of use.
	Pins      accountstore.Pins
	Connected func() bool
}

// SetUpAccountStore builds the account store of the owner. Call it before RegisterAll. The
// caller starts the goroutine of the store.
func (svc *Service) SetUpAccountStore(p AccountStoreParams) *accountstore.Store {
	svc.AccountStore = accountstore.New(accountstore.Options{
		DB: svc.DB, WorkerID: svc.WorkerID, Keys: p.Keys, Hub: p.Hub, Sealer: p.Sealer, Pins: p.Pins, Kinds: accountKinds{}, Clock: svc.Clock,
		Owner: svc.RegisteredBy, Connected: p.Connected,
	})
	svc.AccountStore.Subscribe(func(level *leapmuxv1.AccountStoreLevel) {
		if owner := svc.RegisteredBy(); !owner.IsZero() {
			svc.PrivateEvents.PublishState(owner, accountStoreUpdate(level))
		}
	})
	svc.AccountStore.SubscribePrefix(seal.MessagingChannelObjectPrefix, func() {
		if owner := svc.RegisteredBy(); !owner.IsZero() {
			svc.publishNotificationChannelsChanged(owner)
		}
		if svc.Messaging != nil {
			svc.Messaging.Wake()
		}
	})
	return svc.AccountStore
}

func accountStoreUpdate(level *leapmuxv1.AccountStoreLevel) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AccountStore{AccountStore: level}}
}

// accountKinds knows the kinds of the objects in the account store.
type accountKinds struct{}

// UntitledWorkspaces returns the workspaces that have something in the memory, but no
// title. The Hub cannot see that they need a deletion, because it knows a workspace only by its title.
func (accountKinds) UntitledWorkspaces(ctx context.Context, view accountstore.View) []string {
	m := memory.New(memoryAndDefaultsVersions(view), memory.Options{Versions: versionsIn(ctx, view)})
	untitled := slices.DeleteFunc(slices.Collect(maps.Keys(m.OnWorkspaces())), func(workspaceID string) bool {
		return view.IsKnown(seal.WorkspaceObjectPrefix + workspaceID)
	})
	slices.Sort(untitled)
	return slices.Compact(untitled)
}

func roleDeletedPastGrace(view accountstore.View, roleID string) bool {
	roleObjID := seal.MemoryObjectPrefix + roleID
	roleV, ok := view.Object(roleObjID)
	if view.IsDeleted(roleObjID) && !ok {
		return true
	}
	return ok && roleV.Object.GetDeleted() && !roleV.ChangedAt.IsZero() && view.HubTime().Sub(roleV.ChangedAt) >= 5*time.Minute
}

func (accountKinds) DeletionsFor(ctx context.Context, view accountstore.View, workspaceIDs []string) []*leapmuxv1.StoredObject {
	var deletions []*leapmuxv1.StoredObject
	emitted := map[string]bool{}
	// The user deleted the workspace or a deleted role left orphaned objects behind.
	remove := func(objectID string) {
		if emitted[objectID] {
			return
		}
		emitted[objectID] = true
		deletions = append(deletions, &leapmuxv1.StoredObject{ObjectId: objectID, ChangedBy: changedByUser()})
	}
	for _, workspaceID := range workspaceIDs {
		objectID := seal.WorkspaceObjectPrefix + workspaceID
		if title, ok := view.Object(objectID); ok && !title.Object.GetDeleted() {
			remove(objectID)
		}
	}
	// The title goes first, so a deleted title says that the rest must go also. The Hub lists the
	// workspace no longer then.
	isDeleted := func(workspaceID string) bool {
		return slices.Contains(workspaceIDs, workspaceID) || view.IsDeleted(seal.WorkspaceObjectPrefix+workspaceID)
	}
	m := memory.New(memoryAndDefaultsVersions(view), memory.Options{
		Versions: versionsIn(ctx, view),
		Workspace: func(workspaceID string) memory.WorkspaceState {
			if isDeleted(workspaceID) {
				return memory.WorkspaceDeleted
			}
			return memory.WorkspacePresent
		},
		WorkspaceTitle: func(workspaceID string) string { return workspaceTitleIn(view, workspaceID) },
		Now:            view.HubTime(),
	})
	onWorkspaces := m.OnWorkspaces()
	for _, workspaceID := range slices.Sorted(maps.Keys(onWorkspaces)) {
		if isDeleted(workspaceID) {
			for _, id := range onWorkspaces[workspaceID] {
				remove(seal.MemoryObjectPrefix + id)
			}
		}
	}
	// Crash recovery for orphaned entries of a deleted role (after 5-minute grace window or 30-day forget()).
	for _, entryV := range m.Entries() {
		if lvl, ok := memory.LevelOf(entryV.Entry().GetLevel()); ok && lvl.Kind == memory.LevelRole && roleDeletedPastGrace(view, lvl.ID) {
			remove(entryV.Object.GetObjectId())
		}
	}
	// Crash recovery for orphaned per-entry notices of a deleted role once no live DELETED role notice remains.
	for _, noticeV := range m.Notices() {
		n := noticeV.Object.GetMemoryNotice()
		if n.GetTarget().GetEntryId() == "" {
			continue
		}
		if lvl, ok := memory.LevelOf(n.GetEntryLevel()); ok && lvl.Kind == memory.LevelRole && roleDeletedPastGrace(view, lvl.ID) {
			if rn, hasRoleNotice := m.NoticeFor(memory.RoleNoticeTarget(lvl.ID)); !hasRoleNotice || rn.Object.GetMemoryNotice().GetKind() != leapmuxv1.MemoryNoticeKind_MEMORY_NOTICE_KIND_DELETED {
				remove(noticeV.Object.GetObjectId())
			}
		}
	}
	// Nobody can allow a question any more that needs something of this. A change of a machine that ends its questions
	// itself leaves none (memory.WithEnded).
	return memory.EndHopeless(m, deletions)
}

func (accountKinds) ProjectLevel(view accountstore.View, level *leapmuxv1.AccountStoreLevel) {
	level.LaunchDefaults, level.LaunchDefaultsChangeId = rawLaunchDefaultsIn(view)
}

// messagingChannelsIn projects live channels from one committed AccountStore view.
func messagingChannelsIn(view accountstore.View) []accountstore.Version {
	channels := view.Objects(seal.MessagingChannelObjectPrefix)
	return slices.DeleteFunc(channels, func(version accountstore.Version) bool {
		object := version.Object
		channel := object.GetMessagingChannel()
		return object.GetDeleted() || channel == nil ||
			object.GetObjectId() != seal.MessagingChannelObjectPrefix+channel.GetId()
	})
}

// versionsIn reads the versions of an object for the rules of the memory, memoized per call.
func versionsIn(ctx context.Context, view accountstore.View) func(objectID string) ([]memory.Version, error) {
	return newVersionsCache(ctx, view).load
}

// versionsCache memoizes per-object version history lookups for a single memoryView and supports
// one-query preloading via AllVersions. A memoryView is never shared across goroutines.
type versionsCache struct {
	ctx       context.Context
	view      accountstore.View
	preloaded bool
	byObject  map[string][]memory.Version
}

func newVersionsCache(ctx context.Context, view accountstore.View) *versionsCache {
	return &versionsCache{ctx: ctx, view: view}
}

func (c *versionsCache) load(objectID string) ([]memory.Version, error) {
	if c.byObject != nil {
		if list, ok := c.byObject[objectID]; ok {
			return list, nil
		}
		if c.preloaded {
			return nil, nil
		}
	}
	raw, err := c.view.Versions(c.ctx, objectID)
	if err != nil {
		return nil, err
	}
	converted := memoryVersions(raw)
	if c.byObject == nil {
		c.byObject = map[string][]memory.Version{}
	}
	c.byObject[objectID] = converted
	return converted, nil
}

func (c *versionsCache) preloadAll(ctx context.Context) error {
	if c.preloaded {
		return nil
	}
	all, err := c.view.AllVersions(ctx)
	if err != nil {
		return err
	}
	converted := make(map[string][]memory.Version, len(all))
	for oid, list := range all {
		converted[oid] = memoryVersions(list)
	}
	c.byObject = converted
	c.preloaded = true
	return nil
}

// workspaceTitleIn returns the title of a workspace, also of a deleted one while the store still has it.
func workspaceTitleIn(view accountstore.View, workspaceID string) string {
	v, _ := view.Object(seal.WorkspaceObjectPrefix + workspaceID)
	return v.Object.GetWorkspace().GetTitle()
}

// storedMemory returns the memory that every machine can have, without a change that waits here.
func storedMemory(view accountstore.View) *memory.Model {
	return memory.New(memoryAndDefaultsVersions(view), memory.Options{})
}

// memoryAndDefaultsVersions returns every committed memory object plus agents/launch-defaults
// so every memory.New snapshot and notice view sees launch defaults consistently.
func memoryAndDefaultsVersions(view accountstore.View) []memory.Version {
	committed := memoryVersions(view.Objects(seal.MemoryObjectPrefix))
	if defaults, ok := view.Object(seal.LaunchDefaultsObjectID); ok {
		committed = append(committed, memoryVersion(defaults))
	}
	return committed
}

func memoryVersions(versions []accountstore.Version) []memory.Version {
	out := make([]memory.Version, len(versions))
	for i, v := range versions {
		out[i] = memoryVersion(v)
	}
	return out
}

func memoryVersion(v accountstore.Version) memory.Version {
	return memory.Version{Object: v.Object, ChangeID: v.ChangeID, ChangedAt: v.ChangedAt}
}

func changedByUser() *leapmuxv1.ChangeActor {
	return &leapmuxv1.ChangeActor{Actor: &leapmuxv1.ChangeActor_User{User: &emptypb.Empty{}}}
}

func registerAccountStoreHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, dispatchPlain, svc.handleGetAccountStore)
}

// handleGetAccountStore returns where the store stands. It has no content of an object.
func (svc *Service) handleGetAccountStore(ctx context.Context, caller channel.Caller, r *leapmuxv1.GetAccountStoreRequest, sender channel.ResponseWriter) {
	if r.GetRefresh() {
		svc.refreshAccountStore(ctx)
	}
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		sendAccountStoreError(sender, "read the account store", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.GetAccountStoreResponse{
		Level:         view.Level(),
		Machines:      svc.AccountStore.Machines(),
		CallerIsAgent: len(caller.Agents) > 0,
	})
}
