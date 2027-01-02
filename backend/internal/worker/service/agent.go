package service

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/channel"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	launchcheck "github.com/leapmux/leapmux/internal/worker/launch"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
	"github.com/leapmux/leapmux/util/validate"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

// agentShell returns the resolved default shell path for agent options.
func (svc *Service) agentShell() string {
	return terminal.ResolveDefaultShell()
}

// agentLoginShell returns whether the agent should use interactive+login shell flags.
func (svc *Service) agentLoginShell() bool {
	return svc.UseLoginShell
}

// baseAgentOptions builds an agent.Options pre-filled with the per-agent identity
// (agentID, workingDir, provider) and the shared launch-environment block -- timeouts,
// shell, and home dir -- that every launch / restart / clear-context / relaunch path
// repeats verbatim. Callers overlay the per-site fields (Session, Options,
// ExtraEnv) on the returned value, so a new launch-environment field or a renamed
// timeout accessor is a one-line change here instead of five parallel edits that one
// path would eventually drift on.
func (svc *Service) baseAgentOptions(agentID, workingDir string, provider leapmuxv1.AgentProvider) agent.Options {
	return agent.Options{
		AgentID:        agentID,
		WorkingDir:     workingDir,
		AgentProvider:  provider,
		StartupTimeout: svc.agentStartupTimeout(),
		APITimeout:     svc.agentAPITimeout(),
		Shell:          svc.agentShell(),
		LoginShell:     svc.agentLoginShell(),
		HomeDir:        svc.HomeDir,
	}
}

// deduplicateNonEmpty returns the unique non-empty strings in order of first appearance.
func deduplicateNonEmpty(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, value := range ids {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// registerAgentHandlers registers all agent-related inner RPC handlers.
func registerAgentHandlers(d ownerOnlyRegistrar, svc *Service) {
	failoverRule := d.r.agentRule(leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure, dispatchTracked,
		func(ctx context.Context, caller channel.Caller, req *leapmuxv1.FailoverAgentRequest, sender channel.ResponseWriter) {
			svc.handleFailoverAgent(ctx, caller, req, failoverRule, sender)
		})
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerAgentServiceAskSideChatProcedure, dispatchTracked, sideChatOwnerRefusal, svc.handleAskSideChat)
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerAgentServiceStopSideChatProcedure, dispatchTracked, sideChatOwnerRefusal, svc.handleStopSideChat)
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerAgentServiceDeleteSideChatProcedure, dispatchTracked, sideChatOwnerRefusal, svc.handleDeleteSideChat)
	// These only read, and Shutdown must not wait for an open watch.
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerAgentServiceWatchSideChatProcedure, dispatchPlain, sideChatOwnerRefusal, svc.handleWatchSideChat)
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerAgentServiceListSideChatsProcedure, dispatchPlain, sideChatOwnerRefusal, svc.handleListSideChats)
	registerLiveDirectAccount(d, leapmuxv1connect.WorkerAgentServiceListSideChatStepsProcedure, dispatchPlain, sideChatOwnerRefusal, svc.handleListSideChatSteps)
	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceReconcileAgentMessagesProcedure, svc.reconcileAgentMessages)
	registerAgentInputQueueHandlers(d, svc)
	registerAgentSearchHandlers(d, svc)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, dispatchTracked,
		svc.handleOpenAgent)

	// SendAgentRawMessage forwards a provider-shaped raw message (Codex
	// interrupt frames etc.) to the agent subprocess. The forward + any
	// synthetic-message persistence must complete past a client
	// disconnect; dispatcher ctx is intentionally not threaded.
	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure,
		func(_ context.Context, caller channel.Caller, r *leapmuxv1.SendAgentRawMessageRequest, dbAgent db.Agent, sender channel.ResponseWriter) {
			agentID := r.GetAgentId()
			// A child agent has no process and no raw-control surface; reject.
			if dbAgent.ParentAgentID.Valid {
				sendFailedPrecondition(sender, "this subagent cannot be messaged")
				return
			}
			finish := svc.requireAgentMutation(sender, dbAgent)
			if finish == nil {
				return
			}
			defer finish()
			content := r.GetContent()
			plugin := svc.Agents.Registry().Plugin(dbAgent.AgentProvider)
			if mode, ok := plugin.PermissionModeFromRawInput(content); ok {
				if err := svc.sendRawPermissionMode(agentID, mode, content); err != nil {
					sendFailedPrecondition(sender, err.Error())
					return
				}
				sendProtoResponse(sender, &leapmuxv1.SendAgentRawMessageResponse{})
				return
			}
			isInterrupt := svc.Agents.Registry().IsInterrupt(dbAgent.AgentProvider, content)
			// A raw message starts the program, and it is no input that continues an ended run.
			if !isInterrupt {
				if err := svc.refuseProgramStart(bgCtx(), caller, agentID); err != nil {
					sendStatusError(sender, err)
					return
				}
			}
			var stop *agentStopRequest
			target, err := func() (agent.StopTarget, error) {
				unlock := svc.Agents.LockAgent(agentID)
				defer unlock()
				mutation := changeSettings
				if isInterrupt {
					mutation = interruptProcess
				}
				target, err := svc.admitRestartMutation(agentID, mutation)
				if err != nil || !isInterrupt {
					return target, err
				}
				// Admit the stop mark, queue pause and notice for this registration
				// before a restart can take ownership of the tab.
				stop = svc.Output.NoteAgentStopRequested(agentID, agentID)
				svc.pauseInputQueueForStop(agentID)
				if notice := plugin.SyntheticInterruptNotice(); notice != "" {
					svc.enqueueSyntheticUserMessage(agentID, dbAgent.AgentProvider, notice)
				}
				return target, nil
			}()
			if err != nil {
				sendFailedPrecondition(sender, err.Error())
				return
			}
			if isInterrupt {
				svc.Watchers.DrainAgentEvents(agentID)
			}

			// A raw message answers no control request, so it states no
			// request instance: AnswerControl is the one path of an answer.
			deliver := func(data []byte) error {
				if stop != nil {
					return target.SendRawInput(agent.RawInput{Data: data, Stop: stop.Context()})
				}
				if target.InstanceID() == "" {
					unlock := svc.Agents.LockAgent(agentID)
					defer unlock()
					var err error
					target, err = svc.admitRestartMutation(agentID, changeSettings)
					if err != nil {
						return err
					}
				}
				return target.SendRawInput(agent.RawInput{Data: data})
			}
			if err := svc.handleControlRequestMessage(agentID, dbAgent.AgentProvider, content, deliver); err != nil {
				if stop != nil {
					stop.Failed()
				}
				sendFailedPrecondition(sender, err.Error())
				return
			}
			if stop != nil {
				stop.Delivered(target)
				stop.SettleIdleRootStop()
			}
			sendProtoResponse(sender, &leapmuxv1.SendAgentRawMessageResponse{})
		})

	// ListAgents is a synchronous read-only handler: the response shape is
	// the only side effect, so the inbound dispatcher ctx is threaded
	// through the DB and git probes. A mid-call client disconnect cancels
	// the remaining work instead of wasting subprocess forks against
	// BatchGetGitStatus.
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListAgentsRequest, sender channel.ResponseWriter) {
		tabIDs := r.GetTabIds()
		spawnerIDs := deduplicateNonEmpty(r.GetSpawnedByAgentIds())
		if len(tabIDs) == 0 && len(spawnerIDs) == 0 {
			sendProtoResponse(sender, &leapmuxv1.ListAgentsResponse{})
			return
		}

		selected, err := svc.Queries.ListAgentSelections(ctx, append(slices.Clone(tabIDs), spawnerIDs...))
		if err != nil {
			slog.Error("failed to read agent selectors", "error", err)
			sendInternalError(sender, "failed to list agents")
			return
		}
		liveByID := make(map[string]db.Agent, len(selected))
		deniedAliases := make(map[string]bool)
		for _, row := range selected {
			live, err := svc.liveAgentAttempt(ctx, caller.UserID, row)
			if errors.Is(err, sql.ErrNoRows) {
				deniedAliases[row.ID] = true
				continue
			}
			if err != nil {
				slog.Error("failed to resolve an agent selector", "agent_id", row.ID, "error", err)
				sendInternalError(sender, "failed to list agents")
				return
			}
			if !live.ClosedAt.Valid {
				liveByID[row.ID] = live
			}
		}

		var agents []db.Agent
		found := make(map[string]bool, len(tabIDs))
		for _, tabID := range tabIDs {
			if row, ok := liveByID[tabID]; ok && !found[row.ID] {
				found[row.ID] = true
				agents = append(agents, row)
			}
		}
		seenSpawners := make(map[string]bool, len(spawnerIDs))
		for _, spawnerID := range spawnerIDs {
			if deniedAliases[spawnerID] {
				continue
			}
			if row, ok := liveByID[spawnerID]; ok {
				spawnerID = row.ID
			}
			if seenSpawners[spawnerID] {
				continue
			}
			seenSpawners[spawnerID] = true
			spawned, err := svc.Queries.ListAgentsBySpawnedBy(ctx, spawnerID)
			if err != nil {
				slog.Error("failed to list agents by spawner", "spawned_by_agent_id", spawnerID, "error", err)
				sendInternalError(sender, "failed to list agents")
				return
			}
			for i := range spawned {
				if !found[spawned[i].ID] {
					found[spawned[i].ID] = true
					agents = append(agents, spawned[i])
				}
			}
		}

		var descendantIDs []string
		if r.GetIncludeDescendants() {
			parentSeen := make(map[string]bool, len(tabIDs)+len(agents))
			parentIDs := make([]sql.NullString, 0, len(tabIDs)+len(agents))
			for _, tid := range tabIDs {
				if deniedAliases[tid] {
					continue
				}
				if row, ok := liveByID[tid]; ok {
					tid = row.ID
				}
				if !parentSeen[tid] {
					parentSeen[tid] = true
					parentIDs = append(parentIDs, sql.NullString{String: tid, Valid: true})
				}
			}
			for i := range agents {
				if !parentSeen[agents[i].ID] {
					parentSeen[agents[i].ID] = true
					parentIDs = append(parentIDs, sql.NullString{String: agents[i].ID, Valid: true})
				}
			}
			if len(parentIDs) > 0 {
				descIDs, descErr := svc.Queries.ListDescendantAgentIDsByParentIDs(ctx, parentIDs)
				if descErr != nil {
					slog.Error("failed to list descendant agents", "tab_ids", tabIDs, "spawned_by_agent_ids", spawnerIDs, "error", descErr)
					sendInternalError(sender, "failed to list descendant agents")
					return
				}
				descendantIDs = descIDs
			}
		}

		if len(descendantIDs) > 0 {
			extraAgents, err := svc.Queries.ListAgentsByIDs(ctx, descendantIDs)
			if err != nil {
				slog.Error("failed to list agents", "tab_ids", tabIDs, "spawned_by_agent_ids", spawnerIDs, "error", err)
				sendInternalError(sender, "failed to list agents")
				return
			}
			for i := range extraAgents {
				if !found[extraAgents[i].ID] {
					found[extraAgents[i].ID] = true
					agents = append(agents, extraAgents[i])
				}
			}
		}

		if r.GetLineageOnly() {
			lineage := make([]*leapmuxv1.AgentInfo, 0, len(agents))
			for _, row := range agents {
				lineage = append(lineage, &leapmuxv1.AgentInfo{
					Id: row.ID, WorkerId: svc.WorkerID,
					ParentAgentId: row.ParentAgentID.String, SpawnedByAgentId: row.SpawnedByAgentID,
				})
			}
			sendProtoResponse(sender, &leapmuxv1.ListAgentsResponse{Agents: lineage, Verdicts: tabHydrationVerdicts(tabIDs, found)})
			return
		}

		// Run git FIRST. It is the one slow step of this call: a large working
		// tree takes seconds. The reply leaves the Worker after the last step, and
		// the client takes it as the state of the agent. A status that the call read
		// before git is older than every event that the Worker broadcast while git
		// ran. A client that applied such an event, such as the ACTIVE at the end of
		// a startup, then takes the older reply over it, and nothing sends the event
		// again. The status below is therefore read after git, with no slow step
		// between the read and the reply.
		//
		// The row of an agent never changes its working directory, so the rows
		// that this call read first give the same directories as a refreshed row.
		workingDirs := make([]string, len(agents))
		for i := range agents {
			workingDirs[i] = agents[i].WorkingDir
		}
		gitStatuses := gitutil.BatchGetGitStatus(ctx, workingDirs)

		// Every row here is an open transcript. A child tab derives ACTIVE from
		// its root process. A root tab derives ACTIVE from its own process.
		//
		// Read the runtime state of every agent now, and keep it until the status
		// is built. The registry comes before the process inside each sample, for
		// the reason that agentLiveness states.
		live := make([]agentLiveness, len(agents))
		running := make([]bool, len(agents))
		for i := range agents {
			live[i] = svc.agentLivenessOf(&agents[i])
			running[i] = live[i].running
		}
		// Read the rows of the running agents AFTER the sample.
		// A startup stores its session ID, and registers its process only after
		// that, so a row read after the sample states the ID that the process owns.
		// The rows above predate the sample, and a startup that completed in
		// between left an ACTIVE agent with no session ID.
		if err := svc.refreshRunningAgentRows(ctx, agents, running); err != nil {
			slog.Error("failed to refresh running agents", "tab_ids", tabIDs, "error", err)
			sendInternalError(sender, "failed to list agents")
			return
		}

		facts := svc.readAgentFacts(ctx, agents)
		protoAgents := make([]*leapmuxv1.AgentInfo, 0, len(agents))
		for i := range agents {
			// agentToProto -> optionGroupsForAgent -> optionGroupsView already preloads the
			// cached option-group catalog from the DB for an inactive agent (and decodes
			// option_groups exactly once), so no separate PreloadCache is needed here -- a
			// second one would decode and re-seed every closed agent's catalog redundantly.
			protoAgents = append(protoAgents, svc.agentToProtoWithFacts(&agents[i], live[i], gitStatuses[i], facts))
		}

		sendProtoResponse(sender, &leapmuxv1.ListAgentsResponse{
			Agents:   protoAgents,
			Verdicts: tabHydrationVerdicts(tabIDs, found),
		})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerAgentServiceInspectAgentActivityProcedure, dispatchPlain,
		func(ctx context.Context, _ channel.Caller, r *leapmuxv1.InspectAgentActivityRequest, sender channel.ResponseWriter) {
			ids := deduplicateNonEmpty(r.GetTabIds())
			if len(ids) == 0 {
				sendProtoResponse(sender, &leapmuxv1.InspectAgentActivityResponse{})
				return
			}
			rows, err := svc.Queries.ListAgentsByIDs(ctx, ids)
			if err != nil {
				slog.Error("failed to read agents for activity inspection", "error", err)
				sendInternalError(sender, "could not inspect agent activity")
				return
			}
			found := make(map[string]bool, len(rows))
			activity := make([]*leapmuxv1.AgentActivityInspection, 0, len(rows))
			for _, row := range rows {
				root := row.ID
				if row.ParentAgentID.Valid {
					root = svc.rootAgentIDFor(ctx, row.ID)
				}
				exact, published := svc.Output.agentActivityForReply(ctx, row.ID, root)
				found[row.ID] = true
				activity = append(activity, &leapmuxv1.AgentActivityInspection{
					TabId: row.ID, ActivityState: exact.State, PublishedActivityState: published,
				})
			}
			sendProtoResponse(sender, &leapmuxv1.InspectAgentActivityResponse{
				Agents: activity, Verdicts: tabHydrationVerdicts(ids, found),
			})
		})

	// ListAgentMessages is a synchronous read-only paginated handler: the
	// response shape is the only side effect, so the inbound dispatcher
	// ctx is threaded through every DB read. A mid-call client disconnect
	// cancels the remaining page query instead of wasting DB load.
	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure,
		func(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListAgentMessagesRequest, agentRow db.Agent, sender channel.ResponseWriter) {
			if r.GetIncludeClosed() {
				if err := svc.allowClosedAgentRead(ctx, caller.UserID, agentRow); err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						sendNotFoundError(sender, "the closed agent is unavailable")
					} else {
						slog.Error("failed to verify closed agent ownership", "agent_id", agentRow.ID, "error", err)
						sendInternalError(sender, "failed to verify closed agent ownership")
					}
					return
				}
			} else if r.GetHistoricalAttempt() {
				if err := svc.allowExactAttemptRead(ctx, caller.UserID, agentRow); err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						sendNotFoundError(sender, "the historical agent attempt is unavailable")
					} else {
						slog.Error("failed to verify historical agent attempt", "agent_id", agentRow.ID, "error", err)
						sendInternalError(sender, "failed to verify historical agent attempt")
					}
					return
				}
			} else {
				var ok bool
				agentRow, ok = svc.requireLiveAgentAttempt(ctx, caller.UserID, agentRow, sender)
				if !ok {
					return
				}
			}
			if agentRow.ClosedAt.Valid && !r.GetHistoricalAttempt() && !r.GetIncludeClosed() {
				sendProtoResponse(sender, &leapmuxv1.ListAgentMessagesResponse{})
				return
			}

			// Resolve the anchor + cursor + caller limit to a query plan. The routing
			// and the cursor/limit clamps are pure (resolveMessagePage), so they're
			// unit tested without a DB; this handler only runs the selected query and
			// plumbs the result.
			plan := resolveMessagePage(r.GetAnchor(), r.GetCursorSeq(), int64(r.GetLimit()))

			if r.GetReplyInputId() != "" {
				if r.GetAnchor() != leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_OLDEST || r.GetCursorSeq() != 0 || r.GetReplyCursor() < 0 {
					sendInvalidArgument(sender, "select an oldest page and use only the reply cursor")
					return
				}
			} else if r.GetReplyCursor() != 0 || r.ReplyCursorCanonical != nil {
				sendInvalidArgument(sender, "reply_cursor requires an input ID")
				return
			}
			page, err := svc.messagePage(ctx, r, agentRow, plan)
			if err != nil {
				sendInternalError(sender, err.Error())
				return
			}
			sendProtoResponse(sender, page)
		})

	registerLiveAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceGetAgentSnapshotProcedure, dispatchPlain,
		func(ctx context.Context, _ channel.Caller, _ *leapmuxv1.GetAgentSnapshotRequest, agentRow db.Agent, sender channel.ResponseWriter) {
			if agentRow.ClosedAt.Valid {
				sendProtoResponse(sender, &leapmuxv1.GetAgentSnapshotResponse{})
				return
			}
			snap := svc.loadAgentSnapshot(ctx, agentRow)
			sendProtoResponse(sender, &leapmuxv1.GetAgentSnapshotResponse{
				Todos:           snap.todos,
				BackgroundTasks: snap.backgroundTasks,
				Goal:            snap.goal,
			})
		})

	// GetAgentMessages fetches rows for a batch of sequence lookups, stopping
	// before the first lookup whose rows would exceed the channel payload budget.
	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure,
		func(ctx context.Context, caller channel.Caller, r *leapmuxv1.GetAgentMessagesRequest, agentRow db.Agent, sender channel.ResponseWriter) {
			if r.GetIncludeClosed() {
				if err := svc.allowClosedAgentRead(ctx, caller.UserID, agentRow); err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						sendNotFoundError(sender, "the closed agent is unavailable")
					} else {
						slog.Error("failed to verify closed agent ownership", "agent_id", agentRow.ID, "error", err)
						sendInternalError(sender, "failed to verify closed agent ownership")
					}
					return
				}
			} else {
				var ok bool
				agentRow, ok = svc.requireLiveAgentAttempt(ctx, caller.UserID, agentRow, sender)
				if !ok {
					return
				}
			}
			agentID := agentRow.ID
			lookups := r.GetLookups()

			var totalRows int64
			for _, lookup := range lookups {
				if lookup.GetSeq() < 1 {
					sendInvalidArgument(sender, "lookup seq must be at least 1")
					return
				}
				if lookup.GetPrecedingRows() < 0 {
					sendInvalidArgument(sender, "preceding_rows must not be negative")
					return
				}
				totalRows += 1 + int64(lookup.GetPrecedingRows())
				if totalRows > contracts.MessagePageLimit {
					sendInvalidArgument(sender, fmt.Sprintf("requested rows exceed page limit %d", contracts.MessagePageLimit))
					return
				}
			}

			if len(lookups) == 0 {
				sendProtoResponse(sender, &leapmuxv1.GetAgentMessagesResponse{})
				return
			}

			// Return no messages for closed agents unless include_closed is requested
			// (mirrors ListAgentMessages), with every lookup counted as served.
			if agentRow.ClosedAt.Valid && !r.GetIncludeClosed() {
				sendProtoResponse(sender, &leapmuxv1.GetAgentMessagesResponse{
					ServedLookups: int32(len(lookups)),
				})
				return
			}

			tx, txErr := svc.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if txErr != nil {
				slog.Error("failed to start get agent messages read transaction", "agent_id", agentID, "error", txErr)
				sendInternalError(sender, "failed to get messages")
				return
			}
			defer func() { _ = tx.Rollback() }()
			queries := svc.Queries.WithTx(tx)

			budget := svc.payloadBudget(sender)
			var usedBytes int64
			bySeq := make(map[int64]*leapmuxv1.AgentChatMessage)
			var served int32

			for _, lookup := range lookups {
				var candidates []db.Message
				if _, exists := bySeq[lookup.GetSeq()]; !exists {
					row, err := queries.GetMessageByAgentIDAndSeq(ctx, db.GetMessageByAgentIDAndSeqParams{
						AgentID: agentID,
						Seq:     lookup.GetSeq(),
					})
					if err != nil {
						if !errors.Is(err, sql.ErrNoRows) {
							slog.Error("failed to get agent message", "agent_id", agentID, "seq", lookup.GetSeq(), "error", err)
							sendInternalError(sender, "failed to get messages")
							return
						}
					} else {
						candidates = append(candidates, row)
					}
				}
				if lookup.GetPrecedingRows() > 0 {
					prevRows, err := queries.ListMessagesByAgentIDReverse(ctx, db.ListMessagesByAgentIDReverseParams{
						AgentID: agentID,
						Seq:     lookup.GetSeq(),
						Limit:   int64(lookup.GetPrecedingRows()),
					})
					if err != nil {
						slog.Error("failed to list preceding agent messages", "agent_id", agentID, "seq", lookup.GetSeq(), "error", err)
						sendInternalError(sender, "failed to get messages")
						return
					}
					candidates = append(candidates, prevRows...)
				}

				newMessages := make([]*leapmuxv1.AgentChatMessage, 0, len(candidates))
				var addedBytes int64
				exceeded := false
				for i := range candidates {
					if _, exists := bySeq[candidates[i].Seq]; exists {
						continue
					}
					message, supplement, err := messageToProtoWithSupplement(&candidates[i], agentRow.AgentProvider)
					if err != nil {
						slog.Error("prepare the requested transcript message", "agent_id", agentID, "message_id", candidates[i].ID, "error", err)
						sendInternalError(sender, "failed to prepare transcript message")
						return
					}
					if r.GetIncludeReplyText() {
						message.ReplyText = svc.replyTextOf(message, supplement)
					}
					addedBytes += int64(proto.Size(message))
					if usedBytes+addedBytes > budget {
						exceeded = true
						break
					}
					newMessages = append(newMessages, message)
				}

				if exceeded {
					break
				}
				usedBytes += addedBytes
				for _, message := range newMessages {
					bySeq[message.GetSeq()] = message
				}
				served++
			}

			if commitErr := tx.Commit(); commitErr != nil {
				slog.Error("failed to finish get agent messages read transaction", "agent_id", agentID, "error", commitErr)
				sendInternalError(sender, "failed to get messages")
				return
			}

			messages := make([]*leapmuxv1.AgentChatMessage, 0, len(bySeq))
			for _, message := range bySeq {
				messages = append(messages, message)
			}
			slices.SortFunc(messages, func(a, b *leapmuxv1.AgentChatMessage) int {
				return cmp.Compare(a.GetSeq(), b.GetSeq())
			})
			sendProtoResponse(sender, &leapmuxv1.GetAgentMessagesResponse{
				Messages:      messages,
				ServedLookups: served,
			})
		})

	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceGetAgentSessionInfoProcedure,
		func(_ context.Context, _ channel.Caller, r *leapmuxv1.GetAgentSessionInfoRequest, agentRow db.Agent, sender channel.ResponseWriter) {
			if agentRow.ClosedAt.Valid {
				sendProtoResponse(sender, &leapmuxv1.GetAgentSessionInfoResponse{SessionInfoJson: "{}"})
				return
			}
			info := svc.Output.SessionInfoSnapshot(r.GetAgentId())
			if len(info) == 0 {
				sendProtoResponse(sender, &leapmuxv1.GetAgentSessionInfoResponse{SessionInfoJson: "{}"})
				return
			}
			raw, err := json.Marshal(info)
			if err != nil {
				slog.Error("failed to marshal agent session info", "agent_id", r.GetAgentId(), "error", err)
				sendInternalError(sender, "failed to encode agent session info")
				return
			}
			sendProtoResponse(sender, &leapmuxv1.GetAgentSessionInfoResponse{SessionInfoJson: string(raw)})
		})

	registerLiveAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceGetAgentSpanMessagesProcedure, dispatchPlain,
		func(ctx context.Context, _ channel.Caller, r *leapmuxv1.GetAgentSpanMessagesRequest, agentRow db.Agent, sender channel.ResponseWriter) {
			if strings.TrimSpace(r.GetSpanId()) == "" {
				sendInvalidArgument(sender, "span_id must not be empty")
				return
			}
			if agentRow.ClosedAt.Valid {
				sendProtoResponse(sender, &leapmuxv1.GetAgentSpanMessagesResponse{})
				return
			}
			rows, err := svc.Queries.ListMessagesByAgentAndSpan(ctx, db.ListMessagesByAgentAndSpanParams{
				AgentID: agentRow.ID, AgentSessionID: r.GetAgentSessionId(), SpanID: r.GetSpanId(),
			})
			if err != nil {
				slog.Error("Get related tool messages", "agent_id", agentRow.ID, "error", err)
				sendInternalError(sender, "failed to get related tool messages")
				return
			}
			messages := make([]*leapmuxv1.AgentChatMessage, 0, len(rows))
			for i := range rows {
				message, supplement, err := messageToProtoWithSupplement(&rows[i], agentRow.AgentProvider)
				if err != nil {
					slog.Error("prepare the related transcript message", "agent_id", agentRow.ID, "message_id", rows[i].ID, "error", err)
					sendInternalError(sender, "failed to prepare transcript message")
					return
				}
				if r.GetIncludeReplyText() {
					message.ReplyText = svc.replyTextOf(message, supplement)
				}
				messages = append(messages, message)
			}
			sendProtoResponse(sender, &leapmuxv1.GetAgentSpanMessagesResponse{Messages: messages})
		})

	// ListLandmarks returns every landmark row of the agent plus its whole-history
	// sequence range. Plain indexed SQL -- no content decompression -- because
	// landmark_kind and completion are set at write time.
	registerLiveAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceListLandmarksProcedure, dispatchPlain,
		func(ctx context.Context, _ channel.Caller, _ *leapmuxv1.ListLandmarksRequest, agentRow db.Agent, sender channel.ResponseWriter) {
			agentID := agentRow.ID

			// Return empty for closed agents with a present 0 range so the client
			// does not treat it as an indeterminate DB error and reschedule.
			if agentRow.ClosedAt.Valid {
				zeroSeq := int64(0)
				sendProtoResponse(sender, &leapmuxv1.ListLandmarksResponse{MinSeq: &zeroSeq, MaxSeq: &zeroSeq})
				return
			}

			tx, txErr := svc.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if txErr != nil {
				slog.Error("failed to start landmarks read transaction", "agent_id", agentID, "error", txErr)
				sendInternalError(sender, "failed to list landmarks")
				return
			}
			queries := svc.Queries.WithTx(tx)

			// Returns all landmarks in one response; cursor pagination for sessions
			// with tens of thousands of landmarks is tracked in
			// https://github.com/leapmux/leapmux/issues/723.
			rows, landmarksErr := queries.ListLandmarksByAgentID(ctx, agentID)
			if landmarksErr != nil {
				_ = tx.Rollback()
				slog.Error("failed to list landmarks", "agent_id", agentID, "error", landmarksErr)
				sendInternalError(sender, "failed to list landmarks")
				return
			}
			landmarks := make([]*leapmuxv1.Landmark, 0, len(rows))
			for i := range rows {
				storedKind := workerdb.StorageEnumValue(rows[i].LandmarkKind)
				completion := workerdb.StorageEnumValue(rows[i].Completion)
				landmarks = append(landmarks, &leapmuxv1.Landmark{
					Seq:        rows[i].Seq,
					Kind:       agent.EffectiveLandmarkKind(storedKind, completion),
					Completion: completion,
					CreatedAt:  timefmt.Format(rows[i].CreatedAt.Time),
				})
			}

			// Two endpoint seeks for the whole-history limits. min/max are left UNSET on error
			// (both together), matching latest_seq's explicit-presence convention.
			var minSeq, maxSeq *int64
			if seqRange, rangeErr := queries.GetSeqRangeByAgentID(ctx, agentID); rangeErr != nil {
				slog.Warn("failed to read seq range for landmarks response", "agent_id", agentID, "error", rangeErr)
			} else {
				minSeq, maxSeq = &seqRange.MinSeq, &seqRange.MaxSeq
			}
			if commitErr := tx.Commit(); commitErr != nil {
				slog.Error("failed to finish landmarks read transaction", "agent_id", agentID, "error", commitErr)
				sendInternalError(sender, "failed to list landmarks")
				return
			}

			sendProtoResponse(sender, &leapmuxv1.ListLandmarksResponse{
				Landmarks: landmarks,
				MinSeq:    minSeq,
				MaxSeq:    maxSeq,
			})
		})

	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceGetAgentReadPositionProcedure,
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.GetAgentReadPositionRequest, agentRow db.Agent, sender channel.ResponseWriter) {
			readAt := ""
			if agentRow.ReadAt.Valid {
				readAt = timefmt.Format(agentRow.ReadAt.Time)
			}
			sendProtoResponse(sender, &leapmuxv1.GetAgentReadPositionResponse{
				Seq:    agentRow.ReadSeq,
				ReadAt: readAt,
			})
		})

	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceAdvanceAgentReadPositionProcedure,
		func(ctx context.Context, _ channel.Caller, r *leapmuxv1.AdvanceAgentReadPositionRequest, agentRow db.Agent, sender channel.ResponseWriter) {
			if r.GetSeq() < 0 {
				sendInvalidArgument(sender, "seq must not be negative")
				return
			}
			if agentRow.ClosedAt.Valid {
				sendProtoResponse(sender, &leapmuxv1.AdvanceAgentReadPositionResponse{})
				return
			}
			now := svc.Clock.Now()
			if _, err := svc.Queries.AdvanceAgentReadPosition(ctx, db.AdvanceAgentReadPositionParams{
				Seq:    r.GetSeq(),
				ReadAt: sqltime.NewSQLiteNullTime(&now),
				ID:     agentRow.ID,
			}); err != nil {
				slog.Error("failed to advance agent read position", "agent_id", agentRow.ID, "seq", r.GetSeq(), "error", err)
				sendInternalError(sender, "failed to advance agent read position")
				return
			}
			svc.publishAgentState(bgCtx(), agentRow.ID, "", 0)
			sendProtoResponse(sender, &leapmuxv1.AdvanceAgentReadPositionResponse{})
		})

	// RenameAgent persists the new title and publishes an updated AgentStateLevel
	// to the owner's subscribed clients. The DB write + publish
	// must complete past a client disconnect (otherwise sibling clients
	// would miss the rename); dispatcher ctx is intentionally not threaded.
	// registerAgentGuardedByID, not registerAgentGuarded: the handler needs no
	// agent field on the path that stores a title. The full-row gate runs
	// `SELECT *`, which copies the agent's `options` and `option_groups` JSON
	// columns out of SQLite -- for an agent with a large option-group catalog
	// that is several KB per rename, discarded immediately. This is the case
	// the package's own note on requireAgentID describes. The one field the
	// handler ever reads is the title, only on the empty-title path, through
	// the single-column GetAgentTitle.
	registerAgentGuardedByID(d, leapmuxv1connect.WorkerAgentServiceRenameAgentProcedure, dispatchPlain,
		func(_ context.Context, caller channel.Caller, r *leapmuxv1.RenameAgentRequest, sender channel.ResponseWriter) {
			agentID := r.GetAgentId()
			if err := validatePrivateClientMeta(r.GetClientId(), r.GetClientSeq()); err != nil {
				sendInvalidArgument(sender, err.Error())
				return
			}

			// Clean the title, never refuse it -- the same rule OpenAgent and
			// the plan auto-rename apply. An empty result means the request
			// carried nothing that survives cleaning, so the stored title
			// stays as it is: writing "" would leave the tab with no name at
			// all, and there is no better title available here. The handler
			// answers OK because the rename is a no-op, not a failure.
			title := validate.CleanName(r.GetTitle())
			if title == "" {
				slog.Debug("ignoring agent rename to an empty title", "agent_id", agentID)
				// The reply reports the title that is IN FORCE, which on this
				// path is the one the row already holds -- not the empty
				// string the handler refused to store. A client that cannot
				// apply the cleaning rule itself reads this field to learn
				// what the tab is called, so reporting "" here would make the
				// field lie in the one case the client cannot work out alone.
				current, err := svc.Queries.GetAgentTitle(bgCtx(), agentID)
				if err != nil {
					// requireAgentID already proved the row exists, so this
					// is a real DB fault, or another caller deleted the row
					// between the two reads. The handler cannot state the
					// effective title, so it reports the failure rather than
					// answer with "".
					slog.Error("failed to read agent title", "agent_id", agentID, "error", err)
					if errors.Is(err, sql.ErrNoRows) {
						sendNotFoundError(sender, "agent not found")
					} else {
						sendInternalError(sender, "failed to read agent title")
					}
					return
				}
				if r.GetClientId() != "" && r.GetClientSeq() > 0 {
					svc.publishAgentState(bgCtx(), agentID, r.GetClientId(), r.GetClientSeq())
				}
				sendProtoResponse(sender, &leapmuxv1.RenameAgentResponse{Title: current})
				return
			}

			if _, err := svc.Queries.RenameAgent(bgCtx(), db.RenameAgentParams{
				Title: title,
				ID:    agentID,
			}); err != nil {
				slog.Error("failed to rename agent", "agent_id", agentID, "error", err)
				sendInternalError(sender, "failed to rename agent")
				return
			}

			// Broadcast updated AgentStateLevel over the worker-private E2EE bus
			// with atomic client ack so the owner's clients update their tab title
			// without the hub ever seeing the new title string.
			svc.publishAgentState(bgCtx(), agentID, r.GetClientId(), r.GetClientSeq())

			sendProtoResponse(sender, &leapmuxv1.RenameAgentResponse{Title: title})
		})

	// UpdateAgentSettings persists the new settings and (for providers
	// that need it) restarts the agent subprocess. Both must complete past
	// a client disconnect, otherwise the agent ends up in a half-applied
	// state mismatched with the persisted row. Dispatcher ctx is
	// intentionally not threaded.
	registerAgentGuardedByID(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, dispatchPlain,
		func(_ context.Context, caller channel.Caller, r *leapmuxv1.UpdateAgentSettingsRequest, sender channel.ResponseWriter) {
			agentID := r.GetAgentId()
			// Read and update the row in the same lifecycle interval. A cold start
			// commits a pending preset before registration, while holding this lock.
			unlock := sync.OnceFunc(svc.Agents.LockAgent(agentID))
			defer unlock()
			dbAgent, ok := svc.requireAgent(sender, agentID)
			if !ok || refuseArchivedWrite(sender, leapmuxv1.Scope_SCOPE_AGENT_WRITE, dbAgent.WorkspaceArchived, "agent") {
				return
			}
			if dbAgent.ClosedAt.Valid {
				sendFailedPrecondition(sender, "the agent is closed")
				return
			}

			// A virtual child agent has no process and no settings of its own
			// (it inherits the owner's). Reject before the optimistic DB write
			// would persist divergent options to the child row that no live
			// process ever honors.
			if dbAgent.ParentAgentID.Valid {
				sendFailedPrecondition(sender, "a subagent has no settings of its own")
				return
			}

			if err := svc.checkRestartMutation(agentID); err != nil {
				sendFailedPrecondition(sender, err.Error())
				return
			}
			settings := r.GetSettings()
			changesRole, repoRoleInstructions, err := svc.changesRole(bgCtx(), dbAgent, settings)
			if err != nil {
				sendMemoryError(sender, "change the role of an agent", err)
				return
			}
			saveRole := func() bool {
				if !changesRole {
					return true
				}
				if err := svc.Queries.SetAgentRole(bgCtx(), db.SetAgentRoleParams{
					RoleID:                     settings.GetRoleId(),
					RepositoryRoleInstructions: repoRoleInstructions,
					ID:                         agentID,
				}); err != nil {
					slog.Error("failed to save the role of an agent", "agent_id", agentID, "error", err)
					sendInternalError(sender, "failed to save the role of the agent")
					return false
				}
				return true
			}
			if settings.RoleId != nil && len(settings.GetOptions()) == 0 && settings.GetPermissionPreset() == leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
				if !saveRole() {
					return
				}
				unlock()
				svc.publishAgentState(bgCtx(), agentID, "", 0)
				sendProtoResponse(sender, &leapmuxv1.UpdateAgentSettingsResponse{})
				return
			}
			provider := dbAgent.AgentProvider
			// A permission preset is the provider's settings change under a standard
			// name, so it joins the requested options before anything reads them.
			requested, err := svc.Agents.Registry().ApplyPermissionPreset(provider, r.GetSettings().GetPermissionPreset(), r.GetSettings().GetOptions())
			if err != nil {
				sendInvalidArgument(sender, err.Error())
				return
			}
			oldOptions := loadOptions(svc.Agents.Registry(), dbAgent.Options, provider)
			preset := svc.Agents.Registry().PermissionPreset(provider, r.GetSettings().GetPermissionPreset())
			newOptions, err := svc.sanitizeIncomingOptions(&dbAgent, oldOptions, requested, preset)
			if err != nil {
				sendInvalidArgument(sender, err.Error())
				return
			}
			live := svc.Agents.HasAgent(agentID) && !svc.AgentStartup.startupWindowOpen(agentID)
			if preset != nil && !live {
				status, _, _, _ := svc.AgentStartup.status(agentID)
				if status == leapmuxv1.AgentStatus_AGENT_STATUS_STARTING {
					sendFailedPrecondition(sender, "the agent is starting; select the preset again after it starts")
					return
				}
			}
			storedOptions := newOptions
			if preset != nil {
				// Store preset values only after native confirmation. An offline edit
				// saves its selection separately for the next launch.
				storedOptions = newOptions.Clone()
				for id := range preset.GetOptions() {
					if value, ok := oldOptions[id]; ok {
						storedOptions[id] = value
					} else {
						delete(storedOptions, id)
					}
				}
			}

			// Persist ordinary requested options first. A later correction contains only
			// values that the provider confirms. Persist only the axes that this edit
			// changes, via compare-and-swap, so a concurrent server-initiated PersistSettingsRefresh
			// (no shared lock) can't be clobbered by a stale full-map blob and vice versa.
			pending := pendingPresetAfterOptionEdit(svc.Agents.Registry(), dbAgent, requested)
			if preset != nil && !live {
				pending = sql.NullInt64{Int64: int64(preset.GetKind()), Valid: true}
			}
			delta := optionsChangeDelta(oldOptions, storedOptions)
			defer svc.trackSettingsUpdate(agentID)()
			var optimistic optionsCASResult
			if !live || pending != dbAgent.PendingPermissionPreset {
				optimistic, err = writeAgentOptionsAndPendingPreset(bgCtx(), svc.Queries, dbAgent, pending, delta)
			} else {
				optimistic, err = casPersistAgentOptions(bgCtx(), svc.Queries, agentID, dbAgent.Options, delta)
			}
			optimistic.report(agentID)
			if errors.Is(err, errPendingPermissionPresetChanged) {
				sendFailedPrecondition(sender, err.Error())
				return
			}
			if err != nil {
				slog.Error("failed to update agent settings", "agent_id", agentID, "error", err)
				sendInternalError(sender, "failed to update agent settings")
				return
			}
			// Refresh the in-memory row to the blob we just persisted so applySettingsLive's
			// corrective CAS starts from the current row rather than the pre-write snapshot --
			// otherwise its first compare-and-swap is guaranteed to miss (the row already moved)
			// and burns an extra re-read before converging.
			pendingChanged := pending != dbAgent.PendingPermissionPreset
			if !saveRole() {
				return
			}
			dbAgent.Options = optimistic.options
			dbAgent.PendingPermissionPreset = pending
			unlock()

			if !live {
				svc.broadcastSettingsStatusChange(dbAgent)
			} else if pendingChanged || changesRole {
				svc.publishAgentState(bgCtx(), agentID, "", 0)
			}

			// Apply each confirmed correction to the requested options. Keep a requested
			// value when the agent is offline or the provider cannot confirm its readback.
			settledOptions := storedOptions
			applyResult := unresolvedSettingsResult(newOptions)
			if live {
				// Try a live update first; fall back to a full restart for changes the
				// provider can't apply in place (e.g. Claude Code switching to the account's
				// default model, which only a relaunch resolves).
				if settled, result := svc.applySettingsLive(dbAgent, newOptions, storedOptions, preset); result.AppliedLive {
					settledOptions = settled
					applyResult = result
				} else {
					settledOptions, applyResult = svc.applySettingsViaRestart(dbAgent, newOptions, storedOptions, preset)
				}
			}

			// Broadcast the effective stored change. An unresolved axis keeps its
			// requested value until a later provider status corrects it.
			changes := svc.buildSettingsChanges(&dbAgent, oldOptions, settledOptions, sortedOptionKeys(oldOptions, settledOptions), true)
			if len(changes) > 0 {
				svc.Output.PersistLeapMuxNotification(agentID, dbAgent.AgentProvider, map[string]any{
					contracts.NotificationFieldType:    contracts.NotificationTypeSettingsChanged,
					contracts.NotificationFieldChanges: changes,
				})
			}

			// Return each requested or indirectly changed axis. The client applies only
			// confirmed settlements and keeps its optimistic value for unresolved axes.
			settlements := settingsResponseSettlements(oldOptions, requested, newOptions, settledOptions, applyResult)
			sendProtoResponse(sender, &leapmuxv1.UpdateAgentSettingsResponse{
				OptionSettlements:          protoOptionSettlements(settlements),
				PermissionPresetSettlement: permissionPresetSettlement(preset, applyResult.Settlements),
			})
		})

	// A response must finish even if the requesting client disconnects.
	// The saved delivery state distinguishes provider delivery from local recording.
	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceRecordControlResponseProcedure,
		func(_ context.Context, caller channel.Caller, r *leapmuxv1.RecordControlResponseRequest, dbAgent db.Agent, sender channel.ResponseWriter) {
			response, err := svc.recordControlResponse(dbAgent, r)
			if err != nil {
				sendControlError(sender, err)
				return
			}

			sendProtoResponse(sender, response)
		})

	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure,
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.ListControlRequestsRequest, dbAgent db.Agent, sender channel.ResponseWriter) {
			response, err := svc.listControlRequests(dbAgent)
			if err != nil {
				slog.Error("failed to list control requests", "agent_id", dbAgent.ID, "error", err)
				sendInternalError(sender, "failed to list control requests")
				return
			}
			sendProtoResponse(sender, response)
		})

	// An answer must finish even if the requesting client disconnects, as a
	// recording does.
	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceAnswerControlProcedure,
		func(_ context.Context, caller channel.Caller, r *leapmuxv1.AnswerControlRequest, dbAgent db.Agent, sender channel.ResponseWriter) {
			response, err := svc.answerControl(dbAgent, r)
			if err != nil {
				sendControlError(sender, err)
				return
			}
			sendProtoResponse(sender, response)
		})

	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceAnswerControlGroupProcedure,
		func(_ context.Context, caller channel.Caller, r *leapmuxv1.AnswerControlGroupRequest, dbAgent db.Agent, sender channel.ResponseWriter) {
			response, err := svc.answerControlGroup(dbAgent, r)
			if err != nil {
				sendControlError(sender, err)
				return
			}
			sendProtoResponse(sender, response)
		})

	registerAgentGuardedByID(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, dispatchTracked, svc.handleRestartAgent)
	registerAgentGuardedByID(d, leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure, dispatchTracked, svc.handleInspectAgentRestart)

	// The stop must reach the program even if the requesting client disconnects
	// mid-RPC, so interruptAgentTurn gets bgCtx.
	registerAgentGuardedByID(d, leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, dispatchPlain,
		func(_ context.Context, _ channel.Caller, r *leapmuxv1.InterruptAgentRequest, sender channel.ResponseWriter) {
			if _, err := svc.interruptAgentTurn(bgCtx(), r.GetAgentId()); err != nil {
				sendInterruptError(sender, err)
				return
			}
			sendProtoResponse(sender, &leapmuxv1.InterruptAgentResponse{})
		})

	// UpdateAgentGoal sets, clears, pauses or resumes the session goal.
	//
	// It writes no optimistic state. A side-band provider reports its change.
	// A text-route provider returns a message for the durable queue.
	//
	// A child agent has no goal of its own (see ProviderServices.UpsertGoal), so it is
	// refused rather than redirected to its root -- silently acting on a
	// different agent than the one addressed is worse than saying no.
	registerAgentGuardedByID(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentGoalProcedure, dispatchPlain,
		func(_ context.Context, caller channel.Caller, r *leapmuxv1.UpdateAgentGoalRequest, sender channel.ResponseWriter) {
			agentID := r.GetAgentId()
			action, ok := agent.GoalActionFromProto(r.GetAction())
			if !ok {
				sendInvalidArgument(sender, "unknown session-goal action")
				return
			}
			// Sanitized, then REFUSED when it is too long -- not truncated.
			//
			// A truncation here would store and send text the user did not
			// write, and they would have no way to see that it happened: the
			// dialog would show one objective and the card another. The browser
			// measures the same limit in the same unit and disables its submit
			// button, so reaching this branch means a client that did not.
			//
			// GoalUpdate.Clean still truncates on the report path, and that
			// asymmetry is deliberate: there the writer is a PROVIDER whose
			// report cannot be refused without losing the goal entirely.
			objective := strings.TrimSpace(validate.StripUnreadable(r.GetObjective(), 0))
			if action == agent.GoalActionSet && objective == "" {
				sendInvalidArgument(sender, "a session goal needs an objective")
				return
			}
			if len(objective) > contracts.GoalObjectiveByteLimit {
				sendInvalidArgument(sender, fmt.Sprintf(
					"a session goal is limited to %d bytes", contracts.GoalObjectiveByteLimit))
				return
			}
			dbAgent, err := svc.Queries.GetAgentByID(bgCtx(), agentID)
			if err != nil {
				sendNotFoundError(sender, "agent not found")
				return
			}
			if dbAgent.ParentAgentID.Valid {
				sendFailedPrecondition(sender, "a subagent has no session goal")
				return
			}
			// A side-band provider performs the action now. A text-route provider
			// returns command text that takes effect after queue delivery.
			command, err := svc.Agents.UpdateGoal(agentID, action, objective)
			if err != nil {
				slog.Warn("update agent goal failed", "agent_id", agentID, "action", r.GetAction(), "error", err)
				sendGoalUpdateError(sender, err)
				return
			}
			if command != "" {
				if sendQueueError(sender, svc.enqueueGoalCommand(caller, agentID, command)) {
					return
				}
			} else if _, err := svc.applyUserAction(bgCtx(), caller, agentID, userGoal); err != nil {
				// The program has the goal already, so a refusal would be false.
				slog.Warn("record a goal of the user for the run of the agent failed", "agent_id", agentID, "error", err)
			}
			sendProtoResponse(sender, &leapmuxv1.UpdateAgentGoalResponse{})
		})

	registerAutoReviewApprovalHandler(d, svc)

	// RetryAgentTurn stops the turn and sends its input again on a faster model.
	// The provider removes the stopped attempt from its native history. LeapMux keeps its transcript.
	// File changes and other actions that the stopped attempt already took stay.
	// The running agent must offer this retry through the turn_retry_offer key.
	// The response confirms acceptance. Normal events report the stop and the new turn.
	// A failure after acceptance reaches the transcript as an agent_error notification.
	registerAgentGuardedByID(d, leapmuxv1connect.WorkerAgentServiceRetryAgentTurnProcedure, dispatchPlain,
		func(_ context.Context, _ channel.Caller, r *leapmuxv1.RetryAgentTurnRequest, sender channel.ResponseWriter) {
			agentID := r.GetAgentId()
			turnID := strings.TrimSpace(r.GetTurnId())
			model := strings.TrimSpace(r.GetModel())
			if turnID == "" || model == "" {
				sendInvalidArgument(sender, "a turn retry needs the offered turn and model")
				return
			}
			dbAgent, err := svc.getAgentByIDFn(bgCtx(), agentID)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					sendNotFoundError(sender, "agent not found")
				} else {
					slog.Error("read agent for turn retry failed", "agent_id", agentID, "error", err)
					sendInternalError(sender, "failed to read the agent for a turn retry")
				}
				return
			}
			if dbAgent.ParentAgentID.Valid {
				sendFailedPrecondition(sender, "only a root agent offers a turn retry")
				return
			}
			finish := svc.requireAgentMutation(sender, dbAgent)
			if finish == nil {
				return
			}
			if err := svc.Agents.RetryTurn(agentID, turnID, model, finish); err != nil {
				finish()
				slog.Warn("retry agent turn failed", "agent_id", agentID, "error", err)
				sendTurnRetryError(sender, err)
				return
			}
			sendProtoResponse(sender, &leapmuxv1.RetryAgentTurnResponse{})
		})

	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceRespondAgentStartupPromptProcedure,
		svc.handleRespondAgentStartupPrompt)

	// WatchWorkerPrivateEvents streams this worker's private events (every
	// case of WorkerPrivateEvent) over the existing E2EE channel. The
	// authorized snapshot or its changes precede all live events.
	//
	// SnapshotAndSubscribe drives the stream lifetime off a cancellable
	// context bound to the stream's correlation id (via BindStream). An
	// InnerStreamRequest that selects cancel from the client cancels that ctx,
	// which exits the subscribe loop and deletes the subscriber. The
	// parent dispatch context also cancels the subscription, including an
	// idle local-IPC stream whose caller ends without sending a cancel frame.
	// Registered as STREAMING, because the proto declares it server-streaming:
	// the browser opens this with channelManager.stream and holds the
	// correlation id in streamListeners only. Every reply is therefore a stream
	// frame, a refusal or a panic included (see channel.Registration).
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, dispatchPlain,
		func(parent context.Context, caller channel.Caller, r *leapmuxv1.WatchWorkerPrivateEventsRequest, sender channel.ResponseWriter) {
			if err := validatePrivateClientID(r.GetClientId()); err != nil {
				sendInvalidArgument(sender, err.Error())
				return
			}
			var domains map[leapmuxv1.WorkerStateDomain]bool
			if reqDomains := r.GetDomains(); len(reqDomains) > 0 {
				domains = make(map[leapmuxv1.WorkerStateDomain]bool, len(reqDomains))
				for _, dom := range reqDomains {
					if dom == leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_UNSPECIFIED {
						sendInvalidArgument(sender, "domains must not contain WORKER_STATE_DOMAIN_UNSPECIFIED")
						return
					}
					if _, known := leapmuxv1.WorkerStateDomain_name[int32(dom)]; !known {
						sendInvalidArgument(sender, fmt.Sprintf("unknown worker state domain %d", dom))
						return
					}
					if !privateDomainAllowed(caller, dom) {
						sendPermissionDenied(sender, fmt.Sprintf("caller lacks required scope for domain %s", dom.String()))
						return
					}
					domains[dom] = true
				}
			}
			var agentIDs map[string]bool
			if ids := r.GetAgentIds(); len(ids) > 0 {
				agentIDs = make(map[string]bool, len(ids))
				for _, id := range ids {
					if id != "" {
						agentIDs[id] = true
					}
				}
			}
			var terminalIDs map[string]bool
			if ids := r.GetTerminalIds(); len(ids) > 0 {
				terminalIDs = make(map[string]bool, len(ids))
				for _, id := range ids {
					if id != "" {
						terminalIDs[id] = true
					}
				}
			}

			ctx, cancel := context.WithCancel(parent)
			ctrl := &privateEventsController{cancel: cancel}
			release, ok := sender.BindStream(ctrl)
			if !ok {
				cancel()
				sendFailedPrecondition(sender, "stream binding unavailable")
				return
			}
			defer release()
			defer cancel()

			opts := PrivateSubscribeOptions{
				caller:           caller,
				BatchSnapshot:    r.GetBatchSnapshot(),
				PriorityTabID:    r.GetPriorityTabId(),
				CheckpointID:     r.GetCheckpointId(),
				WorkerBootID:     r.GetWorkerBootId(),
				MaxPayloadBudget: sender.MaxPayloadBudget(),
				ClientID:         r.GetClientId(),
				Domains:          domains,
				AgentIDs:         agentIDs,
				TerminalIDs:      terminalIDs,
				Visible:          func(evt *leapmuxv1.WorkerPrivateEvent) bool { return privateEventVisible(caller, evt) },
			}
			if opts.BatchSnapshot {
				opts.presets = make(map[leapmuxv1.AgentProvider][]*leapmuxv1.PermissionPreset)
				opts.ReadPriority = func(ctx context.Context) *leapmuxv1.WorkerStateUpdate {
					return svc.readPrivatePriority(ctx, caller, opts)
				}
			}
			err := svc.PrivateEvents.SnapshotAndSubscribe(
				ctx,
				caller.UserID,
				opts,
				func(ctx context.Context, _ userid.UserID) (PrivateSnapshotResult, error) {
					return svc.buildPrivateEventsSnapshot(ctx, caller, opts)
				},
				func(ctx context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
					data, err := proto.Marshal(evt)
					if err != nil {
						return err
					}
					return sendStreamWhileActive(ctx, sender, &leapmuxv1.InnerStreamMessage{Payload: data})
				},
			)
			if errors.Is(err, errPrivateEventOverflow) {
				_ = sendStreamWhileActive(parent, sender, channelwire.NewStreamError(int32(codes.Unavailable), "private event subscription fell behind. Subscribe again"))
			} else if err != nil && ctx.Err() == nil {
				_ = sendStreamWhileActive(parent, sender, channelwire.NewStreamError(int32(codes.Unavailable), "private event stream failed. Subscribe again"))
			}
		})

	// RegisterTabPayload writes the (tab_id -> payload) registry row. The
	// write must survive a client disconnect, otherwise a subsequent
	// GetTabPayload from a sibling client would see a stale "not found".
	// Dispatcher ctx is intentionally not threaded.
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, dispatchTracked,
		svc.handleRegisterTabPayload)

	registerCheckoutPinHandlers(d, svc)
	registerScratchHandlers(d, svc)
	registerAccountStoreHandlers(d, svc)
	registerWorkspaceInfoHandlers(d, svc)
	registerLaunchDefaultsHandlers(d, svc)
	registerMemoryHandlers(d, svc)
	registerAutomationHandlers(d, svc)

	// GetTabPayload is a synchronous read-only handler: the response is
	// the only side effect, so the inbound dispatcher ctx is threaded
	// through the store lookup to fail-fast on disconnect.
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, r *leapmuxv1.GetTabPayloadRequest, sender channel.ResponseWriter) {
		if r.GetTabId() == "" {
			sendInvalidArgument(sender, "tab_id is required")
			return
		}
		// The lookup binds the caller as half the (user_id, tab_id) key, so a
		// tab id another user minted resolves to NOT_FOUND rather than to
		// their row -- which is the whole reason the store is owner-keyed.
		payload, err := svc.TabPayloads.getForCaller(ctx, caller, r.GetTabId())
		if err != nil {
			if errors.Is(err, ErrTabPayloadNotFound) {
				sendNotFoundError(sender, "tab payload not found")
				return
			}
			sendInternalError(sender, "could not read the tab payload")
			return
		}
		details, err := svc.TabPayloads.viewerDetails(ctx, caller.UserID, payload)
		if err != nil {
			sendInternalError(sender, err.Error())
			return
		}
		sendProtoResponse(sender, &leapmuxv1.GetTabPayloadResponse{
			Payload:              payload,
			ArtifactDetails:      details.artifact(payload),
			ArtifactGroupDetails: details.group(payload),
			ComputerDetails:      details.computer(payload),
		})
	})

	// ListAvailableProviders enumerates the agent CLIs installed on this
	// worker. Owner-only: like sysinfo, it discloses machine-scoped state
	// (which binaries are present on the host), so a non-owner channel --
	// notably a delegation bearer minted for a different user -- must not
	// reach it. The worker owner's own agents (via the local-IPC remote CLI,
	// which dispatches with the owner's user id) still pass this gate.
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure, dispatchPlain, func(ctx context.Context, caller channel.Caller, _ *leapmuxv1.ListAvailableProvidersRequest, sender channel.ResponseWriter) {
		// Discovery runs within one request deadline. Use the
		// API timeout rather than startup timeout: probing binary presence
		// should never take as long as the MCP-heavy agent handshake.
		ctx, cancel := context.WithTimeout(ctx, svc.agentAPITimeout())
		defer cancel()
		registry := svc.Agents.Registry()
		providers, complete := registry.ListAvailable(ctx, svc.agentShell(), svc.agentLoginShell())
		if !complete {
			// The shell may fail before any executable lookup runs.
			sendUnavailable(sender, "provider scan did not finish; retry")
			return
		}
		cached := loadCachedProviderOptionCatalogs(ctx, svc.Queries)
		available := make([]*leapmuxv1.AvailableAgentProvider, 0, len(providers))
		for _, provider := range providers {
			available = append(available, buildAvailableAgentProvider(svc.Agents, provider, cached[provider]))
		}
		sendProtoResponse(sender, &leapmuxv1.ListAvailableProvidersResponse{Providers: available})
	})

	// RefreshProviderOptionCatalog probes one provider's live model, effort, and
	// mode catalog on demand, persists the sanitized result into
	// provider_option_catalogs, and returns the updated provider record.
	// Owner-only for the same reason as ListAvailableProviders: it runs the
	// host's installed CLI and inspects machine-scoped provider configuration.
	registerOwnerGuarded(d, leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure, dispatchTracked, func(ctx context.Context, _ channel.Caller, r *leapmuxv1.RefreshProviderOptionCatalogRequest, sender channel.ResponseWriter) {
		provider := r.GetProvider()
		if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			sendInvalidArgument(sender, "provider is required")
			return
		}
		registry := svc.Agents.Registry()
		if _, ok := registry.Registration(provider); !ok {
			sendInvalidArgument(sender, fmt.Sprintf("unknown provider %v", provider))
			return
		}
		// opts carries the startup timeout. The Manager starts it when the probe
		// runs, because the probe can first wait for the probes of other providers.
		opts := svc.baseAgentOptions("", "", provider)
		probe, err := svc.Agents.ProbeProviderOptionCatalog(ctx, provider, opts, true)
		if err != nil {
			switch {
			case errors.Is(err, context.Canceled) && ctx.Err() != nil:
				_ = sender.SendError(int32(codes.Canceled), "provider catalog refresh canceled")
			case errors.Is(err, agent.ErrManagerClosed):
				sendUnavailable(sender, "worker is shutting down")
			case probe.SignIn == leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT:
				sendFailedPrecondition(sender, "the agent is not signed in on this Worker")
			case errors.Is(err, agent.ErrStartupCanceled):
				sendFailedPrecondition(sender, "provider requires interactive credential approval; start a session to refresh its models")
			case errors.Is(err, agent.ErrCatalogProbeControlRefused):
				sendFailedPrecondition(sender, "provider requires interactive approval; start a session to refresh its models")
			case errors.Is(err, context.DeadlineExceeded):
				_ = sender.SendError(int32(codes.DeadlineExceeded), "provider catalog refresh timed out")
			default:
				sendFailedPrecondition(sender, svc.Agents.RedactProbeError(ctx, provider, opts, err))
			}
			return
		}
		cachedForResponse := svc.persistProbedCatalog(provider, probe.OptionGroups, probe.SignIn, probe.Cached)
		sendProtoResponse(sender, &leapmuxv1.RefreshProviderOptionCatalogResponse{
			Provider: buildAvailableAgentProvider(svc.Agents, provider, cachedForResponse),
		})
	})

	registerOwnerGuarded(d, leapmuxv1connect.WorkerAgentServiceDiagnoseAgentProviderProcedure, dispatchTracked, svc.handleDiagnoseAgentProvider)

	registerOwnerGuarded(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, dispatchPlain, handleWatchEvents(svc))
}

