package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/inputwait"
	"github.com/leapmux/leapmux/tunnel"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// The places of a message in the result of `agent send --wait`.
const (
	// messageQueued is a message that waits in the agent's input queue.
	messageQueued = "queued"
	// messageDelivered is a message that the agent received: its row is in
	// the transcript.
	messageDelivered = "delivered"
)

// agentReplyResult is the result of `agent send --wait`.
type agentReplyResult struct {
	ID        string `json:"id"`
	InputID   string `json:"input_id"`
	RequestID string `json:"request_id,omitempty"`
	// Message is "queued" or "delivered".
	Message string `json:"message"`
	// State is the agent's activity when the wait ended: a token of
	// AgentActivityState, or "unknown". A turn that a background task outlives
	// ends in the state "working".
	State string `json:"state"`
	// TurnOutcome reports the native turn's result when the Worker proved it.
	TurnOutcome string `json:"turn_outcome,omitempty"`
	// Replies is the agent's reply text after the message, as the transcript
	// shows it: the last reply, or every reply with --all. It is empty when
	// the agent replied with no text.
	Replies []string `json:"replies"`
	// Structured holds the validated JSON value when --output-schema succeeded.
	Structured json.RawMessage `json:"structured,omitempty"`
	// SchemaAttempts counts the turns taken to satisfy --output-schema.
	SchemaAttempts int `json:"schema_attempts,omitempty"`
	// Receipt carries recovery metadata when a keyed wait ended without settling.
	Receipt *cli.RetryReceipt `json:"receipt,omitempty"`
	// statusRequestID overrides RequestID in agentReplyEnded when a corrective
	// schema retry turn is the active input that request-status should inspect.
	statusRequestID string
	// statusAgentID is the attempt used to derive the input ID before migration.
	statusAgentID string
	// replacementObserved suppresses the mutating retry after a known replacement.
	replacementObserved bool
}

// agentLaunchReplyResult wraps agentReplyResult for `agent open --wait` and
// `agent fork --wait` so `-q` prints the created agent ID instead of the
// initial message input ID. Its JSON also includes the confirmed parent and
// attention mode.
type agentLaunchReplyResult struct {
	agentReplyResult
	ParentTabID   string         `json:"parent_tab_id"`
	AttentionMode string         `json:"attention_mode"`
	Role          *openedTabRole `json:"role,omitempty"`
	Warnings      []string       `json:"warnings,omitempty"`
}

func (tab openedTab) launchReply(reply agentReplyResult) agentLaunchReplyResult {
	return agentLaunchReplyResult{
		agentReplyResult: reply, ParentTabID: tab.ParentTabID, AttentionMode: tab.AttentionMode,
		Role: tab.Role, Warnings: tab.Warnings,
	}
}

func (r agentLaunchReplyResult) QuietLines() []string {
	if r.ID != "" {
		return []string{r.ID}
	}
	return r.agentReplyResult.QuietLines()
}

// formatSanitizedReplies sanitizes each reply for terminal output and joins
// them with blank lines.
func formatSanitizedReplies(replies []string) string {
	sanitized := make([]string, len(replies))
	for i, reply := range replies {
		sanitized[i] = termsanitize.Text(reply)
	}
	return strings.Join(sanitized, "\n\n")
}

// RenderText prints the validated JSON when --output-schema was used, or the
// replies separated by blank lines otherwise.
func (r agentReplyResult) RenderText(w io.Writer) error {
	if len(r.Structured) > 0 {
		_, err := fmt.Fprintln(w, string(r.Structured))
		return err
	}
	if len(r.Replies) == 0 {
		return nil
	}
	_, err := fmt.Fprintln(w, formatSanitizedReplies(r.Replies))
	return err
}

// QuietLines returns the input_id for `agent send --wait -q` (falling back to
// agent ID when no input ID is set).
func (r agentReplyResult) QuietLines() []string {
	if r.InputID != "" {
		return []string{r.InputID}
	}
	if r.ID != "" {
		return []string{r.ID}
	}
	return nil
}

// replyStep is where a wait for a reply stands after one evaluation.
type replyStep int

const (
	// replyPending keeps the wait going.
	replyPending replyStep = iota
	// replySettled is an agent that settled after it received the message.
	replySettled
	// replyWaitingForUser is an agent that waits for an answer to a
	// permission prompt, before or after it received the message.
	replyWaitingForUser
	replyInterrupted
	replyFailed
	replyUnproved
)

// replyVerdict is the result of one evaluation.
type replyVerdict struct {
	step        replyStep
	message     string
	replies     []string
	turnOutcome leapmuxv1.AgentInputTurnOutcome
	// activity is the exact activity of the agent, or UNSPECIFIED when the
	// Worker states none.
	activity leapmuxv1.AgentActivityState
	// closing reports a finished reply whose turn still runs. The Worker commits
	// the last row of a turn before it ends the turn.
	closing bool
	// paused is the pause reason of the queue that holds the message, or
	// UNSPECIFIED. A pause can end by itself, as after a planned restart, so
	// the wait goes on and only says why it waits.
	paused leapmuxv1.AgentInputQueuePauseReason
}

// replyReader reads what an evaluation needs from the Worker.
type replyReader struct {
	readQueue func(ctx context.Context, inputID string) (*leapmuxv1.ListAgentInputQueueResponse, error)
	// readRowsAfter reads every row after the seq in ascending order, each
	// with its reply text.
	readRowsAfter func(ctx context.Context, afterSeq int64, replyInputID string) ([]*leapmuxv1.AgentChatMessage, error)
	// latestSeq reads the seq of the agent's last row, or 0 when the Worker
	// cannot tell.
	latestSeq func(ctx context.Context) (int64, error)
}

// channelOpen coalesces concurrent opens on one persistentWorkerChannel so
// parallel RPCs to a cold machine share a single Noise_NK handshake.
type channelOpen struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	w       workerCall
	err     error
}

// persistentWorkerChannel holds one reusable E2EE channel to workerID (or a
// direct local IPC client) across multiple RPCs, avoiding a fresh Noise_NK
// handshake on every wake-up evaluation and transcript page.
//
// It opens lazily on first use, closes on Close, and reconnects once on a hub
// E2EE transport error (never on an in-band RPC refusal or caller cancellation).
type persistentWorkerChannel struct {
	peer     control.Peer
	workerID string

	mu      sync.Mutex
	w       *workerCall
	opening *channelOpen
	closed  bool
}

func newPersistentWorkerChannel(peer control.Peer, workerID string) *persistentWorkerChannel {
	return &persistentWorkerChannel{peer: peer, workerID: workerID}
}

func (p *persistentWorkerChannel) open(ctx context.Context) (workerCall, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return workerCall{}, context.Canceled
	}
	if p.w != nil {
		w := *p.w
		p.mu.Unlock()
		return w, nil
	}
	if err := ctx.Err(); err != nil {
		p.mu.Unlock()
		return workerCall{}, &codedRPCError{Code: stageChannelOpenFailed, Cause: err}
	}

	switch c := p.peer.(type) {
	case *control.WorkerIPCClient:
		w := workerCall{ipc: c, workerID: p.workerID}
		p.w = &w
		p.mu.Unlock()
		return w, nil
	case *control.HubClient:
		call := p.opening
		if call == nil {
			openCtx, cancel := rpcDeadline(context.WithoutCancel(ctx))
			call = &channelOpen{done: make(chan struct{}), cancel: cancel}
			p.opening = call
			go p.dial(openCtx, c, call)
		}
		call.waiters++
		p.mu.Unlock()

		select {
		case <-call.done:
			return call.w, call.err
		case <-ctx.Done():
			p.mu.Lock()
			select {
			case <-call.done:
				p.mu.Unlock()
				return call.w, call.err
			default:
			}
			call.waiters--
			cancelOpen := call.waiters == 0 && p.opening == call
			if cancelOpen {
				p.opening = nil
			}
			p.mu.Unlock()
			if cancelOpen {
				call.cancel()
			}
			return workerCall{}, &codedRPCError{Code: stageChannelOpenFailed, Cause: ctx.Err()}
		}
	default:
		p.mu.Unlock()
		return workerCall{}, fmt.Errorf("unsupported control peer %T", p.peer)
	}
}

