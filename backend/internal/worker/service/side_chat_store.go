package service

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/search/docindex"
	"github.com/leapmux/leapmux/internal/worker/search/query"
)

// sideChatAsk is one validated question of a user.
type sideChatAsk struct {
	owner    userid.UserID
	req      *leapmuxv1.AskSideChatRequest
	question string
}

// ownedSideChat reads a chat of owner. It gives sql.ErrNoRows for an absent chat, and for the chat of another user.
func ownedSideChat(ctx context.Context, q *db.Queries, owner userid.UserID, chatID string) (db.SideChat, error) {
	userID, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.SideChat{}, sql.ErrNoRows
	}
	return q.GetSideChat(ctx, db.GetSideChatParams{ID: chatID, UserID: userID})
}

// ownedSideChatTurn reads a turn in a chat of owner. It gives sql.ErrNoRows as ownedSideChat does.
func ownedSideChatTurn(ctx context.Context, q *db.Queries, owner userid.UserID, turnID string) (db.SideChatTurn, error) {
	userID, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.SideChatTurn{}, sql.ErrNoRows
	}
	return q.GetSideChatTurn(ctx, db.GetSideChatTurnParams{ID: turnID, UserID: userID})
}

// stored reports whether the turn exists already, which makes a repeated request a success. The same turn
// ID with another chat or another question is a different request.
func (a sideChatAsk) stored(ctx context.Context, q *db.Queries) (bool, error) {
	turn, err := ownedSideChatTurn(ctx, q, a.owner, a.req.GetTurnId())
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("look for the turn of a side chat: %w", err)
	}
	sameProvider := a.req.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED || a.req.GetProvider() == turn.AgentProvider
	if turn.ChatID != a.req.GetChatId() || turn.Question != a.question || !sameProvider ||
		!maps.Equal(parseOptions(turn.RequestedOptions), OptionMap(a.req.GetOptions())) {
		return false, invalidArgument("this turn ID belongs to another question")
	}
	return true, nil
}

// storeSideChatTurn inserts the running turn, and the chat with the first one. It returns no chat when the
// turn exists already.
func (svc *Service) storeSideChatTurn(ctx context.Context, ask sideChatAsk, agentRow db.Agent, provider leapmuxv1.AgentProvider, options OptionMap, askedAt time.Time) (*db.SideChat, error) {
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	// The first look for the turn ran before the admission, so another request can have stored it since.
	if stored, err := ask.stored(ctx, q); err != nil || stored {
		return nil, err
	}

	chatID, at := ask.req.GetChatId(), sqltime.NewSQLiteTime(askedAt)
	chat, err := ownedSideChat(ctx, q, ask.owner, chatID)
	switch create := ask.req.GetCreate(); {
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("read the side chat of a question: %w", err)
	case create == nil && err != nil:
		return nil, &rpcStatusError{code: codes.NotFound, message: "side chat not found"}
	case create != nil && err == nil:
		return nil, &rpcStatusError{code: codes.AlreadyExists, message: "the side chat already exists"}
	case create != nil:
		source, err := proto.Marshal(create.GetSource())
		if err != nil {
			return nil, fmt.Errorf("encode the source of a side chat: %w", err)
		}
		if err := q.CreateSideChat(ctx, db.CreateSideChatParams{
			ID: chatID, UserID: ask.owner.String(), WorkspaceID: create.GetWorkspaceId(), Source: source, CreatedAt: at, LastAskedAt: at,
		}); err != nil {
			return nil, fmt.Errorf("store a side chat: %w", err)
		}
		chat = db.SideChat{ID: chatID, UserID: ask.owner.String(), WorkspaceID: create.GetWorkspaceId(), Source: source}
	}

	last, err := q.GetLastSideChatTurnOrdinal(ctx, chatID)
	if err != nil {
		return nil, fmt.Errorf("count the turns of a side chat: %w", err)
	}
	if last >= maxSideChatTurns {
		return nil, &rpcStatusError{code: codes.FailedPrecondition, message: "This side chat is full. Start a new one."}
	}
	// The admission proves that no turn of this chat runs, so a running row comes from a failed write at the
	// end of its turn. Without this step, only a restart of the Worker would unblock the chat.
	if err := q.FailRunningTurnsOfSideChat(ctx, db.FailRunningTurnsOfSideChatParams{
		ChatID: chatID, Failure: sideChatFailedWorker,
		Failed:  leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_FAILED,
		Running: leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING,
	}); err != nil {
		return nil, fmt.Errorf("end an abandoned turn of a side chat: %w", err)
	}
	if err := q.CreateSideChatTurn(ctx, db.CreateSideChatTurnParams{
		ID: ask.req.GetTurnId(), ChatID: chatID, Ordinal: last + 1,
		AgentID: agentRow.ID, AgentTitle: agentRow.Title, AgentProvider: provider, WorkingDir: agentRow.WorkingDir,
		Options: marshalOptions(options), RequestedOptions: marshalOptions(ask.req.GetOptions()),
		Question: ask.question, State: leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING, AskedAt: at,
	}); err != nil {
		return nil, fmt.Errorf("store a turn of a side chat: %w", err)
	}
	if err := q.SetSideChatLastAskedAt(ctx, db.SetSideChatLastAskedAtParams{ID: chatID, LastAskedAt: at}); err != nil {
		return nil, fmt.Errorf("store the time of a question: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store a question: %w", err)
	}
	return &chat, nil
}

