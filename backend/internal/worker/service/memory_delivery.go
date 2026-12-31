package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// An agent gets the shared memory in two ways. The start text stands in the system prompt of a new
// session, for a program that has a place for it. Everything else comes as a block before an input:
// each change, and the whole start text for every other program. The Worker records what each session
// knows, so a block has only the difference.
//
// When nobody can say whether a session read something, the Worker states it again. A repeated fact
// does no harm, and a missing one does.
//
// The memory never holds up an input or a start. After a failure of this machine, the agent works
// without the change, and the next input brings it.

// sessionMemory is what the Worker compares for one agent: the present memory, and what its session
// knows.
type sessionMemory struct {
	provider leapmuxv1.AgentProvider
	model    *memory.Model
	view     memory.AgentView
	// rows has what the session read, from agent_memory_objects.
	rows  []db.AgentMemoryObject
	known memory.SessionKnowledge
}

// agentMemoryView returns what an agent gets now. It is false while nobody here knows whether the
// shared memory is on.
func (svc *Service) agentMemoryView(ctx context.Context, row db.Agent) (*memory.Model, memory.AgentView, bool) {
	view, err := svc.AccountStore.View(ctx)
	if err != nil || view.NeverHadCopy() {
		return nil, memory.AgentView{}, false // The only error says that this machine has no owner yet.
	}
	// What waits for the Hub can still fail, so an agent gets only what every machine can have.
	stored := storedMemory(view)
	levels := memory.AgentLevels{RoleID: row.RoleID, RoleInstructions: row.RepositoryRoleInstructions.String}
	if stored.Enabled() {
		levels = svc.agentMemoryLevels(ctx, svc.memoryOf(ctx, view), row)
	}
	return stored, stored.ViewOf(levels), true
}

// presentMemoryOf returns the present memory of an agent, and what its session knows.
func (svc *Service) presentMemoryOf(ctx context.Context, agentID string) (sessionMemory, bool, error) {
	row, err := svc.memoryAgent(ctx, agentID)
	if err != nil {
		return sessionMemory{}, false, err
	}
	model, view, ok := svc.agentMemoryView(ctx, row)
	if !ok {
		return sessionMemory{}, false, nil
	}
	out, err := svc.sessionKnowledge(ctx, model, row.ID)
	if err != nil {
		return sessionMemory{}, false, err
	}
	out.provider, out.view = row.AgentProvider, view
	return out, true, svc.rememberTheLost(ctx, view, out.known)
}

// sessionKnowledge reads what the present session of an agent knows.
func (svc *Service) sessionKnowledge(ctx context.Context, model *memory.Model, agentID string) (sessionMemory, error) {
	rows, err := svc.Queries.ListPresentMemoryObjects(ctx, agentID)
	if err != nil {
		return sessionMemory{}, fmt.Errorf("read what the session knows: %w", err)
	}
	if err := svc.sameForAgents(ctx, model, rows); err != nil {
		return sessionMemory{}, fmt.Errorf("compare what the session knows: %w", err)
	}
	out := sessionMemory{model: model, rows: rows, known: memory.SessionKnowledge{Objects: map[string]memory.Known{}}}
	for _, o := range rows {
		out.add(o)
	}
	return out, nil
}

// add takes one row of agent_memory_objects.
func (s *sessionMemory) add(o db.AgentMemoryObject) {
	state := leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_UNSPECIFIED
	if o.BlockState != nil {
		state = *o.BlockState
	}
	unknown := state == leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_UNKNOWN
	id, ok := strings.CutPrefix(o.ObjectID, seal.MemoryObjectPrefix)
	if !ok {
		return
	}
	gone := state == leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_GONE
	switch {
	case id == memory.SettingsID && gone:
		s.known.General = memory.GeneralOff
	case id == memory.SettingsID && unknown:
		s.known.General = memory.GeneralUnsure
	case id == memory.SettingsID:
		s.known.General = memory.GeneralOn
	case gone:
	case unknown:
		s.known.Objects[id] = memory.Known{}
	case state == leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_HOLDS:
		s.known.Objects[id] = memory.Known{ChangeID: o.BlockChangeID.String}
	default:
		s.known.Objects[id] = memory.Known{ChangeID: o.StartChangeID.String}
	}
}