func (p *persistentWorkerChannel) dial(openCtx context.Context, c *control.HubClient, call *channelOpen) {
	defer call.cancel()
	ch, err := openHubE2EEChannel(openCtx, context.WithoutCancel(openCtx), c, p.workerID)
	var opened workerCall
	if err == nil {
		opened = workerCall{workerID: p.workerID, ch: ch}
	}

	p.mu.Lock()
	abandoned := p.closed || p.opening != call
	if p.opening == call {
		p.opening = nil
	}
	if abandoned {
		call.w, call.err = workerCall{}, context.Canceled
	} else {
		if err == nil {
			p.w = &opened
		}
		call.w, call.err = opened, err
	}
	close(call.done)
	p.mu.Unlock()

	if abandoned && ch != nil {
		ch.Close()
	}
}

func (p *persistentWorkerChannel) reset(failed *tunnel.Channel) {
	p.mu.Lock()
	if p.w == nil || p.w.ch == nil || p.w.ch != failed {
		p.mu.Unlock()
		return
	}
	ch := p.w.ch
	p.w = nil
	p.mu.Unlock()
	ch.Close()
}

// Close closes any open hub E2EE channel held by p.
func (p *persistentWorkerChannel) Close() {
	p.mu.Lock()
	p.closed = true
	w := p.w
	p.w = nil
	opening := p.opening
	p.opening = nil
	p.mu.Unlock()
	if opening != nil {
		opening.cancel()
	}
	if w != nil && w.ch != nil {
		w.ch.Close()
	}
}

// Call invokes a read RPC over the shared channel, reconnecting once if a hub
// E2EE channel drops at the transport layer.
func (p *persistentWorkerChannel) Call(ctx context.Context, method string, in, out proto.Message) error {
	return p.call(ctx, method, in, out, channelCallPolicy{retries: true})
}

// CallOnce invokes a mutating RPC over the shared channel without automatic
// transport retry, so the caller retains ownership of retry disposition.
func (p *persistentWorkerChannel) CallOnce(ctx context.Context, method string, in, out proto.Message) error {
	return p.call(ctx, method, in, out, channelCallPolicy{})
}

// CallFor is Call for an RPC whose answer can take up to limit, such as one that
// waits for a command on the Worker.
func (p *persistentWorkerChannel) CallFor(ctx context.Context, limit time.Duration, method string, in, out proto.Message) error {
	return p.call(ctx, method, in, out, channelCallPolicy{retries: true, limit: limit})
}

// channelCallPolicy says how persistentWorkerChannel sends one call.
type channelCallPolicy struct {
	// retries sends the call once more after the channel dropped.
	retries bool
	// limit replaces defaultInnerRPCTimeout, and the call then takes the
	// untimed lane of the tab socket. 0 keeps both.
	limit time.Duration
}

func (p *persistentWorkerChannel) call(ctx context.Context, method string, in, out proto.Message, policy channelCallPolicy) error {
	for attempt := 0; ; attempt++ {
		w, err := p.open(ctx)
		if err != nil {
			return err
		}
		limit := defaultInnerRPCTimeout
		if policy.limit > 0 {
			limit = policy.limit
			untimedIPCLane(&w)
		}
		callCtx, cancel := context.WithTimeout(ctx, limit)
		err = w.Call(callCtx, method, in, out)
		cancel()
		if err == nil {
			return nil
		}
		if w.ch == nil || ctx.Err() != nil || !isChannelTransportError(err) {
			return err
		}
		p.reset(w.ch)
		if !policy.retries || attempt > 0 {
			return err
		}
	}
}

func isChannelTransportError(err error) bool {
	var coded *codedRPCError
	return errors.As(err, &coded) && coded.Code == stageRPCFailed
}

// channelReplyReader reads the queue and the transcript of agentID over a
// reusable persistentWorkerChannel.
func channelReplyReader(ch *persistentWorkerChannel, agentID string) replyReader {
	return buildReplyReader(ch.Call, agentID)
}

func buildReplyReader(call func(ctx context.Context, method string, in, out proto.Message) error, agentID string) replyReader {
	return replyReader{
		readQueue: func(ctx context.Context, inputID string) (*leapmuxv1.ListAgentInputQueueResponse, error) {
			var resp leapmuxv1.ListAgentInputQueueResponse
			if err := call(ctx, leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure,
				&leapmuxv1.ListAgentInputQueueRequest{AgentId: agentID, ReplyInputId: inputID}, &resp); err != nil {
				return nil, err
			}
			return &resp, nil
		},
		readRowsAfter: func(ctx context.Context, afterSeq int64, replyInputID string) ([]*leapmuxv1.AgentChatMessage, error) {
			list := func(req *leapmuxv1.ListAgentMessagesRequest) (*leapmuxv1.ListAgentMessagesResponse, error) {
				// A replacement can commit between reading a receipt and any page.
				req.AgentId, req.IncludeReplyText, req.HistoricalAttempt = agentID, true, true
				req.ReplyInputId = replyInputID
				var resp leapmuxv1.ListAgentMessagesResponse
				if err := call(ctx, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, req, &resp); err != nil {
					return nil, err
				}
				return &resp, nil
			}
			if replyInputID != "" {
				return pageExactInputReply(list)
			}
			return pageRowsAfter(afterSeq, list)
		},
		latestSeq: func(ctx context.Context) (int64, error) {
			var resp leapmuxv1.ListAgentMessagesResponse
			if err := call(ctx, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, &leapmuxv1.ListAgentMessagesRequest{
				AgentId: agentID, Anchor: leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_LATEST, Limit: 1,
			}, &resp); err != nil {
				return 0, err
			}
			return latestSeqOf(&resp), nil
		},
	}
}

func pageExactInputReply(list func(*leapmuxv1.ListAgentMessagesRequest) (*leapmuxv1.ListAgentMessagesResponse, error)) ([]*leapmuxv1.AgentChatMessage, error) {
	var rows []*leapmuxv1.AgentChatMessage
	var cursor int64
	var canonical *bool
	for {
		resp, err := list(&leapmuxv1.ListAgentMessagesRequest{
			Anchor: leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_OLDEST, ReplyCursor: cursor,
			ReplyCursorCanonical: canonical,
			Limit:                contracts.MessagePageLimit,
		})
		if err != nil {
			return nil, err
		}
		respCanonical := resp.GetReplyCanonical()
		if canonical != nil && !*canonical && respCanonical {
			// The turn became canonical between pages, so the Worker restarted
			// from canonical ordinal 0 instead of reusing the pre-publication seq.
			rows = nil
			cursor = 0
		}
		canonical = &respCanonical
		rows = append(rows, resp.GetMessages()...)
		if !resp.GetHasMore() {
			return rows, nil
		}
		next := resp.GetNextReplyCursor()
		if next <= cursor || len(resp.GetMessages()) == 0 {
			return nil, cli.Newf(cli.CodeInternal, "the Worker's exact reply page did not advance")
		}
		cursor = next
	}
}

// latestSeqOf is the seq of the agent's last row that a LATEST page states:
// its latest_seq, or the seq of its last row when the Worker could not read
// the tail, or 0 for an agent with no row. A baseline of 0 only makes the
// reads page from the oldest row, so a wrong guess costs time, not a reply.
func latestSeqOf(resp *leapmuxv1.ListAgentMessagesResponse) int64 {
	if resp.LatestSeq != nil {
		return resp.GetLatestSeq()
	}
	if n := len(resp.GetMessages()); n > 0 {
		return resp.GetMessages()[n-1].GetSeq()
	}
	return 0
}

// pageRowsAfter reads every row after afterSeq through list, one page at a
// time. A seq of 0 or less reads from the oldest row, because the Worker
// needs a positive cursor for the page after it. A page that does not move
// past its cursor ends the read, so a Worker that answers the same page
// again cannot loop it forever.
func pageRowsAfter(afterSeq int64, list func(*leapmuxv1.ListAgentMessagesRequest) (*leapmuxv1.ListAgentMessagesResponse, error)) ([]*leapmuxv1.AgentChatMessage, error) {
	var rows []*leapmuxv1.AgentChatMessage
	cursor := afterSeq
	for {
		req := &leapmuxv1.ListAgentMessagesRequest{Limit: contracts.MessagePageLimit}
		if cursor > 0 {
			req.Anchor, req.CursorSeq = leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_AFTER, cursor
		} else {
			req.Anchor = leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_OLDEST
		}
		resp, err := list(req)
		if err != nil {
			return nil, err
		}
		before := cursor
		for _, row := range resp.GetMessages() {
			if row.GetSeq() > cursor {
				rows = append(rows, row)
				cursor = row.GetSeq()
			}
		}
		if !resp.GetHasMore() || cursor <= before {
			return rows, nil
		}
	}
}