// failAbandonedSideChatTurns ends the turns whose run ended with the previous process of the Worker.
func (svc *Service) failAbandonedSideChatTurns(ctx context.Context) error {
	_, err := svc.Queries.FailRunningSideChatTurns(ctx, db.FailRunningSideChatTurnsParams{
		Failure: sideChatFailedWorker,
		Failed:  leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_FAILED,
		Running: leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING,
	})
	return err
}

func sideChatSourceOf(row db.SideChat) (*leapmuxv1.SideChatSource, error) {
	source := &leapmuxv1.SideChatSource{}
	if err := proto.Unmarshal(row.Source, source); err != nil {
		return nil, fmt.Errorf("decode the source of side chat %q: %w", row.ID, err)
	}
	return source, nil
}

// loadSideChat reads a chat with its turns. An absent chat gives sql.ErrNoRows.
func loadSideChat(ctx context.Context, q *db.Queries, owner userid.UserID, chatID string) (*leapmuxv1.SideChat, error) {
	row, err := ownedSideChat(ctx, q, owner, chatID)
	if err != nil {
		return nil, err
	}
	source, err := sideChatSourceOf(row)
	if err != nil {
		return nil, err
	}
	turns, err := q.ListSideChatTurns(ctx, chatID)
	if err != nil {
		return nil, err
	}
	chat := &leapmuxv1.SideChat{
		Id: row.ID, WorkspaceId: row.WorkspaceID, Source: source,
		CreatedAtMs: row.CreatedAt.UnixMilli(), LastAskedAtMs: row.LastAskedAt.UnixMilli(),
	}
	counts, err := q.CountSideChatSteps(ctx, chatID)
	if err != nil {
		return nil, fmt.Errorf("count the steps of a side chat: %w", err)
	}
	steps := make(map[string]uint32, len(counts))
	for _, count := range counts {
		steps[count.TurnID] = uint32(count.Steps)
	}
	for i := range turns {
		turn := sideChatTurnProto(&turns[i])
		turn.StepCount = steps[turn.GetId()]
		chat.Turns = append(chat.Turns, turn)
	}
	return chat, nil
}

func sideChatTurnProto(row *db.SideChatTurn) *leapmuxv1.SideChatTurn {
	return &leapmuxv1.SideChatTurn{
		Id: row.ID, AgentId: row.AgentID, AgentTitle: row.AgentTitle, AgentProvider: row.AgentProvider, WorkingDir: row.WorkingDir,
		Question: row.Question, Answer: row.Answer, State: row.State, Failure: row.Failure,
		AskedAtMs: row.AskedAt.UnixMilli(), DurationMs: uint64(max(0, row.DurationMs)),
		Options: parseOptions(row.Options), StepsTruncated: row.StepsTruncated != 0,
	}
}

