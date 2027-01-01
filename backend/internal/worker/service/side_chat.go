package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/validate"
)

// A side chat is a conversation that the user has beside an agent. An isolated, read-only helper process
// answers each turn. A side chat never enters the transcript or the input queue of an agent.

const (
	maxSideChatQuestionBytes = 16 << 10
	maxSideChatExcerptBytes  = 64 << 10
	maxSideChatSourceBytes   = 192 << 10
	maxSideChatTurns         = 50

	defaultSideChatTimeout = 90 * time.Second
	minSideChatTimeout     = 5 * time.Second
	maxSideChatTimeout     = 300 * time.Second

	sideChatOwnerRefusal = "only the connected Worker owner can use side chats"
	// The refusal of a call that acts for an agent.
	msgSideChatByAgent = "only the user can use side chats"
)

// handleAskSideChat stores a question and starts its run. The reply says only that the turn exists, and
// WatchSideChat delivers every state.
func (svc *Service) handleAskSideChat(ctx context.Context, caller channel.Caller, req *leapmuxv1.AskSideChatRequest, sender channel.ResponseWriter) {
	// The helper reads files.
	if refuseUngranted(sender, caller, leapmuxv1.Scope_SCOPE_FILE_READ) {
		return
	}
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, sideChatOwnerRefusal)
		return
	}
	if err := svc.askSideChat(ctx, caller, owner, req); err != nil {
		if _, ok := errors.AsType[*rpcStatusError](err); !ok {
			slog.Error("ask in a side chat", "error", err)
			sendInternalError(sender, "The Worker could not store the question.")
			return
		}
		sendStatusError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.AskSideChatResponse{})
}

func (svc *Service) askSideChat(ctx context.Context, caller channel.Caller, owner string, req *leapmuxv1.AskSideChatRequest) error {
	question, err := validateSideChatQuestion(req)
	if err != nil {
		return err
	}
	ask := sideChatAsk{owner: owner, req: req, question: question}
	// Before every check of the source, the agent, and the workspace: a retry succeeds also after its agent
	// closed or its workspace was archived.
	if stored, err := ask.stored(ctx, svc.Queries); err != nil || stored {
		return err
	}
	if create := req.GetCreate(); create != nil {
		if err := svc.validateSideChatCreation(create); err != nil {
			return err
		}
	}
	agentRow, err := svc.sideChatAgent(ctx, caller, req.GetAgentId())
	if err != nil {
		return err
	}

	settings, err := svc.resolveSideChatSettings(ctx, agentRow, req)
	if err != nil {
		return err
	}

	// The run belongs to the Worker and not to the caller, so an answer survives a closed page.
	runCtx, cancel := context.WithCancelCause(bgCtx())
	registry := svc.Agents.Registry()
	run := &sideChatRun{
		chatID: req.GetChatId(), turnID: req.GetTurnId(), cancel: cancel,
		planned: sideChatRunSettingsOf(registry, settings.provider, settings.options),
	}
	run.sink = newSideQuerySink(registry.Plugin(settings.provider), func() { svc.sideChats.textChanged(run.chatID) })
	run.sink.steps = svc.sideChatStepStore(run.turnID, settings.provider)
	if err := svc.admitSideChat(caller, run); err != nil {
		cancel(nil)
		return err
	}
	started := false
	defer func() {
		if !started {
			svc.releaseSideChat(run)
		}
	}()

	askedAt := svc.Clock.Now()
	chat, err := svc.storeSideChatTurn(ctx, ask, agentRow, settings.provider, run.planned, askedAt)
	if err != nil || chat == nil {
		return err
	}
	svc.PrivateEvents.PublishSideChatChanged(caller.UserID, chat.ID, chat.WorkspaceID, false)
	svc.sideChats.turnsChanged(chat.ID)
	source, err := sideChatSourceOf(*chat)
	if err != nil {
		return err
	}
	started = true
	go svc.runSideChat(runCtx, sideChatTurnRequest{
		run: run, owner: caller.UserID, workspaceID: chat.WorkspaceID, agent: agentRow, source: source, settings: settings,
		question: question, timeout: sideChatTimeout(req.GetTimeoutSeconds()), askedAt: askedAt,
	})
	return nil
}