// judgeQueued judges a message that still waits in the queue.
func judgeQueued(state leapmuxv1.AgentActivityState, queue *leapmuxv1.AgentInputQueueSnapshot, item *leapmuxv1.QueuedAgentInput) (replyVerdict, error) {
	if failure := queuedInputDeliveryFailure(item); failure != nil {
		return replyVerdict{}, failure
	}
	// The user can continue the run any time later, or never. A message of the user itself continues it, so
	// that wait goes on.
	if runEnded(queue) && item.GetKind() == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE {
		return replyVerdict{}, cli.Newf(cli.CodeConflict, "%s", inputwait.RunEndedText).WithExitCode(cli.ExitWaitEnded)
	}
	verdict := replyVerdict{step: replyPending, message: messageQueued, paused: queue.GetPauseReason()}
	if state == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER {
		verdict.step = replyWaitingForUser
	}
	return verdict, nil
}

// judgeDelivered judges a message that left the queue. rows are the rows
// after the baseline.
//
// The Worker writes the message's row and marks the queue's turn active in
// one transaction, so "the row exists and no turn runs" proves that the
// message's turn ended. The published state then says whether the agent
// settled, because a background task can keep it working after its turn.
func judgeDelivered(state leapmuxv1.AgentActivityState, queue *leapmuxv1.AgentInputQueueSnapshot, rows []*leapmuxv1.AgentChatMessage, inputID string, all bool) (replyVerdict, error) {
	replies, found := repliesForInput(rows, inputID, all)
	if !found {
		return replyVerdict{}, cli.Newf(cli.CodeNotFound, "the message %s left the agent's input queue before the agent received it", inputID).
			WithHint("someone removed it from the queue in LeapMux").
			WithExitCode(cli.ExitWaitEnded)
	}
	verdict := replyVerdict{step: replyPending, message: messageDelivered, replies: replies}
	switch {
	case state == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER:
		verdict.step = replyWaitingForUser
	case queue.GetActiveTurn(), state == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING:
	default:
		verdict.step = replySettled
	}
	return verdict, nil
}

func repliesForInput(rows []*leapmuxv1.AgentChatMessage, inputID string, all bool) ([]string, bool) {
	at := slices.IndexFunc(rows, func(row *leapmuxv1.AgentChatMessage) bool { return row.GetId() == inputID })
	if at < 0 {
		return nil, false
	}
	return repliesAfter(rows[at+1:], all), true
}

// repliesAfter collects the reply text of the agent's own rows, until the
// next message that a user sent. A subagent's row has a parent span, and
// its text answers its parent, not the user. The user's answer to a prompt
// is no new message, so the turn goes on past it.
func repliesAfter(rows []*leapmuxv1.AgentChatMessage, all bool) []string {
	if next := slices.IndexFunc(rows, func(row *leapmuxv1.AgentChatMessage) bool {
		return row.GetParentSpanId() == "" && row.GetLandmarkKind() == leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE
	}); next >= 0 {
		rows = rows[:next]
	}
	return replyTexts(rows, all)
}

func replyTexts(rows []*leapmuxv1.AgentChatMessage, all bool) []string {
	replies := []string{}
	for _, row := range rows {
		if row.GetParentSpanId() != "" {
			continue
		}
		if row.GetSource() == leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT && row.ReplyText != nil {
			replies = append(replies, row.GetReplyText())
		}
	}
	if !all && len(replies) > 1 {
		return replies[len(replies)-1:]
	}
	return replies
}

// replyWaitSpec states one wait for the replies to a message.
type replyWaitSpec struct {
	agentID string
	inputID string
	// baseline is the agent's last seq before the send. The message's row
	// lands after it.
	baseline int64
	// acceptedSeq is the input sequence reported on an accepted retry.
	acceptedSeq int64
	all         bool
	// timeout ends the wait after this long. Zero waits without a limit.
	timeout time.Duration
	// onActivity, when non-nil, runs inside awaitReply for each activity event.
	onActivity func(activityEvent)
}

// replyWaitOutcome is how a wait for a reply ended.
type replyWaitOutcome int

const (
	// replyWaitSettled is an agent that settled after the message.
	replyWaitSettled replyWaitOutcome = iota + 1
	// replyWaitWaiting is an agent that waits for an answer.
	replyWaitWaiting
	// replyWaitTimedOut is a wait that its timeout ended.
	replyWaitTimedOut
	replyWaitInterrupted
	replyWaitFailed
	replyWaitUnproved
)

// waitOutcome is the outcome of a step that ends the wait because the turn of
// the message finished.
func (s replyStep) waitOutcome() (replyWaitOutcome, bool) {
	switch s {
	case replySettled:
		return replyWaitSettled, true
	case replyInterrupted:
		return replyWaitInterrupted, true
	case replyFailed:
		return replyWaitFailed, true
	case replyUnproved:
		return replyWaitUnproved, true
	default:
		return 0, false
	}
}

// replyEvaluator evaluates the message of one wait.
type replyEvaluator struct {
	reader replyReader
	spec   replyWaitSpec
	// notice says why the wait goes on: a paused queue.
	notice func(format string, args ...any)
	// noticed is the pause reason that the last notice stated.
	noticed leapmuxv1.AgentInputQueuePauseReason
	// delivered records a receipt even if a later transcript read is canceled.
	delivered bool
	// exactAcceptedSeq records the Worker's exact accepted_seq when InputReply
	// is observed so a timeout fetch can read exact partial replies once.
	exactAcceptedSeq int64
	// skippedReplies reports that the last pending evaluation intentionally
	// skipped paging the transcript, so a timeout fetches partial replies once.
	skippedReplies bool
	// evalOverride, when non-nil, replaces evaluate in tests to inject synthetic verdicts.
	evalOverride func(ctx context.Context, state leapmuxv1.AgentActivityState) (replyVerdict, error)
}

// evaluate reads the queue first, and the transcript only when the message
// left the queue. The other order could read the transcript before the
// Worker accepted the message, and the queue after it: the message would
// then be in neither.
func (e *replyEvaluator) evaluate(ctx context.Context, state leapmuxv1.AgentActivityState) (replyVerdict, error) {
	if e.evalOverride != nil {
		return e.evalOverride(ctx, state)
	}
	observation, err := e.reader.readQueue(ctx, e.spec.inputID)
	if err != nil {
		return replyVerdict{}, err
	}
	if next := observation.GetReplacedByAgentId(); next != "" {
		return replyVerdict{}, closedReplyAttempt(e.spec.agentID, next)
	}
	queue := observation.GetSnapshot()
	if exact := observation.GetInputReply(); exact != nil {
		verdict, err := e.evaluateExact(ctx, exact)
		verdict.activity = observation.GetActivityState()
		_, finished := verdict.step.waitOutcome()
		verdict.closing = finished && queue.GetActiveTurn() &&
			verdict.activity == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING
		return verdict, err
	}
	baseline := e.spec.baseline
	if accepted := observation.GetAcceptedSeq(); accepted > 0 {
		// Acceptance can commit after the Worker captured the queue snapshot.
		baseline = accepted - 1
	} else if item := findQueuedInput(queue, e.spec.inputID); item != nil {
		e.skippedReplies = false
		verdict, err := judgeQueued(state, queue, item)
		if err == nil && verdict.paused != e.noticed {
			e.noticed = verdict.paused
			if verdict.paused != leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED {
				e.notice("the input queue of agent %s is paused (%s); the message waits until it resumes", e.spec.agentID, enumToken(verdict.paused))
			}
		}
		return verdict, err
	}
	// Once delivery is confirmed in the transcript on the legacy path, skip
	// re-paging all rows on intermediate wake-ups while the turn is still running.
	if e.delivered && state != leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER &&
		(queue.GetActiveTurn() || state == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING) {
		e.skippedReplies = true
		return replyVerdict{step: replyPending, message: messageDelivered}, nil
	}
	e.skippedReplies = false
	rows, err := e.reader.readRowsAfter(ctx, baseline, "")
	if err != nil {
		return replyVerdict{}, err
	}
	verdict, err := judgeDelivered(state, queue, rows, e.spec.inputID, e.spec.all)
	if err == nil {
		e.delivered = true
	}
	return verdict, err
}