// sideChatStepStore builds the steps of a turn with the function that builds the rows of a transcript, so the
// app draws both in the same way.
func (svc *Service) sideChatStepStore(turnID string, provider leapmuxv1.AgentProvider) sideChatStepStore {
	return sideChatStepStore{
		build: func(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) *leapmuxv1.AgentChatMessage {
			return svc.Output.prepareMessageWithSpanLines("side-chat-"+turnID, provider, source, content, span, 0, -1, "[]").message
		},
		save: func(message *leapmuxv1.AgentChatMessage) error {
			raw, err := proto.Marshal(message)
			if err != nil {
				return err
			}
			_, err = svc.Queries.SaveSideChatStep(bgCtx(), db.SaveSideChatStepParams{
				TurnID: turnID, Ordinal: message.GetSeq(), SpanID: message.GetSpanId(), Message: raw,
				Running: leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING,
			})
			return err
		},
	}
}

// storedSideChatStep decodes a step as the read of a transcript row returns it. No step gives no message.
func storedSideChatStep(step *leapmuxv1.AgentChatMessage) (*agent.StoredMessage, error) {
	if step == nil {
		return nil, nil
	}
	return storedMessage("a step of a side chat", db.Message{
		Seq: step.GetSeq(), SpanID: step.GetSpanId(), AgentSessionID: step.GetAgentSessionId(),
		Content: step.GetContent(), ContentCompression: step.GetContentCompression(),
		SupplementalContent: step.GetSupplementalContent(), SupplementalContentCompression: step.GetSupplementalContentCompression(),
		SupplementalRevision: step.GetSupplementalRevision(), Completion: workerdb.OptionalStorageEnum(step.GetCompletion()),
	}, nil)
}

// enrichedSideChatStep returns a copy of step with the tool data of change, or nothing when the data changes nothing.
// stored is the decoded form of step.
func enrichedSideChatStep(step *leapmuxv1.AgentChatMessage, stored agent.MessageContent, change agent.MessageEnrichment) (*leapmuxv1.AgentChatMessage, error) {
	previous, err := agent.EncodeMessageSupplement(stored)
	if err != nil {
		return nil, err
	}
	stored.Supplemental = change.SupplementalContent
	supplement, err := agent.EncodeMessageSupplement(stored)
	if err != nil {
		return nil, err
	}
	completion := step.GetCompletion()
	if change.Completion != "" {
		_, completion = agent.MessageMetadata(agent.MessageContent{Completion: change.Completion})
	}
	if completion == step.GetCompletion() && agent.JSONCanonicalEqual(previous, supplement) {
		return nil, nil
	}
	next := proto.CloneOf(step)
	next.Completion = completion
	next.SupplementalContent, next.SupplementalContentCompression = msgcodec.Compress(supplement)
	next.SupplementalRevision++
	next.ArtifactDiscoveryFingerprint = artifactMessageFingerprint(next.GetContent(), next.GetSupplementalContent(), next.GetSource(),
		next.GetAssembledKind(), completion, next.GetContentCompression(), next.GetSupplementalContentCompression())
	return next, nil
}

// sideChatStepPage limits the rows of one page. The payload budget of the caller limits it further.
const sideChatStepPage = 50