func buildAvailableAgentProvider(
	agents *agent.Manager,
	provider leapmuxv1.AgentProvider,
	cached cachedProviderCatalog,
) *leapmuxv1.AvailableAgentProvider {
	registry := agents.Registry()
	reg, _ := registry.Registration(provider)
	launchDefaults := resolveLaunchOptions(registry, nil, provider, false).Options
	preLaunch := registry.PreLaunchOptionGroups(provider, cached.groups, launchDefaults[agent.OptionIDModel])
	if resolved := registry.ResolvePreLaunchModel(preLaunch, provider, launchDefaults[agent.OptionIDModel]); resolved != "" {
		launchDefaults[agent.OptionIDModel] = resolved
	}
	preLaunch = agents.CompleteCatalog(preLaunch, provider)
	optionGroups := overlayOptionGroupCurrents(preLaunch, launchDefaults)
	var updatedAt string
	if len(cached.groups) > 0 && !cached.updatedAt.IsZero() {
		updatedAt = cached.updatedAt.UTC().Format(time.RFC3339)
	}
	return &leapmuxv1.AvailableAgentProvider{
		SupportsAdditionalDirs:         reg.Directories.Fresh,
		ChecksAdditionalDirsAtStart:    reg.Directories.CheckAtStart,
		SupportsAdditionalDirsOnResume: reg.Directories.Resume,
		SupportsAdditionalDirsOnFork:   reg.Directories.Fork,
		Provider:                       provider,
		PermissionPresets:              registry.PermissionPresets(provider),
		OptionGroups:                   optionGroups,
		OptionGroupsUpdatedAt:          updatedAt,
		SupportsSideQuestion:           agents.OffersSideQuestion(provider),
	}
}

// resolveChildRegistryRow looks up the registry row for a child agent id. A
// not-yet-seeded row (a worker restart where the child row exists but the
// registry upsert hasn't replayed) is transient, so its error tells the client
// to retry; a genuine DB error is a hard failure with the text hardMsg.
func (svc *Service) resolveChildRegistryRow(ctx context.Context, agentID, hardMsg string) (db.AgentBackgroundTask, error) {
	row, err := svc.Queries.GetAgentBackgroundTaskByChildAgentID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.AgentBackgroundTask{}, &rpcStatusError{code: codes.Unavailable, message: "subagent registry not yet loaded; retry", cause: err}
	}
	if err != nil {
		return db.AgentBackgroundTask{}, &rpcStatusError{code: codes.FailedPrecondition, message: hardMsg, cause: err}
	}
	return row, nil
}

// agentAttemptCreation proves ownership of the exact attempt. Native transcripts
// use the creation record of their ordinary root, including after retirement.
func (svc *Service) agentAttemptCreation(ctx context.Context, userID userid.UserID, agentID string) (db.TabCreation, error) {
	if svc.WorkerID == "" || !callerIsWorkerOwner(svc, userID) {
		return db.TabCreation{}, sql.ErrNoRows
	}
	rootID, err := svc.Queries.GetRootAgentID(ctx, agentID)
	if err != nil {
		return db.TabCreation{}, err
	}
	return svc.exactAgentCreation(ctx, svc.Queries, userID, rootID)
}

func (svc *Service) isLiveUnreplacedAgentTree(ctx context.Context, agentRow db.Agent) (bool, error) {
	if agentRow.ClosedAt.Valid || agentRow.ReplacedByAgentID != "" {
		return false, nil
	}
	if !agentRow.ParentAgentID.Valid {
		return true, nil
	}
	rootID, err := svc.Queries.GetRootAgentID(ctx, agentRow.ID)
	if err != nil {
		return false, err
	}
	rootRow, err := svc.getAgentByID(ctx, rootID)
	if err != nil {
		return false, err
	}
	return !rootRow.ClosedAt.Valid && rootRow.ReplacedByAgentID == "", nil
}

// allowClosedAgentRead authorizes reading a closed or historical failover attempt
// (IncludeClosed: true). Live attempts in an unreplaced tree are already authorized
// by registerAgentGuarded; once the attempt or its root is closed or replaced, the
// caller must own the root tab creation record so foreign closed agents stay hidden.
func (svc *Service) allowClosedAgentRead(ctx context.Context, userID userid.UserID, agentRow db.Agent) error {
	live, err := svc.isLiveUnreplacedAgentTree(ctx, agentRow)
	if err != nil {
		return err
	}
	if live {
		return nil
	}
	_, err = svc.agentAttemptCreation(ctx, userID, agentRow.ID)
	return err
}

