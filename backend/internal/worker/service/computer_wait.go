package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
)

const (
	// computerWaitDefaultTimeout and computerWaitMaxTimeout are the default and the
	// maximum of WaitForComputerRequest.timeout_ms.
	computerWaitDefaultTimeout = 10 * time.Second
	computerWaitMaxTimeout     = 2 * time.Minute
	// Each check of the screen takes time of the companion and of the processor, and a
	// search also delays the input. So the pause after a check grows from the first value
	// to the second one. A text recognition costs the most, and it gets the second one from
	// the start.
	computerWaitFirstPause = 200 * time.Millisecond
	computerWaitMaxPause   = time.Second
)

// computerWait is a parsed WaitForComputerRequest.
type computerWait struct {
	focused bool
	tabID   string
	// generation is the session generation that the client saw; 0 accepts each one.
	generation uint64
	timeout    time.Duration
	// query is the inspection that the condition reads, without the tab and the
	// generation. It is nil for a condition that reads no screen.
	query *leapmuxv1.InspectComputerRequest
	// met compares the reply of that inspection.
	met func(reply *leapmuxv1.InspectComputerResponse) bool
	// unread reports whether a reply without a match leaves a part of the screen that nobody
	// read, because the time of the check was over. It is nil for a condition without this case.
	unread func(reply *leapmuxv1.InspectComputerResponse) bool
	// firstPause is the pause after the first check.
	firstPause time.Duration
	// agentControl waits until the bound agent has control. It also holds when that agent
	// waits and takes control with its next action.
	agentControl bool
	returnFind   bool
	// delay waits for this time when it is set.
	delay *time.Duration
}