func listSideChatSteps(ctx context.Context, q *db.Queries, owner userid.UserID, req *leapmuxv1.ListSideChatStepsRequest, budget int) (*leapmuxv1.ListSideChatStepsResponse, error) {
	turn, err := ownedSideChatTurn(ctx, q, owner, req.GetTurnId())
	if errors.Is(err, sql.ErrNoRows) || (err == nil && turn.ChatID != req.GetChatId()) {
		return nil, &rpcStatusError{code: codes.NotFound, message: "side chat answer not found"}
	}
	if err != nil {
		return nil, fmt.Errorf("read the turn of side chat steps: %w", err)
	}
	page := &leapmuxv1.ListSideChatStepsResponse{}
	after := int64(req.GetAfterOrdinal())
	for {
		// One row more than the page shows whether another page follows.
		rows, err := q.ListSideChatSteps(ctx, db.ListSideChatStepsParams{TurnID: turn.ID, AfterOrdinal: after, PageSize: sideChatStepPage + 1})
		if err != nil {
			return nil, fmt.Errorf("read the steps of a side chat: %w", err)
		}
		for _, row := range rows[:min(len(rows), sideChatStepPage)] {
			message := &leapmuxv1.AgentChatMessage{}
			if err := proto.Unmarshal(row.Message, message); err != nil {
				return nil, fmt.Errorf("decode a step of a side chat: %w", err)
			}
			page.Messages = append(page.Messages, message)
			if budget > 0 && proto.Size(page) > budget-sideChatDeltaOverhead {
				page.Messages = page.Messages[:len(page.Messages)-1]
				if len(page.Messages) > 0 {
					page.HasMore = true
					return page, nil
				}
				slog.Warn("leave out a side chat step that no page can hold", "turn_id", turn.ID, "ordinal", row.Ordinal)
			}
			after = row.Ordinal
		}
		more := len(rows) > sideChatStepPage
		// The caller continues after the last message, so a page without one must not say that more follow.
		if !more || len(page.Messages) > 0 {
			page.HasMore = more
			return page, nil
		}
	}
}

// sideChatCursor is the position of the last chat of a page.
type sideChatCursor struct {
	LastAskedAt string `json:"last_asked_at"`
	ID          string `json:"id"`
}