// allowExactAttemptRead authorizes an exact-attempt transcript read
// (HistoricalAttempt: true). Live attempts in an unreplaced tree are already
// authorized by registerAgentGuarded and stay pinned to agentRow without
// redirecting. Once the attempt or its root is closed or replaced, it must
// satisfy requireHistoricalFailoverAttempt so ordinary closed and foreign
// attempts cannot expose transcripts.
func (svc *Service) allowExactAttemptRead(ctx context.Context, userID userid.UserID, agentRow db.Agent) error {
	live, err := svc.isLiveUnreplacedAgentTree(ctx, agentRow)
	if err != nil {
		return err
	}
	if live {
		return nil
	}
	return svc.requireHistoricalFailoverAttempt(ctx, svc.Queries, userID, agentRow)
}

// requireHistoricalFailoverAttempt verifies that agentRow belongs to an owned
// failover attempt whose root was actually replaced by a successor. Ordinary
// closed agents have no replacement and must not expose transcripts through
// historical_attempt.
func (svc *Service) requireHistoricalFailoverAttempt(ctx context.Context, q *db.Queries, userID userid.UserID, agentRow db.Agent) error {
	if svc.WorkerID == "" || !callerIsWorkerOwner(svc, userID) {
		return sql.ErrNoRows
	}
	rootID, err := q.GetRootAgentID(ctx, agentRow.ID)
	if err != nil {
		return err
	}
	if _, err := svc.exactAgentCreation(ctx, q, userID, rootID); err != nil {
		return err
	}
	replacementID := agentRow.ReplacedByAgentID
	if rootID != agentRow.ID {
		root, err := q.GetAgentLifecycleMeta(ctx, rootID)
		if err != nil {
			return err
		}
		replacementID = root.ReplacedByAgentID
	}
	if replacementID == "" {
		return sql.ErrNoRows
	}
	return nil
}

func (svc *Service) exactAgentCreation(ctx context.Context, q *db.Queries, userID userid.UserID, agentID string) (db.TabCreation, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || svc.WorkerID == "" || !callerIsWorkerOwner(svc, userID) {
		return db.TabCreation{}, sql.ErrNoRows
	}
	record, err := q.GetTabCreation(ctx, db.GetTabCreationParams{
		UserID: owner, WorkerID: svc.WorkerID, TabID: agentID,
	})
	if err == nil && record.TabType != int64(leapmuxv1.TabType_TAB_TYPE_AGENT) {
		return db.TabCreation{}, sql.ErrNoRows
	}
	return record, err
}

const maxAgentReplacementHops = 16

func (svc *Service) resolveLiveAgentAttempt(ctx context.Context, userID userid.UserID, agentID string) (db.Agent, error) {
	row, err := svc.getAgentByID(ctx, agentID)
	if err != nil {
		return db.Agent{}, err
	}
	return svc.liveAgentAttempt(ctx, userID, row)
}

// liveAgentAttempt checks each persisted replacement ID against its own creation.
// Native transcripts on the ordinary path keep their existing root ownership.
func (svc *Service) liveAgentAttempt(ctx context.Context, userID userid.UserID, row db.Agent) (db.Agent, error) {
	if row.ReplacedByAgentID == "" {
		return row, nil
	}
	for hops := 0; hops <= maxAgentReplacementHops; hops++ {
		if _, err := svc.exactAgentCreation(ctx, svc.Queries, userID, row.ID); err != nil {
			return db.Agent{}, err
		}
		if row.ReplacedByAgentID == "" {
			return row, nil
		}
		if hops == maxAgentReplacementHops {
			break
		}
		var err error
		row, err = svc.getAgentByID(ctx, row.ReplacedByAgentID)
		if err != nil {
			return db.Agent{}, err
		}
	}
	return db.Agent{}, sql.ErrNoRows
}

func (svc *Service) requireLiveAgentAttempt(ctx context.Context, userID userid.UserID, row db.Agent, sender channel.ResponseWriter) (db.Agent, bool) {
	resolved, err := svc.liveAgentAttempt(ctx, userID, row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			sendNotFoundError(sender, "the replacement agent is unavailable")
		} else {
			slog.Error("failed to read the replacement agent", "agent_id", row.ID, "error", err)
			sendInternalError(sender, "could not read the replacement agent")
		}
		return db.Agent{}, false
	}
	return resolved, true
}

func (svc *Service) messagePage(ctx context.Context, r *leapmuxv1.ListAgentMessagesRequest, agentRow db.Agent, plan messagePagePlan) (*leapmuxv1.ListAgentMessagesResponse, error) {
	agentID := agentRow.ID
	// Only ship the to-do list on the cold-start LATEST page — scroll
	// pagination requests don't need to re-fetch it (the client
	// already has the authoritative snapshot from cold start and
	// receives live mutations via todos_changed broadcasts).
	// Derived from the resolved plan, NOT from the raw anchor, so it stays in
	// lockstep with the query: LATEST, UNSPECIFIED, AND any unknown anchor all
	// resolve to messagePageLatest (the switch default), so any caller that
	// gets the latest messages also gets the to-do snapshot -- never the
	// latest page with an empty to-do list.
	isLatestPage := plan.mode == messagePageLatest
	var snap agentSnapshot
	if isLatestPage {
		snap = svc.loadAgentSnapshot(ctx, agentRow)
	}

	// Fetch one extra (plan.limit+1) so a full page reveals has_more below.
	var dbMessages []db.Message
	var nextReplyCursor int64
	var replyCanonical bool
	var queryErr error
	if inputID := r.GetReplyInputId(); inputID != "" {
		dbMessages, nextReplyCursor, replyCanonical, queryErr = svc.listExactInputReply(ctx, agentID, inputID, r.GetReplyCursor(), r.ReplyCursorCanonical, plan.limit)
	} else {
		dbMessages, queryErr = svc.fetchMessagePageRows(ctx, agentID, plan.mode, plan.bound, plan.limit+1)
	}
	if queryErr != nil {
		slog.Error("failed to list messages", "agent_id", agentID, "error", queryErr)
		return nil, errors.New("failed to list messages")
	}

	hasMore := int64(len(dbMessages)) > plan.limit
	if hasMore {
		dbMessages = dbMessages[:plan.limit]
	}

	// LATEST and BEFORE come back descending; flip to ascending so the
	// response is always ordered oldest-to-newest by seq.
	if plan.mode.descending() {
		reverseMessages(dbMessages)
	}

	protoMessages := make([]*leapmuxv1.AgentChatMessage, 0, len(dbMessages))
	for i := range dbMessages {
		message, supplement, err := messageToProtoWithSupplement(&dbMessages[i], agentRow.AgentProvider)
		if err != nil {
			slog.Error("prepare the listed transcript message", "agent_id", agentID, "message_id", dbMessages[i].ID, "error", err)
			return nil, errors.New("failed to prepare transcript message")
		}
		if r.GetIncludeReplyText() {
			message.ReplyText = svc.replyTextOf(message, supplement)
		}
		protoMessages = append(protoMessages, message)
	}

	// The authoritative live-tail seq, so the --follow CLI can resolve a resume
	// point even when this page is empty (never inferring a spurious seq 0 from an
	// empty page on a populated agent). A query error leaves it UNSET (indeterminate),
	// NOT present-0: a present 0 means "the agent genuinely has no messages" (resume
	// fresh), so a spurious 0 from an error would wrongly tell the CLI to drain from
	// the start. An unset field tells the consumer to fall back to its own loaded
	// cursor instead. See ListAgentMessagesResponse.latest_seq.
	var latestSeq *int64
	if seq, maxErr := svc.Queries.GetMaxSeqByAgentID(ctx, agentID); maxErr != nil {
		slog.Warn("failed to read max seq for list response", "agent_id", agentID, "error", maxErr)
	} else {
		latestSeq = &seq
	}

	return &leapmuxv1.ListAgentMessagesResponse{
		Messages:        protoMessages,
		HasMore:         hasMore,
		Todos:           snap.todos,
		LatestSeq:       latestSeq,
		BackgroundTasks: snap.backgroundTasks,
		Goal:            snap.goal,
		NextReplyCursor: nextReplyCursor,
		ReplyCanonical:  replyCanonical,
	}, nil
}

// replayCurrentAfter sends a snapshot of state that live events also replace whole, and sends it again
// while the state differs from what it sent last.
//
// The live events of the same state reach the subscriber from another goroutine. One can therefore
// overtake a snapshot between its read and its send, and the older snapshot would then stay on the
// client. The last read follows the last send, so the subscriber always ends with the current state.
func replayCurrentAfter[T proto.Message](sink *replaySink, sent T, load func() (T, error), send func(T, leapmuxv1.ReplayFailureReason)) error {
	// Recover a failed initial read once per owner and list. A second
	// failure must leave the other projections free to finish.
	canRecover := sink.initial
	for sink.alive() {
		snapshot, err := load()
		var reason leapmuxv1.ReplayFailureReason
		if err != nil && canRecover && sink.alive() {
			canRecover = false
			reason = replayReadFailed
			snapshot, err = load()
		}
		if err != nil || !sink.alive() || proto.Equal(sent, snapshot) {
			return err
		}
		failures := len(sink.failedParts)
		send(snapshot, reason)
		if len(sink.failedParts) != failures {
			return nil
		}
		sent = snapshot
	}
	return nil
}

// replayAgentCatchUp sends messages, task snapshots, session information,
// option groups and the input queue to a new subscriber. The tail reads at
// CatchUpStart and CatchUpComplete let the client discard missing messages
// without removing live arrivals that raced with replay.
func (svc *Service) replayAgentCatchUp(
	sink *replaySink,
	agentEntry *leapmuxv1.WatchAgentEntry,
	dbAgent db.Agent,
) {
	agentID := agentEntry.GetAgentId()
	if !sink.alive() {
		return
	}

	rootID := svc.rootAgentIDFor(bgCtx(), agentID)

	replayStartTail := svc.maxSeqOrNil(agentID, "failed to read max seq for catch-up start")
	pageLimit := int64(contracts.MessagePageLimit)
	gapLimit := int64(contracts.CatchUpGapLimit)
	var effectivePageLimit *uint32
	if requestedLimit := agentEntry.GetReplayPageLimit(); requestedLimit > 0 {
		pageLimit = min(int64(requestedLimit), pageLimit)
		gapLimit = min(gapLimit, 2*pageLimit)
		effectivePageLimit = new(uint32(pageLimit))
	}
	skipGapBase := agentEntry.GetCursorSeq()
	if agentEntry.WindowTailSeq != nil {
		skipGapBase = agentEntry.GetWindowTailSeq()
	}
	skipMessages := shouldSkipCatchUpReplay(agentEntry.GetReplay(), agentEntry.GetCursorSeq(), skipGapBase, replayStartTail, gapLimit)
	broadcastReplayAgentEvent(sink, agentID, &leapmuxv1.AgentEvent{
		AgentId: agentID,
		Event: &leapmuxv1.AgentEvent_CatchUpStart{
			CatchUpStart: &leapmuxv1.CatchUpStart{
				LatestSeq:            replayStartTail,
				MessageReplaySkipped: skipMessages,
				ReplayPageLimit:      effectivePageLimit,
			},
		},
	})

	if !sink.alive() {
		return
	}

	var landed *leapmuxv1.ListAgentMessagesResponse
	if sink.initial {
		request := &leapmuxv1.ListAgentMessagesRequest{AgentId: agentID, Anchor: leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_LATEST, IncludeReplyText: agentEntry.GetIncludeReplyText()}
		page, err := svc.messagePage(bgCtx(), request, dbAgent, resolveMessagePage(request.Anchor, 0, pageLimit))
		if err != nil {
			sink.failPart(agentID, leapmuxv1.ReplayFailure_PART_PAGE, replayReadFailed)
		} else {
			failures := len(sink.failedParts)
			broadcastReplayAgentEvent(sink, agentID, &leapmuxv1.AgentEvent{AgentId: agentID, Event: &leapmuxv1.AgentEvent_InitialPage{InitialPage: page}})
			if len(sink.failedParts) == failures {
				landed = page
			}
		}
	} else if !skipMessages {
		replayAnchor := replayPageAnchor(agentEntry.GetReplay(), agentEntry.GetCursorSeq())
		replayPlan := resolveMessagePage(replayAnchor, agentEntry.GetCursorSeq(), pageLimit)
		replayMessages, replayErr := svc.fetchMessagePageRows(bgCtx(), agentID, replayPlan.mode, replayPlan.bound, replayPlan.limit)
		if replayPlan.mode.descending() {
			reverseMessages(replayMessages)
		}
		if replayErr != nil {
			slog.Error("failed to list messages for replay", "agent_id", agentID, "error", replayErr)
			sink.fail(replayErr)
			return
		}
		previousSeq := replayPlan.bound
		for j := range replayMessages {
			message, supplement, err := messageToProtoWithSupplement(&replayMessages[j], dbAgent.AgentProvider)
			if err != nil {
				slog.Error("prepare the replayed transcript message", "agent_id", agentID, "message_id", replayMessages[j].ID, "error", err)
				sink.fail(err)
				return
			}
			if agentEntry.GetIncludeReplyText() {
				message.ReplyText = svc.replyTextOf(message, supplement)
			}
			event := &leapmuxv1.AgentEvent{
				AgentId: agentID,
				Event:   &leapmuxv1.AgentEvent_AgentMessage{AgentMessage: message},
			}
			if replayAnchor == leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_AFTER {
				event.Replay = &leapmuxv1.ReplayOrigin{PreviousSeq: previousSeq}
				previousSeq = message.Seq
			}
			broadcastReplayAgentEvent(sink, agentID, event)
		}
	}

	if !sink.alive() {
		return
	}
	// The sidebar of a subagent tab shows the to-dos and the background tasks of its root, so the
	// replay carries both under the ID of the root. classRootState then carries their changes.
	todoOwners := []string{agentID}
	if rootID != agentID {
		todoOwners = append(todoOwners, rootID)
	}
	for _, ownerID := range todoOwners {
		var prior *leapmuxv1.AgentTodoSnapshot
		if ownerID == agentID {
			prior = landed.GetTodos()
		}
		if err := replayCurrentAfter(sink, prior, func() (*leapmuxv1.AgentTodoSnapshot, error) {
			items, err := svc.Output.LoadTodos(bgCtx(), ownerID)
			return todoevents.SnapshotToProto(items), err
		}, func(snapshot *leapmuxv1.AgentTodoSnapshot, reason leapmuxv1.ReplayFailureReason) {
			broadcastReplayAgentEvent(sink, agentID, &leapmuxv1.AgentEvent{
				AgentId: ownerID, Replay: &leapmuxv1.ReplayOrigin{RecoveryReason: reason},
				Event: &leapmuxv1.AgentEvent_TodosChanged{TodosChanged: snapshot},
			})
		}); err != nil {
			if sink.initial {
				sink.failPart(ownerID, leapmuxv1.ReplayFailure_PART_TODOS, replayReadFailed)
			}
			slog.Warn("failed to load agent_todos for replay", "agent_id", agentID, "owner_agent_id", ownerID, "error", err)
		}
	}
	var prior *leapmuxv1.AgentBackgroundTaskSnapshot
	if rootID == agentID {
		prior = landed.GetBackgroundTasks()
	}
	if err := replayCurrentAfter(sink, prior, func() (*leapmuxv1.AgentBackgroundTaskSnapshot, error) {
		items, err := svc.Output.LoadBackgroundTasks(bgCtx(), rootID)
		return bgtask.SnapshotToProto(items), err
	}, func(snapshot *leapmuxv1.AgentBackgroundTaskSnapshot, reason leapmuxv1.ReplayFailureReason) {
		broadcastReplayAgentEvent(sink, agentID, &leapmuxv1.AgentEvent{
			AgentId: rootID, Replay: &leapmuxv1.ReplayOrigin{RecoveryReason: reason},
			Event: &leapmuxv1.AgentEvent_BackgroundTasksChanged{BackgroundTasksChanged: snapshot},
		})
	}); err != nil {
		if sink.initial {
			sink.failPart(rootID, leapmuxv1.ReplayFailure_PART_BACKGROUND_TASKS, replayReadFailed)
		}
		slog.Warn("failed to load agent_background_tasks for replay", "agent_id", agentID, "error", err)
	}

	if !sink.alive() {
		return
	}
	for _, event := range svc.Output.SessionInfoReplayEvents(agentID) {
		broadcastReplayAgentEvent(sink, agentID, event)
		if !sink.alive() {
			return
		}
	}

	// Preload the cached option-group catalog from DB for inactive agents, then
	// replay full option_groups / permission_presets / pending_permission_preset
	// so FULL tabs have the complete settings catalog on subscribe.
	live := svc.sampleAgentLiveness(agentID, func() bool {
		return svc.agentProcessRunningForRoot(&dbAgent, rootID) && svc.agentMayReportActive(rootID)
	})
	if !live.running {
		svc.Agents.PreloadCache(agentID, parseOptionGroups(dbAgent.OptionGroups))
	}
	broadcastReplayAgentEvent(sink, agentID, svc.agentOptionGroupsEvent(&dbAgent, svc.optionGroupsForAgent(&dbAgent)))

	if queueSnapshot, queueErr := svc.InputQueue.Snapshot(bgCtx(), agentID); queueErr != nil {
		if sink.initial {
			sink.failPart(agentID, leapmuxv1.ReplayFailure_PART_INPUT_QUEUE, replayReadFailed)
		}
		slog.Warn("failed to load agent input queue for replay", "agent_id", agentID, "error", queueErr)
	} else {
		broadcastReplayAgentEvent(sink, agentID, &leapmuxv1.AgentEvent{
			AgentId: agentID,
			Event: &leapmuxv1.AgentEvent_InputQueueChanged{
				InputQueueChanged: &leapmuxv1.AgentInputQueueChanged{Snapshot: svc.queueSnapshotProto(queueSnapshot)},
			},
		})
	}

	if !sink.alive() {
		return
	}

	// The sink reports completion or an initial replay failure with the
	// same two tails. Preserve arrivals above the start tail. Send the authoritative
	// live-tail seq (highest existing message seq) so a client that missed
	// deletions while disconnected can drop phantom rows beyond it and clamp
	// its recorded live-tail (see CatchUpComplete.latest_seq). On a query error
	// leave it UNSET (NOT 0): the client trims rows strictly above latest_seq, so a
	// present 0 (empty agent) correctly drops a fully-deleted window, while a
	// spurious 0 would wrongly wipe a populated one -- an unset field tells the
	// client "couldn't determine, skip reconciliation".
	catchUpLatestSeq := svc.maxSeqOrNil(agentID, "failed to read max seq for catch-up complete")
	tail := &leapmuxv1.CatchUpComplete{LatestSeq: catchUpLatestSeq, StartTailSeq: replayStartTail}
	event := &leapmuxv1.AgentEvent{AgentId: agentID, Event: &leapmuxv1.AgentEvent_CatchUpComplete{CatchUpComplete: tail}}
	broadcastReplayAgentEvent(sink, agentID, event)
}

// agentLiveness is what the Worker's runtime says about one agent: a snapshot of
// its startup registry entry, if the registry holds one, and whether its process
// runs. It is the whole runtime input of deriveAgentStatus.
//
// Build it with sampleAgentLiveness. The ORDER of the reads decides whether
// the pair can contradict itself. A startup ends in this order: the Manager
// registers the process, then the registry drops the entry. Read the registry
// first and the process second. The sample then holds the entry, or the process,
// or both. Read them in the other order and the sample can hold neither: the
// process is absent at the early read, and the entry is gone at the late read.
// The agent then reads INACTIVE although its startup ended with a running
// process.
//
// A process replacement begins in the opposite order: it claims its entry
// (see relaunchHold), and then it stops the old process. A sample that read no
// entry and then read no process can hold neither, because the replacement
// began between the two reads. So a sample that found neither reads the
// registry once more. That read finds the entry of the replacement.
type agentLiveness struct {
	// startup is nil when the registry holds no entry.
	startup *startupState[leapmuxv1.AgentStatus]
	running bool
}

// sampleAgentLiveness reads the startup registry for agentID, then calls
// processRuns. It calls processRuns exactly once, and after the first registry
// read. When both reads found nothing, it reads the registry once more. See
// agentLiveness for why the order is fixed and why the last read exists.
func (svc *Service) sampleAgentLiveness(agentID string, processRuns func() bool) agentLiveness {
	startup := svc.readAgentStartup(agentID)
	running := processRuns()
	if startup == nil && !running {
		startup = svc.readAgentStartup(agentID)
	}
	return agentLiveness{startup: startup, running: running}
}

// readAgentStartup reads the startup registry entry of agentID. It returns nil
// when the registry holds none.
func (svc *Service) readAgentStartup(agentID string) *startupState[leapmuxv1.AgentStatus] {
	snap, tracked := svc.AgentStartup.readSnapshot(agentID)
	if !tracked {
		return nil
	}
	return &snap
}

// agentLivenessOf is sampleAgentLiveness for the process that feeds the agent in
// a: its own process for a root, the process of its root for a child.
func (svc *Service) agentLivenessOf(a *db.Agent) agentLiveness {
	return svc.sampleAgentLiveness(a.ID, func() bool { return svc.agentProcessRunning(a) })
}

// deriveAgentStatus computes status, startupError, startupMessage, and
// startupPrompt for an agent, in priority order:
//  1. A running agent reports ACTIVE unless a manual restart still owns startup.
//  2. in-memory startup registry — STARTING / STARTUP_FAILED while a
//     startup is in flight or has just failed. The current phase
//     message and any pending startup prompt are surfaced so a
//     WatchEvents subscriber that arrived after the initial STARTING
//     broadcast still sees the right label and confirmation dialog.
//  3. persisted startup_error column — surfaces a prior failure across
//     worker restarts (the in-memory registry is wiped on restart).
//  4. INACTIVE otherwise.
//
// It reads nothing from the runtime itself. live holds both runtime reads, so
// the two cannot come from different moments in the wrong order.
func deriveAgentStatus(a *db.Agent, live agentLiveness) startupState[leapmuxv1.AgentStatus] {
	if live.running && (live.startup == nil || !live.startup.manualRestart) {
		return startupState[leapmuxv1.AgentStatus]{status: leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE}
	}
	if startup := live.startup; startup != nil {
		out := *startup
		if out.status != leapmuxv1.AgentStatus_AGENT_STATUS_STARTING {
			out.startupPrompt = nil
		}
		return out
	}
	if a.StartupError != "" {
		return startupState[leapmuxv1.AgentStatus]{
			status:       leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED,
			startupError: a.StartupError,
		}
	}
	return startupState[leapmuxv1.AgentStatus]{status: leapmuxv1.AgentStatus_AGENT_STATUS_INACTIVE}
}

// errAgentStartupFailed refuses work for an agent whose last startup failed.
// The user reads it on the refused input, so it states both ways forward: a
// /clear recovers the agent in a fresh session (see clearRecovery), and a new
// agent starts over.
var errAgentStartupFailed = errors.New("agent failed to start; send /clear to start a fresh session, or open a new agent")

// errWorkerShuttingDown is the cold-start refusal for a claim that
// closeClaims refused: the Worker is going away and starts no process.
var errWorkerShuttingDown = errors.New("the worker is shutting down")

// agentStartupFailed reports whether the last startup of an agent failed and
// no process runs for it. Two paths record such a failure: the open path
// (failStartup) and a context clear whose restart failed (prepareClearContext).
// A cold start that fails records none, so the next input retries it. A clear
// that starts a process removes the record (see clearRecovery).
//
// It reads both records of the failure, because either one alone can miss.
// persistAgentStartupError only logs when its write fails, so the registry can
// hold STARTUP_FAILED over an empty column. A Worker restart clears the
// registry, so the column can be the only record.
//
// Queue dispatch and ensureAgentRunning both refuse through this one
// predicate, so the gate before the in-flight join and the gate after it
// cannot disagree.
func (svc *Service) agentStartupFailed(a *db.Agent) bool {
	if status, _, _, ok := svc.AgentStartup.status(a.ID); ok &&
		status == leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED {
		return true
	}
	return a.StartupError != "" && !svc.Agents.HasAgent(a.ID)
}

// agentToProto converts a DB Agent to a proto AgentInfo. Status,
// startup_error, and startup_message are derived via deriveAgentStatus.
func (svc *Service) agentToProto(a *db.Agent, live agentLiveness, gs *leapmuxv1.GitRepoStatus) *leapmuxv1.AgentInfo {
	return svc.agentToProtoWithFacts(a, live, gs, svc.readAgentFacts(bgCtx(), []db.Agent{*a}))
}

// agentFacts holds what the messages about an agent state and its row lacks. One read covers a whole list, so a list
// of agents needs no query for each one.
type agentFacts struct {
	// turnEnds is the result of sessionTurnEnds.
	turnEnds map[string]bool
	agentRunFacts
}

func (svc *Service) readAgentFacts(ctx context.Context, rows []db.Agent) agentFacts {
	return agentFacts{turnEnds: svc.sessionTurnEnds(ctx, rows), agentRunFacts: svc.agentRuns(ctx, rows)}
}

func (svc *Service) agentToProtoWithFacts(a *db.Agent, live agentLiveness, gs *leapmuxv1.GitRepoStatus, facts agentFacts) *leapmuxv1.AgentInfo {
	isRunning := live.running
	derived := deriveAgentStatus(a, live)
	fork := svc.forkCapabilities(a, facts.turnEnds)
	info := &leapmuxv1.AgentInfo{
		Id:                   a.ID,
		Title:                a.Title,
		Status:               derived.status,
		WorkingDir:           a.WorkingDir,
		AgentSessionId:       a.AgentSessionID,
		ResumeHandle:         a.ResumeHandle,
		WorkerId:             svc.WorkerID,
		CreatedAt:            timefmt.Format(a.CreatedAt.Time),
		GitStatus:            gs,
		AgentProvider:        a.AgentProvider,
		SupportsSideQuestion: svc.Agents.OffersSideQuestion(a.AgentProvider),
		ReplacesAgentId:      a.ReplacesAgentID, ReplacedByAgentId: a.ReplacedByAgentID, AttemptNumber: uint32(a.AttemptNumber),
		OptionGroups:      svc.optionGroupsForAgent(a),
		PermissionPresets: svc.Agents.Registry().PermissionPresets(a.AgentProvider),

		StartupError:         derived.startupError,
		StartupMessage:       derived.startupMessage,
		StartupPrompt:        derived.startupPrompt,
		QueuedInputDispatch:  svc.queuedInputDispatch(a, isRunning),
		SpawnedByAgentId:     a.SpawnedByAgentID,
		ForkedFromAgentId:    a.ForkedFromAgentID,
		SupportsFork:         fork.UnavailableReason == "",
		ForkCapabilities:     fork,
		SupportsAgentRestart: svc.supportsAgentRestart(a),

		RoleId:                 a.RoleID,
		WithoutWorkspaceMemory: a.WithoutWorkspaceMemory,
		QuietTurnEnd:           facts.quiet[a.ID],
	}

	if a.PendingPermissionPreset.Valid {
		preset := leapmuxv1.PermissionPresetKind(a.PendingPermissionPreset.Int64)
		info.PendingPermissionPreset = &preset
	}

	// Subagent linkage. parent_agent_id is set only for virtual child agents.
	if a.ParentAgentID.Valid {
		info.ParentAgentId = a.ParentAgentID.String
		info.SpawnSpanId = a.SpawnSpanID
		info.ProviderChildKey = a.ProviderChildKey
		// A child accepts messages only when its feeding provider permits direct
		// subagent input. Roots always accept. Other children are read-only. The
		// same holds for an interrupt from the child's own tab.
		plugin := svc.Agents.Registry().Plugin(a.AgentProvider)
		capabilities := plugin.ChildCapabilities(parseOptions(a.Options))
		info.AcceptsMessages = capabilities.AcceptsMessages
		info.AcceptsInterrupt = capabilities.AcceptsInterrupt
		// Resolve the root owner once here so the frontend reads the registry
		// owner and its NOTIFY subscription from the wire, instead of walking a
		// client-side parent chain that can be partially hydrated.
		info.RootAgentId = svc.rootAgentIDFor(bgCtx(), a.ID)
	} else {
		info.AcceptsMessages = true
		info.AcceptsInterrupt = true
		info.RootAgentId = a.ID
	}

	root := a
	if a.ParentAgentID.Valid {
		if row, err := svc.Queries.GetAgentByID(bgCtx(), info.RootAgentId); err == nil {
			root = &row
		}
	}
	roots, err := storedAgentDirectories(*root)
	if err != nil {
		info.StartupError = err.Error()
	} else {
		info.ScratchId = roots.ScratchID
		info.AdditionalDirs = roots.AdditionalDirs
	}

	// The hydration path of the activity state AgentActivityChanged pushes. A
	// tab watching in NOTIFY mode gets no catch-up replay, so the record
	// includes the current value.
	//
	// ONE snapshot, which is what AgentActivitySnapshot returns both values for.
	// Asking separately read the registry twice for every row of the reply, and
	// the two reads were not atomic: a subagent finishing between them shipped
	// WORKING with active_background_tasks=0, and the CLI then refused the close
	// naming work its own count said was not there.
	activity, published := svc.Output.agentActivityForReply(bgCtx(), a.ID, info.RootAgentId)
	info.ActivityState, info.ActiveBackgroundTasks, info.PendingControlRequests = activity.State, activity.ActiveTasks, activity.PendingControlRequests
	if a.ParentAgentID.Valid {
		info.BackgroundTaskStatus = leapmuxv1.BackgroundTaskStatus(activity.TaskStatus)
	}
	// Both, because they answer different questions. A close guard wants the
	// exact state above; a client that CACHES the pushed state seeds its display
	// from this one, or its cache and the next broadcast disagree. See
	// AgentInfo.published_activity_state.
	info.PublishedActivityState = published

	if a.ClosedAt.Valid {
		info.ClosedAt = timefmt.Format(a.ClosedAt.Time)
	}

	return info
}

// Read all eligible turn landmarks together for a list or private snapshot.
// A single-agent operation reads the same query with one ID.
func (svc *Service) sessionTurnEnds(ctx context.Context, rows []db.Agent) map[string]bool {
	var ids []string
	for i := range rows {
		a := &rows[i]
		if !a.ParentAgentID.Valid && a.Resumed == 0 && storedSessionID(*a) != "" && svc.Agents.Registry().ForkSupport(a.AgentProvider).RequiresCompletedTurn {
			ids = append(ids, a.ID)
		}
	}
	ended := make(map[string]bool)
	for len(ids) > 0 {
		n := min(len(ids), privateSnapshotBatchSize)
		kind := leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END
		matches, err := svc.Queries.ListAgentsWithSessionTurnEnd(ctx, db.ListAgentsWithSessionTurnEndParams{Ids: ids[:n], LandmarkKind: &kind})
		if err != nil {
			slog.Warn("read source turns before forking", "error", err)
			return nil
		}
		for _, id := range matches {
			ended[id] = true
		}
		ids = ids[n:]
	}
	return ended
}

func (svc *Service) forkCapabilities(a *db.Agent, ended map[string]bool) *leapmuxv1.AgentForkCapabilities {
	policy := svc.Agents.Registry().ForkSupport(a.AgentProvider)
	live := svc.Agents.RunningAgent(a.ID)
	if dynamic, ok := live.(agent.ForkCapable); ok {
		policy.ActiveSource = dynamic.SupportsNativeFork()
	}
	result := &leapmuxv1.AgentForkCapabilities{
		ActiveSource: policy.ActiveSource, StoredSource: policy.StoredSource,
		DifferentDirectory: policy.DifferentDirectory, NewWorktree: policy.NewWorktree,
		RequiresCompletedTurn: policy.RequiresCompletedTurn,
	}
	switch {
	case a.ParentAgentID.Valid:
		result.UnavailableReason = "A virtual child subagent cannot provide conversation history."
	case storedSessionID(*a) == "" || storedResumeHandle(*a) == "":
		result.UnavailableReason = "The source agent has no native session to fork yet."
	case !policy.ActiveSource && !policy.StoredSource || live != nil && !policy.ActiveSource:
		result.UnavailableReason = fmt.Sprintf("provider %s does not support native conversation-history forking for this session", agentlabels.CLIAlias(a.AgentProvider))
	case live == nil && !policy.StoredSource:
		result.UnavailableReason = "Start the source agent before copying history."
	case policy.RequiresCompletedTurn && a.Resumed == 0:
		if ended == nil {
			result.UnavailableReason = "The Worker could not check the last turn."
		} else if !ended[a.ID] {
			result.UnavailableReason = "Complete a turn before copying conversation history."
		}
	}
	return result
}

