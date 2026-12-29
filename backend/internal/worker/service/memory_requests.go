package service

import (
	"context"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// The system questions about the memory (RemoteChange and FileMatch), which only the user can answer.

func (svc *Service) requestView(m memoryView, v memory.Version) *leapmuxv1.MemoryRequestView {
	request := v.Object.GetMemoryRequest()
	view := &leapmuxv1.MemoryRequestView{
		RequestId: v.ID(),
		Revision:  v.Object.GetRevision(),
		Request:   request,
		ChangeId:  v.ChangeID,
		Refusal:   m.RefusalOf(request),
	}
	if fm := request.GetFileMatch(); fm != nil {
		view.Present = m.presentEntry(fm.GetEntryId())
	}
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
		resp.Requests = append(resp.Requests, svc.requestView(m, v))
	}
	slices.SortStableFunc(resp.Requests, func(a, b *leapmuxv1.MemoryRequestView) int {
		return b.GetRequest().GetAskedAt().AsTime().Compare(a.GetRequest().GetAskedAt().AsTime())
	})
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleDecideMemoryRequest(ctx context.Context, caller channel.Caller, r *leapmuxv1.DecideMemoryRequestRequest, sender channel.ResponseWriter) {
	const what = "decide a question"
	answer := memory.Answer{
		ExpectedChangeID: r.GetExpectedChangeId(),
		Allow:            r.GetAllow(),
		Note:             r.GetNote(),
	}
	_, err := svc.changeMemoryAlwaysOn(ctx, caller, r.GetChangeId(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		return memory.Decide(m.Model, r.GetRequestId(), answer)
	})
	if err != nil {
		sendMemoryError(sender, what, err)
		return
	}
	m, ok := svc.readMemoryForRoles(ctx, caller, sender)
	if !ok {
		return
	}
	v, ok := m.Object(r.GetRequestId())
	if !ok || v.Object.GetMemoryRequest() == nil {
		sendMemoryError(sender, what, errOtherMemoryChange)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.DecideMemoryRequestResponse{
		Request: svc.requestView(m, v),
	})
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
