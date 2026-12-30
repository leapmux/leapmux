package cmd

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

// fakeTitles answers the calls for the workspace titles as a Worker does.
type fakeTitles struct {
	mu     sync.Mutex
	titles map[string]string
	// automations holds the info of each workspace that belongs to an Automation, without its title.
	automations map[string]*leapmuxv1.WorkspaceInfo
	status      leapmuxv1.AccountStoreStatus
	// position rises with each new title.
	position uint64
	// lists and sets hold the requests, in their order.
	lists []*leapmuxv1.ListWorkspaceInfoRequest
	sets  []*leapmuxv1.SetWorkspaceTitleRequest
	// readFrom holds the Worker of each call of readForStream.
	readFrom []string
	// before runs before each answer, and its error is then the answer.
	before func(ctx context.Context, procedure string) *titleFailure
}

// titleFailure is the error with which a Worker answers a call.
type titleFailure struct {
	code    codes.Code
	message string
}

var titleProcedures = []string{
	leapmuxv1connect.WorkerPrivateServiceListWorkspaceInfoProcedure,
	leapmuxv1connect.WorkerPrivateServiceSetWorkspaceTitleProcedure,
}

func newFakeTitles(titles map[string]string) *fakeTitles {
	f := &fakeTitles{titles: maps.Clone(titles), status: leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY, position: uint64(len(titles))}
	if f.titles == nil {
		f.titles = map[string]string{}
	}
	return f
}

func (f *fakeTitles) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	f.mu.Lock()
	before := f.before
	f.mu.Unlock()
	if before != nil {
		if failure := before(ctx, req.GetMethod()); failure != nil {
			_ = w.SendError(int32(failure.code), failure.message)
			return
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerPrivateServiceListWorkspaceInfoProcedure:
		in := &leapmuxv1.ListWorkspaceInfoRequest{}
		if err := proto.Unmarshal(req.GetPayload(), in); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		f.lists = append(f.lists, in)
		reply := &leapmuxv1.ListWorkspaceInfoResponse{Level: f.level()}
		for _, id := range slices.Sorted(maps.Keys(f.titles)) {
			reply.Workspaces = append(reply.Workspaces, &leapmuxv1.WorkspaceInfoView{WorkspaceId: id, Revision: 1, Info: &leapmuxv1.WorkspaceInfo{
				Title: f.titles[id], AutomationId: f.automations[id].GetAutomationId(), AutomationWorkerId: f.automations[id].GetAutomationWorkerId(),
			}})
		}
		writeProtoResponse(w, reply)
	case leapmuxv1connect.WorkerPrivateServiceSetWorkspaceTitleProcedure:
		in := &leapmuxv1.SetWorkspaceTitleRequest{}
		if err := proto.Unmarshal(req.GetPayload(), in); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		f.sets = append(f.sets, in)
		f.titles[in.GetWorkspaceId()] = in.GetTitle()
		f.position++
		writeProtoResponse(w, &leapmuxv1.SetWorkspaceTitleResponse{Workspace: &leapmuxv1.WorkspaceInfoView{
			WorkspaceId: in.GetWorkspaceId(), Info: &leapmuxv1.WorkspaceInfo{Title: in.GetTitle()}, ChangeId: in.GetChangeId(),
		}})
	default:
		_ = w.SendError(int32(codes.Unimplemented), req.GetMethod())
	}
}

func (f *fakeTitles) level() *leapmuxv1.AccountStoreLevel {
	return &leapmuxv1.AccountStoreLevel{Status: f.status, Position: f.position, WorkspacePosition: f.position}
}

// rename gives a workspace another title, and returns the update that the Worker then sends.
func (f *fakeTitles) rename(workspaceID, title string) *leapmuxv1.WorkerStateUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.titles[workspaceID] = title
	f.position++
	return f.levelUpdateLocked()
}

func (f *fakeTitles) levelUpdate() *leapmuxv1.WorkerStateUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.levelUpdateLocked()
}

func (f *fakeTitles) levelUpdateLocked() *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_AccountStore{AccountStore: f.level()}}
}

// readForStream is eventStreamConfig.readTitles.
func (f *fakeTitles) readForStream(ctx context.Context, workerID string) (streamTitles, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readFrom = append(f.readFrom, workerID)
	if f.before != nil {
		if failure := f.before(ctx, leapmuxv1connect.WorkerPrivateServiceListWorkspaceInfoProcedure); failure != nil {
			return streamTitles{}, errors.New(failure.message)
		}
	}
	return streamTitles{byID: maps.Clone(f.titles), position: f.position}, nil
}

func (f *fakeTitles) title(workspaceID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.titles[workspaceID]
}

// failWith makes each later title call fail.
func (f *fakeTitles) failWith(procedure string, code codes.Code, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.before = func(_ context.Context, called string) *titleFailure {
		if called != procedure {
			return nil
		}
		return &titleFailure{code: code, message: message}
	}
}

// titleDispatcher answers the title calls with titles, and it passes each other call to next.
type titleDispatcher struct {
	titles *fakeTitles
	next   controlipc.LocalDispatcher
}

func (d titleDispatcher) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	switch {
	case slices.Contains(titleProcedures, req.GetMethod()):
		d.titles.DispatchWith(ctx, caller, req, w)
	case d.next == nil:
		_ = w.SendError(int32(codes.Unimplemented), "local dispatcher not configured")
	default:
		d.next.DispatchWith(ctx, caller, req, w)
	}
}
