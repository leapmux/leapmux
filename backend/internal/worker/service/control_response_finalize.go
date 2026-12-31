package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

var (
	errControlResponseAlreadyFinalized = errors.New("the control response is already finalized")
	errRetiredControlFollowUp          = errors.New("the closed agent cannot receive follow-up input")
)

func (svc *Service) resumeControlResponseFinalization(ctx context.Context, answer db.ControlResponseAnswer) error {
	if answer.State == storedStatePending {
		if _, active := svc.activeControlDeliveryOrigin(answer.DeliveryID); active {
			return nil
		}
	}
	return resumeControlDelivery(answer.State, func() error { return svc.finalizeControlResponse(ctx, answer) })
}

// storedAnswerRequestMetadata is the metadata of the request that a stored answer is for.
func storedAnswerRequestMetadata(answer db.ControlResponseAnswer) controlResponseRequestMetadata {
	return completeControlRequestMetadata(controlResponseRequestMetadata{
		RequestID: answer.RequestID, ClaimToken: answer.ClaimToken,
		AgentSessionID: answer.AgentSessionID, Payload: answer.RequestPayload,
		SourceSeq: answer.SourceSeq, NonBlocking: answer.NonBlocking,
		Exists: len(answer.RequestPayload) > 0,
	})
}

func controlResponsePlanFromAnswer(registry *agent.Registry, answer db.ControlResponseAnswer) (controlResponsePlan, error) {
	plan := resolveControlResponsePlan(registry.Plugin(answer.AgentProvider), storedAnswerRequestMetadata(answer), answer.ResponseContent, nil)
	if len(answer.PlanApprovalSettings) != 0 {
		plan.settings = &leapmuxv1.PlanApprovalSettings{}
		if err := protojson.Unmarshal(answer.PlanApprovalSettings, plan.settings); err != nil {
			return controlResponsePlan{}, fmt.Errorf("read saved plan approval settings: %w", err)
		}
		// Keep the stored bytes so the transcript row repeats the claim row exactly.
		// Protobuf JSON output can differ across builds, even when the message is unchanged.
		plan.settingsJSON = answer.PlanApprovalSettings
	}
	// Recovery must retain the actual prepared bytes, even if the provider encoder changes.
	plan.resolution.Content = answer.ResolvedContent
	plan.resolution.FollowUp = agent.ControlFollowUp{Kind: answer.FollowUpKind, Text: answer.FollowUp}
	plan.controlDecision = storedControlDecision(answer)
	plan.byLeapMux = answer.ByLeapmux
	return plan, nil
}

// storedControlDecision decodes the decision that an answer row stores, or
// returns nil for a row that stores none.
//
// A stored decision that does not decode also gives nil, with a warning,
// rather than an error. The decision only words the answer's transcript
// row, and the agent already received the answer. An error here would stop
// the Worker from recording that answer at all, and every later retry would
// stop at the same bytes.
func storedControlDecision(answer db.ControlResponseAnswer) *leapmuxv1.ControlDecision {
	if len(answer.Decision) == 0 {
		return nil
	}
	decision := &leapmuxv1.ControlDecision{}
	if err := proto.Unmarshal(answer.Decision, decision); err != nil {
		slog.Warn("could not decode the stored control decision", "agent_id", answer.AgentID, "request_id", answer.RequestID, "error", err)
		return nil
	}
	if decision.GetKind() == nil {
		slog.Warn("the stored control decision states no kind", "agent_id", answer.AgentID, "request_id", answer.RequestID)
		return nil
	}
	return decision
}

func decodeStoredControlPrompt(answer db.ControlResponseAnswer) *leapmuxv1.ControlPrompt {
	if len(answer.Prompt) == 0 {
		return nil
	}
	prompt := &leapmuxv1.ControlPrompt{}
	if err := proto.Unmarshal(answer.Prompt, prompt); err != nil {
		slog.Warn("could not decode the stored control prompt", "agent_id", answer.AgentID, "request_id", answer.RequestID, "error", err)
		return nil
	}
	if prompt.GetKind() == nil {
		return nil
	}
	return prompt
}