func (e *replyEvaluator) evaluateExact(ctx context.Context, reply *leapmuxv1.AgentInputTurnReply) (replyVerdict, error) {
	if reply.GetAcceptedSeq() <= 0 {
		return replyVerdict{}, cli.Newf(cli.CodeInternal, "the Worker returned an invalid input sequence")
	}
	e.delivered = true
	e.exactAcceptedSeq = reply.GetAcceptedSeq()
	outcome := reply.GetOutcome()
	verdict := replyVerdict{
		step: replyPending, message: messageDelivered, turnOutcome: outcome,
	}
	switch outcome {
	case leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNSPECIFIED:
		if reply.GetWaitingForUser() {
			verdict.step = replyWaitingForUser
		}
	case leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED:
		verdict.step = replySettled
	case leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED:
		verdict.step = replyInterrupted
	case leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED:
		verdict.step = replyFailed
	case leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED:
		verdict.step = replyUnproved
	default:
		return replyVerdict{}, cli.Newf(cli.CodeVersionMismatch, "the Worker returned an unknown input turn outcome")
	}
	if verdict.step == replyPending {
		e.skippedReplies = true
		return verdict, nil
	}
	e.skippedReplies = false
	rows, err := e.reader.readRowsAfter(ctx, reply.GetAcceptedSeq(), e.spec.inputID)
	if err != nil {
		return replyVerdict{}, err
	}
	verdict.replies = replyTexts(rows, e.spec.all)
	return verdict, nil
}

// fetchPartialReplies reads the latest partial replies once when a wait times
// out after skipping transcript reads during pending wake-ups.
func (e *replyEvaluator) fetchPartialReplies(parentCtx context.Context) []string {
	if !e.skippedReplies || e.reader.readRowsAfter == nil {
		return nil
	}
	fetchCtx, cancel := context.WithTimeout(parentCtx, 5*time.Second)
	defer cancel()
	if e.exactAcceptedSeq > 0 {
		rows, err := e.reader.readRowsAfter(fetchCtx, e.exactAcceptedSeq, e.spec.inputID)
		if err != nil {
			return nil
		}
		return replyTexts(rows, e.spec.all)
	}
	rows, err := e.reader.readRowsAfter(fetchCtx, e.spec.baseline, "")
	if err != nil {
		return nil
	}
	replies, _ := repliesForInput(rows, e.spec.inputID, e.spec.all)
	return replies
}

// awaitReply evaluates the message after each event of the agent until the
// agent settles after it, waits for the user, or the timeout passes. state
// is the agent's published state when the wait began.
func awaitReply(parentCtx context.Context, clock quartz.Clock, events <-chan activityEvent, evaluator *replyEvaluator, state leapmuxv1.AgentActivityState) (agentReplyResult, replyWaitOutcome, error) {
	spec := evaluator.spec
	waitCtx, stop := withClockTimeoutCause(parentCtx, clock, spec.timeout, replyWaitTimerTag, errAgentWaitExpired)
	defer stop()
	result := func(v replyVerdict) agentReplyResult {
		replies := v.replies
		if replies == nil {
			replies = []string{}
		}
		activity := state
		if _, finished := v.step.waitOutcome(); finished && v.activity != leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_UNSPECIFIED {
			// The published state still says "working" during the settle window.
			activity = v.activity
		}
		return agentReplyResult{
			ID: spec.agentID, InputID: spec.inputID, Message: v.message, State: agentStateToken(activity),
			TurnOutcome: enumToken(v.turnOutcome), Replies: replies,
		}
	}
	// closeGrace runs while the turn of a finished reply closes. The end of the
	// turn wakes the next evaluation. A turn that runs past the grace is a later one.
	var closeGrace *quartz.Timer
	var closeGraceEnd <-chan time.Time
	graceSpent := false
	defer func() {
		if closeGrace != nil {
			closeGrace.Stop(replyCloseGraceTag)
		}
	}()
	last := replyVerdict{message: messageQueued}
	if spec.acceptedSeq > 0 {
		last.message = messageDelivered
		evaluator.spec.baseline = spec.acceptedSeq - 1
	}
wait:
	for waitCtx.Err() == nil {
		verdict, err := evaluator.evaluate(waitCtx, state)
		if err != nil {
			if waitCtx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errAgentWaitExpired)) {
				break
			}
			return result(last), 0, err
		}
		last = verdict
		outcome, finished := verdict.step.waitOutcome()
		switch {
		case finished && verdict.closing && !graceSpent:
			if closeGrace == nil {
				closeGrace = clock.NewTimer(replyCloseGrace, replyCloseGraceTag)
				closeGraceEnd = closeGrace.C
			}
		case finished:
			return result(verdict), outcome, nil
		case verdict.step == replyWaitingForUser:
			// The Worker can report the prompt before its activity event arrives.
			state = leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER
			return result(verdict), replyWaitWaiting, nil
		case verdict.step == replyPending:
			// The next event of the agent wakes the next evaluation.
		default:
			return agentReplyResult{}, 0, cli.Newf(cli.CodeInternal, "unexpected reply evaluation step %d", verdict.step)
		}
		if waitCtx.Err() != nil {
			break
		}
		select {
		case <-waitCtx.Done():
			break wait
		case <-closeGraceEnd:
			graceSpent = true
		case ev := <-events:
			if waitCtx.Err() != nil {
				break wait
			}
			if spec.onActivity != nil {
				spec.onActivity(ev)
			}
			if finished && (ev.kind == activityFailed || ev.kind == activityClosed || ev.kind == activityReplaced) {
				return result(verdict), outcome, nil
			}
			switch ev.kind {
			case activityFailed:
				return agentReplyResult{}, 0, ev.err
			case activityClosed, activityReplaced:
				return result(last), 0, &replyAttemptClosed{replacementID: ev.replacementID,
					err: cli.Newf(cli.CodeNotFound, "agent %s closed before it settled after the message", spec.agentID).
						WithExitCode(cli.ExitWaitEnded)}
			case activityLevel, activityChange:
				state = ev.state
			case activityRequests:
				// A request alone cannot complete a wait for a specific reply.
				continue
			case activityTurnEnd, activityStatusChange, activityInputChanged:
				// Recheck the queue and transcript without changing the activity.
			}
		}
	}
	cause := context.Cause(waitCtx)
	if errors.Is(cause, errAgentWaitExpired) {
		if outcome, finished := last.step.waitOutcome(); finished {
			return result(last), outcome, nil
		}
		if evaluator.delivered {
			last.message = messageDelivered
		}
		if replies := evaluator.fetchPartialReplies(parentCtx); replies != nil {
			last.replies = replies
		}
		return result(last), replyWaitTimedOut, nil
	}
	return agentReplyResult{}, 0, cause
}

// replyCloseGrace limits how long a finished reply waits for the end of its turn.
const replyCloseGrace = time.Second

// replyCloseGraceTag identifies the grace timer to a test clock.
const replyCloseGraceTag = "agent-send-close-grace"

// replyWaitTimerTag identifies the timeout of a wait for a reply to a test
// clock.
const replyWaitTimerTag = "agent-send-wait-timeout"

// agentStateToken is the token of state, or "unknown" when the Worker states
// none.
func agentStateToken(state leapmuxv1.AgentActivityState) string {
	if token := enumToken(state); token != "" {
		return token
	}
	return agentStateUnknown
}

// awaitFirstLevel reads events until the first level of agentID: the
// state after the Worker registered the watch. A change before it is older
// than the level, so the level replaces it.
func awaitFirstLevel(ctx context.Context, events <-chan activityEvent, agentID string) (leapmuxv1.AgentActivityState, error) {
	for {
		select {
		case <-ctx.Done():
			return 0, context.Cause(ctx)
		case ev := <-events:
			switch ev.kind {
			case activityFailed:
				return 0, ev.err
			case activityClosed, activityReplaced:
				return 0, closedReplyAttempt(agentID, ev.replacementID)
			case activityLevel:
				return ev.state, nil
			case activityChange, activityTurnEnd, activityStatusChange, activityInputChanged, activityRequests:
				// The level read began after this event, so the level
				// replaces it.
			}
		}
	}
}

// sendDeliveryMode is the delivery that `agent send` asks for after the
// Worker queued the message.
type sendDeliveryMode int

const (
	// sendDeliveryNormal asks for nothing: the message waits for the end of the turn (--queue).
	sendDeliveryNormal sendDeliveryMode = iota
	// sendDeliverySteerOrQueue steers the message into the running turn. A message that the
	// turn cannot take stays in the queue, and that is a success (no delivery option).
	sendDeliverySteerOrQueue
	// sendDeliverySteer steers the message, and fails when the running turn cannot take it (--steer).
	sendDeliverySteer
	// sendDeliveryPreempt interrupts the running turn for the message (--preempt).
	sendDeliveryPreempt
)

// mustReachAgent reports whether the caller needs the agent to take the message now, so that the
// Worker refuses a message that only the user can bring to the agent.
func (m sendDeliveryMode) mustReachAgent() bool {
	return m == sendDeliverySteer || m == sendDeliveryPreempt
}

