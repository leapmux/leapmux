package service

import (
	"context"
	"maps"
	"slices"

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
	return svc.AccountStore
}

func accountStoreUpdate(level *leapmuxv1.AccountStoreLevel) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AccountStore{AccountStore: level}}
}

// accountKinds knows the kinds of the objects in the account store.
type accountKinds struct{}

// UntitledWorkspaces returns the workspaces that have something in the memory, but no title. The Hub
// cannot see that they need a deletion, because it knows a workspace only by its title.
func (accountKinds) UntitledWorkspaces(view accountstore.View) []string {
	var untitled []string
	for workspaceID := range storedMemory(view).OnWorkspaces() {
		if !view.IsKnown(seal.WorkspaceObjectPrefix + workspaceID) {
			untitled = append(untitled, workspaceID)
		}
	}
	slices.Sort(untitled)
	return untitled
}

func (accountKinds) DeletionsFor(view accountstore.View, workspaceIDs []string) []*leapmuxv1.StoredObject {
	var deletions []*leapmuxv1.StoredObject
	// The user deleted the workspace.
	remove := func(objectID string) {
		deletions = append(deletions, &leapmuxv1.StoredObject{ObjectId: objectID, ChangedBy: changedByUser()})
	}
	for _, workspaceID := range workspaceIDs {
		objectID := seal.WorkspaceObjectPrefix + workspaceID
		if title, ok := view.Object(objectID); ok && !title.Object.GetDeleted() {
			remove(objectID)
		}
	}
	onWorkspaces := storedMemory(view).OnWorkspaces()
	for _, workspaceID := range slices.Sorted(maps.Keys(onWorkspaces)) {
		// The title goes first, so a deleted title says that the rest must go also. The Hub lists the
		// workspace no longer then.
		if slices.Contains(workspaceIDs, workspaceID) || view.IsDeleted(seal.WorkspaceObjectPrefix+workspaceID) {
			for _, id := range onWorkspaces[workspaceID] {
				remove(seal.MemoryObjectPrefix + id)
			}
		}
	}
	return deletions
}

// storedMemory returns the memory that every machine can have, without a change that waits here.
func storedMemory(view accountstore.View) *memory.Model {
	return memory.New(memoryVersions(view.Objects(seal.MemoryObjectPrefix)), memory.Options{})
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
func (svc *Service) handleGetAccountStore(ctx context.Context, _ channel.Caller, r *leapmuxv1.GetAccountStoreRequest, sender channel.ResponseWriter) {
	if r.GetRefresh() {
		svc.refreshAccountStore(ctx)
	}
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		sendAccountStoreError(sender, "read the account store", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.GetAccountStoreResponse{Level: view.Level(), Machines: svc.AccountStore.Machines()})
}