// isAgentBusyForFork reports whether a root agent is actively working or
// waiting for user input, in which case forking must wait for the turn to
// settle so the transcript snapshot and native session stay consistent.
func (svc *Service) isAgentBusyForFork(a *db.Agent) bool {
	return svc.Output.AgentActivitySnapshot(a.ID, a.ID).InterruptsWork()
}

// rootAgentIDFor resolves the ROOT main agent id for the given agent. A root
// agent (parent_agent_id IS NULL) resolves to itself; a virtual child resolves
// to its root via GetRootAgentID. Used to key the background-task registry
// (one registry per root) when the agent in hand is a child tab. On a query
// error or an unresolved chain, falls back to agentID (treated as a root) so a
// transient failure degrades to an empty registry rather than erroring.
func (svc *Service) rootAgentIDFor(ctx context.Context, agentID string) string {
	rootID, err := svc.Queries.GetRootAgentID(ctx, agentID)
	if err != nil || rootID == "" {
		return agentID
	}
	return rootID
}

// agentProcessRunning reports whether the feeding process for agentID is
// running. A child tab shows ACTIVE while the feeding process runs,
// even though the child never owns a process itself. On a transient root-CTE
// failure, fall back to the immediate parent (parent_agent_id is always set on
// a child) so a query hiccup does not falsely flip a child tab to INACTIVE.
func (svc *Service) agentProcessRunning(agentRow *db.Agent) bool {
	var rootID string
	if agentRow.ParentAgentID.Valid {
		rootID, _ = svc.Queries.GetRootAgentID(bgCtx(), agentRow.ID)
	}
	return svc.agentProcessRunningForRoot(agentRow, rootID)
}