// finalizeControlResponse commits the transcript, cancellation, and completion in one transaction.
// Provider delivery occurs before this function. No database transaction waits for provider output.
func (svc *Service) finalizeControlResponse(ctx context.Context, answer db.ControlResponseAnswer) error {
	agentID := answer.AgentID
	plan, err := controlResponsePlanFromAnswer(svc.Agents.Registry(), answer)
	if err != nil {
		return err
	}
	provider := answer.AgentProvider
	if !plan.isPlanPrompt() && !plan.exitPlanClearingContext() {
		if err := svc.recordControlResponsePlanMode(ctx, agentID, provider, plan); err != nil {
			return err
		}
	}
	var baseWrite *messageWrite
	if plan.needsTranscriptRow() {
		if answer.ReservedSeq <= 0 {
			return fmt.Errorf("control response %q has a non-positive reserved sequence %d", answer.RequestID, answer.ReservedSeq)
		}
		prompt := decodeStoredControlPrompt(answer)
		if prompt == nil {
			prompt = controlRequestPrompt(svc.Queries, svc.Agents.Registry().Plugin(provider), agentID, plan.requestMeta.controlRequest())
		}
		content, err := controlResponseMessageContent(plan, prompt)
		if err != nil {
			return err
		}
		// The timeline of the chat shows the answers of the user, and it reads each one as an action of
		// the user. An answer of LeapMux is neither.
		if !answer.ByLeapmux {
			content.LandmarkKind = leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE
		}
		prepared := svc.Output.prepareMessageWithSpanLines(
			agentID,
			provider,
			leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
			content,
			agent.SpanInfo{},
			0,
			0,
			answer.SpanLines,
		)
		baseWrite = &prepared
	}
	st, _, release := svc.Output.lockControlMutation(agentID, "")
	publication := controlPublication{}
	defer func() {
		if release != nil {
			svc.Output.finishControlPublication(st, agentID, "", publication, release)
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	var write *messageWrite
	var seq int64
	var removedRequestID string
	apply := func(tx *sql.Tx) error {
		seq = 0
		removedRequestID = ""
		write = nil
		queries := svc.Queries.WithTx(tx)
		completed, err := completeControlDelivery(ctx, queries, answer.DeliveryID)
		if err != nil {
			return err
		}
		if !completed {
			return errControlResponseAlreadyFinalized
		}
		if baseWrite != nil {
			seq, err = createMessageRowAtSeq(ctx, queries, baseWrite.params, answer.ReservedSeq)
			if err != nil {
				return err
			}
			write = baseWrite
		}
		if !answer.NonBlocking {
			return nil
		}
		removed, err := queries.DeleteObservedControlRequest(ctx, db.DeleteObservedControlRequestParams{
			AgentID: agentID, RequestID: answer.RequestID, ClaimToken: answer.ClaimToken,
			RequestPayload: answer.RequestPayload, AgentSessionID: answer.AgentSessionID,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		removedRequestID = removed.RequestID
		return nil
	}
	record := func() error {
		tx, err := svc.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if err := apply(tx); err != nil {
			return err
		}
		return tx.Commit()
	}
	if answer.FollowUpKind == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_UNSPECIFIED {
		err = record()
	} else {
		live, liveErr := svc.Queries.CanWatchAgentHistory(ctx, agentID)
		if liveErr != nil {
			return liveErr
		}
		if !live {
			err = record()
		} else {
			_, err = svc.InputQueue.EnqueueWithMutation(ctx, inputqueue.NewItem{
				ID: answer.InputID, AgentID: agentID, Kind: answer.FollowUpKind, Text: answer.FollowUp,
			}, func(tx *sql.Tx) error {
				live, err := svc.Queries.WithTx(tx).CanWatchAgentHistory(ctx, agentID)
				if err != nil {
					return err
				}
				if !live {
					return errRetiredControlFollowUp
				}
				return apply(tx)
			})
			if err != nil {
				live, liveErr = svc.Queries.CanWatchAgentHistory(ctx, agentID)
				if liveErr != nil {
					return errors.Join(err, liveErr)
				}
				if !live {
					err = record()
				}
			}
		}
	}
	if errors.Is(err, errControlResponseAlreadyFinalized) {
		return nil
	}
	if err != nil {
		return err
	}
	if !answer.NonBlocking {
		if removed, ok := svc.Output.controls.deleteObservedBlocking(agentID, answer.RequestID, answer.ClaimToken, answer.AgentSessionID, answer.RequestPayload); ok {
			removedRequestID = removed.RequestID
		}
	}
	if removedRequestID != "" {
		if plan.resolution.SelfDisplayed && plan.requestMeta.ToolUseID != "" {
			if sink := svc.Output.sinkForAgent(agentID); sink != nil {
				sink.SetSpanType(plan.requestMeta.ToolUseID, plan.requestMeta.ToolName)
			}
		}
	}
	// Every subscriber must retire the response, even if its provider request disappeared earlier. No
	// subscriber has a request that LeapMux answered before the user could see it.
	if !answer.ByLeapmux || st.showsControl(answer.RequestID, answer.ClaimToken) {
		publication.enqueueCancellation(svc.Output, agentID, answer.RequestID, answer.ClaimToken)
	} else {
		st.forgetHiddenControl(answer.RequestID, answer.ClaimToken)
	}
	if write != nil {
		svc.Output.publishMessageWrite(*write, seq)
	}
	unlock := release
	release = nil
	svc.Output.finishControlPublication(st, agentID, "", publication, func() {
		unlock()
		svc.Notifications.ResolvePrompt(
			svc.agentPublicationOwner(agentID),
			notify.Claim{AgentID: agentID, RequestID: answer.RequestID, Token: answer.ClaimToken},
			leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED,
		)
	})
	if answer.InputID != "" {
		svc.InputQueue.NotifyDependencyReady(agentID)
	}
	return nil
}

// recordControlResponsePlanMode follows the plan mode that an answer changed in its
// provider session. The provider took the answer before.
func (svc *Service) recordControlResponsePlanMode(ctx context.Context, agentID string, provider leapmuxv1.AgentProvider, plan controlResponsePlan) error {
	if plan.resolution.PlanModeControl == agent.PlanModeControlNone || !plan.decidesPlanMode() {
		return nil
	}
	plugin := svc.Agents.Registry().Plugin(provider)
	if plan.optionsPrecedeExit(plugin) {
		// executeControlResponse applied and stored the options before the approval. A
		// second write here could hide a mode that the provider reported since.
		return nil
	}
	unlock := svc.Agents.LockAgent(agentID)
	defer unlock()
	current, err := svc.planSessionRow(ctx, agentID, provider, plan)
	if current == nil || err != nil {
		return err
	}
	if plan.resolution.PlanModeControl == agent.PlanModeControlEnter {
		return svc.storePlanMode(*current, plugin.PlanModePermissionMode(agent.PlanModeControlEnter))
	}
	return svc.recordPlanExitLocked(*current, plugin, plan)
}

// planSessionRow reads the row of the agent while it still serves the provider session of
// plan. It returns nil for a closed agent, and for an agent with another session: the
// answer changed nothing in that one.
func (svc *Service) planSessionRow(ctx context.Context, agentID string, provider leapmuxv1.AgentProvider, plan controlResponsePlan) (*db.Agent, error) {
	current, err := svc.Queries.GetAgentByID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if current.ClosedAt.Valid || current.AgentProvider != provider || current.AgentSessionID != plan.requestMeta.AgentSessionID {
		return nil, nil
	}
	return &current, nil
}

// recordPlanExitLocked follows an approved plan exit. The stored permission mode must be the
// one that the agent runs, so the service stores the chosen mode only when nobody else can:
//
//   - A provider with options for the exit (PlanApprovalOptions) gets them now, and the
//     service stores what the running agent confirms.
//   - A PlanExitModeDeferrer applies the mode after the exit, and publishes what runs.
//   - A PlanExitModeReporter publishes the mode that its runtime returned to.
//   - Otherwise the service stores the mode, also as the launch setting of an agent that
//     does not run.
//
// The approval already reached the provider, so a refused mode does not fail the answer: the
// user cannot answer the plan again. The chat reports it (reportPlanExitRefusal). The caller
// holds the lifecycle lock.
func (svc *Service) recordPlanExitLocked(current db.Agent, plugin agent.Provider, plan controlResponsePlan) error {
	mode := svc.planExitMode(current.ID, plugin, plan)
	if options := plugin.PlanApprovalOptions(mode); len(options) > 0 {
		_, err := svc.applyPlanOptionsLocked(current, options)
		var refusal *planSettingsRefusal
		if !errors.As(err, &refusal) {
			return err
		}
		if running := svc.runningPermissionMode(current.ID); running != "" {
			if err := svc.storePlanMode(current, running); err != nil {
				return err
			}
		}
		svc.reportPlanExitRefusal(current, mode, refusal)
		return nil
	}
	switch running := svc.Agents.RunningAgent(current.ID).(type) {
	case agent.PlanExitModeDeferrer:
		if mode != "" {
			running.DeferPlanExitMode(mode, func(refusal error) {
				svc.settlePlanExit(current.ID, current.AgentProvider, plan, mode, refusal)
			})
		}
		return nil
	case agent.PlanExitModeReporter:
		return nil
	default:
		return svc.storePlanMode(current, mode)
	}
}

// settlePlanExit ends the exit of a PlanExitModeDeferrer. The provider stores the mode that runs,
// so this only tells the user: about the change from plan mode, and about a refusal of wanted.
func (svc *Service) settlePlanExit(agentID string, provider leapmuxv1.AgentProvider, plan controlResponsePlan, wanted string, refusal error) {
	current, err := svc.planSessionRow(bgCtx(), agentID, provider, plan)
	if err != nil {
		slog.Warn("could not read the agent to report the end of its plan mode", "agent_id", agentID, "error", err)
		return
	}
	if current == nil || svc.Agents.RunningAgent(agentID) == nil {
		// Another session replaced the one of the plan, or the process ended.
		return
	}
	sink, running := svc.Output.sinkForAgent(agentID), svc.runningPermissionMode(agentID)
	if sink != nil && running != "" {
		planMode := svc.Agents.Registry().Plugin(provider).PlanModePermissionMode(agent.PlanModeControlEnter)
		sink.NotifyPermissionModeChanged(planMode, running)
	}
	if refusal != nil {
		svc.reportPlanExitRefusal(*current, wanted, refusal)
	}
}

// runningPermissionMode is the permission mode that the running agent confirms, or "" when it
// confirms none or does not run.
func (svc *Service) runningPermissionMode(agentID string) string {
	return svc.Agents.CurrentSettings(agentID).ConfirmedOptions()[agent.OptionIDPermissionMode]
}

// reportPlanExitRefusal tells the user in the chat that the agent runs an approved plan under
// another permission mode than the chosen one.
func (svc *Service) reportPlanExitRefusal(current db.Agent, wanted string, refusal error) {
	groups := svc.optionGroupsForAgent(&current)
	label := func(mode string) string { return optionLabelInGroups(groups, agent.OptionIDPermissionMode, mode) }
	slog.Warn("the agent does not run the permission mode of the approved plan", "agent_id", current.ID, "mode", wanted, "error", refusal)
	text := fmt.Sprintf("The plan is approved, but the agent did not switch to %s: %s.", label(wanted), strings.TrimRight(refusal.Error(), ". "))
	if running := svc.runningPermissionMode(current.ID); running != "" {
		text += fmt.Sprintf(" It continues in %s.", label(running))
	}
	svc.Output.PersistLeapMuxNotification(current.ID, current.AgentProvider, map[string]any{
		contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
		contracts.NotificationFieldError: text + " To switch, select the mode again.",
	})
}