func parseComputerWait(req *leapmuxv1.WaitForComputerRequest) (computerWait, error) {
	wait := computerWait{tabID: req.GetTabId(), generation: req.GetExpectedSessionGeneration(), firstPause: computerWaitFirstPause}
	wait.timeout = min(time.Duration(req.GetTimeoutMs())*time.Millisecond, computerWaitMaxTimeout)
	if wait.timeout <= 0 {
		wait.timeout = computerWaitDefaultTimeout
	}
	// The companion compares each element, also the ones for which a snapshot has no room.
	// The agent still holds the refs of its last snapshot.
	find := func(text string) *leapmuxv1.InspectComputerRequest {
		return &leapmuxv1.InspectComputerRequest{Query: &leapmuxv1.InspectComputerRequest_Find{
			Find: &leapmuxv1.ComputerFindQuery{Text: text, Limit: 1, PreserveRefs: true},
		}}
	}
	windows := &leapmuxv1.InspectComputerRequest{Query: &leapmuxv1.InspectComputerRequest_Windows{Windows: &emptypb.Empty{}}}
	anyWindow := func(matches func(*leapmuxv1.ComputerWindow) bool) func(*leapmuxv1.InspectComputerResponse) bool {
		return func(reply *leapmuxv1.InspectComputerResponse) bool {
			return slices.ContainsFunc(reply.GetWindows().GetWindows(), func(w *leapmuxv1.ComputerWindow) bool {
				return (!req.GetFocused() || w.GetFocused()) && matches(w)
			})
		}
	}
	if req.GetFocused() {
		if req.GetApp() == "" && req.GetWindow() == "" {
			return computerWait{}, computerRefusal(codes.InvalidArgument, noComputerReason, "focus needs an application or a window")
		}
		wait.focused = true
	}
	var text string
	switch condition := req.GetCondition().(type) {
	case *leapmuxv1.WaitForComputerRequest_AgentControl:
		wait.agentControl = true
		wait.generation = 0 // The handback that gives control to the agent can follow a new generation.
		return wait, nil
	case *leapmuxv1.WaitForComputerRequest_DelayMs:
		delay := time.Duration(condition.DelayMs) * time.Millisecond
		wait.delay = &delay
		return wait, nil
	case *leapmuxv1.WaitForComputerRequest_Find:
		q := condition.Find
		if strings.TrimSpace(q.GetText()) == "" && strings.TrimSpace(q.GetRole()) == "" {
			return computerWait{}, computerRefusal(codes.InvalidArgument, noComputerReason, "a search needs a text or a role")
		}
		wait.returnFind = true
		wait.query = &leapmuxv1.InspectComputerRequest{Query: &leapmuxv1.InspectComputerRequest_Find{Find: proto.CloneOf(q)}}
		wait.query.GetFind().PreserveRefs = false
		wait.query.GetFind().Waiting = true
		wait.met = func(reply *leapmuxv1.InspectComputerResponse) bool { return len(reply.GetFind().GetElements()) > 0 }
		wait.unread = func(reply *leapmuxv1.InspectComputerResponse) bool { return reply.GetFind().GetTruncated() }
		return wait, nil
	case *leapmuxv1.WaitForComputerRequest_Text:
		text = condition.Text
		wait.query = find(text)
		wait.met = func(reply *leapmuxv1.InspectComputerResponse) bool { return len(reply.GetFind().GetElements()) > 0 }
	case *leapmuxv1.WaitForComputerRequest_TextGone:
		text = condition.TextGone
		wait.query = find(text)
		wait.met = func(reply *leapmuxv1.InspectComputerResponse) bool {
			// An incomplete search cannot show that a text is gone.
			return len(reply.GetFind().GetElements()) == 0 && !reply.GetFind().GetTruncated()
		}
	case *leapmuxv1.WaitForComputerRequest_Ocr:
		text = condition.Ocr
		wait.firstPause = computerWaitMaxPause
		// The companion compares the text, because it knows what a recognition cannot separate.
		wait.query = &leapmuxv1.InspectComputerRequest{Query: &leapmuxv1.InspectComputerRequest_Ocr{
			Ocr: &leapmuxv1.ComputerTextQuery{Text: text, PreserveRefs: true},
		}}
		wait.met = func(reply *leapmuxv1.InspectComputerResponse) bool { return len(reply.GetOcr().GetBlocks()) > 0 }
		wait.unread = func(reply *leapmuxv1.InspectComputerResponse) bool { return reply.GetOcr().GetTruncated() }
	case *leapmuxv1.WaitForComputerRequest_App:
		text = condition.App
		contains := newTextMatcher(text)
		wait.query, wait.met = windows, anyWindow(func(w *leapmuxv1.ComputerWindow) bool { return contains(w.GetAppName(), w.GetAppId()) })
	case *leapmuxv1.WaitForComputerRequest_Window:
		text = condition.Window
		contains := newTextMatcher(text)
		wait.query, wait.met = windows, anyWindow(func(w *leapmuxv1.ComputerWindow) bool { return contains(w.GetTitle()) })
	default:
		return computerWait{}, computerRefusal(codes.InvalidArgument, noComputerReason, "the condition is missing")
	}
	if strings.TrimSpace(text) == "" {
		return computerWait{}, computerRefusal(codes.InvalidArgument, noComputerReason, "the text of the condition must not be empty")
	}
	return wait, nil
}

// newTextMatcher reports whether one of the texts contains value, without regard to
// case.
func newTextMatcher(value string) func(texts ...string) bool {
	value = strings.ToLower(value)
	return func(texts ...string) bool {
		return slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(strings.ToLower(text), value) })
	}
}

func (svc *Service) handleWaitForComputer(ctx context.Context, caller channel.Caller, req *leapmuxv1.WaitForComputerRequest, sender channel.ResponseWriter) {
	wait, err := parseComputerWait(req)
	if err != nil {
		sendComputerError(sender, err)
		return
	}
	serveComputerTab(ctx, svc, caller, wait.tabID, sender, func(call *computerCall) (*leapmuxv1.WaitForComputerResponse, error) {
		return svc.waitForComputer(call, caller.SourceTabID, wait)
	})
}

// admitComputerWait returns the state of a session that permits the wait.
func (svc *Service) admitComputerWait(wait computerWait) (*leapmuxv1.ComputerState, error) {
	if wait.query == nil {
		return svc.Computer.AdmitWait(wait.tabID, wait.generation)
	}
	return svc.Computer.AdmitInspection(wait.tabID, wait.generation)
}