// refreshRunningAgentRows replaces the row of each agent whose process runs with a
// row that it reads now, and leaves every other row as it is. running[i] states the
// process of agents[i], sampled before this call.
//
// A row that predates the sample can lack what the startup of the process stored:
// the process registers after the startup stored its session ID, so a row read
// after the sample holds that ID. A row that a close removed since the first read
// stays as the first read returned it.
func (svc *Service) refreshRunningAgentRows(ctx context.Context, agents []db.Agent, running []bool) error {
	var ids []string
	for i := range agents {
		if running[i] {
			ids = append(ids, agents[i].ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	fresh, err := svc.Queries.ListAgentsByIDs(ctx, ids)
	if err != nil {
		return err
	}
	byID := make(map[string]db.Agent, len(fresh))
	for _, row := range fresh {
		byID[row.ID] = row
	}
	for i := range agents {
		if row, ok := byID[agents[i].ID]; ok && running[i] {
			agents[i] = row
		}
	}
	return nil
}

// agentProcessRunningForRoot reports whether the feeding process for agentRow is
// running, reusing a pre-resolved rootID when agentRow is a child. Call this
// instead of agentProcessRunning when the caller already resolved the root (a
// child's recursive root CTE is expensive to run twice). When rootID did not
// resolve (an error fallback returned the child's own id, or empty), fall back
// to the immediate parent so a transient failure does not report INACTIVE.
func (svc *Service) agentProcessRunningForRoot(agentRow *db.Agent, rootID string) bool {
	if !agentRow.ParentAgentID.Valid {
		return svc.Agents.AgentReportsRunning(agentRow.ID)
	}
	if rootID != "" && rootID != agentRow.ID {
		return svc.Agents.AgentReportsRunning(rootID)
	}
	return svc.Agents.AgentReportsRunning(agentRow.ParentAgentID.String)
}

// runAgentStartup is the async body of OpenAgent: it executes the git-mode
// plan, spawns the subprocess, runs the initialize handshake, and reports
// success/failure via the per-status broadcastAgent{Starting,Failed,Active}
// helpers. Phases 0–2 run serially so the user sees a phased progress
// label ("Creating worktree…" → "Checking Git status…" → "Starting
// {provider}…") rather than overlapping noise.
func (svc *Service) runAgentStartup(ctx context.Context, dbAgent db.Agent, plan gitModePlan, agentOpts agent.Options, h *startupEntry) {
	agentID := agentOpts.AgentID
	defer svc.AgentStartup.finishEntry(h)
	defer func() { svc.finishCreationStartup(h.creation, svc.AgentStartup.creationOutcome(h)) }()
	if agentOpts.Session.IsFork() && h.creation != nil {
		runtime := h.creation.runtime.(*agentCreationRuntime)
		release := runtime.releaseSource
		if release == nil {
			// Recovery has no in-memory hold. Reacquire it and reject a changed source.
			var err error
			_, release, err = svc.holdStoredFork(ctx, dbAgent.ForkedFromAgentID, agentOpts.Session.ForkID(), runtime.SourceSequence)
			if err != nil {
				svc.failAgentStartup(&dbAgent, gitModeResult{}, err, nil, h)
				return
			}
		}
		defer release()
	}

	sink, sourceErr := svc.Output.NewRootSink(agentID, agentOpts.AgentProvider)
	if sourceErr != nil {
		svc.failAgentStartup(&dbAgent, gitModeResult{}, sourceErr, nil, h)
		return
	}

	// Phase 0: execute the git-mode mutation (worktree add, branch create,
	// checkout). Validation already ran synchronously in OpenAgent; what
	// runs here is only the potentially slow shell-outs.
	gm, gmErr := svc.runAgentPhase0(ctx, &dbAgent, plan, h)
	if gmErr != nil {
		svc.failAgentStartup(&dbAgent, gm, gmErr, nil, h)
		return
	}
	// Link the tab to its worktree now that we know the worktree id, unless a
	// CloseTab already landed during startup and decided the worktree's fate
	// itself (see registerTabForWorktreeAfterClose). The close-during-startup
	// detection after startAgent applies the same decision to the rollback.
	agentClosedDuringStartup := false
	if latest, fetchErr := svc.getAgentByID(bgCtx(), agentID); fetchErr == nil {
		agentClosedDuringStartup = latest.ClosedAt.Valid
	}
	svc.linkWorktreeAfterPhase0(&svc.AgentStartup.startupCore, h, gm.WorktreeID,
		leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, agentClosedDuringStartup)
	if gm.WorkingDir != "" {
		agentOpts.WorkingDir = gm.WorkingDir
	}
	if svc.waitsForUserAfterReopening(ctx, h.creation, agentID) {
		svc.AgentStartup.succeed(agentID, h)
		svc.broadcastAgentInactive(&dbAgent)
		return
	}

	// Phase 1: compute gitStatus here rather than in the sync prologue —
	// the git shell-out would otherwise block the OpenAgent RPC. Record
	// each phase label in the registry *before* broadcasting so a
	// WatchEvents subscriber that attaches mid-phase reads the current
	// label via catch-up replay rather than seeing a generic fallback.
	phase1Msg := "Checking Git status…"
	svc.AgentStartup.setMessage(agentID, phase1Msg)
	svc.broadcastAgentStarting(&dbAgent, phase1Msg, nil, nil)
	gitStatus := gitutil.GetGitStatus(ctx, agentOpts.WorkingDir)
	// initialOpts captures the launch-time settings. applyDBSettingsToAgentOptions
	// (called below) assigns a fresh Options map to agentOpts, so this
	// snapshot stays valid as long as no caller mutates agentOpts.Options
	// in place between here and the final settings handoff.
	initialOpts := agentOpts

	// OpenAgent returns before this goroutine starts the subprocess, so a
	// user can change settings while the agent is still in STARTING.
	// Re-read here so changes made during phase 0/1 affect startup itself.
	if latest, err := svc.getAgentByID(bgCtx(), agentID); err == nil {
		dbAgent = latest
		agentOpts = applyDBSettingsToAgentOptions(svc.Agents.Registry(), agentOpts, &dbAgent)
	} else {
		slog.Warn("agent startup: failed to refresh settings before start", "agent_id", agentID, "error", err)
	}
	if agentOpts.ConfirmStartupPrompt == nil {
		agentOpts.ConfirmStartupPrompt = svc.startupPromptConfirmer(agentID, h, gitStatus)
	}

	// Phase 2: spawn the subprocess and run the init handshake.
	phase2Msg := agentStartupLabel("Starting", agentOpts.AgentProvider)
	svc.AgentStartup.setMessage(agentID, phase2Msg)
	svc.broadcastAgentStarting(&dbAgent, phase2Msg, gitStatus, nil)
	agent.TraceStartupPhase(agentID, "before_start_agent")
	startedOpts := agentOpts
	launch := svc.agentLauncher()
	if h.creation != nil {
		selection := h.creation.runtime.(*agentCreationRuntime).Directories
		if gm.CreatedDirectory != nil {
			selection.Primary = gm.CreatedDirectory
		}
		start := launch
		launch = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
			if err := selection.verify(opts.WorkingDir, opts.AdditionalDirs); err != nil {
				return nil, err
			}
			if err := plan.sourcePinForWorkingDir(opts.WorkingDir).verify(ctx); err != nil {
				return nil, err
			}
			if err := svc.verifyCreatedGitBeforeLaunch(ctx, gm); err != nil {
				gm.Rollback.CreatedWorktree = nil
				return nil, err
			}
			if opts.Session.IsFork() {
				src, err := svc.getAgentByID(ctx, dbAgent.ForkedFromAgentID)
				if err != nil {
					return nil, fmt.Errorf("read fork source: %w", err)
				}
				if src.MessageSeqHwm != h.creation.runtime.(*agentCreationRuntime).SourceSequence || storedResumeHandle(src) != opts.Session.ForkID() || svc.isAgentBusyForFork(&src) {
					return nil, errors.New("the source conversation changed before the native fork. Create a new fork")
				}
			}
			if created := gm.CreatedGitIdentity; created != nil {
				selection := created.selection(gm.WorkingDir)
				opts.LaunchVerification = &launchcheck.Verification{
					GitCommonDir: created.CommonDir,
					VerifyDirectories: func() error {
						err := verifyWorktreeRegistration(selection.paths(), selection.RegistrationToken)
						if err != nil {
							gm.Rollback.CreatedWorktree = nil
						}
						return err
					},
					VerifyDestination: func(ctx context.Context) error {
						_, err := selection.read(ctx)
						if err != nil {
							gm.Rollback.CreatedWorktree = nil
						}
						return err
					},
				}
			}
			if err := guardAgentLaunch(&opts, func() error {
				if err := h.launchDirectories.verify(); err != nil {
					return err
				}
				if err := h.destinationGuards.verify(); err != nil {
					gm.Rollback.CreatedWorktree = nil
					return errors.Join(errSelectedWorktreeChanged, err)
				}
				return nil
			}); err != nil {
				return nil, err
			}
			return start(ctx, opts, sink)
		}
	}
	confirmedSettings, appliedPreference, startedSession, startErr := svc.startAgentWithPermissionPreference(ctx, initialOpts, agentOpts, sink, launch)
	startedOpts.Session = startedSession
	agent.TraceStartupPhase(agentID, "after_start_agent")

	// Re-read to detect whether CloseTab landed during startup
	// (closed_at gets set) and to see the latest StartupError before
	// we potentially overwrite it.
	latest, fetchErr := svc.getAgentByID(bgCtx(), agentID)
	if fetchErr == nil {
		dbAgent = latest
	}
	switch svc.AgentStartup.interruptionOf(h, interruptionFacts{
		closed: fetchErr == nil && dbAgent.ClosedAt.Valid, archived: fetchErr == nil && dbAgent.WorkspaceArchived,
		runEnded: errors.Is(startErr, errRunMayNotStart),
	}) {
	case interruptionClosed:
		if startErr == nil {
			svc.Agents.StopAgent(agentID)
		}
		svc.finishStartupAfterClose(&svc.AgentStartup.startupCore, h, agentID, gm)
		return
	case interruptionArchived:
		if startErr == nil {
			svc.Agents.StopAndWaitAgent(agentID)
		}
		// succeed, not fail, even when startErr is non-nil: archival is not a
		// startup failure, and STARTUP_FAILED would refuse the user's next
		// message after the unarchive and make the resume sweep skip the tab.
		// Log it, because otherwise a real provider failure inside the archive
		// window leaves no evidence anywhere.
		if startErr != nil {
			slog.Warn("agent startup stopped by workspace archival", "agent_id", agentID, "error", startErr)
		}
		svc.AgentStartup.succeed(agentID, h)
		return
	case interruptionRunEnded:
		if startErr == nil {
			svc.Agents.StopAndWaitAgent(agentID)
		} else if !errors.Is(startErr, errRunMayNotStart) {
			slog.Warn("agent startup stopped by the end of its run", "agent_id", agentID, "error", startErr)
		}
		// No failure, for the reason of an archive. The stamp keeps the creation pending, so it
		// starts again when the user continues the run.
		svc.AgentStartup.retireInterrupted(agentID, h, interruptionFacts{runEnded: true})
		svc.broadcastAgentInactive(&dbAgent)
		return
	case interruptionNone:
	}
	if startErr != nil {
		slog.Error("failed to start agent", "agent_id", agentID, "error", startErr)
		svc.failAgentStartup(&dbAgent, gm, startErr, gitStatus, h)
		return
	}

	// Clear the startup registry entry before persistConfirmedAgentSettings.
	// A queue dispatch can race with the early ACTIVE broadcast from the output
	// sink. The subprocess is ready for input at this
	// point; settings persistence is a best-effort DB write.
	unlockFinalSettingsHandoff := svc.Agents.LockAgent(agentID)
	// Released explicitly before any relaunch below (the relaunch re-acquires
	// this same non-reentrant lock); the guard keeps the deferred release a
	// safety net for the panic path without double-unlocking.
	handoffUnlocked := false
	releaseHandoff := func() {
		if !handoffUnlocked {
			handoffUnlocked = true
			unlockFinalSettingsHandoff()
		}
	}
	defer releaseHandoff()
	svc.AgentStartup.succeed(agentID, h)
	if dbAgent.StartupError != "" {
		svc.persistAgentStartupError(agentID, "")
	}

	// A settings update can also land while startAgent is blocked in the
	// provider handshake, before Manager.HasAgent can accept live updates.
	// Re-read at the final handoff, then use an atomic preserving UPDATE so
	// late control requests cannot be overwritten by confirmed startup
	// defaults while ACTIVE is being persisted.
	if latest, err := svc.getAgentByID(bgCtx(), agentID); err == nil {
		dbAgent = latest
	} else {
		slog.Warn("agent startup: failed to refresh settings before active persist", "agent_id", agentID, "error", err)
	}
	latestOpts, confirmedForPersist := resolveConfirmedStartupSettings(svc.Agents.Registry(), startedOpts, initialOpts, confirmedSettings, &dbAgent)
	unchangedOptions := maps.Equal(initialOpts.Options, latestOpts.Options)
	if appliedPreference != nil && !unchangedOptions {
		if samePermissionPresetAxes(appliedPreference, initialOpts.Options, latestOpts.Options) {
			latestOpts.Options = svc.optionsWithPermissionPreference(latestOpts.AgentProvider, latestOpts.Options, appliedPreference)
		} else {
			for id := range appliedPreference.GetOptions() {
				delete(confirmedForPersist, id)
			}
		}
	}
	latestOpts.PreferredPermissionPreset = nil

	activeDbAgent, err := svc.persistConfirmedAgentSettingsPreservingStartedSettings(agentID, dbAgent.Options, latestOpts, confirmedForPersist, dbAgent.OptionGroups)
	if err != nil {
		slog.Warn("failed to persist confirmed agent settings", "agent_id", agentID, "error", err)
		activeDbAgent = dbAgent
	}

	// Apply startup-time changes after the final DB handoff. For Claude Code
	// this means set_permission_mode is sent after the initialize/startup
	// sequence has fully settled, while the ACTIVE broadcast still carries
	// the preserved DB value. A change the provider can't apply live (e.g. a
	// switch made during startup to Claude Code's account-default model, which only
	// a relaunch resolves) returns false; we relaunch below so the switch takes
	// effect rather than being silently dropped.
	relaunch := false
	if !unchangedOptions {
		if !svc.Agents.UpdateSettings(agentID, latestOpts.Options).AppliedLive {
			relaunch = true
		}
	}
	releaseHandoff()

	running := true
	if relaunch {
		activeDbAgent, running = svc.relaunchForStartupSettingsChange(agentID, dbAgent.AgentProvider, latestOpts, activeDbAgent)
	}
	if latest, err := svc.getAgentByID(bgCtx(), agentID); err == nil {
		activeDbAgent = latest
	}
	switch svc.AgentStartup.interruptionOf(h, interruptionFacts{closed: activeDbAgent.ClosedAt.Valid, archived: activeDbAgent.WorkspaceArchived}) {
	case interruptionClosed:
		if running {
			svc.Agents.StopAndWaitAgent(agentID)
		}
		svc.finishStartupAfterClose(&svc.AgentStartup.startupCore, h, agentID, gm)
		return
	case interruptionArchived, interruptionRunEnded:
		if running {
			svc.Agents.StopAndWaitAgent(agentID)
		}
		// No broadcast here: succeed already ran above, so the client saw
		// ACTIVE, and the caller of the cancellation broadcasts INACTIVE for
		// every tab that it stops once waitForFinished returns.
		return
	case interruptionNone:
	}
	if !running && (svc.AgentStartup.shutdownStopped(h) || svc.shuttingDown.Load()) {
		return
	}

	activeOptions := loadOptions(svc.Agents.Registry(), activeDbAgent.Options, activeDbAgent.AgentProvider)
	slog.Info("agent started",
		"agent_id", agentID,
		"model", activeOptions[agent.OptionIDModel],
		"permission_mode", activeOptions[agent.OptionIDPermissionMode])

	// ACTIVE must describe a running process. The startup-window relaunch is the
	// one step here that can end with none: it stops the old process before it
	// starts the new one, so a start that fails there leaves the tab empty.
	if !running {
		svc.broadcastAgentInactive(&activeDbAgent)
		svc.Output.PersistLeapMuxNotification(agentID, dbAgent.AgentProvider, map[string]any{
			contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
			contracts.NotificationFieldError: "Failed to apply the settings changed during startup; the agent stopped. Send a message to start it again.",
		})
		return
	}

	svc.broadcastAgentActive(&activeDbAgent, gitStatus)
	if latest, err := svc.getAgentByID(bgCtx(), agentID); err == nil && !maps.Equal(loadOptions(svc.Agents.Registry(), activeDbAgent.Options, activeDbAgent.AgentProvider), loadOptions(svc.Agents.Registry(), latest.Options, latest.AgentProvider)) {
		svc.broadcastSettingsStatusChange(latest)
	} else if err != nil {
		slog.Warn("agent startup: failed to reconcile settings after active broadcast", "agent_id", agentID, "error", err)
	}
}

// relaunchForStartupSettingsChange restarts the agent with opts after a settings
// change that landed during the startup window required a relaunch (the live
// update could not apply it -- e.g. Claude Code's switch to the account's default
// model, which only a fresh launch applies). Without this
// the change is written to the DB but never applied to the running process,
// leaving the agent on its launch settings. Returns the refreshed db row, or
// fallback when the relaunch or its persistence fails, plus whether a process
// is still running for the tab.
// Must be called with the per-agent lifecycle lock released: it takes the lock
// itself, around its own control-socket mint.
func (svc *Service) relaunchForStartupSettingsChange(agentID string, provider leapmuxv1.AgentProvider, opts agent.Options, fallback db.Agent) (db.Agent, bool) {
	slog.Info("agent startup: relaunching to apply settings changed during startup",
		"agent_id", agentID, "model", opts.Model(), "effort", opts.Effort())
	queueRestart, err := svc.InputQueue.BeginPlannedRestart(bgCtx(), agentID)
	if err != nil {
		slog.Error("agent startup: failed to pause input before settings relaunch",
			"agent_id", agentID, "error", err)
		return fallback, true
	}
	queueRestartFinished := false
	defer func() {
		if !queueRestartFinished {
			if finishErr := queueRestart.Finish(bgCtx(), true, false); finishErr != nil {
				slog.Error("agent startup: failed to finish input queue settings relaunch",
					"agent_id", agentID, "error", finishErr)
			}
		}
	}()
	// This is a relaunch like any other, so it mints its own control socket.
	// opts came from the OPEN path, and resolveConfirmedStartupSettings replaces
	// only opts.Options -- so without this the new process would inherit the
	// previous process's LEAPMUX_CONTROL_* and talk to a socket that the next
	// relaunch retires under it.
	confirmed, launched, err := func() (map[string]string, bool, error) {
		unlock := svc.Agents.LockAgent(agentID)
		defer unlock()
		// Hold the startup before the stop. The caller announces the outcome.
		hold := svc.holdRelaunch(agentID, provider)
		defer hold.release()
		// Overwrite runAgentStartup's retired confirmer (even when hold.handle is nil).
		opts.ConfirmStartupPrompt = svc.relaunchStartupPromptConfirmer(agentID, hold.handle)
		// If the initial launch already forked and confirmed its new session ID,
		// resume that session on relaunch instead of forking the source again.
		// Re-read under LockAgent rather than relying on the pre-handoff
		// fallback snapshot, which can miss a session ID confirmed after
		// releaseHandoff.
		if opts.Session.IsFork() {
			current := fallback
			if latest, readErr := svc.getAgentByID(bgCtx(), agentID); readErr == nil {
				current = latest
			} else {
				slog.Warn("agent startup: failed to refresh agent row before fork relaunch; using fallback snapshot",
					"agent_id", agentID, "error", readErr)
			}
			if confirmedHandle := storedResumeHandle(current); confirmedHandle != "" {
				opts.Session = agent.ResumeSession(confirmedHandle)
			}
		}
		sink, sourceErr := svc.Output.NewRootSink(agentID, provider)
		if sourceErr != nil {
			return nil, false, sourceErr
		}
		confirmed, launched, launchErr := svc.restartAgentLocked(hold.launchContext(), fallback, opts, sink)
		if launchErr == nil {
			hold.keepContext()
		}
		return confirmed, launched, launchErr
	}()
	if finishErr := queueRestart.Finish(bgCtx(), launched, err == nil); finishErr != nil {
		slog.Error("agent startup: failed to finish input queue settings relaunch",
			"agent_id", agentID, "error", finishErr)
	}
	queueRestartFinished = true
	if err != nil {
		slog.Error("agent startup: failed to relaunch for startup-time settings change",
			"agent_id", agentID, "error", err, "process_stopped", launched)
		// Publish the settled state now that hold.release() dropped STARTING, so
		// PrivateEvents subscribers are never left stuck on STARTING (except on
		// worker shutdown, which suppresses INACTIVE broadcasts).
		if !svc.shuttingDown.Load() && !errors.Is(err, errWorkerShuttingDown) {
			svc.publishAgentState(bgCtx(), agentID, "", 0)
		}
		// A failed LAUNCH already stopped the old process, so the tab has none.
		// The caller broadcasts ACTIVE next, which would tell every connected
		// watcher that an agent with no process is healthy -- while a fresh
		// subscriber reads INACTIVE from the manager, so the two disagree until
		// something else moves the status. A failed MINT is the opposite case:
		// it returned before the stop, so the old process is still serving the
		// tab and ACTIVE is the truth.
		//
		// The tab stays retryable either way. The next message takes the
		// cold-start path, which mints again.
		return fallback, !launched
	}
	// No orphan reconciliation on the startup path: persist the launch opts overlaid with the
	// confirmed values + provider defaults, keeping every launch axis (a complete-snapshot
	// reconcile is the apply paths' job, not startup's).
	active, err := svc.persistConfirmedStartupSettings(agentID, provider, opts.Options, confirmed)
	if err != nil {
		slog.Warn("agent startup: failed to persist confirmed settings after relaunch",
			"agent_id", agentID, "error", err)
		// The relaunch itself succeeded, so the tab has a process; only the
		// persist did not land.
		return fallback, true
	}
	return active, true
}

// applyDBSettingsToAgentOptions overlays the row's stored settings onto launch options.
// Every relaunch -- a settings restart, a clear-context, a cold start, a plan-execution
// relaunch -- funnels through here, so this is also where the defaulted-id set is
// rebuilt: it is derived from the OpenAgent request, which no relaunch has, and a stale
// or absent set silently disables a provider's launch fallback (an Agent Client Protocol
// provider then fails every restart on a CLI that refuses its default permission mode).
func applyDBSettingsToAgentOptions(registry *agent.Registry, opts agent.Options, dbAgent *db.Agent) agent.Options {
	o := loadOptions(registry, dbAgent.Options, dbAgent.AgentProvider)
	if o[agent.OptionIDPermissionMode] == "" {
		o[agent.OptionIDPermissionMode] = registry.PermissionModeOrDefault(dbAgent.AgentProvider, "")
	}
	opts.Options = o
	opts.NewSessionDefaultOptionIDs = defaultSourcedOptionIDs(registry, o, dbAgent.AgentProvider)
	return opts
}

// confirmedSettingsPreservingStartupChanges drops, from the confirmed option
// map, any option the user changed while startup was finishing (initial !=
// latest), so the confirmed-settings persist can't overwrite a late edit with a
// startup-time default. Returns nil for a nil confirmed map.
func confirmedSettingsPreservingStartupChanges(confirmed OptionMap, initial, latest agent.Options) OptionMap {
	if confirmed == nil {
		return nil
	}
	out := confirmed.Clone()
	initialOpts, latestOpts := initial.Options, latest.Options
	for _, key := range sortedOptionKeys(initialOpts, latestOpts) {
		if initialOpts[key] != latestOpts[key] {
			delete(out, key)
		}
	}
	return out
}

// resolveConfirmedStartupSettings derives the two values the startup handoff persists from the
// (already-refreshed) DB row: latestOpts -- the launch options overlaid with the row's stored
// settings (so a setting changed mid-startup is carried) -- and confirmedForPersist -- the
// provider's confirmed blob with any such mid-startup edit dropped so it can't be overwritten
// by a startup-time default. Pure: it reads dbAgent but performs no I/O, so the caller owns the
// re-read that refreshes dbAgent first.
func resolveConfirmedStartupSettings(registry *agent.Registry, startedOpts, initialOpts agent.Options, confirmedSettings map[string]string, dbAgent *db.Agent) (latestOpts agent.Options, confirmedForPersist OptionMap) {
	latestOpts = applyDBSettingsToAgentOptions(registry, startedOpts, dbAgent)
	confirmedForPersist = confirmedSettingsPreservingStartupChanges(confirmedSettings, initialOpts, latestOpts)
	return latestOpts, confirmedForPersist
}

// baseAgentStatusChange fills the fields that are identical across every
// AgentStatusChange broadcast regardless of status. Per-status builders
// layer status-specific fields (startupMessage, startupError, available
// catalogs) on top.
// baseAgentStatusChange omits OptionGroups: a STARTING/FAILED/INACTIVE broadcast
// must not overwrite the frontend's last-known catalog (empty = don't update).
// The ACTIVE and settings-refresh paths attach the catalog explicitly.
func baseAgentStatusChange(dbAgent *db.Agent, status leapmuxv1.AgentStatus, gitStatus *leapmuxv1.GitRepoStatus) *leapmuxv1.AgentStatusChange {
	return &leapmuxv1.AgentStatusChange{
		Status:              status,
		AgentSessionId:      dbAgent.AgentSessionID,
		ResumeHandle:        dbAgent.ResumeHandle,
		GitStatus:           gitStatus,
		AgentProvider:       dbAgent.AgentProvider,
		QueuedInputDispatch: leapmuxv1.QueuedInputDispatch_QUEUED_INPUT_DISPATCH_NONE,
	}
}

// buildAgentStartingStatus builds a STARTING AgentStatusChange carrying
// the current phase label and any pending startup confirmation prompt.
// gitStatus is populated once phase 1 has finished computing it; earlier phases
// pass nil.
func buildAgentStartingStatus(dbAgent *db.Agent, message string, gitStatus *leapmuxv1.GitRepoStatus, prompt *leapmuxv1.AgentStartupPrompt) *leapmuxv1.AgentStatusChange {
	sc := baseAgentStatusChange(dbAgent, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, gitStatus)
	sc.StartupMessage = message
	sc.StartupPrompt = prompt
	return sc
}

// buildAgentFailedStatus builds a STARTUP_FAILED AgentStatusChange. The
// gitStatus is attached when phase 1 completed before the failure so the
// frontend can show branch info alongside the error.
func buildAgentFailedStatus(dbAgent *db.Agent, errMsg string, gitStatus *leapmuxv1.GitRepoStatus) *leapmuxv1.AgentStatusChange {
	sc := baseAgentStatusChange(dbAgent, leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED, gitStatus)
	sc.StartupError = errMsg
	return sc
}

// buildAgentActiveStatus captures the live catalog for the ACTIVE broadcast.
// A starting or failed agent must not replace the client's catalog with an empty one.
func (svc *Service) buildAgentActiveStatus(dbAgent *db.Agent, gitStatus *leapmuxv1.GitRepoStatus) *leapmuxv1.AgentStatusChange {
	sc := baseAgentStatusChange(dbAgent, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, gitStatus)
	sc.OptionGroups = svc.optionGroupsForAgent(dbAgent)
	sc.QueuedInputDispatch = svc.queuedInputDispatch(dbAgent, true)
	return sc
}

// buildAgentInactiveStatus builds an INACTIVE AgentStatusChange. Used by
// WatchEvents replay (when the agent is neither running nor starting up
// and has no persisted startup_error, where deriveAgentStatus would
// otherwise return STARTUP_FAILED) and by broadcastAgentInactive to
// revert a transient STARTING after an auto-start failure.
func buildAgentInactiveStatus(dbAgent *db.Agent, gitStatus *leapmuxv1.GitRepoStatus) *leapmuxv1.AgentStatusChange {
	return baseAgentStatusChange(dbAgent, leapmuxv1.AgentStatus_AGENT_STATUS_INACTIVE, gitStatus)
}

// agentStartupLabel renders the user-visible "<verb> <provider>…" phase
// label shown beneath the chat startup banner during cold-start and
// restart of an agent subprocess. Verb is typically "Starting" or
// "Restarting".
func agentStartupLabel(verb string, provider leapmuxv1.AgentProvider) string {
	return verb + " " + agentlabels.DisplayName(provider) + "…"
}

// newAgentOptionGroupsChanged builds the event that states the option groups of an agent, with the
// rest of what a client needs to show them: the provider, its permission presets, and the preset
// that the agent still waits to apply. agents is nil in a test that runs no agent manager.
func newAgentOptionGroupsChanged(agents *agent.Manager, dbAgent *db.Agent, groups []*leapmuxv1.AvailableOptionGroup) *leapmuxv1.AgentOptionGroupsChanged {
	out := &leapmuxv1.AgentOptionGroupsChanged{
		OptionGroups:  groups,
		AgentProvider: dbAgent.AgentProvider,
	}
	if agents != nil {
		out.PermissionPresets = agents.Registry().PermissionPresets(dbAgent.AgentProvider)
	}
	if dbAgent.PendingPermissionPreset.Valid {
		preset := leapmuxv1.PermissionPresetKind(dbAgent.PendingPermissionPreset.Int64)
		out.PendingPermissionPreset = &preset
	}
	return out
}

func (svc *Service) agentOptionGroupsEvent(dbAgent *db.Agent, groups []*leapmuxv1.AvailableOptionGroup) *leapmuxv1.AgentEvent {
	changed := newAgentOptionGroupsChanged(svc.Agents, dbAgent, groups)
	return &leapmuxv1.AgentEvent{
		AgentId: dbAgent.ID,
		Event:   &leapmuxv1.AgentEvent_OptionGroupsChanged{OptionGroupsChanged: changed},
	}
}

// broadcastStatusChange records the lifecycle transition and publishes the
// compact private state. Only ACTIVE carries a catalog for FULL watchers.
// They may have finished replay before the manager registered the provider.
func (svc *Service) broadcastStatusChange(dbAgent *db.Agent, sc *leapmuxv1.AgentStatusChange) {
	if sc.GetStatus() != leapmuxv1.AgentStatus_AGENT_STATUS_UNSPECIFIED {
		fact := semanticevents.AgentFactInput{
			Status: &semanticevents.AgentStatusFact{
				Status:       sc.GetStatus(),
				StartupError: sc.GetStartupError(),
			},
		}
		if sc.GetStatus() == leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE {
			event := svc.agentOptionGroupsEvent(dbAgent, sc.GetOptionGroups())
			svc.Watchers.EnqueueAgentEventAndFact(dbAgent.ID, event, fact)
			svc.Watchers.DrainAgentEvents(dbAgent.ID)
		} else {
			svc.Watchers.RecordAgentFact(dbAgent.ID, fact)
		}
	}
	svc.publishAgentState(bgCtx(), dbAgent.ID, "", 0)
	// A question at the start of a program comes and goes only here, and so does a start that failed.
	svc.automations.note(dbAgent.ID)
}

// broadcastAgentStarting fans out a STARTING AgentStatusChange to all
// subscribers. Used by the OpenAgent startup goroutine for each phase
// label transition and startup confirmation prompt update.
func (svc *Service) broadcastAgentStarting(dbAgent *db.Agent, message string, gitStatus *leapmuxv1.GitRepoStatus, prompt *leapmuxv1.AgentStartupPrompt) {
	svc.broadcastStatusChange(dbAgent, buildAgentStartingStatus(dbAgent, message, gitStatus, prompt))
}

func (svc *Service) checkPromptInterruption(h *startupEntry, closedInDB, archivedInDB bool, ctx context.Context) error {
	switch svc.AgentStartup.interruptionOf(h, interruptionFacts{closed: closedInDB, archived: archivedInDB}) {
	case interruptionClosed:
		return errAgentClosedDuringLaunch
	case interruptionArchived:
		return errAgentArchivedDuringLaunch
	case interruptionRunEnded:
		return errRunMayNotStart
	case interruptionNone:
	}
	if svc.AgentStartup.shutdownStopped(h) || svc.shuttingDown.Load() {
		return errWorkerShuttingDown
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func (svc *Service) promptInterruptionError(h *startupEntry, closedInDB, archivedInDB bool, ctx context.Context) error {
	if err := svc.checkPromptInterruption(h, closedInDB, archivedInDB, ctx); err != nil {
		return err
	}
	return errors.New("agent startup is no longer active")
}

func (svc *Service) relaunchStartupPromptConfirmer(agentID string, h *startupEntry) agent.StartupPromptConfirmer {
	if h != nil {
		return svc.startupPromptConfirmer(agentID, h, nil)
	}
	if svc.shuttingDown.Load() {
		return func(context.Context, agent.StartupPrompt) (bool, error) {
			return false, errWorkerShuttingDown
		}
	}
	return nil
}

// startupPromptConfirmer returns an agent.StartupPromptConfirmer bound to the
// startup goroutine's claim h. All STARTING broadcasts for opening and clearing
// the prompt occur synchronously on the startup goroutine so no RPC broadcast
// can race and overwrite STARTUP_FAILED, INACTIVE, or ACTIVE.
func (svc *Service) startupPromptConfirmer(agentID string, h *startupEntry, gitStatus *leapmuxv1.GitRepoStatus) agent.StartupPromptConfirmer {
	return func(ctx context.Context, prompt agent.StartupPrompt) (bool, error) {
		promptID := id.Generate()
		protoPrompt := &leapmuxv1.AgentStartupPrompt{
			PromptId:     promptID,
			Title:        prompt.Title,
			Description:  prompt.Description,
			Steps:        append([]string(nil), prompt.Steps...),
			Note:         prompt.Note,
			ConfirmLabel: prompt.ConfirmLabel,
			CancelLabel:  prompt.CancelLabel,
		}
		decisionCh, effectiveWaitingMsg, ok := svc.AgentStartup.setPrompt(h, protoPrompt, prompt.WaitingMessage, prompt.ProceedMessage)
		if !ok {
			return false, svc.promptInterruptionError(h, false, false, ctx)
		}
		defer svc.AgentStartup.clearPrompt(h, promptID)

		dbAgent, err := svc.getAgentByID(bgCtx(), agentID)
		if err != nil {
			return false, err
		}
		if interruptErr := svc.checkPromptInterruption(h, dbAgent.ClosedAt.Valid, dbAgent.WorkspaceArchived, ctx); interruptErr != nil {
			return false, interruptErr
		}

		svc.broadcastAgentStarting(&dbAgent, effectiveWaitingMsg, gitStatus, protoPrompt)

		select {
		case proceed := <-decisionCh:
			if interruptErr := svc.checkPromptInterruption(h, false, false, ctx); interruptErr != nil {
				return false, interruptErr
			}
			if proceed {
				nextMsg := prompt.ProceedMessage
				if nextMsg == "" {
					nextMsg = effectiveWaitingMsg
				}
				svc.broadcastAgentStarting(&dbAgent, nextMsg, gitStatus, nil)
				return true, nil
			}
			svc.broadcastAgentStarting(&dbAgent, effectiveWaitingMsg, gitStatus, nil)
			return false, nil
		case <-ctx.Done():
			return false, svc.promptInterruptionError(h, false, false, ctx)
		case <-h.done:
			return false, svc.promptInterruptionError(h, false, false, ctx)
		}
	}
}

// handleRespondAgentStartupPrompt delivers the user's decision for a pending
// AgentStartupPrompt. It never acquires svc.Agents.LockAgent(agentID) because
// interactive restart paths hold LockAgent while blocked inside startAgent, and
// it emits no broadcast because the woken startup goroutine owns broadcast
// ordering.
func (svc *Service) handleRespondAgentStartupPrompt(_ context.Context, caller channel.Caller, r *leapmuxv1.RespondAgentStartupPromptRequest, dbAgent db.Agent, sender channel.ResponseWriter) {
	promptID := strings.TrimSpace(r.GetPromptId())
	if promptID == "" {
		sendInvalidArgument(sender, "prompt_id is required")
		return
	}
	if dbAgent.ParentAgentID.Valid {
		sendFailedPrecondition(sender, "only a root agent supports startup confirmations")
		return
	}
	if err := svc.AgentStartup.resolvePrompt(dbAgent.ID, promptID, r.GetProceed()); err != nil {
		sendFailedPrecondition(sender, err.Error())
		return
	}
	sendProtoResponse(sender, &leapmuxv1.RespondAgentStartupPromptResponse{})
}

// broadcastAgentFailed fans out a STARTUP_FAILED AgentStatusChange and records
// durable ERROR Needs Attention for the agent tab (see recordTabEnd).
func (svc *Service) broadcastAgentFailed(dbAgent *db.Agent, errMsg string, gitStatus *leapmuxv1.GitRepoStatus) {
	svc.recordTabEnd(bgCtx(), leapmuxv1.TabType_TAB_TYPE_AGENT, dbAgent.ID, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR, nil)
	svc.broadcastStatusChange(dbAgent, buildAgentFailedStatus(dbAgent, errMsg, gitStatus))
}

// broadcastAgentActive fans out an ACTIVE AgentStatusChange, unless the tab
// may not report ACTIVE now (see agentMayReportActive). Each caller validated
// the row before it got here, and a close can still land between that check
// and this broadcast. The close then owns what the client sees next.
//
// Publish the live catalog with the ACTIVE transition. A client can
// finish replay while the provider is still starting.
func (svc *Service) broadcastAgentActive(dbAgent *db.Agent, gitStatus *leapmuxv1.GitRepoStatus) {
	// A settings edit can land between the launch and this broadcast.
	// Use the row from the close check for the selections when available.
	current, err := svc.readOpenAgentForLaunch(dbAgent.ID)
	if isLaunchRowUnavailableError(err) {
		return
	}
	if err == nil {
		dbAgent = &current
	}
	svc.broadcastStatusChange(dbAgent, svc.buildAgentActiveStatus(dbAgent, gitStatus))
}

// broadcastAgentInactive fans out an INACTIVE AgentStatusChange. Used to
// clear a transient STARTING spinner when an auto-start attempt fails. The
// queue retains the failed input, so the agent remains available for retry.
func (svc *Service) broadcastAgentInactive(dbAgent *db.Agent) {
	svc.broadcastStatusChange(dbAgent, buildAgentInactiveStatus(dbAgent, nil))
}

// runAgentPhase0 broadcasts the per-mode label and executes the git-mode
// mutation. Newly owned mutations carry rollback metadata, including
// mutations that partially succeeded before an error.
func (svc *Service) runAgentPhase0(ctx context.Context, dbAgent *db.Agent, plan gitModePlan, h *startupEntry) (gitModeResult, error) {
	var result gitModeResult
	var err error
	if h.creation != nil {
		h.creation.announcePhase0(svc.agentStartupCallbacks(dbAgent, nil, h))
		result, err = h.creation.runCreationPhase0(ctx)
	} else {
		result, err = svc.runStartupPhase0(ctx, plan, svc.agentStartupCallbacks(dbAgent, nil, h))
	}
	result.bindCreatedWorktreeStartup(worktreeRollbackStartup{key: newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, dbAgent.ID, ""), registry: &svc.AgentStartup.startupCore, entry: h})
	return result, err
}

// failAgentStartup is the common tail for every failure after the sync
// prologue. It rolls back any partial git-mode mutation, persists the
// error, marks the registry failed, and broadcasts STARTUP_FAILED. The
// shared `failStartup` enforces this order (persist, registry,
// broadcast), so an observer reads a durable final state.
func (svc *Service) failAgentStartup(dbAgent *db.Agent, gm gitModeResult, cause error, gitStatus *leapmuxv1.GitRepoStatus, h *startupEntry) {
	svc.failStartup(gm, cause, svc.agentStartupCallbacks(dbAgent, gitStatus, h))
}

// persistAgentStartupError writes (or clears when errMsg is "") the
// agents.startup_error column so the startup panel survives a worker
// restart that wipes the in-memory registry.
func (svc *Service) persistAgentStartupError(agentID, errMsg string) {
	if err := svc.Queries.SetAgentStartupError(bgCtx(), db.SetAgentStartupErrorParams{
		StartupError: errMsg,
		ID:           agentID,
	}); err != nil {
		action := "persist"
		if errMsg == "" {
			action = "clear"
		}
		slog.Warn("failed to "+action+" agent startup error", "agent_id", agentID, "error", err)
	}
}

// confirmedOptions overlays the values the provider actually confirmed
// (CurrentOptions, captured after a live update or restart) onto the requested
// base options, then fills provider defaults. A nil/empty confirmed map (offline
// edit or failed restart) yields the base unchanged.
func confirmedOptions(registry *agent.Registry, provider leapmuxv1.AgentProvider, base, confirmed OptionMap) OptionMap {
	final := base.Clone()
	for k, v := range confirmed {
		if v != "" {
			final[k] = v
		}
	}
	return resolveProviderDefaults(registry, final, provider)
}

// surfacedOptions is a COMPLETE snapshot of every axis a running session currently surfaces (its
// post-start CurrentOptions), as opposed to a sparse confirmation blob. reconcileOrphanedOptions /
// settleConfirmedOptions consume it to decide which persisted axes the session no longer surfaces;
// the named type makes the "must be complete" precondition a compile-time barrier (a caller has to
// write an explicit surfacedOptions(...) conversion, asserting completeness) rather than a comment a
// sparse-blob caller can silently ignore.
type surfacedOptions OptionMap

// reconcileOrphanedOptions drops from opts any axis the running agent's COMPLETE confirmed
// snapshot (surfaced) no longer carries -- e.g. an ACP effort/reasoning_effort the relaunched
// model dropped, or an option applyStartupOptions re-pushed and the server rejected.
// Leaving such a value persisted is the [E12] three-way disagreement (the row advertises a
// value the session isn't running). Two kinds are kept: the model axis (always live), and the
// provider's persisted-only options (Pi's pi_provider), which are persisted by design but never
// surfaced -- so their absence from `surfaced` is expected, not orphaning.
//
// `surfaced` is the surfacedOptions type precisely because it MUST be a complete snapshot of every
// axis the agent currently surfaces, NOT a sparse confirmation blob -- otherwise a legitimately-
// present-but-unconfirmed axis would be wrongly dropped. Callers without such a snapshot (the
// sparse-confirm startup-preserve path) cannot reach this without an explicit conversion.
func reconcileOrphanedOptions(registry *agent.Registry, provider leapmuxv1.AgentProvider, opts OptionMap, surfaced surfacedOptions) OptionMap {
	persistedOnly := registry.PersistedOnlyOptionIDs(provider)
	out := opts.Clone()
	for k := range out {
		if k == agent.OptionIDModel || persistedOnly[k] {
			continue
		}
		if surfaced[k] == "" {
			delete(out, k)
		}
	}
	return out
}

// settleConfirmedOptions overlays the provider-confirmed values onto requested, fills provider
// defaults, THEN drops any axis the running session does not surface -- reconcile runs LAST so a
// provider default resolveProviderDefaults fills for an axis the session dropped is removed rather
// than resurrected. confirmedOptions alone would re-stamp such a default (e.g. a future provider
// whose option default the session can drop), defeating reconcileOrphanedOptions when it ran
// first. `confirmed` MUST be the running session's COMPLETE CurrentOptions snapshot (see
// reconcileOrphanedOptions) -- the live-apply and restart paths both capture it that way.
func settleConfirmedOptions(registry *agent.Registry, provider leapmuxv1.AgentProvider, requested OptionMap, confirmed surfacedOptions) OptionMap {
	return reconcileOrphanedOptions(registry, provider, confirmedOptions(registry, provider, requested, OptionMap(confirmed)), confirmed)
}

func unresolvedSettingsResult(options OptionMap) agent.SettingsApplyResult {
	settlements := make(agent.OptionSettlements, len(options))
	for id := range options {
		settlements[id] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
	}
	return agent.SettingsApplyResult{Settlements: settlements}
}

// settleAppliedSettings applies only values that the provider confirmed. It
// keeps requested values for unresolved axes and removes confirmed omissions.
func settleAppliedSettings(
	registry *agent.Registry,
	provider leapmuxv1.AgentProvider,
	requested OptionMap,
	result agent.SettingsApplyResult,
) OptionMap {
	settled := requested.Clone()
	for id, settlement := range result.Settlements {
		if settlement.State != agent.OptionSettlementConfirmed {
			continue
		}
		if settlement.Value == nil || *settlement.Value == "" {
			delete(settled, id)
			continue
		}
		settled[id] = *settlement.Value
	}
	settled = resolveProviderDefaults(registry, settled, provider)
	persistedOnly := registry.PersistedOnlyOptionIDs(provider)
	for id := range settled {
		if id == agent.OptionIDModel || persistedOnly[id] {
			continue
		}
		if _, surfaced := result.SurfacedOptions[id]; surfaced {
			continue
		}
		if settlement, ok := result.Settlements[id]; ok && settlement.State == agent.OptionSettlementUnresolved {
			continue
		}
		delete(settled, id)
	}
	return settled
}

func applyConfirmedSettlements(options OptionMap, result agent.SettingsApplyResult) OptionMap {
	settled := options.Clone()
	for id, settlement := range result.Settlements {
		if settlement.State != agent.OptionSettlementConfirmed {
			continue
		}
		if settlement.Value == nil || *settlement.Value == "" {
			delete(settled, id)
		} else {
			settled[id] = *settlement.Value
		}
	}
	return settled
}

// settingsResponseSettlements returns each requested axis and each axis that
// changed as a result of the request.
func settingsResponseSettlements(
	prior OptionMap,
	requested map[string]string,
	optimistic, settled OptionMap,
	result agent.SettingsApplyResult,
) agent.OptionSettlements {
	ids := make(map[string]struct{}, len(requested))
	for id := range requested {
		ids[id] = struct{}{}
	}
	for id := range optionsChangeDelta(prior, optimistic) {
		ids[id] = struct{}{}
	}
	for id := range optionsChangeDelta(optimistic, settled) {
		ids[id] = struct{}{}
	}

	response := make(agent.OptionSettlements, len(ids))
	for id := range ids {
		if providerSettlement, ok := result.Settlements[id]; ok && providerSettlement.State == agent.OptionSettlementUnresolved {
			response[id] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
			continue
		}
		if result.SurfacedOptions == nil {
			response[id] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
			continue
		}
		value, present := settled[id]
		if !present || value == "" {
			response[id] = agent.OptionSettlement{State: agent.OptionSettlementConfirmed}
			continue
		}
		confirmedValue := value
		response[id] = agent.OptionSettlement{State: agent.OptionSettlementConfirmed, Value: &confirmedValue}
	}
	return response
}

func protoOptionSettlements(settlements agent.OptionSettlements) map[string]*leapmuxv1.AgentOptionSettlement {
	out := make(map[string]*leapmuxv1.AgentOptionSettlement, len(settlements))
	for id, settlement := range settlements {
		state := leapmuxv1.AgentOptionSettlementState_AGENT_OPTION_SETTLEMENT_STATE_UNRESOLVED
		if settlement.State == agent.OptionSettlementConfirmed {
			state = leapmuxv1.AgentOptionSettlementState_AGENT_OPTION_SETTLEMENT_STATE_CONFIRMED
		}
		out[id] = &leapmuxv1.AgentOptionSettlement{State: state, Value: settlement.Value}
	}
	return out
}

func permissionPresetSettlement(preset *leapmuxv1.PermissionPreset, settlements agent.OptionSettlements) leapmuxv1.PermissionPresetSettlement {
	if preset == nil {
		return leapmuxv1.PermissionPresetSettlement_PERMISSION_PRESET_SETTLEMENT_UNSPECIFIED
	}
	state := leapmuxv1.PermissionPresetSettlement_PERMISSION_PRESET_SETTLEMENT_APPLIED
	for id, value := range preset.GetOptions() {
		settlement := settlements[id]
		if settlement.State != agent.OptionSettlementConfirmed {
			state = leapmuxv1.PermissionPresetSettlement_PERMISSION_PRESET_SETTLEMENT_UNRESOLVED
			continue
		}
		if settlement.Value == nil || *settlement.Value != value {
			return leapmuxv1.PermissionPresetSettlement_PERMISSION_PRESET_SETTLEMENT_NOT_APPLIED
		}
	}
	return state
}

// reportModelChange decides whether the settings_changed notification should carry
// a model change: true when the prior stored model (oldModel) and the model the
// session settled on (settledModel) differ after normalizing into the provider's
// alias space, so a model that merely re-spelled (e.g. stored "claude-opus-4-8" vs
// settled "opus" on an effort-only edit) is NOT reported as a change.
//
// The account-default sentinel resolving to its concrete model ("default" ->
// "sonnet") IS reported: it is a real, user-visible transition that the settings
// panel (built from the same settled model in AgentInfo) shows too, so chat and
// panel agree. This deliberately also announces the resolution on a new tab's first
// edit -- there is no signal distinguishing that from a session that was stuck on an
// unresolved "default" and only now resolved (the stuck resolution is itself a first
// resolution), and announcing the concrete model is informative rather than noise. A
// sentinel that has NOT resolved stays "default" on both sides and so compares equal
// -- no spurious change.
func reportModelChange(registry *agent.Registry, provider leapmuxv1.AgentProvider, oldModel, settledModel string) bool {
	return registry.NormalizeModelID(provider, oldModel) != registry.NormalizeModelID(provider, settledModel)
}

// optionChangeEntry is the settings_changed payload for one changed option group: the value
// ids (old/new) and their human-readable labels, plus the group's own label. It marshals to
// the {old,new,old_label,new_label,label} JSON shape the chat-view notification renderer reads
// (see frontend notificationRenderers). Using a typed struct rather than a bare
// map[string]string makes a misspelled key a compile error here instead of a silently-absent
// field in the UI, and documents the wire shape in one place that every emitter shares.
type optionChangeEntry struct {
	Old        string `json:"old"`
	New        string `json:"new"`
	OldLabel   string `json:"old_label"`
	NewLabel   string `json:"new_label"`
	GroupLabel string `json:"label"`
}

// optionGroupChangeEntry builds the settings_changed entry a notification carries for one
// changed option group. valueLabel resolves the option value labels; groupLabel is the
// human-readable group name (e.g. "Output Style").
func optionGroupChangeEntry(oldID, newID string, valueLabel func(string) string, groupLabel string) optionChangeEntry {
	return optionChangeEntry{
		Old:        oldID,
		New:        newID,
		OldLabel:   valueLabel(oldID),
		NewLabel:   valueLabel(newID),
		GroupLabel: groupLabel,
	}
}

// acceptExposedOptions filters `incoming` to the axes the provider actually exposes, so a key it
// can't apply never persists a phantom AND emits a misleading settings_changed notification for a
// change the agent's UpdateSettings silently ignores. The CLI can send an arbitrary `agent set
// --set key=value` (or a `--permission-mode` against a primary-agent provider) -- all foreign axes that must be dropped
// rather than stored.
//
// An axis is valid when it is one of the provider's KNOWN ids (the static allowlist: model, the
// secondary permission-mode/primary-agent axis, effort where the provider has one, and the
// provider's declared options -- Codex's permission_profile/..., Pi's pi_provider, the ACP server
// config options) OR is present in `catalog` (a server-driven config option the running agent has
// actually surfaced, accepted even before it is added to the static allowlist). The two together
// make the catalog the authoritative key set; the frontend only ever sends catalog-exposed groups,
// so only CLI mis-targets are stripped. catalog is built by the caller for the model the edit
// settles on, so an option the NEW model exposes isn't rejected on the same edit that selects it.
// Filtering into a fresh map leaves the caller's request (the decoded proto message) untouched.
func (svc *Service) acceptExposedOptions(agentID string, provider leapmuxv1.AgentProvider, incoming OptionMap, catalog []*leapmuxv1.AvailableOptionGroup) OptionMap {
	known := svc.Agents.Registry().KnownOptionIDs(provider)
	accepted := make(OptionMap, len(incoming))
	for axis, value := range incoming {
		// An empty value on the edit path is NOT a clear. Every option is a select whose
		// values are non-empty, the frontend only ever sends a concrete catalog selection, and
		// mergeOptions below treats an empty value as a DELETE -- so a stray CLI
		// `agent set --option key=` (no value) would otherwise destructively wipe the
		// persisted option rather than being the no-op the user intended. Skip it. Provider-
		// driven option clears flow through the separate refresh path (acpRefreshMap), not here.
		if value == "" {
			slog.Warn("ignoring empty option value on settings edit (not a clear)",
				"agent_id", agentID, "option_id", axis, "provider", provider.String())
			continue
		}
		if known[axis] || optionids.GroupByID(catalog, axis) != nil {
			accepted[axis] = value
			continue
		}
		slog.Warn("ignoring option not exposed by the provider",
			"agent_id", agentID, "option_id", axis, "provider", provider.String())
	}
	return accepted
}

// clearEffortUnsupportedByModel clears newOptions' effort, in place, when it wouldn't be valid
// for the model the edit settles on -- for a provider that owns a model-dependent effort catalog,
// which Registry.ManagesEffort states (Claude/Codex/Pi from their static catalogs, and native
// Copilot, whose account decides both the models and their tiers):
//   - whether or not the model switched, when the settled model is one the catalog describes and
//     the effort that WOULD persist -- whether explicitly sent (CLI `--effort xhigh`) OR inherited
//     from the stored row -- is not a tier that model offers. Validating the MERGED value (not just
//     the sent one) also catches a stale stored effort the unchanged model no longer offers because
//     the live catalog narrowed mid-session (e.g. an entitlement was revoked); leaving it would
//     persist an unsupported tier and surface a misleading effort in the settings_changed
//     notification until a relaunch clamps it;
//   - on a model switch that sent NO effort (explicitEffort == ""), unless the catalog describes
//     the new model AND offers the inherited tier. The client sends only the axis that the user
//     changed, so such a switch carries the model alone, and the user expects the tier to stay
//     (Opus at xhigh, then Sonnet, stays at xhigh). When the catalog cannot show that the new model
//     accepts the tier, the agent's own configuration decides instead. The catalog cannot show it
//     for a model that it omits or for the account-default placeholder, and a stale tier there can
//     stop a native process at startup.
//
// It clears the tier rather than storing EffortAuto: Auto is a choice, and the user chose
// neither Auto nor the new model's default. With no effort, the agent's CLI runs the level of its
// own configuration, and the provider reports what it runs. A provider handles the cleared tier
// on the model switch itself: the request states no effort, so the provider stops stating a held
// tier that the new model does not offer. An effort that nobody chose stays absent, because there
// is nothing to validate. An ACP provider's effort is an axis its server owns (or it has none),
// so this is a no-op for them. Compares NORMALIZED model ids, not the raw strings: a model merely
// re-spelled into the same normalized id (a CLI alias, or the account-default sentinel resolving
// to its concrete id) is not a real switch and must not clear the user's effort -- mirroring
// reportModelChange's normalized comparison used for the settings_changed notification.
func clearEffortUnsupportedByModel(registry *agent.Registry, provider leapmuxv1.AgentProvider, newOptions OptionMap, catalog []*leapmuxv1.AvailableOptionGroup, oldModel, newModel, explicitEffort string) {
	merged := newOptions[agent.OptionIDEffort]
	if merged == "" || !registry.ManagesEffort(provider) {
		return
	}
	switched := registry.NormalizeModelID(provider, newOptions[agent.OptionIDModel]) != registry.NormalizeModelID(provider, oldModel)
	// An effort can only be judged against a model whose effort set is known (EffortOffered).
	// A model ABSENT from the catalog -- e.g. a tier valid in the running provider's live catalog
	// but missing from a stopped agent's static seed -- is left for the running session to
	// validate, so a CLI `agent set --model <new> --effort xhigh` on a stopped agent doesn't
	// silently clear a valid effort. Mirrors ValidateLaunchOptions's deliberate non-validation of
	// model/effort against the seed.
	known, offered := registry.EffortOffered(catalog, provider, newModel, merged)
	unsupported := known && !offered
	switchedWithoutEffort := switched && explicitEffort == ""
	if unsupported || (switchedWithoutEffort && !offered) {
		delete(newOptions, agent.OptionIDEffort)
	}
}

// editCatalog returns the catalog that an edit toward model is judged against: the live catalog
// of a running agent, else the catalog that the agent row holds from its last run. The client
// chose from this catalog, because the watch path and optionGroupsView load the cache from the
// same row column. A stopped agent has no live catalog, and the manager cache is empty after a
// process exit and before a watcher loads the agent (the remote CLI can edit first). The static
// seed cannot replace the row catalog: it lists no model for a provider whose models are
// discovered at runtime, and for the other providers it differs from the live model list.
func (svc *Service) editCatalog(dbAgent *db.Agent, model string) []*leapmuxv1.AvailableOptionGroup {
	// A running agent ignores the row catalog, so skip the parse of a large JSON column.
	if !svc.Agents.HasAgent(dbAgent.ID) {
		svc.Agents.PreloadCache(dbAgent.ID, parseOptionGroups(dbAgent.OptionGroups))
	}
	return svc.Agents.OptionGroups(dbAgent.ID, dbAgent.AgentProvider, model)
}

// sanitizeIncomingOptions turns a raw UpdateAgentSettings options map into the full,
// validated option set to persist and apply: it drops axes the provider can't apply,
// merges the rest over the agent's current options, clears an effort that the settled model
// does not offer for catalog-effort providers (see clearEffortUnsupportedByModel), and fills
// the provider's permission-mode and other defaults.
func (svc *Service) sanitizeIncomingOptions(dbAgent *db.Agent, oldOptions, incoming OptionMap, preset *leapmuxv1.PermissionPreset) (OptionMap, error) {
	agentID, provider := dbAgent.ID, dbAgent.AgentProvider
	oldModel := oldOptions[agent.OptionIDModel]
	// The model the edit settles on drives both the catalog the axis filter validates against and
	// the model the effort reset checks: for a running agent the catalog is the live one and
	// ignores the model arg, so this only changes the offline path -- exactly where a CLI
	// `agent set --model X --set someOption=...` targets a stopped agent.
	newModel := oldModel
	if m, ok := incoming[agent.OptionIDModel]; ok && m != "" {
		newModel = m
	}
	catalog := svc.editCatalog(dbAgent, newModel)
	if preset != nil && svc.Agents.HasAgent(agentID) {
		if err := agent.ValidatePermissionPresetSelection(preset, catalog); err != nil {
			return nil, err
		}
	}

	accepted := svc.acceptExposedOptions(agentID, provider, incoming, catalog)
	newOptions := svc.Agents.Registry().Plugin(provider).ResolveOptionConflicts(oldOptions, accepted)
	clearEffortUnsupportedByModel(svc.Agents.Registry(), provider, newOptions, catalog, oldModel, newModel, accepted[agent.OptionIDEffort])

	// Stamp the provider's default permission mode only when it actually has one.
	// Providers with no permission-mode axis (OpenCode primary-agent) return "" here, and writing an empty key would surface it in the RPC
	// response as a confirmed value even though marshalOptions drops it from the row.
	if newOptions[agent.OptionIDPermissionMode] == "" {
		if def := svc.Agents.Registry().PermissionModeOrDefault(provider, ""); def != "" {
			newOptions[agent.OptionIDPermissionMode] = def
		}
	}
	return resolveProviderDefaults(svc.Agents.Registry(), newOptions, provider), nil
}

// optionsChangeDelta returns the minimal set of axes the edit changes: every key whose
// value differs between `from` and `to`, with the NEW value (an empty value for a key
// `to` drops, which the wire merge then deletes). Feeding this delta -- rather than the
// full `to` map -- to casPersistAgentOptions lets a settings edit and a concurrent
// server-initiated refresh converge: the edit writes only what it touched, so a key the
// refresh added (and the edit's stale snapshot lacks) is preserved instead of clobbered.
func optionsChangeDelta(from, to OptionMap) OptionMap {
	delta := OptionMap{}
	for k, v := range to {
		if from[k] != v {
			delta[k] = v
		}
	}
	for k := range from {
		if _, ok := to[k]; !ok {
			delta[k] = ""
		}
	}
	return delta
}

// applySettingsToRunningAgent holds the lifecycle lock while the provider
// applies the options and captures its settlement snapshot.
func (svc *Service) applySettingsToRunningAgent(agentID string, applied OptionMap) agent.SettingsApplyResult {
	unlock := svc.Agents.LockAgent(agentID)
	defer unlock()
	return svc.updateAgentSettingsFn(agentID, applied)
}

// applySettingsLive attempts to apply newOptions to a running agent without a restart.
// Providers apply what they can without a restart (Codex applies to the next turn; Claude
// Code applies model/effort/permission changes via apply_flag_settings) and return true;
// they return false only for changes they can't apply live -- e.g. Claude Code switching
// to the account's default model, which only a relaunch resolves -- and the caller then
// restarts. Returns the settled options (the request overlaid with what the provider
// confirmed) and whether the change was applied live.
func (svc *Service) applySettingsLive(dbAgent db.Agent, newOptions, storedOptions OptionMap, preset *leapmuxv1.PermissionPreset) (OptionMap, agent.SettingsApplyResult) {
	agentID, provider := dbAgent.ID, dbAgent.AgentProvider
	result := svc.applySettingsToRunningAgent(agentID, newOptions)
	if !result.AppliedLive || result.SurfacedOptions == nil {
		return storedOptions, result
	}
	// Apply confirmed values and removals. Keep each unresolved requested value.
	settledOptions := settleAppliedSettings(svc.Agents.Registry(), provider, newOptions, result)
	for id := range preset.GetOptions() {
		if result.Settlements[id].State != agent.OptionSettlementConfirmed {
			if value, ok := storedOptions[id]; ok {
				settledOptions[id] = value
			} else {
				delete(settledOptions, id)
			}
		}
	}

	// Persist EVERY axis the provider confirmed, not just model/effort: the optimistic
	// write stored the REQUESTED values, so a clamp the provider applied to any axis (a
	// re-spelled model, an effort downgrade, an ACP reasoning_effort the server lowered, a
	// Codex permission setting it refused) would otherwise be lost from the DB row --
	// and the AgentInfo broadcast built from it -- even though the running agent applied it.
	// Diff against storedOptions (what the optimistic write left on the row), so
	// the delta also DELETES an axis the reconcile dropped that this very edit added -- a base
	// of oldOptions would miss it (the orphan isn't in oldOptions). Persist via compare-and-swap
	// on only those axes: two concurrent UpdateAgentSettings each merge their own delta, and a
	// server-initiated PersistSettingsRefresh holding no lifecycle lock can't be clobbered --
	// the CAS converges rather than letting a stale full-map write win.
	if delta := optionsChangeDelta(storedOptions, settledOptions); len(delta) > 0 {
		settled, err := casPersistAgentOptions(bgCtx(), svc.Queries, agentID, dbAgent.Options, delta)
		settled.report(agentID)
		if err != nil {
			slog.Warn("failed to persist settled options after live update", "agent_id", agentID, "error", err)
		}
	}
	// A live update can change the catalog without changing a stored option: the level that
	// an effort that nobody chose runs (its observed value) moves with the model. The response
	// carries option values only, so persist the live catalog and broadcast it when it changed,
	// as a provider's own settings refresh does. The restart path broadcasts its catalog itself.
	if sink := svc.Output.sinkForAgent(agentID); sink != nil {
		sink.broadcastChangedCatalog()
	}
	return settledOptions, result
}

// applySettingsViaRestart stops and restarts the agent on newOptions (for a change the
// provider couldn't apply live), persists the confirmed settings, and returns the settled
// options -- the request overlaid with what the relaunched session confirmed, or the
// previously stored options when the restart fails.
func (svc *Service) applySettingsViaRestart(dbAgent db.Agent, newOptions, storedOptions OptionMap, preset *leapmuxv1.PermissionPreset) (OptionMap, agent.SettingsApplyResult) {
	agentID, provider := dbAgent.ID, dbAgent.AgentProvider
	if _, err := svc.restartAgentPreservingSession(dbAgent, func(db.Agent) OptionMap { return newOptions }, settingsRestartMessages, restartTurnEndPending, nil, preset); err != nil {
		return storedOptions, unresolvedSettingsResult(newOptions)
	}
	// Read the typed snapshot from the relaunched provider. A startup readback
	// failure keeps its requested axes unresolved instead of confirming fallbacks.
	result := svc.Agents.CurrentSettings(agentID)
	if result.SurfacedOptions == nil {
		return storedOptions, unresolvedSettingsResult(newOptions)
	}
	settled := settleAppliedSettings(svc.Agents.Registry(), provider, newOptions, result)
	// Pass storedOptions as the state left by the optimistic write, which carries the
	// orphaned axes, so the persisted delta deletes the axes the relaunched session
	// no longer surfaces, while `settled` is the option set we want to keep.
	activeDbAgent, err := svc.persistConfirmedAgentSettings(agentID, provider, storedOptions, settled)
	if err != nil {
		slog.Warn("failed to persist confirmed settings after restart", "agent_id", agentID, "error", err)
	} else {
		// RestartAgent registers the new provider before returning, so this read serves the
		// relaunched process's live catalog. Broadcast it explicitly: the provider's own early
		// ACTIVE push can happen before dynamic catalogs (e.g. Codex model/list) are populated,
		// while the RPC response carries only option values, not the refreshed option list.
		svc.broadcastSettingsStatusChange(activeDbAgent)
	}
	slog.Info("agent restarted with new settings",
		"agent_id", agentID, "model", settled[agent.OptionIDModel], "effort", settled[agent.OptionIDEffort])
	return settled, result
}

var errAgentClosedDuringLaunch = errors.New("agent tab closed during process launch")
var errAgentArchivedDuringLaunch = errors.New("agent workspace archived during process launch")

func storedRestartOptions(row db.Agent) OptionMap { return parseOptions(row.Options) }

type restartTurnEnd uint8

const (
	restartTurnEndPending restartTurnEnd = iota
	restartTurnEndObserved
)

// readOpenAgentForLaunch refuses a closing, closed, or missing root tab.
func (svc *Service) readOpenAgentForLaunch(agentID string) (db.Agent, error) {
	row, err := svc.getAgentByID(bgCtx(), agentID)
	if svc.AgentStartup.closing(agentID) || errors.Is(err, sql.ErrNoRows) || err == nil && row.ClosedAt.Valid {
		return db.Agent{}, errAgentClosedDuringLaunch
	}
	if err != nil {
		return db.Agent{}, fmt.Errorf("read agent for process launch: %w", err)
	}
	if row.WorkspaceArchived {
		return db.Agent{}, errAgentArchivedDuringLaunch
	}
	return row, nil
}

// agentMayReportActive reports whether an agent may report ACTIVE now. It
// refuses a tab that a close holds or closed, and a tab whose workspace is
// archived. readOpenAgentForLaunch states that decision, and the launch paths
// stop a process for the same answer.
//
// A caller that saw a process in the manager must ask AFTER it saw the
// process. A close holds its admission before it stops a process, and it
// stamps closed_at before it releases that admission, so a process that
// registered after a close began always meets that close here. A row that the
// caller read earlier cannot answer for it: the close can land between that
// read and the registration.
//
// A store fault does not refuse. It says nothing about a close, and the
// in-memory close admission still answers for a close in progress.
func (svc *Service) agentMayReportActive(agentID string) bool {
	_, err := svc.readOpenAgentForLaunch(agentID)
	return !isLaunchRowUnavailableError(err)
}

func isLaunchRowUnavailableError(err error) bool {
	return errors.Is(err, errAgentClosedDuringLaunch) || errors.Is(err, errAgentArchivedDuringLaunch)
}

// isLaunchInterruptedError reports whether a lifecycle event stopped a launch. The
// launch did not fail then: the caller records no failure, and it keeps the saved
// session.
func isLaunchInterruptedError(err error) bool {
	return isLaunchRowUnavailableError(err) || errors.Is(err, errRunMayNotStart) || errors.Is(err, errWorkerShuttingDown)
}

// launchInterruption states the lifecycle events that the error of a launch holds.
func launchInterruption(err error) interruptionFacts {
	return interruptionFacts{
		closed: errors.Is(err, errAgentClosedDuringLaunch), archived: errors.Is(err, errAgentArchivedDuringLaunch),
		runEnded: errors.Is(err, errRunMayNotStart),
	}
}

func agentShuttingDownError(agentID string) error {
	return fmt.Errorf("agent %s takes no new process: %w", agentID, errWorkerShuttingDown)
}

func (svc *Service) classifyHoldLaunchError(h *startupEntry, err error) error {
	if err == nil || h == nil {
		return err
	}
	switch svc.AgentStartup.interruptionOf(h, launchInterruption(err)) {
	case interruptionClosed:
		return errAgentClosedDuringLaunch
	case interruptionArchived:
		return errAgentArchivedDuringLaunch
	case interruptionRunEnded:
		return errRunMayNotStart
	case interruptionNone:
	}
	if svc.AgentStartup.shutdownStopped(h) || errors.Is(err, errWorkerShuttingDown) {
		return errWorkerShuttingDown
	}
	return err
}

// readAgentForStart is readOpenAgentForLaunch for a caller that starts a program. It
// also refuses an agent whose Automation run does not allow the start. Such a caller
// asks before it stops the old program, because startAgentWithTurnReset refuses the
// new one.
func (svc *Service) readAgentForStart(agentID string) (db.Agent, error) {
	row, err := svc.readOpenAgentForLaunch(agentID)
	if err != nil {
		return row, err
	}
	if err := svc.checkProgramStart(bgCtx(), agentID); err != nil {
		return db.Agent{}, err
	}
	return row, nil
}

// validateLaunchedAgent stops a process if close reached its tab while the
// provider started. Manager.StartAgent registers the process before it returns.
// The end of an Automation run needs no such check: it cancels each start.
func (svc *Service) validateLaunchedAgent(agentID string) (db.Agent, error) {
	row, err := svc.readOpenAgentForLaunch(agentID)
	if err != nil {
		svc.Agents.StopAndWaitAgent(agentID)
		return db.Agent{}, err
	}
	return row, nil
}

// restartAgentPreservingSession replaces a process while it keeps its native
// session. It validates the open tab under the lifecycle lock and checks it
// again after launch. The option selector receives the latest stored row.
// A failed launch clears a stale saved session ID. Each caller supplies its
// own complete error messages and this function keeps the queue pause paired.
// It returns the session ID that the replacement used.
func (svc *Service) restartAgentPreservingSession(dbAgent db.Agent, optionsFor func(db.Agent) OptionMap, messages restartMessages, turnEnd restartTurnEnd, currentStop func() bool, preset *leapmuxv1.PermissionPreset) (string, error) {
	agentID, provider := dbAgent.ID, dbAgent.AgentProvider
	if currentStop != nil && !currentStop() {
		return "", errStopTargetChanged
	}
	finish, admissionErr := svc.admitAgentMutation(bgCtx(), dbAgent)
	if errors.Is(admissionErr, errAgentPublicationClosed) {
		return "", errAgentClosedDuringLaunch
	}
	if admissionErr != nil {
		return "", admissionErr
	}
	defer finish()
	if err := svc.awaitAgentCreationCheckpoint(agentID); err != nil {
		return "", err
	}
	var queueRestart *inputqueue.PlannedRestart
	queueRestartFinished := false
	defer func() {
		if queueRestart != nil && !queueRestartFinished {
			if finishErr := queueRestart.Finish(bgCtx(), true, false); finishErr != nil {
				slog.Error(messages.finishFailedLog, "agent_id", agentID, "error", finishErr)
			}
		}
	}()

	// Hold the per-agent lifecycle lock across the mint AND the restart, which
	// is why this calls restartAgentLocked. The closure exists so the release is
	// deferred: a panic inside the mint or the start would otherwise hold this
	// agent's lifecycle lock for the life of the process, and the dispatcher
	// recovers a handler panic, so the worker would survive to deadlock every
	// later restart, close and cold start of that tab.
	//
	// The mint retires the previous spawn's cleanup and registers a new one
	// under the same tab id, and cleanupRegistry.register overwrites. Two
	// relaunches for one tab that interleave their mints would therefore drop
	// one of the two cleanups, and a close that lands between a mint's retire
	// and its register would leave the fresh socket registered for a tab that
	// is already gone. The other three relaunch paths already mint inside this
	// lock; this one is the odd path out.
	var resumeSessionID string
	var rowUnavailable, rowReadFailed bool
	_, launched, err := func() (map[string]string, bool, error) {
		unlock := svc.Agents.LockAgent(agentID)
		defer unlock()
		if currentStop != nil && !currentStop() {
			return nil, false, errStopTargetChanged
		}
		current, readErr := svc.readAgentForStart(agentID)
		if readErr != nil {
			rowUnavailable, rowReadFailed = isLaunchRowUnavailableError(readErr), !isLaunchInterruptedError(readErr)
			return nil, false, readErr
		}
		// An escalation can become obsolete while it waits for lifecycle
		// ownership. Admit the queue guard only after revalidating that turn,
		// before minting or stopping its process.
		var pauseErr error
		queueRestart, pauseErr = svc.InputQueue.BeginPlannedRestart(bgCtx(), agentID)
		if pauseErr != nil {
			return nil, false, pauseErr
		}
		// Hold the startup before the stop, and announce the outcome after the
		// entry is back. The hold ends before the lifecycle lock does.
		hold := svc.holdRelaunch(agentID, current.AgentProvider)
		defer hold.settle()
		current, readErr = svc.readAgentForStart(agentID)
		if readErr != nil {
			rowUnavailable, rowReadFailed = isLaunchRowUnavailableError(readErr), !isLaunchInterruptedError(readErr)
			return nil, false, readErr
		}
		resumeSessionID = svc.resolveResumeSessionIDForAgent(agentID, current)
		agentOpts, release, err := svc.storedLaunchOptions(current, resumeSessionID, optionsFor)
		if err != nil {
			return nil, false, err
		}
		if release != nil {
			defer release()
		}
		agentOpts.RequiredPermissionPreset = preset
		agentOpts.ConfirmStartupPrompt = svc.relaunchStartupPromptConfirmer(agentID, hold.handle)
		sink, sourceErr := svc.Output.NewRootSink(agentID, current.AgentProvider)
		if sourceErr != nil {
			return nil, false, sourceErr
		}
		confirmed, launched, launchErr := svc.restartAgentLocked(hold.launchContext(), current, agentOpts, sink)
		if launchErr != nil {
			launchErr = svc.classifyHoldLaunchError(hold.handle, launchErr)
			rowUnavailable = isLaunchRowUnavailableError(launchErr)
			return confirmed, launched, launchErr
		}
		// A database writer that does not take the lifecycle lock can close the
		// row during the launch. Never leave its new process serving a closed tab.
		_, readErr = svc.validateLaunchedAgent(agentID)
		if readErr != nil {
			rowUnavailable, rowReadFailed = isLaunchRowUnavailableError(readErr), !isLaunchInterruptedError(readErr)
			return nil, true, readErr
		}
		hold.keepContext()
		return confirmed, launched, nil
	}()
	if errors.Is(err, errStopTargetChanged) {
		return "", err
	}
	if queueRestart == nil && !rowReadFailed && !isLaunchInterruptedError(err) {
		// Guard admission failed before any native lifecycle operation.
		slog.Error(messages.pauseFailedLog, "agent_id", agentID, "error", err)
		svc.Output.PersistLeapMuxNotification(agentID, provider, map[string]any{
			contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
			contracts.NotificationFieldError: messages.pauseFailedNotice + err.Error(),
		})
		return "", err
	}
	if rowUnavailable || rowReadFailed {
		reason := leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED
		if rowReadFailed {
			reason = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_STORE_FAULT
		}
		if _, pauseErr := svc.InputQueue.Pause(bgCtx(), agentID, reason); pauseErr != nil {
			slog.Error("failed to pause input after restart row changed", "agent_id", agentID, "error", pauseErr)
		}
	} else if err != nil && turnEnd == restartTurnEndObserved && !isLaunchInterruptedError(err) {
		// The native callback already consumed the turn end. A failed restart
		// cannot send queued input through the old process or wait for another
		// end event that will never arrive.
		if _, pauseErr := svc.InputQueue.Pause(bgCtx(), agentID,
			leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_FAILED); pauseErr != nil {
			slog.Error("failed to pause input after native restart failure", "agent_id", agentID, "error", pauseErr)
		}
	}
	if queueRestart != nil {
		if finishErr := queueRestart.Finish(bgCtx(), launched || turnEnd == restartTurnEndObserved, err == nil); finishErr != nil {
			slog.Error(messages.finishFailedLog, "agent_id", agentID, "error", finishErr)
		}
		queueRestartFinished = true
	} else if turnEnd == restartTurnEndObserved {
		// A failed row read never admitted a guard, but the native turn already
		// ended. Keep the read-failure pause and retire that turn explicitly.
		if _, endErr := svc.InputQueue.TurnEnded(bgCtx(), agentID); endErr != nil {
			slog.Error("failed to end the queue turn after restart row read failed", "agent_id", agentID, "error", endErr)
		}
	}
	if err != nil {
		if isLaunchInterruptedError(err) {
			return "", err
		}
		slog.Error(messages.restartFailedLog, "agent_id", agentID, "error", err)
		// A failed mint or prelaunch read leaves the old process running. A
		// postlaunch read fault stops the replacement, but cannot prove that
		// the native session is stale. A control cleanup refusal or canceled
		// startup confirmation also proves that no provider start ran. A preset
		// refusal says the requested settings were unavailable. Preserve the saved
		// session ID in these cases.
		if launched && !rowReadFailed && !errors.Is(err, errAgentProcessStartBlocked) && !errors.Is(err, agent.ErrStartupCanceled) && !errors.Is(err, agent.ErrPermissionPresetUnavailable) {
			svc.clearAgentSessionID(agentID)
		}
		svc.Output.PersistLeapMuxNotification(agentID, provider, map[string]any{
			contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
			contracts.NotificationFieldError: messages.restartFailedNotice + err.Error(),
		})
		return "", err
	}
	return resumeSessionID, nil
}

// restartMessages holds every sentence one caller of restartAgentPreservingSession
// shows, whole.
//
// Each notice ends where the error text begins, so the caller states the punctuation
// its own sentence needs.
type restartMessages struct {
	// The three log lines, in the order the function can reach them.
	pauseFailedLog   string
	finishFailedLog  string
	restartFailedLog string
	// The two notifications the reader sees in the chat.
	pauseFailedNotice   string
	restartFailedNotice string
}

// settingsRestartMessages speaks for a settings change that needs a relaunch.
var settingsRestartMessages = restartMessages{
	pauseFailedLog:      "failed to pause input before applying new agent settings",
	finishFailedLog:     "failed to finish the input queue pause after applying new agent settings",
	restartFailedLog:    "failed to restart agent with new settings",
	pauseFailedNotice:   "Failed to apply the new settings because the input queue could not pause: ",
	restartFailedNotice: "Failed to restart the agent with the new settings: ",
}

// forcedStopMessages speaks for a Stop the provider would not honour, which LeapMux
// answers by replacing the process.
var forcedStopMessages = restartMessages{
	pauseFailedLog:      "failed to pause input before a forced stop",
	finishFailedLog:     "failed to finish the input queue pause after a forced stop",
	restartFailedLog:    "failed to restart agent after a forced stop",
	pauseFailedNotice:   "Failed to force-stop the agent because the input queue could not pause: ",
	restartFailedNotice: "Failed to force-stop the agent because its replacement could not start: ",
}

// buildSettingsChanges assembles the settings_changed "changes" map for the chat view: one
// {old,new,old_label,new_label,label} entry per axis in `keys` whose value actually changed between
// the prior options (oldOptions) and the settled values (newOptions). Display labels are resolved
// here against the agent's option-group catalog so the frontend needs no label maps of its own.
// When notifyFirstSet is false, an axis whose prior value was empty (a first set) is skipped.
// Returns an empty map when nothing reports.
//
// Shared by the model-settle path (full union of keys, first sets announced) and the live
// option-change path (only the applied keys, first sets restricted by the caller's spec), so the
// catalog-resolution rules below -- the SETTLED-model catalog and the row-catalog fallback -- are
// applied once and can't drift between the two notification emitters.
func (svc *Service) buildSettingsChanges(
	dbAgent *db.Agent,
	oldOptions, newOptions OptionMap,
	keys []string,
	notifyFirstSet bool,
) map[string]any {
	agentID, provider := dbAgent.ID, dbAgent.AgentProvider
	// Build the catalog for the SETTLED model, not the provider default: an offline edit
	// has no running agent, so OptionGroups falls back to the static catalog -- built with
	// an empty model arg it enumerates only the provider-default model's effort tiers and
	// leaks the raw id of an effort the new model introduces. Passing the new model rebuilds
	// the effort group for it (matching persistConfirmedAgentSettings / optionGroupsView).
	liveGroups := svc.Agents.OptionGroups(agentID, provider, newOptions[agent.OptionIDModel])
	// A model switch relaunches the agent onto a different model whose rebuilt
	// catalog may no longer list a value we need to name: the model the session
	// switched away from (Claude Code hides standard-context Opus behind "default",
	// so the resolved "opus[1m]" is listed only while it is the active model), or an
	// effort tier the new model doesn't offer (e.g. "xhigh" after Opus->Sonnet).
	// Resolving such a value against the live catalog alone leaks its raw bracketed
	// id; fall back to the catalog persisted on the agent row, captured while those
	// pre-change selections were still current.
	prevGroups := parseOptionGroups(dbAgent.OptionGroups)
	changes := map[string]any{}
	for _, key := range keys {
		oldVal, newVal := oldOptions[key], newOptions[key]
		if oldVal == newVal {
			continue
		}
		// The model axis has a special "report" rule: a value that merely
		// re-spelled into the same normalized model isn't a user-visible change,
		// while the account-default sentinel resolving to a concrete model is.
		if key == agent.OptionIDModel && !reportModelChange(svc.Agents.Registry(), provider, oldVal, newVal) {
			continue
		}
		// An axis whose settled value is empty is no longer in effect: a model switch dropped it
		// (reconcileOrphanedOptions removes an axis the relaunched session no longer surfaces, e.g.
		// effort after switching to a model without an effort axis), or it was cleared. There is no
		// new value to name, so emitting "Label (old -> )" would render a dangling arrow with a
		// blank target. Omit it -- the axis simply disappears from the picker. (oldVal == newVal ==
		// "" already returned above, so this fires only for a real removal, oldVal != "".)
		if newVal == "" {
			continue
		}
		if oldVal == "" {
			// A first set whose value is just the axis's own DEFAULT being materialized is not a
			// user-visible change -- skip it on either path. This bites permissionMode in
			// particular: resolveProviderDefaults does NOT stamp it into oldOptions (only
			// sanitizeIncomingOptions does, into the settled map), so the first settings edit on a
			// fresh agent reads as ""->default and would otherwise announce a spurious
			// "Permission Mode (default)" the user never chose. Compared against the SETTLED-model
			// catalog's DefaultValue (the same liveGroups used for labels); a first set to a
			// NON-default value is a real user choice, still announced when the caller opts in.
			if def := optionids.GroupByID(liveGroups, key).GetDefaultValue(); def != "" && newVal == def {
				continue
			}
			// A first set (no prior value) is otherwise noise on the live option-change path (an
			// axis the agent settles for the first time), so it is announced only when asked.
			if !notifyFirstSet {
				continue
			}
		}
		changes[key] = optionGroupChangeEntry(
			oldVal, newVal,
			func(v string) string { return resolveOptionValueLabel(liveGroups, prevGroups, key, v) },
			// Reuse the already-fetched liveGroups rather than re-resolving the catalog
			// per key (svc.optionGroupLabel would rebuild it every iteration).
			optionGroupLabelInGroups(liveGroups, key),
		)
	}
	return changes
}

// persistConfirmedAgentSettings persists the confirmed option values and the
// provider-reported option-group catalog after a (re)start, returning the refreshed row
// for the ACTIVE broadcast.
//
//   - stored: the option map currently on the row that this confirmation revises -- the options
//     the agent was (re)launched with. Used as the CAS base; the delta against `final` is what
//     this confirmation changes (a provider clamp, or an "" delete for an axis the relaunch dropped).
//   - final:  the option set to settle the row on. The CALLER builds it -- confirmedOptions for the
//     startup paths (which keep launch axes the session may not surface), settleConfirmedOptions for
//     the live/restart apply paths (which reconcile a now-unsurfaced axis away). Recomputing it here
//     would force ONE confirm-vs-settle policy on both kinds of caller; lifting it out keeps that
//     policy with the caller that knows whether it holds a complete CurrentOptions snapshot.
//
// The options column is written via compare-and-swap on only the DELTA between `stored`
// (with provider defaults, i.e. the row as written at launch) and the settled `final` -- the
// provider's clamps plus any axis `final` dropped relative to `stored` (an "" delete).
// CAS-merging the delta, rather than the blind full-map write this used before, means a
// server-initiated PersistSettingsRefresh landing in the post-relaunch window -- the
// relaunched reader goroutine holds no lifecycle lock -- can't be clobbered: its key isn't in
// our delta, so the merge preserves it. The catalog is recomputed wholesale on every
// confirmation, and written via a compare-and-swap against the catalog on the row when this
// began (read into `prior` below): a richer catalog a running ACP provider discovered
// concurrently -- persisted via SetAgentOptionGroups on the unsynchronized reader path -- is
// kept rather than clobbered by this (possibly narrower) handoff catalog, the synchronous
// mirror of the async variant's expected_option_groups guard. The row is then re-read once for
// the broadcast (the writes have no single RETURNING row to hand back).
func (svc *Service) persistConfirmedAgentSettings(agentID string, provider leapmuxv1.AgentProvider, stored, final OptionMap) (db.Agent, error) {
	base := resolveProviderDefaults(svc.Agents.Registry(), stored, provider)
	// Snapshot the catalog on the row BEFORE the write so the option_groups CAS can tell it apart
	// from a concurrently-discovered one (a richer catalog a running provider persisted in between).
	prior, err := svc.Queries.GetAgentByID(bgCtx(), agentID)
	if err != nil {
		return db.Agent{}, err
	}
	// Persist the options DELTA and the catalog in ONE atomic statement so a concurrent
	// PersistSettingsRefresh can't land between two separate writes and strand the row with this
	// handoff's options beside a foreign catalog (the two move together-or-neither). The catalog is
	// CAS-guarded against prior.OptionGroups -- the snapshot on the row when this handoff read it.
	expectedCatalog, catalog, groups, live := svc.confirmedCatalogOrSkip(agentID, provider, final, prior.OptionGroups, "confirmed-settings")
	updated, err := casPersistConfirmedSettings(bgCtx(), svc.Queries, agentID, marshalOptions(base), optionsChangeDelta(base, final), expectedCatalog, catalog)
	if err == nil {
		svc.recordConfirmedProviderCatalog(updated, provider, catalog, groups, live)
	}
	return updated, err
}

func (svc *Service) recordConfirmedProviderCatalog(updated db.Agent, provider leapmuxv1.AgentProvider, catalog string, groups []*leapmuxv1.AvailableOptionGroup, live bool) {
	if !updated.ParentAgentID.Valid && live && updated.OptionGroups == catalog && svc.Agents != nil {
		recordProviderOptionCatalog(bgCtx(), svc.Queries, svc.Agents.Registry(), provider, groups)
	}
}

// persistConfirmedStartupSettings is the startup-path spelling of persistConfirmedAgentSettings:
// it settles the row on the launch options overlaid with the provider-confirmed values + defaults
// (confirmedOptions), keeping every launch axis the session may not surface. The "base == launch
// options" policy lives here in ONE place so the several startup-confirmation sites can't re-spell
// it and drift -- they pass the launch option map and the confirmed snapshot and nothing else.
func (svc *Service) persistConfirmedStartupSettings(agentID string, provider leapmuxv1.AgentProvider, launch, confirmed OptionMap) (db.Agent, error) {
	return svc.persistConfirmedAgentSettings(agentID, provider, launch, confirmedOptions(svc.Agents.Registry(), provider, launch, confirmed))
}

// confirmedCatalogFor marshals the provider-reported option-group catalog for the CONFIRMED
// model (final[model]) -- not the launch model: for an account-default Claude agent the launch
// model is the sentinel "default", whose static fallback (used when the agent is momentarily
// unregistered) enumerates the provider-default model's effort tiers rather than the resolved
// model's. Shared by both confirmed-settings persist paths so the model-resolution rule lives
// in one place. Returns the marshal error rather than a truncated catalog (see marshalOptionGroups);
// callers skip the catalog write on error and keep the prior catalog.
func (svc *Service) confirmedCatalogFor(agentID string, provider leapmuxv1.AgentProvider, final OptionMap) ([]*leapmuxv1.AvailableOptionGroup, string, bool, error) {
	groups, live := svc.Agents.OptionGroupsWithLive(agentID, provider, final[agent.OptionIDModel])
	catalog, err := marshalOptionGroups(groups)
	return groups, catalog, live, err
}

// confirmedCatalogOrSkip marshals the provider-reported catalog for the confirmed model (via
// confirmedCatalogFor) and returns the (expectedCatalog, catalog, groups, live) tuple for a
// confirmed-settings write. On a marshal failure it logs with logCtx and returns ("", "", nil, false)
// so the catalog CAS is a no-op -- the options still persist while the stored catalog is left
// intact rather than overwritten with a truncated one (the next live push re-persists a full
// catalog). Shared by the synchronous (persistConfirmedAgentSettings) and async
// (persistConfirmedAgentSettingsPreservingStartedSettings) confirmed-settings paths so the
// marshal-fail-skip rule lives in one place. `expected` is the catalog the caller read on the
// row -- returned as the CAS expectation when the marshal succeeds.
func (svc *Service) confirmedCatalogOrSkip(agentID string, provider leapmuxv1.AgentProvider, final OptionMap, expected, logCtx string) (expectedCatalog, catalog string, groups []*leapmuxv1.AvailableOptionGroup, live bool) {
	groups, catalog, live, err := svc.confirmedCatalogFor(agentID, provider, final)
	if err != nil {
		slog.Warn("skipping "+logCtx+" catalog write; catalog marshal failed",
			"agent_id", agentID, "error", err)
		return "", "", nil, false
	}
	return expected, catalog, groups, live
}

// persistConfirmedAgentSettingsPreservingStartedSettings is the async startup variant. It
// compare-and-swaps the confirmed options onto the row only while the options column still equals
// `expectedOptions` -- the raw column read at the handoff, the snapshot `latest` was loaded from.
// `latest` already incorporates any setting the user changed during startup, so the confirmed blob
// (provider resolutions overlaid on `latest`) both applies those resolutions and preserves the
// user's edits; a change that raced in AFTER the handoff read leaves the column != expectedOptions
// and is left intact. The provider is taken from latest.AgentProvider.
func (svc *Service) persistConfirmedAgentSettingsPreservingStartedSettings(agentID, expectedOptions string, latest agent.Options, confirmed map[string]string, expectedOptionGroups string) (db.Agent, error) {
	provider := latest.AgentProvider
	final := confirmedOptions(svc.Agents.Registry(), provider, latest.Options, confirmed)
	// The CAS guard must compare against the row's CURRENT serialized options, canonicalized the
	// same way every write produces the column (marshalOptions sorts keys and drops empties).
	// `expectedOptions` is the raw options column read at the handoff. Recomputing
	// resolveProviderDefaults(latest.Options) here instead would be WRONG: the column is not always a
	// fixed point of that resolution -- a settings refresh that CLEARS a default-valued axis mid-
	// startup (an empty-value delete in the options delta) leaves the column without that key, while
	// resolveProviderDefaults re-fills it. The recomputed expectation would then never match the
	// column, the options CASE would silently take ELSE, and the WHOLE confirmed blob (including the
	// model resolution) would be discarded with no error. Guarding on the row's own canonical form
	// makes the CAS land whenever no concurrent writer actually moved the row. (Using `started`
	// instead would discard the confirmed blob whenever the user changed any axis mid-startup.)
	expected := marshalOptions(parseOptions(expectedOptions))

	expectedOptionGroups, catalog, groups, live := svc.confirmedCatalogOrSkip(agentID, provider, final, expectedOptionGroups, "startup-confirmed")
	updated, err := svc.Queries.UpdateAgentConfirmedSettingsPreservingStartedSettings(bgCtx(), db.UpdateAgentConfirmedSettingsPreservingStartedSettingsParams{
		ExpectedOptions:  expected,
		ConfirmedOptions: marshalOptions(final),
		// The catalog (confirmedCatalogFor) is CAS-guarded against expectedOptionGroups (the
		// catalog on the row when this handoff read it) so a richer catalog a running provider
		// discovered after the handoff -- persisted via SetAgentOptionGroups on a separate,
		// unsynchronized path -- isn't clobbered by this one.
		ExpectedOptionGroups: expectedOptionGroups,
		OptionGroups:         catalog,
		ID:                   agentID,
	})
	if err == nil {
		svc.recordConfirmedProviderCatalog(updated, provider, catalog, groups, live)
	}
	return updated, err
}

// clearRecovery is the startup claim of a clear that recovers an agent whose
// last startup failed (see agentStartupFailed).
//
// A clear is the one input that may start such an agent. It is an explicit
// action of the user, and the refusal of a native resume tells the user to send
// it. No automatic path may do the same: queue dispatch of any other input, a
// control request and the resume sweep all refuse the agent.
//
// The recovery goes through the protocol of a start that a user asks for. begin
// replaces the record of the failure with a claim, so a client that connects
// replays STARTING, a close cancels the launch through the claim, and Shutdown
// drains it. succeed or fail then ends the claim with the outcome, so the
// registry states the outcome that the startup_error column states. Only a
// failed column write, which persistAgentStartupError logs, separates them.
//
// The zero value serves an ordinary clear, which claims nothing.
type clearRecovery struct {
	handle *startupEntry
	ctx    context.Context
	cancel context.CancelFunc
}

// beginClearRecovery claims the startup of dbAgent when its last startup
// failed, and returns the zero value otherwise. The failure that this reads
// cannot change before the claim. The caller holds the lifecycle lock, which
// every cold start takes before it refuses the failed agent, and the open path
// that recorded the failure has ended: it runs once for each agent.
func (svc *Service) beginClearRecovery(dbAgent *db.Agent, label string) (clearRecovery, error) {
	if !svc.agentStartupFailed(dbAgent) {
		return clearRecovery{}, nil
	}
	ctx, cancel := context.WithCancel(bgCtx())
	handle := svc.AgentStartup.begin(dbAgent.ID, cancel)
	if handle == nil {
		cancel()
		if svc.AgentStartup.closing(dbAgent.ID) {
			return clearRecovery{}, errAgentClosedDuringLaunch
		}
		return clearRecovery{}, fmt.Errorf("agent %s already has a startup in progress", dbAgent.ID)
	}
	svc.AgentStartup.setMessage(dbAgent.ID, label)
	return clearRecovery{handle: handle, ctx: ctx, cancel: cancel}, nil
}

// launchContext is the context of the process that the clear starts. A
// recovery publishes its cancel through the claim, so a close reaches the
// launch. An ordinary clear keeps the context of every relaunch.
func (r clearRecovery) launchContext() context.Context {
	if r.handle == nil {
		return bgCtx()
	}
	return r.ctx
}

// end retires the claim after a launch that produced a running process. The
// launch context stays alive, because it is the lifetime of that process.
// succeed is identity-guarded, so a claim that a close already retired leaves
// the registry alone.
func (r clearRecovery) end(svc *Service) {
	if r.handle == nil {
		return
	}
	svc.AgentStartup.succeed(r.handle.id, r.handle)
}

// abandon retires the claim without a failure, after a close, an archive or
// the shutdown deadline ended the launch, and releases the launch context,
// which owns no process now.
func (r clearRecovery) abandon(svc *Service) {
	if r.handle == nil {
		return
	}
	r.cancel()
	r.end(svc)
}

// fail records the failure of the launch in the registry and releases the
// launch context, which owns no process now.
func (r clearRecovery) fail(svc *Service, errMsg string) {
	if r.handle == nil {
		return
	}
	r.cancel()
	svc.AgentStartup.fail(r.handle, errMsg)
}

// finish marks the claim's goroutine as returned. See startupCore.finishEntry.
func (r clearRecovery) finish(svc *Service) {
	if r.handle == nil {
		return
	}
	svc.AgentStartup.finishEntry(r.handle)
}

// relaunchHold is the startup registry entry that a process replacement holds,
// from before it stops the old process until the new process runs or the
// replacement gives up. The zero value holds nothing.
//
// Without it the agent reads INACTIVE for the whole gap: the old process is gone,
// the new one is not registered, and the registry is the only source of STARTING.
// The hold starts while the old process still runs. A reader that finds a
// running process reports ACTIVE. A reader that finds none finds the entry,
// because sampleAgentLiveness reads the registry again when both of its reads
// found nothing. So the status never leaves ACTIVE except for STARTING. It
// follows the order of OpenAgent, which registers before it writes the row.
//
// A hold keeps derived status in STARTING, carries any interactive startup
// confirmation prompt, and cancels its launch context on close, archive, or
// shutdown once a prompt has been shown (so a post-Proceed OS authorization
// dialog aborts immediately). Non-prompted replacements keep their launch
// context running so validateLaunchedAgent stops a late process cleanly. It is
// not a startup window (see startupEntry.replacement), so a refresh that the
// new process reports persists as it did before the hold existed.
type relaunchHold struct {
	svc     *Service
	handle  *startupEntry
	ctx     context.Context
	cancel  context.CancelFunc
	keepCtx *atomic.Bool
}

// holdRelaunch claims the startup of a process replacement for agentID. It claims
// nothing when another startup, a failed startup, or a close already holds the
// id. In those cases the holder's own state already keeps the agent from reading
// INACTIVE, or the tab is going away.
//
// It claims nothing once Shutdown began, either. A claim adds one to the
// in-flight count that Shutdown's drainForShutdown joins, and an add after
// that join sampled the count is one the join misses. The handlers
// that reach a hold do not refuse a request in that state, as the handlers that
// open a tab do (see refuseIfShuttingDown). The replacement runs without a hold.
// A reader can then read INACTIVE in the gap, and that is acceptable because the
// Worker is about to exit.
func (svc *Service) holdRelaunch(agentID string, provider leapmuxv1.AgentProvider) relaunchHold {
	if svc.shuttingDown.Load() {
		return relaunchHold{}
	}
	ctx, cancel := context.WithCancel(bgCtx())
	handle := svc.AgentStartup.beginReplacement(agentID, cancel)
	if handle == nil {
		cancel()
		return relaunchHold{}
	}
	svc.AgentStartup.setMessage(agentID, agentStartupLabel("Restarting", provider))
	return relaunchHold{
		svc:     svc,
		handle:  handle,
		ctx:     ctx,
		cancel:  cancel,
		keepCtx: new(atomic.Bool),
	}
}

// launchContext returns the cancellable context owned by the hold, or bgCtx
// when the hold is empty. Call keepContext once the replacement process is live
// and validated so release keeps its lifetime context running.
func (h relaunchHold) launchContext() context.Context {
	if h.ctx == nil {
		return bgCtx()
	}
	return h.ctx
}

// keepContext marks the launch context as owned by a live replacement process
// so release retires the registry claim without cancelling that context.
func (h relaunchHold) keepContext() {
	if h.keepCtx != nil {
		h.keepCtx.Store(true)
	}
}

// release gives the entry back. It is identity-guarded, so a close that already
// retired the entry leaves the registry alone. If keepContext was not called,
// release also cancels the hold's launch context.
func (h relaunchHold) release() {
	if h.handle == nil {
		return
	}
	if h.keepCtx != nil && h.keepCtx.Load() {
		h.svc.AgentStartup.succeed(h.handle.id, h.handle)
		h.svc.AgentStartup.finishEntry(h.handle)
		return
	}
	h.svc.AgentStartup.abandon(h.handle)
}

// settle gives the entry back, and then tells the watchers where the replacement
// ended. A watcher that connected during the hold replayed STARTING from the
// registry, and no other event clears it when the provider's own ACTIVE came
// before the connection. The status follows the process: ACTIVE while one runs,
// INACTIVE after a launch that left none.
func (h relaunchHold) settle() {
	if h.handle == nil {
		return
	}
	finish := h.svc.semanticEvents.agentMutations.begin(h.handle.id)
	defer finish()
	h.release()
	row, err := h.svc.getAgentByID(bgCtx(), h.handle.id)
	if err != nil {
		slog.Warn("could not read the agent to announce the end of its relaunch", "agent_id", h.handle.id, "error", err)
		return
	}
	if row.ClosedAt.Valid {
		return
	}
	if h.svc.Agents.HasAgent(row.ID) {
		h.svc.broadcastAgentActive(&row, nil)
		return
	}
	h.svc.broadcastAgentInactive(&row)
}

// prepareClearContext restarts the agent without resuming its prior session.
// The returned function publishes the boundary after queue acceptance.
//
// It also recovers an agent whose last startup failed. See clearRecovery.
func (svc *Service) prepareClearContext(agentID string) (func(), error) {
	if err := svc.awaitAgentCreationCheckpoint(agentID); err != nil {
		return nil, err
	}
	unlock := svc.Agents.LockAgent(agentID)
	defer unlock()

	// The queue is the only caller, so the read is classified: a database error here
	// never reached the provider, and failing the item permanently makes the reader
	// retype what a retry would have sent. The mintAndLaunch error below is NOT
	// classified -- a start that failed is a real answer about this input.
	dbAgent, err := svc.queueAgentRow(agentID)
	if err != nil {
		slog.Error("clear context: failed to fetch agent", "agent_id", agentID, "error", err)
		return nil, err
	}
	if dbAgent.ClosedAt.Valid || svc.AgentStartup.closing(agentID) {
		return nil, errAgentClosedDuringLaunch
	}
	if dbAgent.WorkspaceArchived {
		return nil, errAgentArchivedDuringLaunch
	}
	if err := svc.checkProgramStart(bgCtx(), agentID); err != nil {
		return nil, err
	}
	if err := svc.requireCurrentHostedAgent(agentID); err != nil {
		return nil, err
	}

	roots, err := storedAgentDirectories(dbAgent)
	if err != nil {
		return nil, err
	}
	guards, err := svc.guardSavedAgentDestination(bgCtx(), svc.RegisteredBy(), dbAgent)
	if err != nil {
		return nil, err
	}
	defer guards.close()

	// Broadcast STARTING so frontends gate the thinking indicator and
	// startup panel correctly while the process is bouncing. Without this,
	// an agent whose status was non-ACTIVE before /clear (e.g. INACTIVE
	// after a worker restart that killed the process) shows no progress
	// affordance until context_cleared lands — by which point the indicator
	// is suppressed again because the chat history ends in a turn boundary.
	startingMsg := agentStartupLabel("Restarting", dbAgent.AgentProvider)
	// Claim before the broadcast, so a client that connects after it replays
	// the same STARTING from the registry.
	recovery, err := svc.beginClearRecovery(&dbAgent, startingMsg)
	if err != nil {
		return nil, err
	}
	defer recovery.finish(svc)
	// An ordinary clear claims the startup too, before it stops the process. A
	// recovery already holds the claim.
	var hold relaunchHold
	if recovery.handle == nil {
		hold = svc.holdRelaunch(agentID, dbAgent.AgentProvider)
	}
	defer hold.release()
	svc.broadcastAgentStarting(&dbAgent, startingMsg, nil, nil)

	// Stop the running agent and wait for it to fully exit so that
	// StartAgent below doesn't fail with "agent already running".
	svc.Agents.StopAndWaitAgent(agentID)

	resetFailed := false
	// Restart the agent with a fresh context.
	// A fresh process needs a fresh control socket -- see remintAgentControlIPC.
	// mintAndLaunch keeps the mint failure and the start failure on one exit, so
	// the STARTING state this function entered is cleared by one piece of code.
	//
	// The launch never resumes: launchOptions carries a fresh Session. That
	// is what makes a clear the recovery from a refused native resume, which a
	// repeated resume could damage further.
	launchOptions := applyDBSettingsToAgentOptions(svc.Agents.Registry(), svc.launchOptionsForAgent(dbAgent, roots), &dbAgent)
	promptHandle := recovery.handle
	launchCtx := recovery.launchContext()
	if promptHandle == nil {
		promptHandle = hold.handle
		launchCtx = hold.launchContext()
	}
	launchOptions.ConfirmStartupPrompt = svc.relaunchStartupPromptConfirmer(agentID, promptHandle)
	confirmedSettings, err := func() (map[string]string, error) {
		// Clear the durable identity before retiring conversation questions
		// or creating the sink that reads the new transcript scope.
		if err := svc.resetStoredSession(agentID); err != nil {
			resetFailed = true
			return nil, err
		}
		svc.Output.ClearAgentRuntimeState(agentID)
		svc.Output.ResetSpanTracker(agentID)
		sink, sourceErr := svc.Output.NewRootSink(agentID, dbAgent.AgentProvider)
		if sourceErr != nil {
			return nil, sourceErr
		}
		sink.ClearGoal(false)
		return svc.mintAndLaunch(launchCtx, "clear", launchOptions, sink, svc.guardedAgentLauncher(guards, svc.agentLauncher()))
	}()
	if err != nil {
		slog.Error("clear context: failed to restart agent", "agent_id", agentID, "error", err)
		switch svc.AgentStartup.interruptionOf(promptHandle, launchInterruption(err)) {
		case interruptionClosed:
			// The close cancelled the launch. The tab is going away, so this
			// is not a startup failure to record.
			recovery.abandon(svc)
			return nil, errAgentClosedDuringLaunch
		case interruptionArchived:
			// The archive cancelled the launch. Archival is not a startup
			// failure: the tab and its rows survive, and the agent keeps the
			// failure that it had before this clear.
			recovery.abandon(svc)
			return nil, errAgentArchivedDuringLaunch
		case interruptionRunEnded:
			// The clear stays in the queue, and the program starts with it when
			// the user continues the run.
			recovery.abandon(svc)
			return nil, errRunMayNotStart
		case interruptionNone:
		}
		if svc.AgentStartup.shutdownStopped(promptHandle) || errors.Is(err, errWorkerShuttingDown) {
			// The shutdown deadline or prompt cancel ended the launch. That is
			// not a startup failure either: the agent keeps the failure that it
			// had before this clear, and the user can clear again after the
			// restart.
			recovery.abandon(svc)
			return nil, fmt.Errorf("clear context: %w", errWorkerShuttingDown)
		}
		// A launch can state its new session and then fail. Forget that
		// session also, so that no cold start resumes a session that no
		// process holds.
		if !resetFailed {
			svc.clearAgentSessionID(agentID)
		}
		// Persist the error and broadcast STARTUP_FAILED so the frontend
		// transitions out of the STARTING state we entered above; otherwise
		// the startup panel would stay stuck on the "Restarting…" label. The
		// registry write sits between the two, for the reason failStartup
		// states.
		errMsg := err.Error()
		if resetFailed {
			err = errors.Join(err, svc.setRestartError(agentID, errMsg))
		} else {
			svc.persistAgentStartupError(agentID, errMsg)
		}
		if recovery.handle != nil {
			recovery.fail(svc, errMsg)
		} else if hold.handle != nil {
			svc.AgentStartup.succeed(agentID, hold.handle)
		}
		svc.broadcastAgentFailed(&dbAgent, errMsg, nil)
		svc.Output.PersistLeapMuxNotification(agentID, dbAgent.AgentProvider, map[string]any{
			contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
			contracts.NotificationFieldError: "Failed to restart agent after clearing context: " + errMsg,
		})
		return nil, err
	}
	if _, err := svc.validateLaunchedAgent(agentID); err != nil {
		// validateLaunchedAgent stopped the process of a closed or archived
		// tab, or a store fault left its row unreadable.
		recovery.abandon(svc)
		return nil, err
	}
	// The process runs, so the agent has no failed startup any more. Both
	// records go: the claim, which replaced the registry record, and the
	// column, which agentStartupFailed reads once the process exits.
	hold.keepContext()
	recovery.end(svc)
	if dbAgent.StartupError != "" {
		svc.persistAgentStartupError(agentID, "")
	}
	activeDbAgent, err := svc.persistConfirmedStartupSettings(agentID, dbAgent.AgentProvider, launchOptions.Options, confirmedSettings)
	if err != nil {
		slog.Warn("clear context: failed to persist confirmed settings", "agent_id", agentID, "error", err)
		activeDbAgent = dbAgent
	}
	slog.Info("clear context: agent restarted successfully", "agent_id", agentID)

	finish := func() {
		if _, err := svc.readOpenAgentForLaunch(agentID); err != nil || !svc.Agents.HasAgent(agentID) {
			return
		}
		// Persist context_cleared before broadcasting ACTIVE so the frontend
		// receives the notification while the startup banner is still showing,
		// and the banner is replaced atomically by the new message instead of
		// disappearing into a brief empty gap. broadcastAgentActive is an
		// in-memory fan-out (microseconds), while PersistLeapMuxNotification
		// runs a DB write before broadcasting (5–50ms) — sending ACTIVE first
		// would let the banner clear before the message lands, producing the
		// flicker the ordering avoids. On failure the agent_error /
		// STARTUP_FAILED pair above stands on its own so clients do not see a
		// "cleared" UI state for an agent that is down.
		svc.Output.PersistLeapMuxNotification(agentID, dbAgent.AgentProvider, map[string]any{
			contracts.NotificationFieldType: contracts.NotificationTypeContextCleared,
		})

		// Broadcast ACTIVE explicitly so the frontend leaves STARTING even if
		// the provider handshake did not yet emit an ACTIVE broadcast.
		// broadcastAgentActive carries the fresh model
		// catalogs that the catch-up path also relies on.
		svc.broadcastAgentActive(&activeDbAgent, nil)
	}
	return finish, nil
}

// resolveResumeSessionID returns the session ID to resume if the agent was
// originally resumed or user messages have been exchanged, or empty string
// otherwise. The agent assigns a session ID during startup, but no conversation
// exists until the user actually sends a message — resuming without messages
// causes errors. A manually selected session already exists in the native
// store, so a resumed agent skips the HasUserMessages check.
func (svc *Service) resolveResumeSessionID(agentID, currentSessionID string, resumed int64) string {
	if currentSessionID == "" {
		return ""
	}
	if resumed != 0 {
		return currentSessionID
	}
	hasMessages, err := svc.Queries.HasUserMessages(bgCtx(), agentID)
	if err == nil && hasMessages {
		return currentSessionID
	}
	return ""
}

// resolveResumeSessionIDForAgent retries a manually selected native session
// after a Worker crash that happened before the provider confirmed its ID.
func (svc *Service) resolveResumeSessionIDForAgent(agentID string, row db.Agent) string {
	if row.RestartResume {
		return storedResumeHandle(row)
	}
	return svc.resolveResumeSessionID(agentID, storedResumeHandle(row), row.Resumed)
}

// storedSessionID prefers the provider-confirmed immutable session ID and falls
// back to a selected native handle whose first startup did not finish.
func storedSessionID(row db.Agent) string {
	if row.AgentSessionID != "" {
		return row.AgentSessionID
	}
	return row.PendingResumeSessionID
}

// storedResumeHandle prefers a provider's mutable resume handle (such as a Pi
// or Oh My Pi session file path), then its immutable session ID, then a
// selected pending resume handle whose first startup did not finish.
func storedResumeHandle(row db.Agent) string {
	if row.ResumeHandle != "" {
		return row.ResumeHandle
	}
	return storedSessionID(row)
}

// resumePolicy states which native session a cold start resumes.
//
// It is a rule, not a session ID, because ensureAgentRunning applies it to the
// row that it reads under the lifecycle lock. A caller that read the row
// earlier can hold a session that is no longer the stored one: a startup that
// the caller joined, or one that ran between its read and the start, can report
// a new session and still leave no process. The resumed session is therefore
// the one that the row holds at the launch, and no caller can supply an older
// one.
type resumePolicy int

const (
	// resumeIfConversation resumes the stored session only when a conversation
	// exists in it. See resolveResumeSessionID. HasUserMessages must not count
	// the message that the start serves, and no caller persists that message
	// first: the input queue writes the transcript row after the dispatch
	// returns.
	resumeIfConversation resumePolicy = iota
	// resumeStoredSession resumes the stored session whenever the row holds
	// one. The resume sweep uses it; AgentResumer.resumeOne states why it
	// skips the conversation check.
	resumeStoredSession
)

// sessionID returns the session that this policy resumes for row, or "" for
// a fresh session.
func (p resumePolicy) sessionID(svc *Service, row db.Agent) string {
	if p == resumeStoredSession {
		return storedResumeHandle(row)
	}
	return svc.resolveResumeSessionIDForAgent(row.ID, row)
}

func (svc *Service) storedLaunchOptions(row db.Agent, resumeID string, selectOptions func(db.Agent) OptionMap) (agent.Options, func(), error) {
	roots, err := storedAgentDirectories(row)
	if err != nil {
		return agent.Options{}, nil, err
	}
	opts := svc.launchOptionsForAgent(row, roots)
	if selectOptions == nil {
		opts = applyDBSettingsToAgentOptions(svc.Agents.Registry(), opts, &row)
	} else {
		opts.Options = selectOptions(row)
		opts.NewSessionDefaultOptionIDs = defaultSourcedOptionIDs(svc.Agents.Registry(), opts.Options, row.AgentProvider)
	}
	opts.Session = agent.ResumeSession(resumeID)
	if row.PendingForkHandle == "" {
		return opts, nil, nil
	}
	session, release, err := svc.holdStoredFork(bgCtx(), row.ForkedFromAgentID, row.PendingForkHandle, row.PendingForkSeq)
	if err != nil {
		return agent.Options{}, nil, err
	}
	opts.Session = session
	opts.ForkSourceAgentID = row.ForkedFromAgentID
	return opts, release, nil
}

// ensureAgentRunning starts the agent process if it is not already running.
// It fetches the agent configuration from the DB and resumes the session
// that resume selects from the row (e.g. after worker restart).
//
// It resolves the resumed session from the row that it reads under the
// lifecycle lock, after any join of a startup in flight. See resumePolicy.
//
// It owns the AgentStartup protocol for every cold start, which is what gives
// all three callers -- queue dispatch, a raw control request, and the resume
// sweep -- the same three properties: a client that connects mid-start replays
// STARTING, a CloseTab cancels the start through cancelAndClear, and
// Shutdown's drainForShutdown drains it. A registration at one call site would
// leave the other callers without any of them.
//
// A request or queue drain does not race a startup that is already in flight
// for the same tab. It waits for that startup and reports its outcome. The wait
// keeps a message sent inside the open path's startup window. A request uses
// the API budget. A queue drain uses the process startup budget because its
// enqueue response already returned.
//
// It never starts an agent whose last startup failed (see agentStartupFailed).
// That failure is an outcome to report, not a startup to repeat: the provider
// already refused the launch, and the queue refuses input to the tab. Only a
// cold start that fails leaves the agent retryable, because it records no
// startup failure. The one way back is an explicit /clear, which
// prepareClearContext serves and never routes through here.
//
// It takes no context. The startup context is rooted at bgCtx() and created
// here, because it is the agent PROCESS's lifetime -- the provider builds its
// exec.CommandContext from it -- and a caller's context is the wrong lifetime
// for that. A cold start that a message triggered must outlive the RPC, and a
// resume must outlive the sweep. begin publishes the cancel, so a close still
// reaches a start that is in its handshake; that is the one route that should
// end this process early, and it is the same route an open uses.
func (svc *Service) ensureAgentRunning(agentID string, resume resumePolicy, priority startPriority) error {
	if svc.Agents.HasAgent(agentID) {
		return nil
	}

	// Join a startup that is ALREADY producing the process this caller needs,
	// rather than race it and then refuse.
	//
	// The open path holds no manager entry until its final handoff, so HasAgent
	// stays false for the whole of it -- and a message that lands in that window
	// takes this path. Without the wait, begin below finds the id claimed and
	// this returns an error. The queue then retains the failed input even though
	// the open path starts the command-line interface a second later.
	//
	// Request and queue callers wait; see startPriority.joinsInFlightStartup.
	//
	// Before the lifecycle lock, because the wait is long compared with
	// everything under it and a CloseTab for this same tab needs that lock to
	// tear the startup down. Re-check HasAgent after: a startup that this caller
	// waited for and that succeeded is exactly the outcome to report.
	//
	// A synchronous request uses its API budget. A durable queue drain already
	// runs after the enqueue response, so it uses the process startup budget.
	// See startPriority.inFlightStartupLimit.
	//
	// A wait that a CLOSE ended is not an outcome to start a replacement on.
	// cancelAndClear wakes this waiter as its FIRST teardown step, several
	// steps before the close stamps closed_at -- so the closed-tab guard below
	// would still read an open row and this would spawn a process for a tab the
	// user just closed, which nothing would ever stop.
	//
	// A wait that a FAILURE ended is not one either. fail() wakes this waiter
	// after failStartup persisted the error, so the startup-failure refusal
	// under the lock below reports it. Without that refusal, this caller would
	// launch a second time the startup that the provider had just refused.
	//
	// The claim below still stands on its own. A startup that begins between
	// this wait and that claim is refused as before -- a window of microseconds
	// where there was one of seconds.
	if priority.joinsInFlightStartup() {
		limit := priority.inFlightStartupLimit(svc)
		wait := svc.AgentStartup.awaitInFlight(agentID, limit)
		switch {
		case wait.closed:
			return fmt.Errorf("agent %s was closed while its startup was in flight", agentID)
		case !wait.settled:
			slog.Warn("ensureAgentRunning: a startup already in flight did not finish in time",
				"agent_id", agentID, "limit", limit)
		}
		if svc.Agents.HasAgent(agentID) {
			return nil
		}
	}
	if svc.shuttingDown.Load() {
		return agentShuttingDownError(agentID)
	}

	creationCtx, cancelCreationWait := context.WithTimeout(bgCtx(), priority.inFlightStartupLimit(svc))
	creationErr := svc.awaitCreationStartup(creationCtx, leapmuxv1.TabType_TAB_TYPE_AGENT, agentID)
	cancelCreationWait()
	if creationErr != nil {
		return creationErr
	}
	if priority == queuedStart || priority == backgroundStart {
		if err := svc.requireCurrentHostedAgent(agentID); err != nil {
			return err
		}
	}

	// Serialize this cold-start against any concurrent auto-start or restart for the same
	// agent. The HasAgent check above and startAgent below otherwise straddle no lock, so two
	// concurrent dispatches to a cold agent would both pass the check and spawn duplicate
	// subprocesses. The second process would then overwrite the first in the manager's agent
	// map, and orphan it. LockAgent is the same per-agent lifecycle mutex restart/clear use
	// (see RestartAgent); re-check HasAgent under it (double-checked locking) so a start that
	// won the race is observed rather than repeated.
	unlock := svc.Agents.LockAgent(agentID)
	defer unlock()
	if svc.Agents.HasAgent(agentID) {
		return nil
	}
	if svc.shuttingDown.Load() {
		return agentShuttingDownError(agentID)
	}

	// Through the seam. The resume sweep reads the row through this same
	// accessor to make its skip decision, so a raw query here would let the two
	// disagree about one row -- and the closed-tab refusal below is exactly the
	// decision that must not diverge from the sweep's.
	dbAgent, err := svc.getAgentByID(bgCtx(), agentID)
	if err != nil {
		slog.Error("ensureAgentRunning: failed to fetch agent", "agent_id", agentID, "error", err)
		return fmt.Errorf("agent not found: %w", err)
	}
	// A virtual child agent (a subagent transcript) never owns a process: it is
	// fed by its parent provider's process. Refuse every auto-start path at this
	// single choke point so a send/interrupt to a child routes through the owner
	// process (SendChildInput / InterruptChild) instead of trying to spawn one.
	if dbAgent.ParentAgentID.Valid {
		return fmt.Errorf("agent %s is a subagent transcript; it has no process of its own", agentID)
	}
	// A closed tab never gets a process either, and this is the only place that
	// can refuse one safely. GetAgentByID carries no closed_at predicate, so
	// every caller reads a row that a CloseTab can invalidate before the spawn
	// -- the resume sweep from its own listing, and the two message-driven
	// callers from their own earlier read. A process started here is one nothing
	// will ever stop: the tab's teardown already ran, so it holds a CLI and a
	// control socket for the life of the worker under a tab no client can see.
	// The re-read above runs under the per-agent lifecycle lock, which is what
	// makes the refusal race-free rather than merely likely.
	if dbAgent.ClosedAt.Valid {
		return fmt.Errorf("agent %s is closed; it takes no new process", agentID)
	}
	if dbAgent.WorkspaceArchived {
		return fmt.Errorf("agent %s belongs to an archived workspace; it takes no new process", agentID)
	}
	// startAgentWithTurnReset asks again. This check refuses the start before the tab
	// shows STARTING.
	if err := svc.checkProgramStart(bgCtx(), agentID); err != nil {
		return err
	}
	// An agent whose last startup failed never gets a process from here. Every
	// caller can arrive after that failure: queue dispatch and a control request
	// through the in-flight join above, and the resume sweep from a row that it
	// read before the failure. failStartup persists the error before it wakes
	// the join, so the re-read above holds the column. beginColdStart below
	// refuses the registry record under its own lock, for a failure that lands
	// after this check.
	if svc.agentStartupFailed(&dbAgent) {
		return errAgentStartupFailed
	}
	// From the row read above, under the lock and after the join: a session ID
	// that a caller resolved earlier can predate a startup that moved it.
	launchOptions, release, err := svc.storedLaunchOptions(dbAgent, resume.sessionID(svc, dbAgent), nil)
	if err != nil {
		return err
	}
	if release != nil {
		defer release()
	}
	// Register the start before anything can observe it. The registry is what
	// makes this cold start reachable: a client that connects mid-start replays
	// STARTING from it, a CloseTab cancels through it, and Shutdown drains it.
	//
	// The claim is also the guard against a duplicate spawn that the lifecycle
	// lock cannot give. An OpenAgent startup holds no manager entry until its
	// final handoff, so HasAgent above is false while one is in flight, and a
	// message that lands in that window used to spawn a second process for the
	// same tab. The claim refuses a failed startup too; see beginColdStart.
	startupCtx, cancel := context.WithCancel(bgCtx())
	handle, outcome := svc.AgentStartup.beginColdStart(agentID, cancel)
	switch outcome {
	case claimAdmitted:
	case claimRefusedShuttingDown:
		cancel()
		return agentShuttingDownError(agentID)
	case claimRefusedClosing:
		cancel()
		return fmt.Errorf("agent %s is closing; it takes no new process", agentID)
	case claimRefusedInFlight:
		cancel()
		return fmt.Errorf("agent %s already has a startup in progress", agentID)
	case claimRefusedFailed:
		cancel()
		return errAgentStartupFailed
	}
	defer svc.AgentStartup.finishEntry(handle)
	// succeed() on BOTH outcomes, because it only means "drop the override and
	// derive the status from the manager again". fail() would report
	// STARTUP_FAILED, which refuses the user's next message for the whole
	// failed-entry TTL. This path stays retryable, and the queue stores a
	// delivery failure on the input.
	defer svc.AgentStartup.succeed(agentID, handle)

	confirmedSettings, err := func() (map[string]string, error) {
		guards, err := svc.guardSavedAgentDestination(startupCtx, svc.RegisteredBy(), dbAgent)
		if err != nil {
			return nil, err
		}
		handle.destinationGuards = guards

		// Show STARTING while the cold subprocess spins up after a Worker restart.
		startingMsg := agentStartupLabel("Starting", dbAgent.AgentProvider)
		svc.AgentStartup.setMessage(agentID, startingMsg)
		svc.broadcastAgentStarting(&dbAgent, startingMsg, nil, nil)

		if priority != backgroundStart {
			launchOptions.ConfirmStartupPrompt = svc.startupPromptConfirmer(agentID, handle, nil)
		}
		sink, err := svc.Output.NewRootSink(agentID, dbAgent.AgentProvider)
		if err != nil {
			return nil, err
		}
		// A cold process needs its own control socket after the old one exits.
		launch := priority.launcher(svc, guards)
		return svc.mintAndLaunch(startupCtx, "resume", launchOptions, sink, launch)
	}()
	if err != nil {
		// No process to keep alive, so release the startup context here rather
		// than stranding it until the worker exits.
		cancel()
		if svc.AgentStartup.runEnded(handle) {
			// The end of the run cancelled the start, so the input waits.
			err = errRunMayNotStart
		}
		slog.Error("ensureAgentRunning: failed to start agent", "agent_id", agentID, "error", err)
		// Revert the STARTING broadcast so the spinner clears. The caller
		// keeps the failed queue item available for retry. Do not broadcast
		// STARTUP_FAILED because that state prevents another dispatch.
		// Clear the startup override first so publishAgentState derives INACTIVE.
		svc.AgentStartup.succeed(agentID, handle)
		svc.broadcastAgentInactive(&dbAgent)
		return err
	}
	validateLaunch := func(message string) error {
		if _, err := svc.validateLaunchedAgent(agentID); err != nil {
			cancel()
			if !isLaunchRowUnavailableError(err) {
				slog.Error(message, "agent_id", agentID, "error", err)
				svc.AgentStartup.succeed(agentID, handle)
				svc.broadcastAgentInactive(&dbAgent)
			}
			return err
		}
		return nil
	}
	if err := validateLaunch("ensureAgentRunning: agent row unavailable after launch"); err != nil {
		return err
	}
	activeDbAgent, err := svc.persistConfirmedStartupSettings(agentID, dbAgent.AgentProvider, launchOptions.Options, confirmedSettings)
	if err != nil {
		slog.Warn("ensureAgentRunning: failed to persist confirmed settings", "agent_id", agentID, "error", err)
		activeDbAgent = dbAgent
	}
	if err := validateLaunch("ensureAgentRunning: agent row unavailable before active status"); err != nil {
		return err
	}

	slog.Info("ensureAgentRunning: agent started", "agent_id", agentID)
	// This function entered STARTING, so it must also leave it -- the same
	// reason prepareClearContext and runAgentStartup broadcast ACTIVE. The sink's
	// own ACTIVE is not guaranteed: persistCatalogAndBuildStatus returns without
	// broadcasting when its row read fails, and the resume sweep is the one
	// caller with no follow-up traffic to correct the banner. A watcher already
	// connected would otherwise sit on "Starting" for ever, for an agent that is
	// running and accepting input.
	// Clear the startup override first so publishAgentState derives ACTIVE.
	svc.AgentStartup.succeed(agentID, handle)
	svc.broadcastAgentActive(&activeDbAgent, nil)
	return nil
}

// sendRawPermissionMode applies a mode to the exact registration admitted for
// this request. Persist eagerly so /clear sees the new mode even when a provider
// sends no mode echo. A stopped agent only needs the stored mode.
func (svc *Service) sendRawPermissionMode(agentID, mode, content string) error {
	unlock := svc.Agents.LockAgent(agentID)
	defer unlock()
	target, err := svc.admitRestartMutation(agentID, changePermission)
	if err != nil {
		return err
	}
	svc.setAgentPermissionMode(agentID, mode)
	if target.InstanceID() == "" {
		return nil
	}
	if err := target.SendRawInput(agent.RawInput{Data: []byte(content)}); err != nil {
		slog.Error("failed to send control request to agent", "agent_id", agentID, "error", err)
		return err
	}
	return nil
}

// handleControlRequestMessage starts an agent if needed, then forwards raw input.
// A failed stop delivery withdraws only the attempt that requested it.
func (svc *Service) handleControlRequestMessage(agentID string, provider leapmuxv1.AgentProvider, content string, deliver func([]byte) error) error {
	// If agent is not running, handle special cases locally.
	if !svc.Agents.HasAgent(agentID) {
		if svc.Agents.Registry().IsInterrupt(provider, content) {
			// Agent is already gone -- nothing to interrupt, and nothing that a
			// withdrawn stop could put back on screen. The stop stands.
			return nil
		}
		// Other control requests need the agent running.
		if err := svc.ensureAgentRunning(agentID, resumeIfConversation, interactiveStart); err != nil {
			slog.Error("failed to start agent for control request", "agent_id", agentID, "error", err)
			return err
		}
	}

	// Send as raw input to the agent's stdin.
	if err := deliver([]byte(content)); err != nil {
		slog.Error("failed to send control request to agent", "agent_id", agentID, "error", err)
		return err
	}
	return nil
}

// pauseInputQueueForStop closes the input queue behind a stop the reader asked
// for, so the queue does not dispatch the next item into a turn they cancelled.
//
// It is bookkeeping, and it NEVER refuses the stop: a database error or a
// stopping queue leaves a queue that possibly dispatches one more item, which the
// reader can pause, and an agent that ignores Stop, the reader cannot. Every stop
// path therefore runs it for its own effect and reads no answer from it, on every
// branch -- including the ones that then find nothing to interrupt.
//
// Its partner is OutputHandler.NoteAgentStopRequested, which publishes the stop.
// A root publishes first and pauses second, because this write must not stand
// between the press and the indicator stopping. See interruptAgentTurn
// for the one branch that cannot take that order.
func (svc *Service) pauseInputQueueForStop(agentID string) {
	if _, err := svc.InputQueue.Pause(bgCtx(), agentID, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_INTERRUPTED); err != nil {
		slog.Warn("failed to pause agent input queue for the stop", "agent_id", agentID, "error", err)
	}
}

// enqueueSyntheticUserMessage stores and enqueues the provider's interrupt notice as an unmarked user row.
// It carries no control-response mark because it answers no control request.
func (svc *Service) enqueueSyntheticUserMessage(agentID string, provider leapmuxv1.AgentProvider, content string) {
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}

	innerJSON, err := userMessageContent(content)
	if err != nil {
		slog.Warn("synthetic user message: marshal failed", "agent_id", agentID, "error", err)
		return
	}
	if err := svc.Output.persistAndEnqueue(agentID, provider, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, agent.MessageContent{Original: innerJSON}, agent.SpanInfo{}, nil); err != nil {
		slog.Error("synthetic user message: failed to persist message", "agent_id", agentID, "error", err)
	}
}

// broadcastSettingsStatusChange publishes the refreshed option-group catalog
// over WatchEvents (FULL) via OptionGroupsChanged and publishes updated
// AgentStateLevel over PrivateEvents.
func (svc *Service) broadcastSettingsStatusChange(dbAgent db.Agent) {
	svc.Watchers.BroadcastAgentEvent(dbAgent.ID, svc.agentOptionGroupsEvent(&dbAgent, svc.optionGroupsForAgent(&dbAgent)))
	svc.publishAgentState(bgCtx(), dbAgent.ID, "", 0)
}

// setAgentPermissionMode updates the agent's permission mode in the DB
// and broadcasts a statusChange + settings_changed notification.
func (svc *Service) setAgentPermissionMode(agentID, mode string) {
	dbAgent, err := svc.Queries.GetAgentByID(bgCtx(), agentID)
	if err != nil {
		slog.Error("set permission mode: agent not found", "agent_id", agentID, "error", err)
		return
	}
	svc.setAgentPermissionModeWithAgent(dbAgent, mode)
}

// applyOptionsSpec tunes how applyOptionChanges treats a set of option changes.
type applyOptionsSpec struct {
	// live pushes the changed values to a running agent via UpdateSettings. The
	// permission-mode path leaves it false: it records a mode the agent already
	// switched to itself (via a control response), so re-pushing would be redundant.
	live bool
	// notifyFirstSet, when false, suppresses the settings_changed notification for a
	// change whose prior value was empty (a first set) -- permission mode shouldn't
	// announce its initial default.
	notifyFirstSet bool
}

// applyOptionChanges diffs `wanted` (id->new value) against the agent's stored options,
// persists the changed axes, optionally pushes them to a running agent, broadcasts the
// refreshed catalog, and emits a settings_changed notification. It returns dbAgent with
// its Options updated (unchanged on a no-op or a DB error). Its one caller is
// setAgentPermissionModeWithAgent. A new option setter reuses it, so the persist,
// broadcast and notify sequence cannot drift between setters.
func (svc *Service) applyOptionChanges(dbAgent db.Agent, wanted OptionMap, spec applyOptionsSpec) db.Agent {
	agentID := dbAgent.ID
	opts := loadOptions(svc.Agents.Registry(), dbAgent.Options, dbAgent.AgentProvider)
	applied := OptionMap{}
	oldVals := OptionMap{}
	for id, newVal := range wanted {
		oldVal := opts[id]
		if oldVal == newVal {
			continue
		}
		oldVals[id] = oldVal
		opts[id] = newVal
		applied[id] = newVal
	}
	if len(applied) == 0 {
		return dbAgent
	}

	// For a live change, push to the running agent and read back the values it confirmed (a
	// provider may clamp/normalize an axis -- e.g. Codex refuses a permission setting that its
	// requirements forbid and confirms the prior value), overlaying them so
	// the row we persist, the catalog we broadcast, AND the chat notification all reflect the
	// CONFIRMED values rather than the optimistic request. The push + readback stay under the
	// lifecycle lock so a concurrent UpdateAgentSettings for the same agent can't interleave and
	// make us read its confirmation instead of ours.
	if spec.live && svc.Agents.HasAgent(agentID) {
		// Push the change and read back the confirmed snapshot under the lifecycle lock (see
		// applySettingsToRunningAgent). Overlay confirmed values only while the session is
		// still live; when it's gone (nil snapshot), keep the REQUESTED values -- the next launch
		// confirms/clamps them -- rather than treating a nil snapshot as confirmation and
		// persisting/broadcasting the optimistic values as if the dead session had settled them.
		if result := svc.applySettingsToRunningAgent(agentID, applied); result.AppliedLive && result.SurfacedOptions != nil {
			opts = applyConfirmedSettlements(opts, result)
		}
	}

	updated, err := svc.persistOptionChanges(dbAgent, oldVals, opts, spec.notifyFirstSet)
	if err != nil {
		slog.Error("apply option changes: DB update failed", "agent_id", agentID, "options", applied, "error", err)
		return dbAgent
	}
	return updated
}

func (svc *Service) setAgentPermissionModeWithAgent(dbAgent db.Agent, mode string) db.Agent {
	return svc.applyOptionChanges(dbAgent,
		map[string]string{agent.OptionIDPermissionMode: mode},
		applyOptionsSpec{live: false, notifyFirstSet: false})
}

// enqueueGoalCommand enqueues the command text of a goal update, for a provider
// that takes a goal as text. The text holds the objective, so the agent that set the
// goal is its sender. Without one, it is a message of the user.
func (svc *Service) enqueueGoalCommand(caller channel.Caller, agentID, command string) error {
	_, _, err := svc.enqueueForCaller(bgCtx(), caller, inputqueue.NewItem{
		ID: id.Generate(), AgentID: agentID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Sender: agentMessageSender(caller), Text: command,
	}, false)
	return err
}

// planExecutionPromptText is the turn that an approved plan starts in the session that
// wrote the plan. The conversation of that session holds the plan, so the agent knows
// which plan this refers to.
const planExecutionPromptText = "Implement the plan."

// errPlanNotSaved refuses Clear Context for a plan whose text LeapMux does not hold. The fresh
// session would get no plan, and the agent would work on a guess.
var errPlanNotSaved = errors.New("LeapMux has no copy of this plan, so a new context would not contain it. Turn off Clear Context, and approve the plan again")

// freshContextPlanMessage is the first message of a fresh session that runs plan, the text that
// the approved request states. It carries the whole plan, because the session holds nothing else.
// It points at the saved plan file only while that file holds the same plan: an older plan, or
// the next one, must not stand in.
func (svc *Service) freshContextPlanMessage(agentID, plan string) (string, error) {
	if strings.TrimSpace(plan) == "" {
		return "", errPlanNotSaved
	}
	dbAgent, err := svc.Queries.GetAgentByID(bgCtx(), agentID)
	if err != nil {
		return "", err
	}
	message := "Execute the following plan:\n\n---\n\n" + plan
	if holdsPlan(dbAgent.PlanFilePath, plan) {
		message += "\n\n---\n\nThe plan is stored at " + dbAgent.PlanFilePath + ". Read it again if needed."
	}
	return message, nil
}

// enqueuePlanExecution queues message as the first turn of a fresh context. targetMode is
// the permission mode of the approval, or "" when the approval keeps the permission mode.
func (svc *Service) enqueuePlanExecution(agentID, message, targetMode, inputID string) error {
	_, err := svc.InputQueue.Enqueue(bgCtx(), inputqueue.NewItem{
		ID: inputID, AgentID: agentID,
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION,
		Text: message, TargetMode: targetMode, PrepareContext: true,
	})
	return err
}

// initiatePlanExecutionRestart performs a full stop-and-restart to clear
// context for providers that don't support in-place clearing (e.g. Claude Code).
func (svc *Service) initiatePlanExecutionRestart(agentID, targetMode string) error {
	if err := svc.awaitAgentCreationCheckpoint(agentID); err != nil {
		return err
	}
	unlock := svc.Agents.LockAgent(agentID)
	defer unlock()
	_, err := svc.restartPlanContextLocked(agentID, targetMode)
	return err
}

// restartPlanContextLocked returns the created session even if later settings persistence fails.
// The caller holds the lifecycle lock.
func (svc *Service) restartPlanContextLocked(agentID, targetMode string) (string, error) {
	dbAgent, err := svc.readAgentForStart(agentID)
	if err != nil {
		return "", err
	}
	roots, err := storedAgentDirectories(dbAgent)
	if err != nil {
		return "", err
	}
	guards, err := svc.guardSavedAgentDestination(bgCtx(), svc.RegisteredBy(), dbAgent)
	if err != nil {
		return "", err
	}
	defer guards.close()

	// Hold the startup before the stop, and announce the outcome after the entry
	// is back.
	hold := svc.holdRelaunch(agentID, dbAgent.AgentProvider)
	defer hold.settle()
	// DiscardOutput before stop so shutdown noise ("stream closed") does not
	// land in the persisted chat history.
	svc.Agents.DiscardOutputAndStopAgent(agentID)

	svc.Output.ClearAgentRuntimeState(agentID)

	// Clear span tracking state from the previous session.
	svc.Output.ResetSpanTracker(agentID)

	// Broadcast context_cleared and plan_execution as separate notifications.
	svc.Output.PersistLeapMuxNotification(agentID, dbAgent.AgentProvider, map[string]any{
		contracts.NotificationFieldType: contracts.NotificationTypeContextCleared,
	})
	svc.Output.PersistLeapMuxNotification(agentID, dbAgent.AgentProvider, map[string]any{
		contracts.NotificationFieldType:         contracts.NotificationTypePlanExecution,
		contracts.NotificationFieldPlanFilePath: dbAgent.PlanFilePath,
	})

	// Restart the agent with the plan in a fresh session.
	launchOptions := applyDBSettingsToAgentOptions(svc.Agents.Registry(), svc.launchOptionsForAgent(dbAgent, roots), &dbAgent)
	// Plan execution leaves plan mode, and takes the target permission mode when the
	// approval states one (e.g. acceptEdits). applyDBSettingsToAgentOptions populated a
	// fresh Options map, so writing the keys here is safe (no shared aliasing).
	maps.Copy(launchOptions.Options, svc.planExecutionOptions(dbAgent.AgentProvider, targetMode))
	launchOptions.ConfirmStartupPrompt = svc.relaunchStartupPromptConfirmer(agentID, hold.handle)
	// A fresh process needs a fresh control socket -- see remintAgentControlIPC.
	// mintAndLaunch keeps a failed mint and a failed start on one exit, so the
	// notice and the session-id reset are written by one piece of code.
	confirmedSettings, err := func() (map[string]string, error) {
		sink, sourceErr := svc.Output.NewRootSink(agentID, dbAgent.AgentProvider)
		if sourceErr != nil {
			return nil, sourceErr
		}
		sink.ClearGoal(false)
		return svc.mintAndLaunch(hold.launchContext(), "restart", launchOptions, sink, svc.guardedAgentLauncher(guards, svc.agentLauncher()))
	}()
	if err != nil {
		err = svc.classifyHoldLaunchError(hold.handle, err)
		if isLaunchInterruptedError(err) {
			return "", err
		}
		slog.Error("plan exec: failed to restart agent", "agent_id", agentID, "error", err)
		if !errors.Is(err, agent.ErrStartupCanceled) {
			svc.clearAgentSessionID(agentID)
		}
		svc.Output.PersistLeapMuxNotification(agentID, dbAgent.AgentProvider, map[string]any{
			contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
			contracts.NotificationFieldError: "Failed to restart agent for plan execution: " + err.Error(),
		})
		return "", err
	}
	current, readErr := svc.validateLaunchedAgent(agentID)
	if readErr != nil {
		return "", readErr
	}
	hold.keepContext()
	if _, err := svc.persistConfirmedStartupSettings(agentID, dbAgent.AgentProvider, launchOptions.Options, confirmedSettings); err != nil {
		return current.AgentSessionID, err
	}

	slog.Info("plan exec: agent restarted successfully", "agent_id", agentID)
	return current.AgentSessionID, nil
}

// broadcastReplayAgentEvent wraps an AgentEvent in the WatchEventsResponse
// envelope and sends it to a single subscriber -- the single-sender twin of
// WatcherManager.BroadcastAgentEvent (which fans the same envelope out to all
// watchers). The WatchEvents replay loop emits several agent events this way, so
// routing them through one helper keeps the four-level envelope from being
// re-spelled (and the AgentId mis-filled) per event.
func broadcastReplayAgentEvent(sink *replaySink, replayAgentID string, event *leapmuxv1.AgentEvent) {
	// The watched agent owns the replay lifetime, including projected root state.
	if event.Replay == nil {
		event.Replay = &leapmuxv1.ReplayOrigin{}
	}
	event.Replay.ReplayId = sink.replayID
	event.Replay.AgentId = replayAgentID
	sink.send(&leapmuxv1.WatchEventsResponse{
		Event: &leapmuxv1.WatchEventsResponse_AgentEvent{AgentEvent: event},
	})
}

func buildAgentControlRequest(output *OutputHandler, plugin agent.Provider, agentID string, provider leapmuxv1.AgentProvider, request agent.ControlRequest, claimToken string) (*leapmuxv1.AgentControlRequest, error) {
	state, err := controlResponseState(bgCtx(), output, agentID, request.RequestID, claimToken)
	return assembleAgentControlRequest(output.queries, plugin, agentID, provider, request, claimToken, state, "", false), err
}

// messagePageMode is the DB scan resolveMessagePage selects for an anchor.
type messagePageMode int

const (
	// messagePageAscending pages forward by seq > bound (OLDEST / AFTER).
	messagePageAscending messagePageMode = iota
	// messagePageBefore pages backward by seq < bound, fetched descending (BEFORE).
	messagePageBefore
	// messagePageLatest returns the most recent page, fetched descending
	// (LATEST / UNSPECIFIED / any unknown anchor).
	messagePageLatest
)

// descending reports whether the mode's query returns rows in DESCENDING seq order
// (so the caller must reverse them to ascending). It is the single source of that
// fact: fetchMessagePageRows routes exactly these modes to the descending queries,
// so a new mode's reverse-direction follows from the mode itself rather than a
// separately-maintained flag that could drift out of step with the query routing.
func (m messagePageMode) descending() bool {
	return m == messagePageBefore || m == messagePageLatest
}

// messagePagePlan is the resolved, query-agnostic decision for one
// ListAgentMessages request: which scan to run, the seq bound, and the clamped page
// size. Whether the result needs reversing to ascending is derived from
// mode.descending(), not stored, so it can't disagree with the query routing.
type messagePagePlan struct {
	mode messagePageMode
	// bound is the seq lower bound (ascending: seq > bound) or exclusive upper
	// bound (before: seq < bound); unused for the latest page.
	bound int64
	// limit is the clamped page size; the caller fetches limit+1 to probe has_more.
	limit int64
}

// replayPageAnchor maps a WatchEvents resume (replay mode + cursor) to the
// MessagePageAnchor that its replay query uses. Both cursor replay modes use
// AFTER with a positive cursor. All other inputs use LATEST. Sequence values
// start at 1, so a non-positive cursor does not identify a resume point. AFTER
// with a non-positive cursor would scan seq > 0 and return the OLDEST page,
// which splices the first messages in front of the latest window.
func replayPageAnchor(replay leapmuxv1.WatchReplayMode, cursorSeq int64) leapmuxv1.MessagePageAnchor {
	if cursorSeq > 0 && (replay == leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_AFTER_CURSOR ||
		replay == leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_AFTER_CURSOR_OR_NONE) {
		return leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_AFTER
	}
	return leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_LATEST
}

// shouldSkipCatchUpReplay reports whether a windowed client will discard the
// replay page and re-anchor. skipGapBase is the seq the client measures the gap
// from: its declared window tail, or the resume cursor when it declares none.
// An absent tail keeps the replay because the client cannot calculate the gap
// or know that it must re-anchor.
func shouldSkipCatchUpReplay(replay leapmuxv1.WatchReplayMode, cursorSeq, skipGapBase int64, latestSeq *int64, gapLimit int64) bool {
	return replay == leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_AFTER_CURSOR_OR_NONE &&
		cursorSeq > 0 && latestSeq != nil && *latestSeq-max(0, skipGapBase) > gapLimit
}

// maxSeqOrNil reads the agent's live-tail seq on a background context, returning nil
// (after logging logMsg) on a query error -- the explicit-presence "indeterminate"
// signal. Leaving the field UNSET (rather than 0) is deliberate: a present 0 means the
// agent is genuinely empty, so a spurious 0 from an error would wrongly wipe a populated
// window / drain from the start, while an unset field tells the consumer to skip
// reconciliation and keep its own cursor. Shared by the delete, catch-up-start, and
// catch-up-complete broadcasts so the presence rule lives in one place. The synchronous
// list-response handler does NOT use this -- it reads max seq on the cancellable request
// ctx and logs an expected cancellation at Warn, not Error.
func (svc *Service) maxSeqOrNil(agentID, logMsg string) *int64 {
	seq, err := svc.Queries.GetMaxSeqByAgentID(bgCtx(), agentID)
	if err != nil {
		slog.Error(logMsg, "agent_id", agentID, "error", err)
		return nil
	}
	return &seq
}

// resolveMessagePage maps an anchor + cursor + caller limit to a query plan.
// Pure (no ctx / DB), so the anchor routing and the cursor/limit clamps are unit
// testable without a database. OLDEST is AFTER from the very first message: both
// scan ascending, OLDEST with bound 0 (ignoring the cursor), AFTER from
// cursor_seq. Seqs are positive (assigned from 1), so a negative cursor is
// malformed and clamps to 0; with bound 0 the natural boundary results hold
// (AFTER returns from the oldest message, BEFORE returns empty).
func resolveMessagePage(anchor leapmuxv1.MessagePageAnchor, cursorSeq, limit int64) messagePagePlan {
	if limit <= 0 || limit > contracts.MessagePageLimit {
		limit = contracts.MessagePageLimit
	}
	if cursorSeq < 0 {
		cursorSeq = 0
	}
	switch anchor {
	case leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_OLDEST:
		return messagePagePlan{mode: messagePageAscending, bound: 0, limit: limit}
	case leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_AFTER:
		return messagePagePlan{mode: messagePageAscending, bound: cursorSeq, limit: limit}
	case leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_BEFORE:
		return messagePagePlan{mode: messagePageBefore, bound: cursorSeq, limit: limit}
	default: // LATEST, UNSPECIFIED, or any unknown anchor.
		return messagePagePlan{mode: messagePageLatest, limit: limit}
	}
}

// fetchMessagePageRows runs the query a resolved page plan selects, returning the
// rows in the query's NATURAL order (ascending for AFTER/OLDEST, descending for
// BEFORE/LATEST -- the caller reverses when plan.mode.descending(), after any
// has_more trim).
// Shared by the paginated ListAgentMessages handler and the WatchEvents replay so
// the mode->query decision lives in one place rather than being hand-rolled twice.
// `limit` is the row cap (the handler passes plan.limit+1 to detect has_more; the
// row-by-row replay passes the bare limit).
func (svc *Service) fetchMessagePageRows(ctx context.Context, agentID string, mode messagePageMode, bound, limit int64) ([]db.Message, error) {
	switch mode {
	case messagePageAscending:
		// Ascending page from `bound`: OLDEST starts at seq > 0 (the earliest page),
		// AFTER at seq > cursor_seq (scroll-down / catch-up / forward resume).
		return svc.Queries.ListMessagesByAgentID(ctx, db.ListMessagesByAgentIDParams{AgentID: agentID, Seq: bound, Limit: limit})
	case messagePageBefore:
		// Older page: seq < cursor_seq, fetched descending, reversed by the caller.
		return svc.Queries.ListMessagesByAgentIDReverse(ctx, db.ListMessagesByAgentIDReverseParams{AgentID: agentID, Seq: bound, Limit: limit})
	default: // messagePageLatest (LATEST / UNSPECIFIED / any unknown anchor)
		// Most recent page, fetched descending, reversed by the caller.
		return svc.Queries.ListLatestMessagesByAgentID(ctx, db.ListLatestMessagesByAgentIDParams{AgentID: agentID, Limit: limit})
	}
}

// reverseMessages flips a []db.Message in place. The descending-order queries
// (ListLatest / ListReverse) come back newest-first; both the paged read and the
// fresh-subscriber replay normalize to ascending-by-seq so every consumer sees
// one ordering.
func reverseMessages(msgs []db.Message) {
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
}

type agentSnapshot struct {
	todos           *leapmuxv1.AgentTodoSnapshot
	backgroundTasks *leapmuxv1.AgentBackgroundTaskSnapshot
	goal            *leapmuxv1.AgentGoalSnapshot
}

// loadAgentSnapshot loads an agent's authoritative to-do list, background-task
// registry, and session goal. Shared by ListAgentMessages (latest page) and
// GetAgentSnapshot so both enforce the same presence contract:
//   - A snapshot is present only when it is authoritative, so a failed DB query
//     leaves the field nil rather than wiping the client's copy.
//   - A child agent owns no background-task registry and no goal, so it returns
//     present empty snapshots for both to overwrite any inherited state.
func (svc *Service) loadAgentSnapshot(ctx context.Context, agentRow db.Agent) agentSnapshot {
	agentID := agentRow.ID
	var snap agentSnapshot
	if items, todoErr := svc.Output.LoadTodos(ctx, agentID); todoErr != nil {
		slog.Warn("failed to load agent_todos", "agent_id", agentID, "error", todoErr)
	} else {
		snap.todos = todoevents.SnapshotToProto(items)
	}
	if agentRow.ParentAgentID.Valid {
		snap.backgroundTasks = bgtask.SnapshotToProto(nil)
	} else if items, bgErr := svc.Output.LoadBackgroundTasks(ctx, agentID); bgErr != nil {
		slog.Warn("failed to load agent_background_tasks", "agent_id", agentID, "error", bgErr)
	} else {
		snap.backgroundTasks = bgtask.SnapshotToProto(items)
	}
	snap.goal = svc.Output.GoalSnapshotFrom(GoalColumnsOfAgent(agentRow)).Proto(svc.Output.SupportedGoalActions(agentID))
	return snap
}

// replyTextOf reads plain text from a transcript message:
//   - MESSAGE_SOURCE_AGENT rows go through the provider's ReplyText, using the
//     same content and uncompressed rendering supplement that the browser reads.
//   - MESSAGE_SOURCE_USER rows read LeapMux's own neutral envelope
//     ({"content": "..."} or untyped {"text": "..."}).
//   - Other sources, rows without text, and rows whose bytes fail to decode
//     return nil.
func (svc *Service) replyTextOf(message *leapmuxv1.AgentChatMessage, supplemental []byte) *string {
	switch message.GetSource() {
	case leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT:
		if svc.Agents == nil {
			return nil
		}
		content, err := msgcodec.Decompress(message.GetContent(), message.GetContentCompression())
		if err != nil {
			slog.Warn("decode the content of a transcript message for its reply text", "message_id", message.GetId(), "error", err)
			return nil
		}
		stored, err := agent.DecodeMessageSupplement(content, supplemental)
		if err != nil {
			slog.Warn("parse the supplement of a transcript message for its reply text", "message_id", message.GetId(), "error", err)
			return nil
		}
		stored.AgentSessionID = message.GetAgentSessionId()
		text, ok := agent.ReplyText(svc.Agents.Registry().Plugin(message.GetAgentProvider()), stored)
		if !ok {
			return nil
		}
		return &text

	case leapmuxv1.MessageSource_MESSAGE_SOURCE_USER:
		content, err := msgcodec.Decompress(message.GetContent(), message.GetContentCompression())
		if err != nil {
			slog.Warn("decode the content of a user transcript message for its reply text", "message_id", message.GetId(), "error", err)
			return nil
		}
		text, ok := neutralUserMessageText(content)
		if !ok {
			return nil
		}
		return &text

	default:
		return nil
	}
}

// replyTextOfMessage extracts reply text from a live AgentChatMessage whose
// rendering supplement may still be compressed on the proto message itself.
func (svc *Service) replyTextOfMessage(message *leapmuxv1.AgentChatMessage) *string {
	var supplemental []byte
	if len(message.GetSupplementalContent()) > 0 {
		var err error
		supplemental, err = msgcodec.Decompress(message.GetSupplementalContent(), message.GetSupplementalContentCompression())
		if err != nil {
			slog.Warn("decode the supplement of a live transcript message for its reply text", "message_id", message.GetId(), "error", err)
			return nil
		}
	}
	return svc.replyTextOf(message, supplemental)
}

// neutralUserMessageText extracts plain text from LeapMux's own neutral user
// envelopes ({"content": "..."} or untyped {"text": "..."}). Typed provider or
// assembled envelopes (such as {"type": "assembled_message", ...} or provider
// tool_result echoes) return false so provider wire shapes never leak here.
func neutralUserMessageText(raw []byte) (string, bool) {
	var envelope struct {
		Type    string `json:"type"`
		Content string `json:"content"`
		Text    string `json:"text"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Type != "" {
		return "", false
	}
	if text := agent.TrimJavaScriptSpace(envelope.Content); text != "" {
		return text, true
	}
	if text := agent.TrimJavaScriptSpace(envelope.Text); text != "" {
		return text, true
	}
	return "", false
}

// messageToProto converts a DB Message to a proto AgentChatMessage.
// The provider is the message's agent's: an agent never changes provider, so
// no message row stores a copy of it.
func messageToProto(m *db.Message, provider leapmuxv1.AgentProvider) (*leapmuxv1.AgentChatMessage, error) {
	msg, _, err := messageToProtoWithSupplement(m, provider)
	return msg, err
}

func messageToProtoWithSupplement(m *db.Message, provider leapmuxv1.AgentProvider) (*leapmuxv1.AgentChatMessage, []byte, error) {
	var projected []byte
	var rendering []byte
	compression := leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE
	if len(m.SupplementalContent) != 0 {
		stored, err := msgcodec.Decompress(m.SupplementalContent, m.SupplementalContentCompression)
		if err != nil {
			return nil, nil, fmt.Errorf("decode the stored supplement of message %q: %w", m.ID, err)
		}
		parsed, err := agent.ParseStoredMessageSupplement(stored)
		if err != nil {
			return nil, nil, err
		}
		messageCount := 0
		if parsed.HasNotificationReduction() {
			content, err := msgcodec.Decompress(m.Content, m.ContentCompression)
			if err != nil {
				return nil, nil, err
			}
			wrapper, err := unwrapNotifContent(content)
			if err != nil || wrapper.Type != notifThreadWrapperType {
				return nil, nil, errors.New("the stored notification reduction has no matching thread")
			}
			messageCount = len(wrapper.Messages)
		}
		projected, err = parsed.Project(messageCount)
		if err != nil {
			return nil, nil, fmt.Errorf("project the stored supplement of message %q: %w", m.ID, err)
		}
		rendering, compression = msgcodec.Compress(projected)
	}
	return &leapmuxv1.AgentChatMessage{
		TranscriptOnly:                 m.TranscriptOnly,
		Id:                             m.ID,
		AgentSessionId:                 m.AgentSessionID,
		Source:                         m.Source,
		Content:                        m.Content,
		Seq:                            m.Seq,
		ContentCompression:             leapmuxv1.ContentCompression(m.ContentCompression),
		SupplementalContent:            rendering,
		SupplementalContentCompression: compression,
		SupplementalRevision:           m.SupplementalRevision,
		AgentProvider:                  provider,
		CreatedAt:                      timefmt.Format(m.CreatedAt.Time),
		Depth:                          int32(m.Depth),
		SpanId:                         m.SpanID,
		ParentSpanId:                   m.ParentSpanID,
		SpanType:                       m.SpanType,
		SpanColor:                      int32(m.SpanColor),
		SpanLines:                      m.SpanLines,
		LandmarkKind:                   agent.EffectiveLandmarkKind(workerdb.StorageEnumValue(m.LandmarkKind), workerdb.StorageEnumValue(m.Completion)),
		AssembledKind:                  workerdb.StorageEnumValue(m.AssembledKind),
		Completion:                     workerdb.StorageEnumValue(m.Completion),
		ArtifactDiscoveryFingerprint:   storedArtifactFingerprint(*m),
	}, projected, nil
}

// tabTypeReadScope returns the scope that governs the facts a tab of this kind
// carries, and whether a scope applies.
//
// The read scope of a viewer also permits closing it, except for IMAGE,
// BROWSER, COMPUTER and the artifact viewers. Each search RPC checks its own scope.
// The switch lists every kind and has no default, so `exhaustive` fails the
// build when a new TabType arrives without an answer here. A default would
// silently let the next payload-backed kind slip past per-kind access checks.
func tabTypeReadScope(tabType leapmuxv1.TabType) (leapmuxv1.Scope, bool) {
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_USAGE, leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS,
		leapmuxv1.TabType_TAB_TYPE_MEMORY, leapmuxv1.TabType_TAB_TYPE_AUTOMATION,
		leapmuxv1.TabType_TAB_TYPE_PREVIOUS_ATTEMPT, leapmuxv1.TabType_TAB_TYPE_OVERVIEW, leapmuxv1.TabType_TAB_TYPE_SEARCH:
		return authscope.TabCloseScope(tabType), true
	case leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_IMAGE:
		return leapmuxv1.Scope_SCOPE_AGENT_READ, true
	case leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, leapmuxv1.TabType_TAB_TYPE_ARTIFACTS:
		return leapmuxv1.Scope_SCOPE_ARTIFACT_READ, true
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		return leapmuxv1.Scope_SCOPE_TERMINAL_READ, true
	case leapmuxv1.TabType_TAB_TYPE_BROWSER:
		return leapmuxv1.Scope_SCOPE_BROWSER_READ, true
	case leapmuxv1.TabType_TAB_TYPE_COMPUTER:
		return leapmuxv1.Scope_SCOPE_COMPUTER_READ, true
	case leapmuxv1.TabType_TAB_TYPE_FILE:
		return leapmuxv1.Scope_SCOPE_FILE_READ, true
	case leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED:
		return leapmuxv1.Scope_SCOPE_UNSPECIFIED, false
	}
	return leapmuxv1.Scope_SCOPE_UNSPECIFIED, false
}

// callerReadsTabType reports whether this caller may learn the facts a tab of
// this kind carries. Fails closed on TAB_TYPE_UNSPECIFIED.
func callerReadsTabType(caller channel.Caller, tabType leapmuxv1.TabType) bool {
	if tabcreation.IsArtifactViewerTabType(tabType) && !isDirectArtifactCaller(caller) {
		return false
	}
	return callerHasTabReadScope(caller, tabType)
}

func callerHasTabReadScope(caller channel.Caller, tabType leapmuxv1.TabType) bool {
	scope, governed := tabTypeReadScope(tabType)
	return governed && caller.Allows(scope)
}

// callerReadsTabView requires workspace:read and the read scope of the tab's
// kind. A status text needs the same protection as the tab's title.
//
// The Worker always states the kind, so an event without one comes from a bug.
// It fails closed instead of reading as a kind that no scope governs.
func callerReadsTabView(caller channel.Caller, tabType leapmuxv1.TabType) bool {
	return tabType != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED &&
		caller.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_READ) &&
		callerReadsTabType(caller, tabType)
}