// asksFor reports whether the mode asks the Worker to deliver item earlier than its queue does.
// Without an option, a message that the agent gets now needs no steer.
func (m sendDeliveryMode) asksFor(item *leapmuxv1.QueuedAgentInput) bool {
	switch m {
	case sendDeliverySteerOrQueue:
		return item != nil && !agentTakesNow(item)
	case sendDeliverySteer, sendDeliveryPreempt:
		return item != nil
	default:
		return false
	}
}

// deliveredInput is what a steer or a preemption knows about its input at the end.
type deliveredInput struct {
	// queue is the last snapshot that the Worker answered.
	queue *leapmuxv1.AgentInputQueueSnapshot
	// accepted: the agent has the input, so the queue does not hold it any more.
	accepted bool
	// comesNext: the Worker interrupts the turn, or it waits for the end of a
	// compaction, and the agent reads the input next. The caller asked for this, so
	// a hint that the input waits for the turn would only confuse.
	comesNext bool
}

// deliverQueuedInput applies mode to the input inputID, which the Worker that
// call reaches queued for the agent agentID: it asks that Worker to steer the
// input into the running turn, or to preempt that turn for the input.
//
// The Worker drains its queue independently. After a refusal, read the state of
// this input to distinguish acceptance or normal queueing from a missed steer
// or preemption. An input absent from the queue requires an acceptance receipt.
// With sendDeliverySteerOrQueue, an input that the running turn holds back is a
// success, and the result carries the queue that says why it waits.
//
// notice reports a preemption that waits for a compaction (see
// noticeCompactionWait).
//
// After a success, the result says what the Worker answered last about the input.
func deliverQueuedInput(call workerCaller, agentID, inputID string, mode sendDeliveryMode, notice func(format string, args ...any)) (deliveredInput, error) {
	var snapshot *leapmuxv1.AgentInputQueueSnapshot
	var interruptRequested bool
	var err error
	heldBack := func(cause error) (deliveredInput, error) {
		if mode == sendDeliverySteerOrQueue {
			return deliveredInput{queue: snapshot}, nil
		}
		return deliveredInput{}, &heldBackInputError{err: cause, agentID: agentID}
	}
	switch mode {
	case sendDeliverySteer, sendDeliverySteerOrQueue:
		var response leapmuxv1.SteerQueuedAgentInputResponse
		err = call(leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure,
			&leapmuxv1.SteerQueuedAgentInputRequest{AgentId: agentID, InputId: inputID}, &response)
		snapshot = response.GetSnapshot()
	case sendDeliveryPreempt:
		var response leapmuxv1.PreemptQueuedAgentInputResponse
		err = call(leapmuxv1connect.WorkerAgentInputServicePreemptQueuedAgentInputProcedure,
			&leapmuxv1.PreemptQueuedAgentInputRequest{AgentId: agentID, InputId: inputID}, &response)
		snapshot = response.GetSnapshot()
		interruptRequested = response.GetInterruptRequested()
	default:
		return deliveredInput{}, nil
	}
	if err == nil {
		item := findQueuedInput(snapshot, inputID)
		if failure := queuedInputDeliveryFailure(item); failure != nil {
			return deliveredInput{}, failure
		}
		if noticeCompactionWait(notice, agentID, item) {
			return deliveredInput{queue: snapshot, comesNext: true}, nil
		}
		if item.GetState() == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED && snapshot.GetActiveTurn() && !interruptRequested {
			return heldBack(cli.Newf(cli.CodeConflict, "the running turn did not take the message"))
		}
		// A steer reserves its input until the Worker accepts it or records its
		// queue state. During a preemption, the user can still remove a queued input.
		if item != nil || mode != sendDeliveryPreempt {
			return deliveredInput{queue: snapshot, accepted: item == nil, comesNext: interruptRequested}, nil
		}
		err = &unknownInputDeliveryError{error: cli.Newf(cli.CodeConflict, "the Worker could not confirm that the preempted input was accepted")}
	} else if code := connect.CodeOf(err); code != connect.CodeFailedPrecondition && code != connect.CodeNotFound {
		// NotFound states that the input left the queue before the request
		// reached it. The drain may have accepted it, so the receipt below
		// decides.
		return deliveredInput{}, err
	}
	var queue leapmuxv1.ListAgentInputQueueResponse
	if readErr := call(leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure,
		&leapmuxv1.ListAgentInputQueueRequest{AgentId: agentID, ReplyInputId: inputID}, &queue); readErr != nil {
		if mode == sendDeliverySteerOrQueue {
			// The refusal is no failure for this caller. The unknown state of the input is one.
			return deliveredInput{}, readErr
		}
		return deliveredInput{}, err
	}
	if queue.GetAcceptedSeq() > 0 {
		return deliveredInput{queue: queue.GetSnapshot(), accepted: true}, nil
	}
	snapshot = queue.GetSnapshot()
	item := findQueuedInput(snapshot, inputID)
	if successor := queue.GetReplacedByAgentId(); successor != "" || item == nil {
		return deliveredInput{}, &unknownInputDeliveryError{error: err, replacementID: successor}
	}
	if failure := queuedInputDeliveryFailure(item); failure != nil {
		return deliveredInput{}, failure
	}
	switch item.GetState() {
	case leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO:
		return deliveredInput{queue: snapshot}, nil
	case leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED:
		if !snapshot.GetActiveTurn() || interruptRequested {
			return deliveredInput{queue: snapshot, comesNext: interruptRequested}, nil
		}
		return heldBack(err)
	default:
		return deliveredInput{}, err
	}
}

// printerNotice writes a notice of the command. The notice goes to stderr, and a
// failed write changes no result.
func printerNotice(inv *cli.Invocation) func(format string, args ...any) {
	return func(format string, args ...any) { _ = inv.Printer.Notice(format, args...) }
}

// noticeCompactionWait says why the agent does not read a preempted input yet,
// when its preemption waits for the end of a compaction. It reports whether the
// preemption waits. A preemption never interrupts a compaction, so the wait can
// take as long as a model request, and nothing else in the output explains it.
func noticeCompactionWait(notice func(format string, args ...any), agentID string, item *leapmuxv1.QueuedAgentInput) bool {
	if !item.GetPreemptsAfterCompaction() {
		return false
	}
	notice("agent %s compacts its context now; it reads the message next, after the compaction", agentID)
	return true
}

func findQueuedInput(queue *leapmuxv1.AgentInputQueueSnapshot, inputID string) *leapmuxv1.QueuedAgentInput {
	for _, item := range queue.GetItems() {
		if item.GetId() == inputID {
			return item
		}
	}
	return nil
}

// queuedInputDeliveryFailure reports a recorded failure even when the Worker
// successfully returned the RPC that attempted delivery.
func queuedInputDeliveryFailure(item *leapmuxv1.QueuedAgentInput) error {
	switch item.GetState() {
	case leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED:
		return &recordedQueuedInputFailure{cli.Newf(cli.CodeInternal, "the agent did not receive the message: %s", item.GetError()).
			WithHint("the message stays in the agent's input queue: retry or remove it in LeapMux")}
	case leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN:
		return &recordedQueuedInputFailure{&unknownInputDeliveryError{error: cli.Newf(cli.CodeConflict, "the Worker could not confirm delivery: %s", item.GetError()).
			WithHint("inspect the input queue before retrying because the agent may have already received the message")}}
	default:
		return nil
	}
}

type recordedQueuedInputFailure struct{ error }

func (e *recordedQueuedInputFailure) Unwrap() error { return e.error }

type unknownInputDeliveryError struct {
	error
	replacementID string
}

func (e *unknownInputDeliveryError) Unwrap() error { return e.error }

// heldBackInputError is a steer or a preemption that the Worker refused while
// a running turn holds the input back. Its hint states that the message stays
// in the queue, so that the caller does not send the message a second time.
type heldBackInputError struct {
	err     error
	agentID string
}

var _ cli.HintProvider = (*heldBackInputError)(nil)

func (e *heldBackInputError) Error() string { return e.err.Error() }
func (e *heldBackInputError) Unwrap() error { return e.err }
func (e *heldBackInputError) CLIHints() []string {
	return []string{fmt.Sprintf("the message stays in the queue of agent %s until the queue can deliver it", e.agentID)}
}

// replyAttemptClosed carries the replacement that the activity feed reported.
type replyAttemptClosed struct {
	replacementID string
	err           *cli.Error
}

func (e *replyAttemptClosed) Error() string { return e.err.Error() }
func (e *replyAttemptClosed) Unwrap() error { return e.err }