// waitForComputer checks the condition until it holds or the timeout passes, which
// gives matched = false and no error. The state of the session must permit the wait
// until its end.
func (svc *Service) waitForComputer(call *computerCall, agentID string, wait computerWait) (*leapmuxv1.WaitForComputerResponse, error) {
	limit, metAtLimit := wait.timeout, false
	if wait.delay != nil {
		limit, metAtLimit = min(*wait.delay, wait.timeout), *wait.delay <= wait.timeout
	}
	ctx, cancel := context.WithCancelCause(call.ctx)
	defer cancel(nil)
	expiry := svc.Clock.AfterFunc(limit, func() { cancel(context.DeadlineExceeded) }, "computer", "wait")
	defer expiry.Stop()
	// expired is false when something else ended the call, such as an archive.
	expired := func() bool {
		return call.ctx.Err() == nil && errors.Is(context.Cause(ctx), context.DeadlineExceeded)
	}
	// unread belongs to the last check that ended. No check ended yet.
	unread := wait.unread != nil
	var focused *leapmuxv1.ComputerWindow
	var observed uint64
	answer := func(matched bool) (*leapmuxv1.WaitForComputerResponse, error) {
		state, err := svc.admitComputerWait(wait)
		if err != nil {
			return nil, err
		}
		result := &leapmuxv1.WaitForComputerResponse{Matched: matched, SessionGeneration: state.GetSessionGeneration(), Truncated: !matched && unread}
		if (!matched || wait.focused) && observed == state.GetSessionGeneration() {
			result.FocusedWindow = focused
		}
		return result, nil
	}

	waitsForItself := wait.agentControl && agentID != "" && svc.Computer.SessionState(wait.tabID).GetBoundAgentId() == agentID
	for pause := wait.firstPause; ; {
		svc.Computer.RenewAgentLease(wait.tabID, agentID)
		state, err := svc.admitComputerWait(wait)
		if err != nil {
			return nil, err
		}
		if waitsForItself && state.GetBoundAgentId() != agentID {
			return nil, errComputerRebound // The control can go only to the new agent.
		}
		agentControls := state.GetStatus() == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE &&
			state.GetController() == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT
		if wait.agentControl && (agentControls || svc.Computer.TakesControl(wait.tabID, agentID)) {
			return &leapmuxv1.WaitForComputerResponse{Matched: true, SessionGeneration: state.GetSessionGeneration()}, nil
		}
		if wait.query != nil {
			query := proto.CloneOf(wait.query)
			query.TabId, query.ExpectedSessionGeneration = wait.tabID, state.GetSessionGeneration()
			reader := ""
			if wait.returnFind {
				reader = agentID
			}
			reply, err := svc.Computer.Inspect(ctx, query, reader)
			switch {
			case err == nil:
				focused = nil
				for _, window := range reply.GetWindows().GetWindows() {
					if window.GetFocused() {
						focused, observed = window, state.GetSessionGeneration()
						break
					}
				}
				if wait.met(reply) {
					// The answer is valid only for the session that showed the match.
					wait.generation = state.GetSessionGeneration()
					result, err := answer(true)
					if err == nil && wait.returnFind {
						result.Find = reply.GetFind()
						result.Truncated = result.Find.GetTruncated()
					}
					return result, err
				}
				unread = wait.unread != nil && wait.unread(reply)
			case expired():
				return answer(false)
			case !computer.Interrupted(err):
				return nil, err
			default:
				// The screen is back when the interruption ends, so the wait continues. The time
				// of a check was not the reason that it read nothing.
				focused = nil
				unread = false
			}
		}
		next := svc.Clock.NewTimer(pause, "computer", "wait-pause")
		select {
		case <-ctx.Done():
			next.Stop()
			if expired() {
				return answer(metAtLimit)
			}
			return nil, call.outcome(ctx.Err())
		case <-next.C:
		}
		if wait.query != nil {
			pause = min(pause+pause/2, computerWaitMaxPause)
		}
	}
}
