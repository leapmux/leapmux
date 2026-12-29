package cmd

import (
	"cmp"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/memory"
)

// ---------------------------------------------------------------------------
// Questions (changed remote URL and facts that arrived in AGENTS.md / CLAUDE.md)
// ---------------------------------------------------------------------------

// memoryRequest is one question from LeapMux that waits for a user decision.
type memoryRequest struct {
	ID string `json:"id" table:"ID,short"`
	// Kind is "in_agents_md" or "remote_changed".
	Kind string `json:"kind" table:"KIND"`
	// Title is the entry title or the folder of a clone whose remote changed.
	Title   string `json:"title" table:"TITLE"`
	EntryID string `json:"entry_id,omitempty"`
	// State is "waiting", "allowed", "denied", or "withdrawn".
	State string `json:"state" table:"STATE,state"`
	// Problem says why nobody can accept the question.
	Problem      string       `json:"problem,omitempty" table:"PROBLEM"`
	Reason       string       `json:"reason,omitempty" table:"REASON"`
	AskedBy      *changeActor `json:"asked_by,omitempty" table:"FROM"`
	AskedAt      string       `json:"asked_at,omitempty" table:"ASKED,dim"`
	SnoozedUntil string       `json:"snoozed_until,omitempty"`
	DecidedAt    string       `json:"decided_at,omitempty"`
	DecisionNote string       `json:"decision_note,omitempty"`
	Present      *memoryEntry `json:"present,omitempty"`
	// Passage belongs to "in_agents_md".
	Passage *arrivedPassage `json:"passage,omitempty"`
	// PreviousRepository and PresentRepository belong to "remote_changed".
	PreviousRepository string `json:"previous_repository,omitempty"`
	PresentRepository  string `json:"present_repository,omitempty"`
}

// MapText gives each hidden character its sign, because the user decides by these texts.
func (memoryRequest) MapText(text string) string { return visibleText(text) }

// memoryRequestList is the result of `memory requests`.
type memoryRequestList struct {
	Requests []memoryRequest `json:"requests"`
}

func (memoryRequestList) MapText(text string) string { return visibleText(text) }

func (m *memoryCall) request(view *leapmuxv1.MemoryRequestView) memoryRequest {
	r := view.GetRequest()
	out := memoryRequest{
		ID: view.GetRequestId(), State: enumToken(r.GetState()), AskedBy: changeActorOf(r.GetAskedBy()),
		AskedAt: formatTime(r.GetAskedAt()), SnoozedUntil: formatTime(r.GetSnoozedUntil()), DecidedAt: formatTime(r.GetDecidedAt()), DecisionNote: r.GetDecisionNote(),
	}
	switch r.GetState() {
	case leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING:
		out.Problem = view.GetRefusal()
	case leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WITHDRAWN:
		out.Problem = cmp.Or(r.GetEndedReason(), view.GetRefusal())
	case leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_UNSPECIFIED,
		leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_ALLOWED,
		leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_DENIED:
		// The user answered, so nothing keeps the question from an answer.
	}
	if view.GetPresent() != nil {
		present := m.entry(view.GetPresent())
		out.Present, out.Title = &present, present.Title
	}
	switch q := r.GetQuestion().(type) {
	case *leapmuxv1.MemoryRequest_FileMatch:
		p := q.FileMatch.GetPassage()
		out.Kind, out.EntryID = "in_agents_md", q.FileMatch.GetEntryId()
		out.Passage = &arrivedPassage{*memoryPassageOf(p)}
		if out.Present != nil && isSamePassage(view.GetPresent().GetEntry().GetPassage(), p) {
			out.Present.Passage = nil // The entry still says that the default branch does not have it.
		}
		if p.GetDefaultBranch() != "" {
			out.Reason = "In " + p.GetPath() + " on " + p.GetDefaultBranch()
		}
	case *leapmuxv1.MemoryRequest_RemoteChange:
		out.Kind, out.Title = "remote_changed", q.RemoteChange.GetFolder()
		out.PreviousRepository, out.PresentRepository = q.RemoteChange.GetPreviousKey(), q.RemoteChange.GetPresentKey()
	}
	return out
}