func closedReplyAttempt(agentID, replacementID string) *replyAttemptClosed {
	return &replyAttemptClosed{replacementID: replacementID, err: cli.Newf(cli.CodeNotFound, "agent %s is closed", agentID)}
}

// replyWaitSession shares a Worker channel and a deadline across every turn
// and replacement. The activity feed stays open while the attempt stays live.
type replyWaitSession struct {
	target              tabTarget
	timeout             time.Duration
	deadline            time.Time
	seen                map[string]bool
	ch                  *persistentWorkerChannel
	stopFeed            func()
	events              chan activityEvent
	state               leapmuxv1.AgentActivityState
	feedErr             error
	replacementObserved bool
}

func (ws *replyWaitSession) watch(ctx context.Context, s *session) error {
	if ws.stopFeed != nil {
		return ws.drainEvents()
	}
	if err := refuseSelfWait(ws.target); err != nil {
		return err
	}
	source := workerActivitySource(s.c, ws.target.WorkerID)
	source.reportReplacementOnly = true
	ws.events = make(chan activityEvent, 16)
	ws.stopFeed = startActivityFeed(s.ctx, source, []string{ws.target.ID}, ws.events)
	ws.state, ws.feedErr = awaitFirstLevel(ctx, ws.events, ws.target.ID)
	return ws.feedErr
}

func (ws *replyWaitSession) Close() {
	if ws.stopFeed != nil {
		ws.stopFeed()
	}
	ws.ch.Close()
}

func (ws *replyWaitSession) switchAttempt(id string) error {
	ws.replacementObserved = true
	if err := rememberReplyAttempt(ws.seen, id); err != nil {
		return err
	}
	if ws.stopFeed != nil {
		ws.stopFeed()
		ws.stopFeed = nil
	}
	ws.target.ID = id
	ws.feedErr = nil
	ws.state = 0
	return nil
}

func (ws *replyWaitSession) observe(ev activityEvent) {
	switch ev.kind {
	case activityFailed:
		ws.feedErr = ev.err
	case activityClosed, activityReplaced:
		ws.feedErr = closedReplyAttempt(ws.target.ID, ev.replacementID)
	case activityLevel, activityChange:
		ws.state = ev.state
	case activityTurnEnd, activityStatusChange, activityInputChanged, activityRequests:
	}
}

// drainEvents updates the activity state and preserves the destination of a
// replacement that arrived while the command was between waits.
func (ws *replyWaitSession) drainEvents() error {
	for ws.feedErr == nil {
		select {
		case ev := <-ws.events:
			ws.observe(ev)
		default:
			return nil
		}
	}
	return ws.feedErr
}

func (ws *replyWaitSession) reportedReplacement(err error) string {
	if closed, ok := errors.AsType[*replyAttemptClosed](err); ok && closed.replacementID != "" {
		return closed.replacementID
	}
	if closed, ok := errors.AsType[*replyAttemptClosed](ws.drainEvents()); ok && closed.replacementID != "" {
		return closed.replacementID
	}
	if delivery, ok := errors.AsType[*unknownInputDeliveryError](err); ok {
		return delivery.replacementID
	}
	return ""
}

func (ws *replyWaitSession) locateReplacement(ctx context.Context, s *session) (string, error) {
	lookupCtx, cancel := rpcDeadline(ctx)
	defer cancel()
	return locatedReplacement(lookupCtx, resolveDeps(s.c).LocateTab, ws.target.WorkerID, ws.target.ID)
}

func (ws *replyWaitSession) watchLiveAttempt(ctx context.Context, s *session) error {
	for {
		err := ws.watch(ctx, s)
		if err == nil || cli.FromError(err).Code != cli.CodeNotFound {
			return err
		}
		next := ws.reportedReplacement(err)
		if next == "" {
			var lookupErr error
			next, lookupErr = ws.locateReplacement(ctx, s)
			if lookupErr != nil {
				return lookupErr
			}
			if next == "" {
				return err
			}
		}
		if err := ws.switchAttempt(next); err != nil {
			return err
		}
	}
}

func (ws *replyWaitSession) waitContext(parent context.Context) (context.Context, context.CancelFunc) {
	if ws.deadline.IsZero() {
		return parent, func() {}
	}
	return context.WithDeadlineCause(parent, ws.deadline, errAgentWaitExpired)
}

func replyWaitError(ctx context.Context, err error) error {
	if isContextCancelError(ctx, err) {
		return context.Cause(ctx)
	}
	return err
}

// sendAndWaitOne scopes a schema correction to the attempt that receives it.
func (ws *replyWaitSession) sendAndWaitOne(s *session, req sendAndWaitRequest, correctionRequestID string) (agentReplyResult, replyWaitOutcome, retryStage, error) {
	ctx, cancel := ws.waitContext(s.ctx)
	defer cancel()
	if err := ws.watchLiveAttempt(ctx, s); err != nil {
		return agentReplyResult{}, 0, retryStageBeforeSend, replyWaitError(ctx, err)
	}
	agentID := ws.target.ID
	exactAttempt := req.exactAttempt
	if exactAttempt && agentID != req.target.ID {
		return agentReplyResult{statusAgentID: req.target.ID}, 0, retryStageBeforeSend, sendAttemptReplaced(req.target.ID)
	}
	inputID, statusAgentID := req.inputID, req.target.ID
	if correctionRequestID != "" {
		inputID = requestScopedID(correctionRequestID, requestScopeAgentSend, agentID)
		statusAgentID = agentID
	}
	waiting := ws.state == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER
	if waiting && !s.inv.Changed("request-id") {
		return agentReplyResult{}, 0, retryStageBeforeSend, newInputWhileWaiting(s, agentID)
	}
	reader := channelReplyReader(ws.ch, agentID)
	baseline, err := reader.latestSeq(ctx)
	if err != nil {
		return agentReplyResult{}, 0, retryStageBeforeSend, replyWaitError(ctx, err)
	}
	request := req.message.request(agentID, inputID)
	request.RequireExisting, request.MustReachAgent, request.ExactAttempt = waiting, true, exactAttempt
	var ack leapmuxv1.EnqueueAgentInputResponse
	sendErr := ws.ch.CallOnce(ctx, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, request, &ack)
	stage := retryStageDuringSend
	if ws.timeout > 0 && ws.deadline.IsZero() {
		// The wait budget starts when the Worker answers the first enqueue.
		ws.deadline = time.Now().Add(ws.timeout)
		var cancelWait context.CancelFunc
		ctx, cancelWait = ws.waitContext(s.ctx)
		defer cancelWait()
	}
	if sendErr == nil {
		if ack.GetExistingInputMissing() {
			return agentReplyResult{}, 0, retryStageBeforeSend, newInputWhileWaiting(s, agentID)
		}
		if ack.GetAcceptedSeq() <= 0 && !queueHolds(ack.GetSnapshot(), inputID) {
			removed := cli.Newf(cli.CodeNotFound, "someone removed the message %s from the input queue of agent %s before the agent received it, so this retry queued nothing", inputID, agentID).
				WithExitCode(cli.ExitWaitEnded)
			if !s.ephemeral {
				removed = removed.WithHint("send the message again with a new --request-id")
			}
			return agentReplyResult{}, 0, retryStageDuringWait, removed
		}
		stage = retryStageDuringWait
		if ack.GetAcceptedSeq() <= 0 && req.delivery.asksFor(findQueuedInput(ack.GetSnapshot(), inputID)) {
			call := func(method string, in, out proto.Message) error { return ws.ch.CallOnce(ctx, method, in, out) }
			_, sendErr = deliverQueuedInput(call, agentID, inputID, req.delivery, printerNotice(s.inv))
		}
	}

	spec := replyWaitSpec{
		agentID: agentID, inputID: inputID, baseline: baseline, all: req.all, acceptedSeq: ack.GetAcceptedSeq(),
	}
	var result agentReplyResult
	var outcome replyWaitOutcome
	err = sendErr
	if err == nil {
		result, outcome, err = ws.awaitInput(s, spec)
	}
	enqueueUncertain := stage == retryStageDuringSend && ambiguousEnqueueReply(sendErr)
	if err != nil && (enqueueUncertain || stage == retryStageDuringWait || cli.FromError(err).Code == cli.CodeNotFound) {
		var recovered bool
		result, outcome, recovered, err = ws.followInput(ctx, s, req, spec, result, err, enqueueUncertain)
		if recovered {
			stage = retryStageDuringWait
		}
	}
	result.statusAgentID = statusAgentID
	return result, outcome, stage, err
}