func sideChatTimeout(seconds uint32) time.Duration {
	if seconds == 0 {
		return defaultSideChatTimeout
	}
	return min(max(time.Duration(seconds)*time.Second, minSideChatTimeout), maxSideChatTimeout)
}

func sideChatInvalid(message string) error {
	return &rpcStatusError{code: codes.InvalidArgument, message: message}
}

// validateSideChatQuestion checks the IDs and the question, and returns the question without the space
// around it.
func validateSideChatQuestion(req *leapmuxv1.AskSideChatRequest) (string, error) {
	for _, id := range []string{req.GetChatId(), req.GetTurnId()} {
		if id == "" || validate.ValidateSessionID(id) != nil {
			return "", sideChatInvalid("a side chat needs a valid chat ID and turn ID")
		}
	}
	question := strings.TrimSpace(req.GetQuestion())
	if question == "" || len(question) > maxSideChatQuestionBytes || !utf8.ValidString(question) || containsNull(question) {
		return "", sideChatInvalid(fmt.Sprintf("a question must contain 1 to %d bytes of text", maxSideChatQuestionBytes))
	}
	return question, nil
}

func (svc *Service) validateSideChatCreation(create *leapmuxv1.SideChatCreation) error {
	if create.GetWorkspaceId() == "" || validate.ValidateSessionID(create.GetWorkspaceId()) != nil {
		return sideChatInvalid("a side chat needs a valid workspace ID")
	}
	source := create.GetSource()
	if containsNull(source.GetWorkerId(), source.GetExcerpt(), source.GetBaseRef()) {
		return sideChatInvalid("the source of a side chat contains a null character")
	}
	if len(source.GetExcerpt()) > maxSideChatExcerptBytes || len(anchorQuote(source.GetAnchor())) > maxSideChatExcerptBytes {
		return sideChatInvalid(fmt.Sprintf("the selected text has more than %d bytes", maxSideChatExcerptBytes))
	}
	if proto.Size(source) > maxSideChatSourceBytes {
		return sideChatInvalid(fmt.Sprintf("the source of a side chat has more than %d bytes", maxSideChatSourceBytes))
	}
	switch subject := source.GetSubject().(type) {
	case *leapmuxv1.SideChatSource_Anchor:
		if err := invalidAnchorStructure(subject.Anchor, source.GetExcerpt()); err != nil {
			return &rpcStatusError{code: err.code, message: err.message}
		}
		// Another Worker can have another path syntax.
		if source.GetWorkerId() == svc.WorkerID {
			if err := invalidAnchorPaths(subject.Anchor, "", svc.HomeDir); err != nil {
				return &rpcStatusError{code: err.code, message: err.message}
			}
		}
		return nil
	case *leapmuxv1.SideChatSource_Unanchored:
		kind := subject.Unanchored.GetKind()
		_, known := leapmuxv1.SideChatSourceKind_name[int32(kind)]
		if !known || kind == leapmuxv1.SideChatSourceKind_SIDE_CHAT_SOURCE_KIND_UNSPECIFIED ||
			subject.Unanchored.GetLabel() == "" || containsNull(subject.Unanchored.GetLabel()) {
			return sideChatInvalid("a side chat without an anchor needs a kind and a label")
		}
		return nil
	default:
		return sideChatInvalid("a side chat needs a source")
	}
}

// sideChatAgent returns the live agent that the question is about. Its own provider need not answer.
func (svc *Service) sideChatAgent(ctx context.Context, caller channel.Caller, agentID string) (db.Agent, error) {
	if agentID == "" || validate.ValidateSessionID(agentID) != nil {
		return db.Agent{}, sideChatInvalid("invalid agent ID")
	}
	row, err := svc.getOwnedSideChatAgent(ctx, caller.UserID, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Agent{}, &rpcStatusError{code: codes.NotFound, message: "agent not found"}
	}
	if err != nil {
		return db.Agent{}, fmt.Errorf("resolve the agent of a side chat: %w", err)
	}
	if row.WorkspaceArchived {
		return db.Agent{}, &rpcStatusError{code: codes.FailedPrecondition, message: "agent belongs to an archived workspace"}
	}
	if row.ClosedAt.Valid || row.WorkingDir == "" {
		return db.Agent{}, &rpcStatusError{code: codes.FailedPrecondition, message: "the selected agent cannot answer in a side chat"}
	}
	return row, nil
}