// isSamePassage reports whether an entry still has the passage of a question, and no machine missed it since.
func isSamePassage(present, asked *leapmuxv1.MemoryFilePassage) bool {
	return !present.GetFileChanged() && present.GetRepositoryKey() == asked.GetRepositoryKey() && present.GetPath() == asked.GetPath() &&
		present.GetBranch() == asked.GetBranch() && present.GetPassage() == asked.GetPassage()
}

func (m *memoryCall) requests(decided bool) ([]*leapmuxv1.MemoryRequestView, error) {
	resp := &leapmuxv1.ListMemoryRequestsResponse{}
	err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryRequestsProcedure, &leapmuxv1.ListMemoryRequestsRequest{IncludeDecided: decided}, resp)
	return resp.GetRequests(), err
}

func (m *memoryCall) findRequest(raw string) (*leapmuxv1.MemoryRequestView, error) {
	handle, err := normalizeIDHandle(raw, "change id")
	if err != nil {
		return nil, err
	}
	requests, err := m.requests(true)
	if err != nil {
		return nil, err
	}
	request, matches, ok := lookupByIDPrefixMin(requests, handle, minMemoryPrefix, (*leapmuxv1.MemoryRequestView).GetRequestId)
	if ok {
		return request, nil
	}
	if len(matches) == 0 {
		return nil, cli.Newf(cli.CodeNotFound, "there is no question %s", handle).WithHint(`list the questions with "leapmux memory requests"`)
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d questions", handle, len(matches)).WithHint("give more characters of the id")
	for _, match := range matches {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetRequestId(), Kind: "question", Title: m.request(match).Title})
	}
	return nil, e
}

