package cmd

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

type usageSessionRow struct {
	ID            string   `json:"id" table:"SESSION,short"`
	WorkerID      string   `json:"worker_id" table:"WORKER,short"`
	Provider      string   `json:"provider" table:"PROVIDER"`
	Model         string   `json:"model" table:"MODEL"`
	Efforts       []string `json:"efforts,omitempty" table:"EFFORT"`
	Title         string   `json:"title,omitempty" table:"TITLE"`
	Source        string   `json:"source" table:"SOURCE,dim"`
	Turns         int64    `json:"turns" table:"TURNS"`
	TotalTokens   int64    `json:"total_tokens" table:"TOKENS"`
	OverageTokens int64    `json:"overage_tokens,omitempty"`
	Cost          string   `json:"cost" table:"EST. COST"`
	CostUSDMicros int64    `json:"cost_usd_micros"`
	CostSource    string   `json:"cost_source,omitempty"`
	LastActive    string   `json:"last_active,omitempty" table:"LAST ACTIVE,dim"`
	FirstActive   string   `json:"first_active,omitempty"`
	AgentID       string   `json:"agent_id,omitempty"`
	Workspace     string   `json:"workspace,omitempty"`
	WorkingDir    string   `json:"working_dir,omitempty"`
	IsLiveTab     bool     `json:"is_live_tab,omitempty"`
	Subagents     int64    `json:"subagent_count,omitempty"`
	Credits       string   `json:"credits,omitempty"`
}

type usageSessionsResult struct {
	Sessions       []usageSessionRow    `json:"sessions"`
	WorkerWarnings []usageWorkerWarning `json:"worker_warnings,omitempty"`
}

func (r usageSessionsResult) QuietLines() []string {
	lines := make([]string, 0, len(r.Sessions))
	for _, s := range r.Sessions {
		lines = append(lines, s.ID)
	}
	return lines
}

type workerSessionsPayload struct {
	workerID string
	sessions []*leapmuxv1.UsageSessionSummary
}

func runUsageSessions(inv *cli.Invocation) (any, error) {
	filter, _, _, err := buildUsageFilter(inv)
	if err != nil {
		return nil, err
	}
	limit, err := inv.Command.Flags().GetInt("limit")
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > math.MaxInt32 {
		return nil, cli.Usagef("--limit must be between 1 and %d", math.MaxInt32)
	}
	search := strings.TrimSpace(stringFlag(inv, "search"))

	s, err := openUsageSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	plan, err := resolveUsageWorkers(s)
	if err != nil {
		return nil, err
	}

	req := &leapmuxv1.QueryUsageSessionsRequest{
		Filter:      filter,
		Limit:       int32(limit),
		SearchQuery: search,
	}
	rawResults := fanOutUsageWorkers(s.ctx, s.c, plan.workerIDs, func(callCtx context.Context, workerID string, w workerCall) (workerSessionsPayload, error) {
		var resp leapmuxv1.QueryUsageSessionsResponse
		if callErr := w.Call(callCtx, leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionsProcedure, req, &resp); callErr != nil {
			return workerSessionsPayload{}, callErr
		}
		return workerSessionsPayload{
			workerID: workerID,
			sessions: resp.GetSessions(),
		}, nil
	})

	payloads, warnings, err := collectUsageWorkerResults(plan, rawResults)
	if err != nil {
		return nil, err
	}

	out := mergeUsageSessions(payloads, limit, warnings)
	emitUsageWarnings(inv, warnings, len(payloads))
	return out, nil
}

type sessionDedupKey struct {
	provider  leapmuxv1.AgentProvider
	sessionID string
}

func mergeUsageSessions(payloads []workerSessionsPayload, limit int, warnings []usageWorkerWarning) usageSessionsResult {
	type entry struct {
		workerID string
		summary  *leapmuxv1.UsageSessionSummary
		lastAt   time.Time
	}
	byKey := map[sessionDedupKey]entry{}
	var unkeyed []entry

	for _, p := range payloads {
		for _, s := range p.sessions {
			e := entry{
				workerID: p.workerID,
				summary:  s,
				lastAt:   parseRFC3339Loose(s.GetLastOccurredAt()),
			}
			sid := strings.TrimSpace(s.GetAgentSessionId())
			if sid == "" {
				unkeyed = append(unkeyed, e)
				continue
			}
			k := sessionDedupKey{provider: s.GetAgentProvider(), sessionID: sid}
			cur, ok := byKey[k]
			if !ok || preferSessionEntry(e.summary, e.lastAt, cur.summary, cur.lastAt) {
				byKey[k] = e
			}
		}
	}

	merged := make([]entry, 0, len(byKey)+len(unkeyed))
	for _, e := range byKey {
		merged = append(merged, e)
	}
	merged = append(merged, unkeyed...)

	slices.SortFunc(merged, func(a, b entry) int {
		if a.lastAt.After(b.lastAt) {
			return -1
		}
		if b.lastAt.After(a.lastAt) {
			return 1
		}
		return cmp.Compare(a.summary.GetAgentSessionId(), b.summary.GetAgentSessionId())
	})
	if limit > 0 && len(merged) > limit {
		merged = merged[:limit]
	}

	rows := make([]usageSessionRow, 0, len(merged))
	for _, e := range merged {
		s := e.summary
		tok := s.GetTokens()
		total := tok.GetUncachedInputTokens() + tok.GetCacheReadTokens() + tok.GetCacheWriteTokens() +
			tok.GetNonReasoningOutputTokens() + tok.GetReasoningTokens()
		model := strings.TrimSpace(s.GetPrimaryModelId())
		if model == "" {
			model = "-"
		}
		source := usageSourceOriginLabel(s.GetSourceOrigin())
		if s.GetIsLiveTab() {
			source = "live"
		}
		rows = append(rows, usageSessionRow{
			ID:            s.GetAgentSessionId(),
			WorkerID:      e.workerID,
			Provider:      usageProviderLabel(s.GetAgentProvider()),
			Model:         model,
			Efforts:       s.GetPrimaryModelEfforts(),
			Title:         s.GetTitle(),
			Source:        source,
			Turns:         s.GetTurnCount(),
			TotalTokens:   total,
			OverageTokens: s.GetOverageTokens(),
			Cost:          formatSessionCost(s.GetCostUsdMicros(), s.GetCostSource(), total, s.GetCreditsAmountMicros()),
			CostUSDMicros: s.GetCostUsdMicros(),
			CostSource:    usageCostSourceLabel(s.GetCostSource()),
			LastActive:    s.GetLastOccurredAt(),
			FirstActive:   s.GetFirstOccurredAt(),
			AgentID:       s.GetAgentId(),
			Workspace:     s.GetWorkspaceHint(),
			WorkingDir:    s.GetWorkingDir(),
			IsLiveTab:     s.GetIsLiveTab(),
			Subagents:     s.GetSubagentCount(),
			Credits:       formatCreditsMicros(s.GetCreditsAmountMicros(), s.GetCreditsUnit()),
		})
	}
	return usageSessionsResult{
		Sessions:       rows,
		WorkerWarnings: warnings,
	}
}

func preferSessionEntry(candidate *leapmuxv1.UsageSessionSummary, candAt time.Time, current *leapmuxv1.UsageSessionSummary, curAt time.Time) bool {
	if candidate.GetIsLiveTab() != current.GetIsLiveTab() {
		return candidate.GetIsLiveTab()
	}
	if candidate.GetTurnCount() != current.GetTurnCount() {
		return candidate.GetTurnCount() > current.GetTurnCount()
	}
	return candAt.After(curAt)
}