func (svc *Service) getOwnedSideChatAgent(ctx context.Context, owner userid.UserID, id string) (db.Agent, error) {
	row, err := svc.resolveLiveAgentAttempt(ctx, owner, id)
	if err != nil {
		return db.Agent{}, err
	}
	creation, err := svc.agentAttemptCreation(ctx, owner, row.ID)
	if err != nil {
		return db.Agent{}, err
	}
	if creation.State != creationCommitted || creation.TeardownPending {
		return db.Agent{}, sql.ErrNoRows
	}
	return row, nil
}

// handleWatchSideChat sends a snapshot, then the text of the running turn as it grows, and a new snapshot
// when a turn starts or ends.
func (svc *Service) handleWatchSideChat(ctx context.Context, caller channel.Caller, req *leapmuxv1.WatchSideChatRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, sideChatOwnerRefusal)
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(caller.ChannelLifetime.Context(), cancel)()
	unbind, ok := sender.BindStream(semanticWatchControl{cancel: cancel})
	if !ok {
		sendFailedPrecondition(sender, "the side chat stream is unavailable")
		return
	}
	defer unbind()

	// The watcher exists before the first read, so no change is lost between the two.
	chatID := req.GetChatId()
	watcher, release := svc.sideChats.watch(chatID)
	defer release()
	var (
		run   *sideChatRun
		turn  string // The turn that the next two belong to.
		sent  int    // The bytes of the running answer that this watch sent.
		steps int    // The steps of the running turn that this watch sent.
		epoch uint64 // The text that sent counts in.
	)
	for {
		if svc.sideChats.takeStale(watcher) || (run != nil && run.sink.progress().epoch != epoch) {
			// Read the run before the rows. A run ends in the database first, so a run that is already gone
			// has a complete row, and a row that is still running has a run.
			run = svc.sideChats.running(chatID)
			chat, err := loadSideChat(ctx, svc.Queries, owner, chatID)
			if errors.Is(err, sql.ErrNoRows) {
				sendNotFoundError(sender, "side chat not found")
				return
			}
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("read a side chat", "chat_id", chatID, "error", err)
					sendInternalError(sender, "The Worker could not read the side chat.")
				}
				return
			}
			run, sent, epoch = mergeRunningAnswer(chat, run)
			if run != nil && run.turnID != turn {
				turn, steps = run.turnID, 0
			}
			event := &leapmuxv1.SideChatEvent{Event: &leapmuxv1.SideChatEvent_Snapshot{Snapshot: chat}}
			fitSideChatSnapshot(event, sender.MaxPayloadBudget())
			if !sendSideChatEvent(ctx, sender, event) {
				return
			}
		}
		if run != nil {
			for _, step := range run.sink.stepsAfter(steps) {
				steps++
				event := &leapmuxv1.SideChatEvent{Event: &leapmuxv1.SideChatEvent_Step{Step: &leapmuxv1.SideChatStep{TurnId: run.turnID, Message: step}}}
				// A step that no frame can hold must not end the watch of the answer.
				if budget := sender.MaxPayloadBudget(); budget > 0 && proto.Size(event) > budget {
					continue
				}
				if !sendSideChatEvent(ctx, sender, event) {
					return
				}
			}
			progress := run.sink.progress()
			if progress.epoch != epoch {
				continue
			}
			text := validPrefix(progress.text)
			for sent < len(text) {
				chunk := text[sent:]
				if budget := sender.MaxPayloadBudget(); budget > 0 {
					chunk = utf8Prefix(chunk, max(utf8.UTFMax, budget-sideChatDeltaOverhead))
				}
				event := &leapmuxv1.SideChatEvent{Event: &leapmuxv1.SideChatEvent_TextDelta{
					TextDelta: &leapmuxv1.SideChatTextDelta{TurnId: run.turnID, Text: strings.ToValidUTF8(chunk, "\uFFFD")},
				}}
				if !sendSideChatEvent(ctx, sender, event) {
					return
				}
				sent += len(chunk)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-watcher.changed:
		}
	}
}

