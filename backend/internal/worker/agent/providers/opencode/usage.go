package opencode

import (
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const openCodeMaxExactTokenCount = 1<<53 - 1

// openCodeTokenBuckets holds the five mutually exclusive token counts OpenCode
// reports on a step or stored assistant message.
type openCodeTokenBuckets struct {
	UncachedInput      int64
	CacheRead          int64
	CacheWrite         int64
	NonReasoningOutput int64
	Reasoning          int64
}

func (b openCodeTokenBuckets) total() int64 {
	return b.UncachedInput + b.CacheRead + b.CacheWrite + b.NonReasoningOutput + b.Reasoning
}

func openCodeDetailedUsageCounts(raw json.RawMessage) (openCodeTokenBuckets, error) {
	var tokens struct {
		Input     *float64 `json:"input"`
		Output    *float64 `json:"output"`
		Reasoning *float64 `json:"reasoning"`
		Cache     struct {
			Read  *float64 `json:"read"`
			Write *float64 `json:"write"`
		} `json:"cache"`
	}
	if err := json.Unmarshal(raw, &tokens); err != nil {
		return openCodeTokenBuckets{}, err
	}
	for _, value := range []*float64{tokens.Input, tokens.Output, tokens.Reasoning, tokens.Cache.Read, tokens.Cache.Write} {
		if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 || *value > openCodeMaxExactTokenCount || math.Trunc(*value) != *value {
			return openCodeTokenBuckets{}, errors.New("the native token counts must be nonnegative exact integers")
		}
	}
	if *tokens.Output+*tokens.Reasoning > openCodeMaxExactTokenCount {
		return openCodeTokenBuckets{}, errors.New("the native output and reasoning total exceeds the exact integer range")
	}
	return openCodeTokenBuckets{
		UncachedInput:      int64(*tokens.Input),
		CacheRead:          int64(*tokens.Cache.Read),
		CacheWrite:         int64(*tokens.Cache.Write),
		NonReasoningOutput: int64(*tokens.Output),
		Reasoning:          int64(*tokens.Reasoning),
	}, nil
}

// Native counters must retain their exact value in Go and the browser.
func openCodeUsageCounts(raw json.RawMessage) (providerkit.ContextTokenCounts, error) {
	buckets, err := openCodeDetailedUsageCounts(raw)
	if err != nil {
		return providerkit.ContextTokenCounts{}, err
	}
	return providerkit.ContextTokenCounts{
		Input:      buckets.UncachedInput,
		Output:     buckets.NonReasoningOutput + buckets.Reasoning,
		CacheRead:  buckets.CacheRead,
		CacheWrite: buckets.CacheWrite,
	}, nil
}

func (run *openCodeRun) publishNativeStepUsage(raw json.RawMessage, occurredAt time.Time) {
	var data struct {
		MessageID    string                  `json:"assistantMessageID"`
		Tokens       json.RawMessage         `json:"tokens"`
		Cost         *float64                `json:"cost"`
		Model        *openCodeModelRef       `json:"model"`
		CredentialID string                  `json:"credentialID"`
		Workspace    *openCodeUsageWorkspace `json:"workspace"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return
	}
	selected := data.Model
	if selected == nil {
		if model, ok := run.stepModels[data.MessageID]; ok {
			selected = &model
		}
	}
	delete(run.stepModels, data.MessageID)

	credentialID := strings.TrimSpace(data.CredentialID)
	if credentialID == "" {
		credentialID = strings.TrimSpace(run.stepCredentials[data.MessageID])
	}
	delete(run.stepCredentials, data.MessageID)

	// Keep 4-bucket ContextUsage unchanged for chat UI.
	run.publishNativeUsage(data.Tokens, selected)
	run.recordNativeStepUsage(data.MessageID, data.Tokens, data.Cost, selected, credentialID, data.Workspace, occurredAt)
}

func (run *openCodeRun) recordNativeStepUsage(
	messageID string,
	rawTokens json.RawMessage,
	cost *float64,
	model *openCodeModelRef,
	credentialID string,
	workspace *openCodeUsageWorkspace,
	occurredAt time.Time,
) {
	if messageID == "" || !providerkit.RawPresent(rawTokens) || run.ctx.Err() != nil {
		return
	}
	buckets, err := openCodeDetailedUsageCounts(rawTokens)
	if err != nil {
		return
	}
	var costMicros int64
	costSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	if cost != nil && finite(*cost) && *cost > 0 {
		costMicros = int64(math.Round(*cost * 1_000_000))
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
	}
	if buckets.total() == 0 && costMicros == 0 {
		return
	}

	run.mu.Lock()
	catalog := run.catalog
	selectedAgentID := run.selectedAgentID
	if model == nil {
		if effective, err := catalog.effectiveModel(run.selectedModel, run.selectedAgentID); err == nil {
			model = &effective
		}
	}
	run.mu.Unlock()

	modelID := ""
	if model != nil {
		modelID = openCodeModelKey(*model)
		if modelID == "" {
			modelID = strings.TrimSpace(model.ID)
		}
	}

	accountKey := ""
	if credentialID != "" {
		accountKey = openCodeCredentialIdentityKey(credentialID)
	} else if workspace != nil && strings.TrimSpace(workspace.ID) != "" {
		wsID := strings.TrimSpace(workspace.ID)
		accountKey = openCodeWorkspaceIdentityKey(wsID)
		displayLabel := strings.TrimSpace(workspace.Name)
		if displayLabel == "" {
			displayLabel = "OpenCode (" + wsID + ")"
		}
		run.sink.RecordUsageAccount(agent.UsageAccountInfo{
			IdentityKey:  accountKey,
			DisplayLabel: displayLabel,
			OrgName:      strings.TrimSpace(workspace.Name),
			AuthMode:     "console",
		})
	} else if run.workspaceIdentity != nil {
		accountKey = run.workspaceIdentity()
	}

	subagentRole := ""
	if run.parentID != "" {
		subagentRole = selectedAgentID
	}
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	} else {
		occurredAt = occurredAt.UTC()
	}

	run.sink.RecordUsage(agent.UsageRecord{
		DedupKey:                 run.id + ":" + messageID,
		AgentSessionID:           run.id,
		ParentSessionID:          run.parentID,
		SubagentRole:             subagentRole,
		AccountIdentityKey:       accountKey,
		ModelID:                  modelID,
		WorkingDir:               run.location.Directory,
		OccurredAt:               occurredAt,
		UncachedInputTokens:      buckets.UncachedInput,
		CacheReadTokens:          buckets.CacheRead,
		CacheWriteTokens:         buckets.CacheWrite,
		NonReasoningOutputTokens: buckets.NonReasoningOutput,
		ReasoningTokens:          buckets.Reasoning,
		CostUSDMicros:            costMicros,
		CostSource:               costSource,
	})
}

func (run *openCodeRun) publishNativeUsage(raw json.RawMessage, model *openCodeModelRef) {
	if !providerkit.RawPresent(raw) || run.ctx.Err() != nil {
		return
	}
	counts, err := openCodeUsageCounts(raw)
	if err != nil {
		slog.Warn("OpenCode reported invalid token counts", "session_id", run.id, "error", err)
		return
	}
	usage := providerkit.ContextUsageMap(counts)
	run.mu.Lock()
	catalog := run.catalog
	if model == nil {
		if effective, err := catalog.effectiveModel(run.selectedModel, run.selectedAgentID); err == nil {
			model = &effective
		}
	}
	run.mu.Unlock()
	if model != nil {
		if info := catalog.findModel(openCodeModelKey(*model)); info != nil && info.Limit.Context > 0 {
			usage[contracts.ContextUsageFieldContextWindow] = info.Limit.Context
		}
	}
	run.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyContextUsage: usage})
}

func (run *openCodeRun) publishNativeTotalCost(raw json.RawMessage) {
	var data struct {
		Cost *float64 `json:"cost"`
	}
	if json.Unmarshal(raw, &data) != nil || data.Cost == nil || math.IsNaN(*data.Cost) || math.IsInf(*data.Cost, 0) || *data.Cost < 0 || run.ctx.Err() != nil {
		return
	}
	run.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyTotalCostUsd: *data.Cost})
}