func (ws *replyWaitSession) awaitInput(s *session, spec replyWaitSpec) (agentReplyResult, replyWaitOutcome, error) {
	if !ws.deadline.IsZero() {
		spec.timeout = time.Until(ws.deadline)
		if spec.timeout <= 0 {
			return pendingReply(spec, ws.state), replyWaitTimedOut, nil
		}
	}
	spin := cli.StartSpinner(s.inv.Printer, fmt.Sprintf("waiting for agent %s (%s)", cli.ShortID(spec.agentID), agentStateToken(ws.state)))
	defer spin.Stop()
	spec.onActivity = func(ev activityEvent) {
		ws.observe(ev)
		if ev.kind == activityLevel || ev.kind == activityChange {
			spin.Update(fmt.Sprintf("waiting for agent %s (%s)", cli.ShortID(spec.agentID), agentStateToken(ev.state)))
		}
	}
	evaluator := &replyEvaluator{
		reader: channelReplyReader(ws.ch, spec.agentID),
		spec:   spec,
		notice: func(format string, args ...any) {
			spin.Stop()
			_ = s.inv.Printer.Notice(format, args...)
		},
	}
	return awaitReply(s.ctx, quartz.NewReal(), ws.events, evaluator, ws.state)
}

func pendingReply(spec replyWaitSpec, state leapmuxv1.AgentActivityState) agentReplyResult {
	message := messageQueued
	if spec.acceptedSeq > 0 {
		message = messageDelivered
	}
	return agentReplyResult{ID: spec.agentID, InputID: spec.inputID, Message: message, State: agentStateToken(state), Replies: []string{}}
}

// followInput checks the old attempt's receipt before rebinding to a
// successor. An accepted input belongs to the attempt that accepted it.
func (ws *replyWaitSession) followInput(ctx context.Context, s *session, req sendAndWaitRequest, spec replyWaitSpec, result agentReplyResult, waitErr error, enqueueUncertain bool) (agentReplyResult, replyWaitOutcome, bool, error) {
	receiptKnown := result.ID != ""
	for {
		reported := ws.reportedReplacement(waitErr)
		if !enqueueUncertain && reported == "" && cli.FromError(waitErr).Code != cli.CodeNotFound {
			break
		}
		receipt, err := readInputReceiptChain(ctx, ws.ch.Call, spec.agentID, spec.inputID, func(current attemptInputReceipt) (string, error) {
			if next := ws.reportedReplacement(waitErr); next != "" {
				return next, nil
			}
			if enqueueUncertain && current.provesAdmission(spec.inputID) && ws.feedErr == nil {
				return "", nil
			}
			return ws.locateReplacement(ctx, s)
		})
		ws.replacementObserved = ws.replacementObserved || reported != "" || receipt.changedAttempt(spec.agentID)
		if err != nil && !enqueueUncertain {
			waitErr = err
			break
		}

		next := receipt.replacementID
		if next == "" && receipt.agentID != spec.agentID {
			next = receipt.agentID
		}
		if enqueueUncertain {
			// A redirect can precede the queue transfer. Admission needs its
			// own evidence, and a failed lookup leaves the original error intact.
			admitted, deliveryErr := receipt.confirmEnqueue(spec.inputID, req.explicitRequestID, req.delivery)
			if !admitted {
				break
			}
			if deliveryErr != nil {
				return pendingReply(spec, ws.state), 0, true, deliveryErr
			}
			receiptKnown, enqueueUncertain = true, false
			if next == "" {
				spec.acceptedSeq = inputAcceptedSeq(receipt.observation)
				result = pendingReply(spec, ws.state)
				if ws.feedErr != nil {
					return result, 0, true, ws.feedErr
				}
				reply, outcome, err := ws.awaitInput(s, spec)
				if err == nil {
					return reply, outcome, true, nil
				}
				result, waitErr = reply, err
				continue
			}
		}
		if next == "" {
			break
		}
		if err := ws.switchAttempt(next); err != nil {
			waitErr = err
			break
		}
		if accepted := inputAcceptedSeq(receipt.observation); receipt.agentID != next && accepted > 0 {
			spec.agentID, spec.acceptedSeq = receipt.agentID, accepted
			historical := buildReplyReader(ws.ch.Call, spec.agentID)
			result = pendingReply(spec, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_UNSPECIFIED)
			result.State = agentStateClosed
			receiptKnown = true
			replies, err := historicalReplies(ctx, historical, spec, receipt.observation.GetInputReply() != nil)
			if err != nil {
				waitErr = err
				break
			}
			result.Replies = replies
			if len(replies) == 0 {
				return result, 0, true, cli.Newf(cli.CodeNotFound, "agent %s ended its attempt without a reply", spec.agentID).WithExitCode(cli.ExitWaitEnded)
			}
			return result, replyWaitSettled, true, nil
		}
		spec.agentID, spec.baseline, spec.acceptedSeq = next, 0, 0
		if receiptKnown {
			result = pendingReply(spec, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_UNSPECIFIED)
		}
		if waitErr = ws.watch(ctx, s); waitErr != nil {
			continue
		}
		if receipt.agentID != next || !receipt.provesAdmission(spec.inputID) {
			// The queue transfer can commit while the successor watch starts.
			observation, err := channelReplyReader(ws.ch, next).readQueue(ctx, spec.inputID)
			if err != nil {
				waitErr = err
				continue
			}
			receipt = attemptInputReceipt{agentID: next, observation: observation}
		}
		if !receipt.provesAdmission(spec.inputID) {
			waitErr = cli.Newf(cli.CodeNotFound, "the input was not delivered before the previous attempt ended").WithExitCode(cli.ExitWaitEnded)
			continue
		}
		spec.acceptedSeq = inputAcceptedSeq(receipt.observation)
		receiptKnown = true
		result = pendingReply(spec, ws.state)
		reply, outcome, err := ws.awaitInput(s, spec)
		if err == nil {
			return reply, outcome, true, nil
		}
		result, waitErr = reply, err
	}
	if receiptKnown && errors.Is(replyWaitError(ctx, waitErr), errAgentWaitExpired) {
		if result.ID == "" {
			result = pendingReply(spec, ws.state)
		}
		return result, replyWaitTimedOut, true, nil
	}
	return result, 0, receiptKnown, waitErr
}

type attemptInputReceipt struct {
	agentID       string
	replacementID string
	observation   *leapmuxv1.ListAgentInputQueueResponse
}

// confirmEnqueue interprets a receipt when the enqueue response was lost.
// A caller can reuse an explicit key with different content. The receipt
// gives the input ID and state, so only a fresh key can prove this send.
//
// A strict delivery that the command did not request yet is an error. The
// caller still requests a steer for sendDeliverySteerOrQueue.
func (r attemptInputReceipt) confirmEnqueue(inputID string, explicit bool, delivery sendDeliveryMode) (bool, error) {
	if explicit || !r.provesAdmission(inputID) {
		return false, nil
	}
	if !delivery.mustReachAgent() || inputAcceptedSeq(r.observation) > 0 {
		return true, nil
	}
	flag := "--steer"
	if delivery == sendDeliveryPreempt {
		flag = "--preempt"
	}
	return true, cli.Newf(cli.CodeUnavailable, "the message is queued. The command stopped before requesting %s", flag)
}

func (r attemptInputReceipt) changedAttempt(original string) bool {
	return r.replacementID != "" || r.agentID != original
}

func (r attemptInputReceipt) provesAdmission(inputID string) bool {
	return inputAcceptedSeq(r.observation) > 0 || queueHolds(r.observation.GetSnapshot(), inputID)
}

// readInputReceiptChain follows the Worker's immediate replacement links.
// An accepted input retains its exact attempt even after later replacements.
func readInputReceiptChain(
	ctx context.Context,
	call func(context.Context, string, proto.Message, proto.Message) error,
	agentID, inputID string,
	locateLive func(attemptInputReceipt) (string, error),
) (attemptInputReceipt, error) {
	seen := make(map[string]bool)
	for {
		if err := rememberReplyAttempt(seen, agentID); err != nil {
			return attemptInputReceipt{agentID: agentID}, err
		}
		observation, err := buildReplyReader(call, agentID).readQueue(ctx, inputID)
		if err != nil {
			return attemptInputReceipt{agentID: agentID}, err
		}
		receipt := attemptInputReceipt{agentID: agentID, observation: observation, replacementID: observation.GetReplacedByAgentId()}
		if receipt.replacementID == "" && locateLive != nil {
			// The Hub can report a newer live attempt than the Worker has linked
			// locally. Read every available immediate link before using that hint.
			next, err := locateLive(receipt)
			if err != nil {
				return receipt, err
			}
			if !seen[next] {
				receipt.replacementID = next
			}
			locateLive = nil
		}
		if receipt.replacementID == "" || inputAcceptedSeq(observation) > 0 {
			return receipt, nil
		}
		agentID = receipt.replacementID
	}
}