// sideChatDeltaOverhead is more than the encoding of a delta adds to its text.
const sideChatDeltaOverhead = 256

// mergeRunningAnswer puts the partial text of run into its turn. It returns no run when the turn of run
// ended or is not stored yet, and a later snapshot then brings the change.
func mergeRunningAnswer(chat *leapmuxv1.SideChat, run *sideChatRun) (running *sideChatRun, sent int, epoch uint64) {
	if run == nil {
		return nil, 0, 0
	}
	for _, turn := range chat.GetTurns() {
		if turn.GetId() == run.turnID && turn.GetState() == leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING {
			progress := run.sink.progress()
			text := validPrefix(progress.text)
			settings := run.settings()
			turn.Answer = strings.ToValidUTF8(text, "\uFFFD")
			turn.Model, turn.Options = settings.model, settings.options
			return run, len(text), progress.epoch
		}
	}
	return nil, 0, 0
}

// validPrefix leaves out an incomplete character at the end, which the next output completes.
func validPrefix(text string) string {
	for end := len(text); end > max(0, len(text)-utf8.UTFMax); end-- {
		if utf8.RuneStart(text[end-1]) {
			if utf8.FullRuneInString(text[end-1:]) {
				return text
			}
			return text[:end-1]
		}
	}
	return text
}

const sideChatAnswerTooLarge = "This answer is too large to show here."

// fitSideChatSnapshot replaces the answers of the oldest turns until the event fits in limit bytes. Zero
// means no limit.
func fitSideChatSnapshot(event *leapmuxv1.SideChatEvent, limit int) {
	if limit <= 0 {
		return
	}
	for _, turn := range event.GetSnapshot().GetTurns() {
		if proto.Size(event) <= limit {
			return
		}
		if len(turn.GetAnswer()) > len(sideChatAnswerTooLarge) {
			turn.Answer = sideChatAnswerTooLarge
		}
	}
}

func sendSideChatEvent(ctx context.Context, sender channel.ResponseWriter, event *leapmuxv1.SideChatEvent) bool {
	payload, err := proto.Marshal(event)
	if err != nil {
		sendInternalError(sender, "The Worker could not encode the side chat.")
		return false
	}
	if limit := sender.MaxPayloadBudget(); limit > 0 && len(payload) > limit {
		_ = sender.SendError(int32(codes.ResourceExhausted), "The side chat is too large to show.")
		return false
	}
	return sender.SendStream(ctx, &leapmuxv1.InnerStreamMessage{Payload: payload}) == nil
}

func (svc *Service) handleListSideChats(ctx context.Context, caller channel.Caller, req *leapmuxv1.ListSideChatsRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, sideChatOwnerRefusal)
		return
	}
	page, err := listSideChats(ctx, svc.Queries, owner, req)
	if err != nil {
		if _, ok := errors.AsType[*rpcStatusError](err); !ok {
			slog.Error("list side chats", "error", err)
			sendInternalError(sender, "The Worker could not list the side chats.")
			return
		}
		sendStatusError(sender, err)
		return
	}
	sendProtoResponse(sender, page)
}

func (svc *Service) handleListSideChatSteps(ctx context.Context, caller channel.Caller, req *leapmuxv1.ListSideChatStepsRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, sideChatOwnerRefusal)
		return
	}
	page, err := listSideChatSteps(ctx, svc.Queries, owner, req, sender.MaxPayloadBudget())
	if err != nil {
		if _, ok := errors.AsType[*rpcStatusError](err); !ok {
			slog.Error("list the steps of a side chat", "turn_id", req.GetTurnId(), "error", err)
			sendInternalError(sender, "The Worker could not read the steps.")
			return
		}
		sendStatusError(sender, err)
		return
	}
	sendProtoResponse(sender, page)
}