// rememberTheLost finds each object that the session knows and does not get any more, in the version
// that the session read, because the present title can be another. After 30 days, no version is left.
func (svc *Service) rememberTheLost(ctx context.Context, view memory.AgentView, known memory.SessionKnowledge) error {
	present := view.Versions()
	var allVersions map[string][]accountstore.Version
	for id, object := range known.Objects {
		if _, there := present[id]; there {
			continue
		}
		if memory.RepositoryRoleName(id) != "" {
			continue // A role from a repository is not in the account store.
		}
		if allVersions == nil {
			var err error
			if allVersions, err = svc.AccountStore.AllVersions(ctx); err != nil {
				return fmt.Errorf("read what the session knows: %w", err)
			}
		}
		if versions := memoryVersions(allVersions[seal.MemoryObjectPrefix+id]); len(versions) > 0 {
			i := max(slices.IndexFunc(versions, func(v memory.Version) bool { return v.ChangeID == object.ChangeID }), 0)
			object.Was = versions[i]
			known.Objects[id] = object
		}
	}
	return nil
}

// sinceStart returns what a session knows that keeps only its start text and its last block, for a
// program with MemorySupport.KeepsBlocks. A block for it has the complete difference to the start
// text. It also has each object that differs from the last block, such as an entry that came back
// after a block said that it no longer holds.
func (s *sessionMemory) sinceStart() memory.SessionKnowledge {
	present := s.view.Versions()
	out := memory.SessionKnowledge{General: s.known.General, Objects: map[string]memory.Known{}}
	for _, row := range s.rows {
		id, ok := strings.CutPrefix(row.ObjectID, seal.MemoryObjectPrefix)
		if !ok {
			continue
		}
		if id == memory.SettingsID {
			if s.view.Enabled && !row.StartChangeID.Valid {
				out.General = memory.GeneralUnknown // The start text does not say what the memory is.
			}
			if !s.view.Enabled && s.known.General != memory.GeneralUnknown {
				out.General = memory.GeneralOn // The last block must say that the memory is off.
			}
			continue
		}
		known, knows := s.known.Objects[id]
		change, there := present[id]
		switch {
		case there && (!knows || known.ChangeID != change):
			if knows {
				out.Objects[id] = known
			}
		case row.StartChangeID.Valid:
			out.Objects[id] = memory.Known{ChangeID: row.StartChangeID.String}
		case !there:
			out.Objects[id] = memory.Known{ChangeID: row.BlockChangeID.String}
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// The start of a session
// ---------------------------------------------------------------------------

// memoryStartText returns the text of the shared memory for the system prompt of a launch. A resume
// and a fork get the text of their session byte for byte, because the program keeps the
// conversation, and a changed system prompt would say something else than the conversation.
func (svc *Service) memoryStartText(ctx context.Context, opts agent.Options) string {
	var text string
	var err error
	switch opts.Session.Kind {
	case agent.SessionInitFresh:
		text, err = svc.beginMemorySession(ctx, opts.AgentID)
	case agent.SessionInitResume:
		// A start that failed can have left the text of a session that never began.
		if err = svc.inTransaction(ctx, func(tx *sql.Tx) error { return dropStartingMemory(ctx, svc.Queries.WithTx(tx), opts.AgentID) }); err == nil {
			text, err = svc.storedMemoryStartText(ctx, opts.AgentID)
		}
	case agent.SessionInitFork:
		text, err = svc.storedMemoryStartText(ctx, opts.AgentID)
	}
	if err != nil {
		slog.Error("cannot prepare the shared memory of a session; the agent starts without it", "agent_id", opts.AgentID, "error", err)
		return ""
	}
	return text
}

// sharedMemoryOn reports whether the shared memory is on. A machine without its first copy does not
// know it, and then every program starts as without LeapMux.
func (svc *Service) sharedMemoryOn(ctx context.Context) bool {
	view, err := svc.AccountStore.View(ctx)
	return err == nil && !view.NeverHadCopy() && storedMemory(view).Enabled()
}

func (svc *Service) memorySupport(provider leapmuxv1.AgentProvider) agent.MemorySupport {
	registration, _ := svc.Agents.Registry().Registration(provider)
	return registration.Memory
}

func (svc *Service) storedMemoryStartText(ctx context.Context, agentID string) (string, error) {
	session, err := svc.Queries.GetPresentMemorySession(ctx, agentID)
	if err != nil {
		return "", fmt.Errorf("read the start text of the session: %w", err)
	}
	return session.StartText, nil
}

// beginMemorySession records a session that starts now, and returns its start text. The session has
// no ID yet (see agent_memory_sessions). For a program without a place for the text, the record says
// that the session knows nothing, so its first input brings the text.
func (svc *Service) beginMemorySession(ctx context.Context, agentID string) (string, error) {
	row, err := svc.memoryAgent(ctx, agentID)
	if err != nil {
		return "", err
	}
	var text memory.Text
	if svc.memorySupport(row.AgentProvider).StartText == agent.MemoryStartNative {
		_, view, _ := svc.agentMemoryView(ctx, row)
		text = memory.StartText(view)
	}
	return text.Text, svc.inTransaction(ctx, func(tx *sql.Tx) error {
		q := svc.Queries.WithTx(tx)
		if err := dropStartingMemory(ctx, q, agentID); err != nil {
			return err
		}
		if err := q.PutStartingMemorySession(ctx, db.PutStartingMemorySessionParams{AgentID: agentID, StartText: text.Text}); err != nil {
			return fmt.Errorf("store the start text of a session: %w", err)
		}
		for _, o := range text.Objects {
			if err := q.PutStartingMemoryObject(ctx, db.PutStartingMemoryObjectParams{
				AgentID: agentID, ObjectID: seal.MemoryObjectPrefix + o.ID, StartChangeID: sql.NullString{String: o.ChangeID, Valid: true},
			}); err != nil {
				return fmt.Errorf("store what a session knows: %w", err)
			}
		}
		return nil
	})
}

func dropStartingMemory(ctx context.Context, q *db.Queries, agentID string) error {
	if err := errors.Join(q.DeleteStartingMemoryObjects(ctx, agentID), q.DeleteStartingMemorySession(ctx, agentID)); err != nil {
		return fmt.Errorf("remove the memory of a session that did not start: %w", err)
	}
	return nil
}

// clearContextWithMemory clears the context of a running process. The new session gets the present
// text. The provider reports its ID during the call or later, and the record then moves to it.
func (svc *Service) clearContextWithMemory(provider agent.Agent, agentID string) (string, error) {
	text, err := svc.beginMemorySession(bgCtx(), agentID)
	if err != nil {
		slog.Error("cannot prepare the shared memory of a new session; the agent works without it", "agent_id", agentID, "error", err)
		text = ""
	}
	sessionID, err := provider.ClearContext(text)
	if err == nil || sessionID != "" {
		return sessionID, err
	}
	refused := errors.Is(err, agent.ErrContextClearUnsupported) || errors.Is(err, agent.ErrContextClearCancelled) || errors.Is(err, agent.ErrAgentBusy)
	if settleErr := svc.inTransaction(bgCtx(), func(tx *sql.Tx) error {
		q := svc.Queries.WithTx(tx)
		if err := dropStartingMemory(bgCtx(), q, agentID); err != nil || refused {
			return err // The process stayed in its session, whose record holds.
		}
		// The process can be in either session: an answer can fail after the clear. A session that
		// knows nothing gets everything with the next input.
		return q.PutStartingMemorySession(bgCtx(), db.PutStartingMemorySessionParams{AgentID: agentID})
	}); settleErr != nil {
		slog.Error("cannot record the shared memory after a failed clear", "agent_id", agentID, "error", settleErr)
	}
	return "", err
}

// ---------------------------------------------------------------------------
// The block before an input
// ---------------------------------------------------------------------------

// takesMemoryKind reports whether an input kind can ever carry a shared memory block.
func takesMemoryKind(kind leapmuxv1.AgentInputKind) bool {
	switch kind {
	case leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE,
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK,
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR,
		// Eight programs get the shared memory only with an input, so the run of an Automation would start without it.
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION:
		return true
	default:
		return false
	}
}

// takesMemory reports whether a block can go before an input. A block before a command would hide the
// command from the program, and an answer belongs to its question alone.
func takesMemory(provider agent.Provider, knownCommands []string, kind leapmuxv1.AgentInputKind, text string) bool {
	if !takesMemoryKind(kind) {
		return false
	}
	if provider == nil {
		provider = agent.ProviderDefaults{}
	}
	return !provider.IsCommandText(text, knownCommands)
}

// memoryBlockFor returns the block before an input of a root agent, and stores with the input what
// the block says. Call it directly before the delivery, after the process is ready: a start can
// change the session.
func (svc *Service) memoryBlockFor(item inputqueue.DispatchItem, text string) string {
	if !takesMemoryKind(item.Kind) || agent.DefaultIsCommandText(text, nil) {
		return ""
	}
	ctx := bgCtx()
	present, ok, err := svc.presentMemoryOf(ctx, item.AgentID)
	if err != nil {
		slog.Error("cannot compare the shared memory with what the session knows; the input goes without it", "agent_id", item.AgentID, "error", err)
	}
	if err != nil || !ok {
		return ""
	}
	if agent.MayStartCommand(strings.TrimSpace(text)) {
		p := agent.ProviderOrDefault(present.provider)
		plugin := svc.Agents.Registry().Plugin(p)
		if !takesMemory(plugin, svc.knownCommandNamesForAgent(ctx, item.AgentID, p), item.Kind, text) {
			return ""
		}
	}
	block := memory.Block(present.known, present.view)
	if block.Text == "" {
		return ""
	}
	if svc.memorySupport(present.provider).KeepsBlocks {
		known := present.sinceStart()
		if err := svc.rememberTheLost(ctx, present.view, known); err != nil {
			slog.Error("cannot read what the session knows; the input goes without the shared memory", "agent_id", item.AgentID, "error", err)
			return ""
		}
		block = memory.Block(known, present.view)
	}
	record := &leapmuxv1.MemoryBlock{}
	for _, o := range block.Objects {
		record.Objects = append(record.Objects, &leapmuxv1.MemoryBlockObject{ObjectId: seal.MemoryObjectPrefix + o.ID, ChangeId: o.ChangeID})
	}
	if err := svc.InputQueue.SetMemoryBlock(ctx, item.AgentID, item.ID, record); err != nil {
		slog.Error("cannot store what the memory block of an input says; the input goes without the block", "agent_id", item.AgentID, "error", err)
		return ""
	}
	return block.Text
}

// noteOwnMemoryWrites records an agent's own synchronous entry writes in agent_memory_objects so
// its next user input does not echo those exact changes back as a <leapmux-memory> diff block.
// Providers with KeepsBlocks are skipped because forgetMemoryBlocks is a no-op for them and they
// rely on explicit delivery to survive compaction.
func (svc *Service) noteOwnMemoryWrites(ctx context.Context, agentID string, versions []accountstore.Version) {
	if len(versions) == 0 {
		return
	}
	row, err := svc.memoryAgent(ctx, agentID)
	if err != nil || svc.memorySupport(row.AgentProvider).KeepsBlocks {
		return
	}
	var entryVersions []accountstore.Version
	for _, v := range versions {
		if v.Object.GetMemoryEntry() != nil && v.ChangeID != "" {
			entryVersions = append(entryVersions, v)
		}
	}
	if len(entryVersions) == 0 {
		return
	}
	if err := svc.inTransaction(ctx, func(tx *sql.Tx) error {
		q := svc.Queries.WithTx(tx)
		if err := q.EnsurePresentMemorySession(ctx, agentID); err != nil {
			return err
		}
		for _, v := range entryVersions {
			state := leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_HOLDS
			changeID := sql.NullString{String: v.ChangeID, Valid: true}
			if v.Object.GetDeleted() {
				state = leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_GONE
				changeID = sql.NullString{}
			}
			if err := q.PutMemoryBlockObject(ctx, db.PutMemoryBlockObjectParams{
				AgentID:       agentID,
				ObjectID:      v.Object.GetObjectId(),
				BlockState:    &state,
				BlockChangeID: changeID,
				BlockInputID:  "",
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		slog.Error("cannot record own memory writes on session", "agent_id", agentID, "error", err)
	}
}

// ---------------------------------------------------------------------------
// The end of a conversation
// ---------------------------------------------------------------------------

// forgetMemoryBlocks records a compaction: the conversation has lost each block, and only the start
// text is left. A program that keeps the blocks loses nothing. It runs in the transaction of the row
// that shows the compaction.
func (h *OutputHandler) forgetMemoryBlocks(ctx context.Context, q *db.Queries, agentID, sessionID string, provider leapmuxv1.AgentProvider) error {
	if registration, ok := h.agents.Registry().Registration(provider); ok && registration.Memory.KeepsBlocks {
		return nil
	}
	if err := errors.Join(
		q.ForgetMemoryBlocksOfSession(ctx, db.ForgetMemoryBlocksOfSessionParams{AgentID: agentID, AgentSessionID: sessionID}),
		q.DeleteMemoryObjectsOfBlocks(ctx, db.DeleteMemoryObjectsOfBlocksParams{AgentID: agentID, AgentSessionID: sessionID}),
	); err != nil {
		return fmt.Errorf("record that a compaction removed the memory: %w", err)
	}
	return nil
}
