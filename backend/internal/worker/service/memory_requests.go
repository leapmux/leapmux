package service

import (
	"context"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// The questions about the memory, which only the user can answer.

func (m memoryView) requestView(v memory.Version) *leapmuxv1.MemoryRequestView {
	request := v.Object.GetMemoryRequest()
	view := &leapmuxv1.MemoryRequestView{RequestId: v.ID(), Revision: v.Object.GetRevision(), Request: request, ChangeId: v.ChangeID}
	entryID := request.GetChange().GetEntryId()
	if match := request.GetFileMatch(); match != nil {
		entryID = match.GetEntryId()
	}
	view.Present = m.presentEntry(entryID)
	view.Outdated = !v.Object.GetDeleted() && m.Outdated(request)
	view.Proposed = m.Proposed(request)
	return view
}

func (svc *Service) handleListMemoryRequests(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListMemoryRequestsRequest, sender channel.ResponseWriter) {
	m, ok := svc.readMemory(ctx, caller, sender)
	if !ok {
		return
	}
	requests := m.Requests()
	if r.GetIncludeDecided() {
		requests = append(slices.Clone(requests), slices.DeleteFunc(slices.Clone(m.Deleted()), func(v memory.Version) bool {
			return v.Object.GetMemoryRequest() == nil
		})...)
	}
	resp := &leapmuxv1.ListMemoryRequestsResponse{}
	for _, v := range requests {
		resp.Requests = append(resp.Requests, m.requestView(v))
	}
	slices.SortStableFunc(resp.Requests, func(a, b *leapmuxv1.MemoryRequestView) int {
		return b.GetRequest().GetAskedAt().AsTime().Compare(a.GetRequest().GetAskedAt().AsTime())
	})
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleDecideMemoryRequest(ctx context.Context, caller channel.Caller, r *leapmuxv1.DecideMemoryRequestRequest, sender channel.ResponseWriter) {
	const what = "decide a question"
	answer := memory.Answer{ExpectedChangeID: r.GetExpectedChangeId(), Allow: r.GetAllow(), Note: r.GetNote(), Text: r.Text, NewEntryID: id.Generate()}
	if r.GetLevel() != nil {
		level, err := svc.memoryLevelToStore(ctx, r.GetLevel())
		if err != nil {
			sendMemoryError(sender, what, err)
			return
		}
		answer.Level = level.Proto()
	}
	err := svc.changeMemoryNow(ctx, caller, r.GetChangeId(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		return memory.Decide(m.Model, r.GetRequestId(), answer)
	})
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	m, ok := svc.readMemory(ctx, caller, sender)
	if !ok {
		return
	}
	v, ok := m.Object(r.GetRequestId())
	if !ok || v.Object.GetMemoryRequest() == nil {
		sendMemoryError(sender, what, errOtherMemoryChange)
		return
	}
	resp := &leapmuxv1.DecideMemoryRequestResponse{Request: m.requestView(v)}
	if savedID := v.Object.GetMemoryRequest().GetSavedEntryId(); savedID != "" {
		saved, err := svc.versionOfChange(ctx, m, savedID, v.ChangeID)
		if err != nil {
			sendMemoryError(sender, what, err)
			return
		}
		resp.SavedEntry = saved
	}
	sendProtoResponse(sender, resp)
}

// versionOfChange returns the version of an entry that a change made, also when a later one replaced it. So a
// repeated call gets the first result, and an undo of it cannot take back a change of somebody else. The present
// version stands for a change that had nothing to do.
func (svc *Service) versionOfChange(ctx context.Context, m memoryView, entryID, changeID string) (*leapmuxv1.MemoryEntryView, error) {
	versions, err := svc.AccountStore.Versions(ctx, seal.MemoryObjectPrefix+entryID)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(versions, func(v accountstore.Version) bool { return v.ChangeID == changeID }); i >= 0 {
		return m.entryView(memoryVersion(versions[i])), nil
	}
	return m.presentEntry(entryID), nil
}

func (svc *Service) handleSnoozeMemoryRequest(ctx context.Context, caller channel.Caller, r *leapmuxv1.SnoozeMemoryRequestRequest, sender channel.ResponseWriter) {
	err := svc.changeMemoryNow(ctx, caller, r.GetChangeId(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		return memory.Snooze(m.Model, r.GetRequestId(), timeOf(r.GetUntil()))
	})
	if err != nil {
		sendMemoryError(sender, "hide a question", err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.SnoozeMemoryRequestResponse{})
}