func encodeSideChatCursor(row db.SideChat) string {
	// Both fields are strings.
	raw, _ := json.Marshal(sideChatCursor{LastAskedAt: timefmt.Format(row.LastAskedAt.Time), ID: row.ID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeSideChatCursor(cursor string) (at sqltime.SQLiteTime, id string, err error) {
	if cursor == "" {
		return sqltime.SQLiteTime{}, "", nil
	}
	invalid := invalidArgument("invalid side chat cursor")
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return sqltime.SQLiteTime{}, "", invalid
	}
	var parsed sideChatCursor
	if json.Unmarshal(raw, &parsed) != nil || parsed.ID == "" {
		return sqltime.SQLiteTime{}, "", invalid
	}
	position, err := time.Parse(time.RFC3339Nano, parsed.LastAskedAt)
	if err != nil {
		return sqltime.SQLiteTime{}, "", invalid
	}
	return sqltime.NewSQLiteTime(position), parsed.ID, nil
}

// listSideChats returns one page, the newest question first. With a query, it reads rows until the page is
// full or the rows end.
func listSideChats(ctx context.Context, q *db.Queries, owner userid.UserID, req *leapmuxv1.ListSideChatsRequest) (*leapmuxv1.ListSideChatsResponse, error) {
	limit := int(req.GetLimit())
	if limit <= 0 {
		limit = contracts.DefaultPageLimit
	}
	limit = min(limit, contracts.MaxPageLimit)
	at, id, err := decodeSideChatCursor(req.GetCursor())
	if err != nil {
		return nil, err
	}
	matches, err := sideChatMatcher(req.GetQuery())
	if err != nil {
		return nil, err
	}

	resp := &leapmuxv1.ListSideChatsResponse{}
	var lastShown db.SideChat
	for {
		// One row more than the page shows whether another page follows.
		rows, err := sideChatRows(ctx, q, owner, req.GetWorkspaceId(), at, id, limit+1)
		if err != nil {
			return nil, fmt.Errorf("read a page of side chats: %w", err)
		}
		selected := make([]db.SideChat, 0, limit)
		more := false
		for i := range rows {
			if matches != nil {
				matched, err := matches(ctx, q, rows[i])
				if err != nil {
					return nil, err
				}
				if !matched {
					continue
				}
			}
			if len(resp.GetChats())+len(selected) == limit {
				more = true
				break
			}
			selected = append(selected, rows[i])
		}
		summaries, err := sideChatSummaries(ctx, q, selected)
		if err != nil {
			return nil, err
		}
		resp.Chats = append(resp.Chats, summaries...)
		if len(selected) > 0 {
			lastShown = selected[len(selected)-1]
		}
		if more {
			resp.NextCursor = encodeSideChatCursor(lastShown)
			return resp, nil
		}
		if len(rows) <= limit {
			return resp, nil
		}
		last := rows[len(rows)-1]
		at, id = last.LastAskedAt, last.ID
	}
}

func sideChatRows(ctx context.Context, q *db.Queries, owner userid.UserID, workspaceID string, at sqltime.SQLiteTime, id string, size int) ([]db.SideChat, error) {
	userID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, nil
	}
	if workspaceID != "" {
		return q.ListSideChatsByWorkspace(ctx, db.ListSideChatsByWorkspaceParams{
			UserID: userID, WorkspaceID: workspaceID, BeforeID: id, BeforeAt: at, PageSize: int64(size),
		})
	}
	return q.ListSideChats(ctx, db.ListSideChatsParams{UserID: userID, BeforeID: id, BeforeAt: at, PageSize: int64(size)})
}

type sideChatMatch func(ctx context.Context, q *db.Queries, row db.SideChat) (bool, error)

// sideChatMatcher compiles a query. An empty query gives no matcher. A side chat has none of the fields that a filter of
// the search needs, so a filter such as "in:flight" matches as plain text.
func sideChatMatcher(raw string) (sideChatMatch, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parsed := query.Parse(raw)
	if parsed.Error != "" {
		return nil, invalidArgument(parsed.Error)
	}
	expression := docindex.CompileExpression(parsed.Expr, false)
	return func(ctx context.Context, q *db.Queries, row db.SideChat) (bool, error) {
		source, err := sideChatSourceOf(row)
		if err != nil {
			return false, err
		}
		turns, err := q.ListSideChatTurns(ctx, row.ID)
		if err != nil {
			return false, fmt.Errorf("read the turns of a side chat: %w", err)
		}
		texts := []string{sideChatSourceTitle(source), source.GetExcerpt()}
		for i := range turns {
			texts = append(texts, turns[i].Question, turns[i].Answer)
		}
		text := strings.Join(texts, "\n")
		if !expression.MatchText(text) {
			return false, nil
		}
		lower := strings.ToLower(text)
		for _, filter := range parsed.Filters {
			if strings.Contains(lower, strings.ToLower(filter.Key+":"+filter.Value)) == filter.Negated {
				return false, nil
			}
		}
		return true, nil
	}, nil
}

// sideChatSourceTitle is the text that identifies a source in a list: its label, its path, or its title.
func sideChatSourceTitle(source *leapmuxv1.SideChatSource) string {
	if unanchored := source.GetUnanchored(); unanchored != nil {
		return unanchored.GetLabel()
	}
	anchor := reviewAnchorColumnsOf(source.GetAnchor())
	return cmp.Or(anchor.filePath, strings.TrimSpace(anchor.artifactTitle+" "+anchor.artifactElementLabel), anchor.chatAgentTitle, anchor.terminalTitle)
}

func sideChatSummaries(ctx context.Context, q *db.Queries, rows []db.SideChat) ([]*leapmuxv1.SideChatSummary, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	ids := make([]string, len(rows))
	summaries := make([]*leapmuxv1.SideChatSummary, len(rows))
	byID := make(map[string]*leapmuxv1.SideChatSummary, len(rows))
	for i := range rows {
		source, err := sideChatSourceOf(rows[i])
		if err != nil {
			return nil, err
		}
		// A page of the list needs no quoted text.
		source.Excerpt = ""
		clearAnchorQuotes(source.GetAnchor())
		ids[i] = rows[i].ID
		summaries[i] = &leapmuxv1.SideChatSummary{
			Id: rows[i].ID, WorkspaceId: rows[i].WorkspaceID, Source: source, LastAskedAtMs: rows[i].LastAskedAt.UnixMilli(),
		}
		byID[rows[i].ID] = summaries[i]
	}
	heads, err := q.ListSideChatTurnHeads(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read the turns of a page of side chats: %w", err)
	}
	// The heads come in the order of their turns, so the last one of a chat gives its state.
	for _, head := range heads {
		summary := byID[head.ChatID]
		if summary.GetTurnCount() == 0 {
			summary.FirstQuestion = head.Question
		}
		summary.TurnCount++
		summary.LastTurnState = head.State
	}
	return summaries, nil
}