func runMemoryRequests(inv *cli.Invocation) (any, error) {
	if inv.HasArg("change") {
		if inv.Changed("all") {
			return nil, cli.Usagef("--all does not apply to one question")
		}
		var result memoryRequest
		err := withMemory(inv, func(m *memoryCall) error {
			view, err := m.findRequest(inv.Arg("change"))
			if err != nil {
				return err
			}
			result = m.request(view)
			return nil
		})
		if err != nil {
			return nil, err
		}
		return result, nil
	}
	result := memoryRequestList{Requests: []memoryRequest{}}
	err := withMemory(inv, func(m *memoryCall) error {
		requests, err := m.requests(boolFlag(inv, "all"))
		if err != nil {
			return err
		}
		for _, view := range requests {
			result.Requests = append(result.Requests, m.request(view))
		}
		m.noteOldCopy()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// decideRequest accepts or declines a waiting MemoryRequest.
func decideRequest(inv *cli.Invocation, allow bool) (any, error) {
	answer := &leapmuxv1.DecideMemoryRequestRequest{
		Allow: allow,
		Note:  strings.TrimSpace(stringFlag(inv, "reason")),
	}
	var result memoryRequest
	err := withMemory(inv, func(m *memoryCall) error {
		view, err := m.findRequest(inv.Arg("change"))
		if err != nil {
			return err
		}
		if view.GetRequest().GetState() == leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WITHDRAWN {
			return cli.Newf(cli.CodeConflict, "%s", view.GetRefusal())
		}
		answer.RequestId = view.GetRequestId()
		answer.ExpectedChangeId = view.GetChangeId()
		answer.ChangeId = newChangeID()
		resp := &leapmuxv1.DecideMemoryRequestResponse{}
		if err := m.decide(leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure, answer, resp); err != nil {
			return err
		}
		result = m.request(resp.GetRequest())
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func runMemoryApprove(inv *cli.Invocation) (any, error) {
	return decideRequest(inv, true)
}

func runMemoryDeny(inv *cli.Invocation) (any, error) {
	return decideRequest(inv, false)
}

func runMemorySnooze(inv *cli.Invocation) (any, error) {
	duration, err := inv.Command.Flags().GetDuration("duration")
	if err != nil {
		return nil, err
	}
	off := boolFlag(inv, "off")
	switch {
	case off && inv.Changed("duration"):
		return nil, cli.Usagef("give --duration or --off, not both")
	case duration <= 0:
		return nil, cli.Usagef("--duration must be more than 0")
	}
	handle, err := normalizeIDHandle(inv.Arg("id"), "id")
	if err != nil {
		return nil, err
	}
	handle = memory.NormalizeNoticeID(handle)
	if handle == "" {
		return nil, cli.Usagef("id is empty")
	}
	result := struct {
		ID           string `json:"id"`
		Kind         string `json:"kind,omitempty"`
		SnoozedUntil string `json:"snoozed_until,omitempty"`
	}{}
	err = withMemory(inv, func(m *memoryCall) error {
		var (
			requests  []*leapmuxv1.MemoryRequestView
			notices   []*leapmuxv1.MemoryNoticeView
			reqErr    error
			noticeErr error
			wg        sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			requests, reqErr = m.requests(false)
		}()
		go func() {
			defer wg.Done()
			notices, noticeErr = m.notices()
		}()
		wg.Wait()
		if reqErr != nil && connect.CodeOf(reqErr) != connect.CodeFailedPrecondition {
			return reqErr
		}
		if noticeErr != nil {
			return noticeErr
		}
		reqMatch, reqMatches, reqFound := lookupByIDPrefixMin(requests, handle, minMemoryPrefix, (*leapmuxv1.MemoryRequestView).GetRequestId)
		noticeMatch, noticeMatches, noticeFound := lookupByIDPrefixMin(notices, handle, minMemoryPrefix, (*leapmuxv1.MemoryNoticeView).GetNoticeId)

		var reqList []*leapmuxv1.MemoryRequestView
		if reqFound {
			reqList = []*leapmuxv1.MemoryRequestView{reqMatch}
		} else {
			reqList = reqMatches
		}
		var noticeList []*leapmuxv1.MemoryNoticeView
		if noticeFound {
			noticeList = []*leapmuxv1.MemoryNoticeView{noticeMatch}
		} else {
			noticeList = noticeMatches
		}

		// Exact match wins over a prefix match of the other kind.
		if reqFound && reqMatch.GetRequestId() == handle && (!noticeFound || noticeMatch.GetNoticeId() != handle) {
			noticeList = nil
		} else if noticeFound && noticeMatch.GetNoticeId() == handle && (!reqFound || reqMatch.GetRequestId() != handle) {
			reqList = nil
		}

		total := len(reqList) + len(noticeList)
		if total == 0 {
			if reqErr != nil {
				return reqErr
			}
			return cli.Newf(cli.CodeNotFound, "there is no waiting question or active notice %s", handle).
				WithHint(`list items with "leapmux memory notices" or "leapmux memory requests"`)
		}
		if total > 1 {
			e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d items", handle, total).WithHint("give more characters of the id")
			for _, match := range reqList {
				e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetRequestId(), Kind: "question", Title: m.request(match).Title})
			}
			for _, match := range noticeList {
				e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetNoticeId(), Kind: "notice", Title: match.GetSummary()})
			}
			return e
		}

		var until *timestamppb.Timestamp
		if !off {
			until = timestamppb.New(time.Now().Add(duration))
		}
		if len(noticeList) == 1 {
			n := noticeList[0]
			result.ID, result.Kind, result.SnoozedUntil = n.GetNoticeId(), "notice", formatTime(until)
			return m.decide(leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
				NoticeId:         n.GetNoticeId(),
				ExpectedChangeId: n.GetChangeId(),
				Action:           &leapmuxv1.SetMemoryNoticeRequest_Snooze{Snooze: &leapmuxv1.MemoryNoticeSnooze{Until: until}},
				ChangeId:         newChangeID(),
			}, &leapmuxv1.SetMemoryNoticeResponse{})
		}
		q := reqList[0]
		result.ID, result.Kind, result.SnoozedUntil = q.GetRequestId(), "question", formatTime(until)
		return m.decide(leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure, &leapmuxv1.SnoozeMemoryRequestRequest{
			RequestId: q.GetRequestId(),
			Until:     until,
			ChangeId:  newChangeID(),
		}, &leapmuxv1.SnoozeMemoryRequestResponse{})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