// handleStopSideChat ends the run of one turn. It compares the turn ID, so a late stop of an earlier turn
// leaves the present one alone. A turn that already ended is a success.
func (svc *Service) handleStopSideChat(ctx context.Context, caller channel.Caller, req *leapmuxv1.StopSideChatRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, sideChatOwnerRefusal)
		return
	}
	turn, err := svc.Queries.GetSideChatTurn(ctx, db.GetSideChatTurnParams{ID: req.GetTurnId(), UserID: owner})
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		slog.Error("read the turn of a side chat", "turn_id", req.GetTurnId(), "error", err)
		sendInternalError(sender, "The Worker could not stop the answer.")
		return
	case turn.ChatID == req.GetChatId() && turn.State == leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING:
		if err := svc.stopSideChatTurn(ctx, caller.UserID, owner, turn); err != nil {
			slog.Error("stop a side chat", "turn_id", turn.ID, "error", err)
			sendInternalError(sender, "The Worker could not stop the answer.")
			return
		}
	}
	sendProtoResponse(sender, &leapmuxv1.StopSideChatResponse{})
}

func (svc *Service) stopSideChatTurn(ctx context.Context, userID userid.UserID, owner string, turn db.SideChatTurn) error {
	if run := svc.sideChats.running(turn.ChatID); run != nil {
		if run.turnID == turn.ID {
			run.cancel(errSideChatStopped)
		}
		return nil
	}
	// A running row without a run comes from a failed write at the end of its turn, and no run will end it.
	// The card shows only Stop for such a turn, so Stop must end it.
	changed, err := svc.Queries.SettleSideChatTurn(ctx, db.SettleSideChatTurnParams{
		ID: turn.ID, State: leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_STOPPED,
		Answer: turn.Answer, Model: turn.Model, Options: turn.Options, StepsTruncated: turn.StepsTruncated,
		Running: leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING,
	})
	if err != nil || changed == 0 {
		return err
	}
	chat, err := svc.Queries.GetSideChat(ctx, db.GetSideChatParams{ID: turn.ChatID, UserID: owner})
	if err == nil {
		svc.PrivateEvents.PublishSideChatChanged(userID, chat.ID, chat.WorkspaceID, false)
	}
	svc.sideChats.turnsChanged(turn.ChatID)
	return nil
}

// handleDeleteSideChat deletes the rows before it stops a run, so the end of the run finds no row and
// publishes nothing more. An absent chat is a success.
func (svc *Service) handleDeleteSideChat(ctx context.Context, caller channel.Caller, req *leapmuxv1.DeleteSideChatRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, sideChatOwnerRefusal)
		return
	}
	workspaceID, err := svc.Queries.DeleteSideChat(ctx, db.DeleteSideChatParams{ID: req.GetChatId(), UserID: owner})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Error("delete a side chat", "chat_id", req.GetChatId(), "error", err)
		sendInternalError(sender, "The Worker could not delete the side chat.")
		return
	}
	if err == nil {
		svc.sideChatDeleted(caller.UserID, req.GetChatId(), workspaceID)
	}
	sendProtoResponse(sender, &leapmuxv1.DeleteSideChatResponse{})
}

// sideChatDeleted ends the run and the watches of a chat whose rows are gone, and tells the apps of its owner.
func (svc *Service) sideChatDeleted(owner userid.UserID, chatID, workspaceID string) {
	if run := svc.sideChats.running(chatID); run != nil {
		run.cancel(errSideChatDeleted)
	}
	svc.sideChats.turnsChanged(chatID)
	svc.PrivateEvents.PublishSideChatChanged(owner, chatID, workspaceID, true)
}

// SideChatExpired handles a chat that the retention cleanup deleted. The chat can belong to a previous owner
// of the Worker, so the event goes to the user of the row.
func (svc *Service) SideChatExpired(row db.DeleteSideChatsBeforeRow) {
	// The schema refuses an empty user ID, and the event bus drops an event without an owner.
	owner, _ := userid.New(row.UserID)
	svc.sideChatDeleted(owner, row.ID, row.WorkspaceID)
}