func rememberReplyAttempt(seen map[string]bool, agentID string) error {
	if seen[agentID] {
		return cli.Newf(cli.CodeInternal, "the agent replacement chain returns to attempt %s", agentID)
	}
	seen[agentID] = true
	return nil
}

func inputAcceptedSeq(receipt *leapmuxv1.ListAgentInputQueueResponse) int64 {
	return max(receipt.GetAcceptedSeq(), receipt.GetInputReply().GetAcceptedSeq())
}

func historicalReplies(ctx context.Context, reader replyReader, spec replyWaitSpec, exact bool) ([]string, error) {
	if exact {
		rows, err := reader.readRowsAfter(ctx, spec.acceptedSeq, spec.inputID)
		if err != nil {
			return nil, err
		}
		return replyTexts(rows, spec.all), nil
	}
	rows, err := reader.readRowsAfter(ctx, spec.acceptedSeq-1, "")
	if err != nil {
		return nil, err
	}
	replies, _ := repliesForInput(rows, spec.inputID, spec.all)
	return replies, nil
}

type sendAndWaitRequest struct {
	target            tabTarget
	message           userMessage
	requestID         string
	explicitRequestID bool
	inputID           string
	delivery          sendDeliveryMode
	exactAttempt      bool
	all               bool
	timeout           time.Duration
	schema            *outputSchemaSpec
}

// sendAndWait sends a message to the agent t and waits until the agent
// settles after it, as `agent send --wait` does:
//
//  1. Watch the agent, and read its state once the Worker registered the
//     watch, so no later change is lost.
//  2. Refuse new input to an agent that waits for an answer. An explicit
//     request ID can still match an input the Worker already recorded.
//  3. Read the last seq, send the message, and evaluate it after each event
//     of the agent.
//
// A run that repeats a request (--request-id) can find that the Worker
// already holds the message. When the message left the queue before this
// run, the Worker returns the sequence of the accepted row. The wait reads
// the replies after that row. If someone removed the message from the queue,
// the Worker queues
// nothing for the repeat, and the transcript holds no row of the message. The
// run then fails as the first run fails when someone removes the message
// while it waits: with not_found, and exit status 6.
func sendAndWait(s *session, req sendAndWaitRequest) (agentReplyResult, replyWaitOutcome, retryStage, error) {
	ws := &replyWaitSession{
		target:  req.target,
		timeout: req.timeout,
		seen:    map[string]bool{req.target.ID: true},
		ch:      newPersistentWorkerChannel(s.c, req.target.WorkerID),
	}
	defer ws.Close()
	var result agentReplyResult
	var outcome replyWaitOutcome
	var stage retryStage
	var err error
	if req.schema != nil {
		result, outcome, stage, err = sendAndWaitWithSchema(s, ws, req)
	} else {
		result, outcome, stage, err = ws.sendAndWaitOne(s, req, "")
	}
	result.replacementObserved = ws.replacementObserved
	return result, outcome, stage, err
}

// newInputWhileWaiting refuses a new message to agentID while the agent waits
// for an answer to a permission prompt. The hint gives the command that lists
// the prompt. A session whose temporary Hub closes when the command exits adds
// no hint, because no later command reaches that agent.
func newInputWhileWaiting(s *session, agentID string) error {
	refusal := cli.Newf(cli.CodeAgentWaiting, "agent %s waits for an answer to a permission prompt, so the message would wait behind it", agentID)
	if s.ephemeral {
		return refusal
	}
	return refusal.WithHint("list the prompt with \"leapmux agent requests %s\", answer it, then send the message again", agentID)
}

// enqueueAgentInput sends one EnqueueAgentInput request for the agent t,
// and returns the Worker acknowledgment.
func enqueueAgentInput(ctx context.Context, c control.Peer, t tabTarget, request *leapmuxv1.EnqueueAgentInputRequest) (*leapmuxv1.EnqueueAgentInputResponse, error) {
	ctx, cancel := rpcDeadline(ctx)
	defer cancel()
	var resp leapmuxv1.EnqueueAgentInputResponse
	if err := callInnerRPC(ctx, c, t.WorkerID, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, request, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// queueHolds reports whether queue holds the input inputID.
func queueHolds(queue *leapmuxv1.AgentInputQueueSnapshot, inputID string) bool {
	return findQueuedInput(queue, inputID) != nil
}

// agentReplyEnded reports a wait for a reply that did not end with a settled
// agent: it prints the result, says why on stderr, and returns exit status 6.
// `agent send` reaches its agent again through the caller's own environment,
// so its recovery commands take no route.
func agentReplyEnded(p *cli.Printer, result agentReplyResult, outcome replyWaitOutcome, timeout time.Duration) error {
	return renderAgentReplyEnded(p, result, outcome, timeout, func(r agentReplyResult) any { return r }, func(command string) string { return command })
}

// agentLaunchReplyEnded is agentReplyEnded for `agent open/fork --wait`,
// wrapping the printed result in agentLaunchReplyResult so `-q` outputs the
// created agent ID and JSON includes the confirmed parent and attention mode.
// A session whose temporary Hub closes when the command exits gives no recovery
// command, so the notice says why.
func agentLaunchReplyEnded(p *cli.Printer, result agentReplyResult, tab openedTab, outcome replyWaitOutcome, timeout time.Duration, receipt agentLaunchReceipt) error {
	err := renderAgentReplyEnded(p, result, outcome, timeout, func(r agentReplyResult) any {
		return tab.launchReply(r)
	}, receipt.routeCommand)
	if receipt.ephemeral {
		_ = p.Notice("%s", launchRouteEnded)
	}
	return err
}

// renderAgentReplyEnded prints the result of a wait that did not settle and
// returns exit status 6. routeCommand renders a recovery command for the
// transport that sent the message, and returns an empty string when no route
// survives the command. Such a wait prints no recovery command.
func renderAgentReplyEnded(
	p *cli.Printer,
	result agentReplyResult,
	outcome replyWaitOutcome,
	timeout time.Duration,
	wrap func(agentReplyResult) any,
	routeCommand func(string) string,
) error {
	disp := dispositionInProgress
	switch outcome {
	case replyWaitSettled, replyWaitWaiting, replyWaitTimedOut:
		disp = dispositionInProgress
	case replyWaitInterrupted:
		disp = "interrupted"
	case replyWaitFailed:
		disp = "failed"
	case replyWaitUnproved:
		disp = dispositionOutcomeUnknown
	}
	queryRequestID := result.RequestID
	if result.statusRequestID != "" {
		queryRequestID = result.statusRequestID
	}
	statusCommand := ""
	if queryRequestID != "" {
		statusAgentID := result.statusAgentID
		if statusAgentID == "" {
			statusAgentID = result.ID
		}
		statusCommand = routeCommand(buildAgentRequestStatusCmd(statusAgentID, queryRequestID))
		result.Receipt = &cli.RetryReceipt{
			RequestID:    queryRequestID,
			Disposition:  disp,
			QueryCommand: statusCommand,
		}
	}
	if err := p.Result(wrap(result)); err != nil {
		return err
	}
	switch {
	case outcome == replyWaitWaiting:
		if command := routeCommand("leapmux agent requests " + result.ID); command != "" {
			_ = p.Notice("agent %s waits for an answer to a permission prompt; list it with %q", result.ID, command)
		} else {
			_ = p.Notice("agent %s waits for an answer to a permission prompt", result.ID)
		}
	case outcome == replyWaitInterrupted:
		_ = p.Notice("the turn for input %s was interrupted", result.InputID)
	case outcome == replyWaitFailed:
		_ = p.Notice("the turn for input %s failed", result.InputID)
	case outcome == replyWaitUnproved:
		_ = p.Notice("the Worker could not prove the outcome of the turn for input %s", result.InputID)
	case result.Message == messageQueued:
		_ = p.Notice("the wait ended after %s. The last queue snapshot for agent %s still held the message", timeout, result.ID)
	default:
		_ = p.Notice("the wait ended after %s. Agent %s received the message and the CLI did not observe it settle", timeout, result.ID)
	}
	if queryRequestID != "" {
		_ = p.Notice("disposition: %s (request_id: %s)", disp, queryRequestID)
		if statusCommand != "" {
			_ = p.Notice("check status: %s", statusCommand)
		}
	}
	return &cli.ExitStatus{Code: cli.ExitWaitEnded}
}
