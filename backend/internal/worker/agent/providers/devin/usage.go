package devin

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	// devinBillingInfoMethod queries live billing/quota status from a running Devin process.
	devinBillingInfoMethod = "_cognition.ai/billingInformation"

	devinCreditsUnitACU = "ACU"
	devinUsageDBTimeout = 5 * time.Second
)

// handlePromptPrepared resets the per-prompt fallback flag when a new LeapMux
// prompt starts (Hooks.PromptPrepared). Autonomous turns (turnID != "") stay
// independent of this flag.
func (a *Agent) handlePromptPrepared() {
	a.stateMu.Lock()
	a.promptFallbackRecorded = false
	a.stateMu.Unlock()
}

// seedUsageWatermark seeds lastUsageNodeID from sessions.db for a resumed
// session before the first live turn runs, so historical rows are never
// replayed as LEAPMUX_LIVE.
func (a *Agent) seedUsageWatermark(sessionID string) {
	if sessionID == "" || a.storeQuery == nil {
		return
	}
	dbPath := devinStorePath(a.storeQuery())
	if dbPath == "" {
		return
	}
	if _, err := os.Stat(dbPath); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), devinUsageDBTimeout)
	defer cancel()
	db, err := sqlitedb.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return
	}
	defer func() { _ = db.Close() }()

	var maxNodeID int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(node_id), 0) FROM message_nodes WHERE session_id = ?`, sessionID).Scan(&maxNodeID); err != nil {
		return
	}
	a.stateMu.Lock()
	if maxNodeID > a.lastUsageNodeID {
		a.lastUsageNodeID = maxNodeID
	}
	a.stateMu.Unlock()
}

// recordAgentStoppedUsage triggers async sessions.db live capture on
// `_cognition.ai/agent_stopped` and stages a fallback UsageRecord from
// `params.stats` only for unit-test environments where sessions.db is absent.
// Autonomous turns (turnID != "") stay independent of promptFallbackRecorded.
func (a *Agent) recordAgentStoppedUsage(sessionID, turnID string, statsRaw json.RawMessage) {
	if sessionID == "" {
		return
	}
	fallbackKey := sessionID + ":" + turnID
	if turnID == "" {
		fallbackKey = sessionID + ":" + id.Generate()
	}
	rec, hasFallback := parseDevinUsageMetrics(
		statsRaw,
		fallbackKey,
		sessionID,
		"",
		"",
		a.CurrentModel(),
		a.WorkingDir(),
		a.Clock().Now().UTC(),
	)
	if hasFallback {
		a.stateMu.Lock()
		if turnID != "" {
			a.pendingUsageFallbacks = append(a.pendingUsageFallbacks, rec)
		} else if !a.promptFallbackRecorded {
			a.promptFallbackRecorded = true
			a.pendingUsageFallbacks = append(a.pendingUsageFallbacks, rec)
		}
		a.stateMu.Unlock()
	}
	a.scheduleUsageSync(sessionID)
}

// recordPromptEndedUsage runs inside Hooks.PromptEnded (under Base.sessionMu.RLock).
// It never holds stateMu across Base/Sink calls and never acquires sessionMu.Lock
// or opens SQLite synchronously; all sessions.db I/O runs asynchronously on usageWork.
func (a *Agent) recordPromptEndedUsage(sessionID string, outcome acp.PromptOutcome) {
	if sessionID == "" {
		return
	}
	usageRaw := extractDevinPromptResultUsage(outcome.Response)
	requestID := strings.TrimSpace(outcome.RequestID)
	if requestID == "" {
		requestID = id.Generate()
	}
	rec, hasFallback := parseDevinUsageMetrics(
		usageRaw,
		sessionID+":"+requestID,
		sessionID,
		"",
		"",
		a.CurrentModel(),
		a.WorkingDir(),
		a.Clock().Now().UTC(),
	)
	if hasFallback {
		a.stateMu.Lock()
		if !a.promptFallbackRecorded {
			a.promptFallbackRecorded = true
			a.pendingUsageFallbacks = append(a.pendingUsageFallbacks, rec)
		}
		a.stateMu.Unlock()
	}
	a.scheduleUsageSync(sessionID)
}

func (a *Agent) scheduleUsageSync(sessionID string) {
	if sessionID == "" {
		return
	}
	a.usageWork.Run(sessionID, func() {
		a.syncSessionUsage(sessionID)
	})
}

func (a *Agent) syncSessionUsage(sessionID string) {
	a.stateMu.Lock()
	afterNodeID := a.lastUsageNodeID
	gen := a.usageSessionGen
	a.stateMu.Unlock()

	var dbPath string
	if a.storeQuery != nil {
		dbPath = devinStorePath(a.storeQuery())
	}
	if dbPath != "" {
		if info, err := os.Stat(dbPath); err == nil && info.Mode().IsRegular() {
			records, maxNodeID, readErr := readDevinLiveSessionNodes(dbPath, sessionID, afterNodeID, a.CurrentModel(), a.WorkingDir())
			if readErr != nil {
				slog.Debug("devin live usage sessions.db read failed", "agent_id", a.AgentID(), "error", readErr)
				return
			}
			a.stateMu.Lock()
			if a.usageSessionGen == gen {
				// sessions.db is present and authoritative; discard fallback records.
				a.pendingUsageFallbacks = nil
				if maxNodeID > a.lastUsageNodeID {
					a.lastUsageNodeID = maxNodeID
				}
			}
			a.stateMu.Unlock()
			for _, rec := range records {
				a.Sink().RecordUsage(rec)
			}
			return
		}
	}

	// sessions.db is absent: drain queued fallback records from agent_stopped / session/prompt.
	a.stateMu.Lock()
	if a.usageSessionGen != gen {
		a.stateMu.Unlock()
		return
	}
	fallbacks := a.pendingUsageFallbacks
	a.pendingUsageFallbacks = nil
	a.stateMu.Unlock()
	for _, rec := range fallbacks {
		a.Sink().RecordUsage(rec)
	}
}

func extractDevinPromptResultUsage(response json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(response)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var env struct {
		Usage json.RawMessage `json:"usage"`
		Stats json.RawMessage `json:"stats"`
		Meta  json.RawMessage `json:"_meta"`
	}
	if json.Unmarshal(trimmed, &env) != nil {
		return nil
	}
	if u := bytes.TrimSpace(env.Usage); len(u) > 0 && u[0] == '{' {
		return u
	}
	if s := bytes.TrimSpace(env.Stats); len(s) > 0 && s[0] == '{' {
		return s
	}
	if metaRaw := bytes.TrimSpace(env.Meta); len(metaRaw) > 0 && metaRaw[0] == '{' {
		var meta struct {
			Usage json.RawMessage `json:"usage"`
		}
		if json.Unmarshal(metaRaw, &meta) == nil {
			if u := bytes.TrimSpace(meta.Usage); len(u) > 0 && u[0] == '{' {
				return u
			}
		}
	}
	return nil
}

type devinMetricsPayload struct {
	InputTokens               *int64 `json:"input_tokens"`
	InputTokensCamel          *int64 `json:"inputTokens"`
	PromptTokens              *int64 `json:"prompt_tokens"`
	PromptTokensCamel         *int64 `json:"promptTokens"`
	CacheReadInputTokens      *int64 `json:"cache_read_input_tokens"`
	CacheReadInputTokensCamel *int64 `json:"cacheReadInputTokens"`
	CacheReadTokens           *int64 `json:"cache_read_tokens"`
	CacheReadTokensCamel      *int64 `json:"cacheReadTokens"`
	CachedReadTokens          *int64 `json:"cachedReadTokens"`
	CacheCreationInputTokens  *int64 `json:"cache_creation_input_tokens"`
	CacheCreationInputCamel   *int64 `json:"cacheCreationInputTokens"`
	CacheWriteTokens          *int64 `json:"cache_write_tokens"`
	CacheWriteTokensCamel     *int64 `json:"cacheWriteTokens"`
	CachedWriteTokens         *int64 `json:"cachedWriteTokens"`
	OutputTokens              *int64 `json:"output_tokens"`
	OutputTokensCamel         *int64 `json:"outputTokens"`
	CompletionTokens          *int64 `json:"completion_tokens"`
	CompletionTokensCamel     *int64 `json:"completionTokens"`
	ReasoningTokens           *int64 `json:"reasoning_tokens"`
	ReasoningTokensCamel      *int64 `json:"reasoningTokens"`
	ThoughtTokens             *int64 `json:"thoughtTokens"`
	ThoughtTokensSnake        *int64 `json:"thought_tokens"`
	ThinkingTokens            *int64 `json:"thinking_tokens"`
	ThinkingTokensCamel       *int64 `json:"thinkingTokens"`

	ACUCost           *float64        `json:"acu_cost"`
	ACUCostCamel      *float64        `json:"acuCost"`
	ACUs              *float64        `json:"acus"`
	TotalACUCost      *float64        `json:"total_acu_cost"`
	TotalACUCostCamel *float64        `json:"totalAcuCost"`
	Credits           *float64        `json:"credits"`
	LatencyMS         *int64          `json:"latency_ms"`
	LatencyMSCamel    *int64          `json:"latencyMs"`
	TTFTMS            *int64          `json:"ttft_ms"`
	TTFTMSCamel       *int64          `json:"ttftMs"`
	Model             string          `json:"model"`
	ModelID           string          `json:"model_id"`
	ModelIDCamel      string          `json:"modelId"`
	ServingModel      string          `json:"serving_model_id"`
	ServingModelCamel string          `json:"servingModelId"`
	NestedMetrics     json.RawMessage `json:"metrics"`
	NestedUsage       json.RawMessage `json:"usage"`
}

func firstInt64(vals ...*int64) (int64, bool) {
	for _, v := range vals {
		if v != nil {
			return *v, true
		}
	}
	return 0, false
}

func firstFloat64(vals ...*float64) (float64, bool) {
	for _, v := range vals {
		if v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) {
			return *v, true
		}
	}
	return 0, false
}

func parseDevinUsageMetrics(
	raw json.RawMessage,
	dedupKey, sessionID, parentSessionID, subagentRole, defaultModel, workingDir string,
	occurredAt time.Time,
) (agent.UsageRecord, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return agent.UsageRecord{}, false
	}
	var p devinMetricsPayload
	if json.Unmarshal(trimmed, &p) != nil {
		return agent.UsageRecord{}, false
	}
	if nested := bytes.TrimSpace(p.NestedMetrics); len(nested) > 0 && nested[0] == '{' {
		if rec, ok := parseDevinUsageMetrics(nested, dedupKey, sessionID, parentSessionID, subagentRole, cmp.Or(p.Model, p.ModelID, p.ModelIDCamel, defaultModel), workingDir, occurredAt); ok {
			if rec.CreditsAmountMicros == 0 {
				if acu, has := firstFloat64(p.ACUCost, p.ACUCostCamel, p.ACUs, p.TotalACUCost, p.TotalACUCostCamel, p.Credits); has && acu > 0 {
					rec.CreditsAmountMicros = providerkit.FloatToMicros(acu)
					rec.CreditsUnit = devinCreditsUnitACU
					rec.CostSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY
				}
			}
			return rec, true
		}
	}
	if nested := bytes.TrimSpace(p.NestedUsage); len(nested) > 0 && nested[0] == '{' {
		if rec, ok := parseDevinUsageMetrics(nested, dedupKey, sessionID, parentSessionID, subagentRole, cmp.Or(p.Model, p.ModelID, p.ModelIDCamel, defaultModel), workingDir, occurredAt); ok {
			if rec.CreditsAmountMicros == 0 {
				if acu, has := firstFloat64(p.ACUCost, p.ACUCostCamel, p.ACUs, p.TotalACUCost, p.TotalACUCostCamel, p.Credits); has && acu > 0 {
					rec.CreditsAmountMicros = providerkit.FloatToMicros(acu)
					rec.CreditsUnit = devinCreditsUnitACU
					rec.CostSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY
				}
			}
			return rec, true
		}
	}

	cacheRead, _ := firstInt64(
		p.CacheReadInputTokens, p.CacheReadInputTokensCamel,
		p.CacheReadTokens, p.CacheReadTokensCamel, p.CachedReadTokens,
	)
	cacheWrite, _ := firstInt64(
		p.CacheCreationInputTokens, p.CacheCreationInputCamel,
		p.CacheWriteTokens, p.CacheWriteTokensCamel, p.CachedWriteTokens,
	)
	var uncachedInput int64
	if input, ok := firstInt64(p.InputTokens, p.InputTokensCamel); ok {
		uncachedInput = max(0, input)
	} else if prompt, ok := firstInt64(p.PromptTokens, p.PromptTokensCamel); ok {
		uncachedInput = providerkit.NormalizeCacheInclusiveInput(prompt, cacheRead, cacheWrite)
	}
	output, _ := firstInt64(p.OutputTokens, p.OutputTokensCamel, p.CompletionTokens, p.CompletionTokensCamel)
	reasoning, _ := firstInt64(p.ReasoningTokens, p.ReasoningTokensCamel, p.ThoughtTokens, p.ThoughtTokensSnake, p.ThinkingTokens, p.ThinkingTokensCamel)
	latencyMS, _ := firstInt64(p.LatencyMS, p.LatencyMSCamel)
	ttftMS, _ := firstInt64(p.TTFTMS, p.TTFTMSCamel)

	var creditsMicros int64
	var creditsUnit string
	costSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	if acu, ok := firstFloat64(p.ACUCost, p.ACUCostCamel, p.ACUs, p.TotalACUCost, p.TotalACUCostCamel, p.Credits); ok && acu > 0 {
		creditsMicros = providerkit.FloatToMicros(acu)
		creditsUnit = devinCreditsUnitACU
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY
	}

	modelID := cmp.Or(strings.TrimSpace(p.Model), strings.TrimSpace(p.ModelID), strings.TrimSpace(p.ModelIDCamel), strings.TrimSpace(defaultModel))
	servingModel := cmp.Or(strings.TrimSpace(p.ServingModel), strings.TrimSpace(p.ServingModelCamel))
	rec := agent.UsageRecord{
		DedupKey:                 dedupKey,
		AgentSessionID:           sessionID,
		ParentSessionID:          parentSessionID,
		SubagentRole:             subagentRole,
		ModelID:                  modelID,
		ServingModelID:           servingModel,
		WorkingDir:               workingDir,
		OccurredAt:               occurredAt,
		UncachedInputTokens:      uncachedInput,
		CacheReadTokens:          max(0, cacheRead),
		CacheWriteTokens:         max(0, cacheWrite),
		NonReasoningOutputTokens: max(0, output),
		ReasoningTokens:          max(0, reasoning),
		CostSource:               costSource,
		CreditsAmountMicros:      creditsMicros,
		CreditsUnit:              creditsUnit,
		LatencyMS:                max(0, latencyMS),
		TTFTMS:                   max(0, ttftMS),
	}
	if rec.TotalTokens() == 0 && rec.CreditsAmountMicros == 0 {
		return agent.UsageRecord{}, false
	}
	return rec, true
}

type devinSessionSchemaCols struct {
	hasTotalACUCost  bool
	hasSubagentHeads bool
	hasHeadNodeID    bool
}

func inspectDevinSessionsSchema(ctx context.Context, db *sql.DB) devinSessionSchemaCols {
	cols, err := sqlitedb.TableColumns(ctx, db, "sessions")
	if err != nil {
		return devinSessionSchemaCols{}
	}
	return devinSessionSchemaCols{
		hasTotalACUCost:  cols["total_acu_cost"],
		hasSubagentHeads: cols["subagent_heads"],
		hasHeadNodeID:    cols["head_node_id"],
	}
}

type devinSessionInfoRow struct {
	id            string
	workingDir    string
	model         string
	lastActivity  time.Time
	totalACUCost  float64
	subagentHeads string
	headNodeID    int64
}

type devinSubagentOwner struct {
	subagentID string
	role       string
}

type devinSubagentHeadSpec struct {
	subagentID string
	headNodeID int64
	role       string
}

func parseDevinSubagentHeads(raw string) []devinSubagentHeadSpec {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var out []devinSubagentHeadSpec
	if trimmed[0] == '{' {
		var m map[string]json.RawMessage
		if json.Unmarshal([]byte(trimmed), &m) != nil {
			return nil
		}
		for _, subID := range slices.Sorted(func(yield func(string) bool) {
			for k := range m {
				if !yield(k) {
					return
				}
			}
		}) {
			val := bytes.TrimSpace(m[subID])
			if len(val) == 0 {
				continue
			}
			var num int64
			if json.Unmarshal(val, &num) == nil && num > 0 {
				out = append(out, devinSubagentHeadSpec{subagentID: subID, headNodeID: num, role: "subagent"})
				continue
			}
			var obj struct {
				NodeID     int64  `json:"node_id"`
				NodeIDCam  int64  `json:"nodeId"`
				HeadNodeID int64  `json:"head_node_id"`
				HeadCam    int64  `json:"headNodeId"`
				Role       string `json:"role"`
				Type       string `json:"type"`
				AgentType  string `json:"agent_type"`
				Name       string `json:"name"`
			}
			if json.Unmarshal(val, &obj) == nil {
				nid := cmp.Or(obj.HeadNodeID, obj.HeadCam, obj.NodeID, obj.NodeIDCam)
				if nid > 0 {
					out = append(out, devinSubagentHeadSpec{
						subagentID: subID,
						headNodeID: nid,
						role:       cmp.Or(strings.TrimSpace(obj.Role), strings.TrimSpace(obj.AgentType), strings.TrimSpace(obj.Type), strings.TrimSpace(obj.Name), "subagent"),
					})
				}
			}
		}
		return out
	}
	if trimmed[0] == '[' {
		var arr []struct {
			ID         string `json:"id"`
			SubagentID string `json:"subagent_id"`
			AgentID    string `json:"agent_id"`
			NodeID     int64  `json:"node_id"`
			HeadNodeID int64  `json:"head_node_id"`
			Role       string `json:"role"`
			Type       string `json:"type"`
		}
		if json.Unmarshal([]byte(trimmed), &arr) == nil {
			for i, item := range arr {
				nid := cmp.Or(item.HeadNodeID, item.NodeID)
				if nid <= 0 {
					continue
				}
				subID := cmp.Or(strings.TrimSpace(item.SubagentID), strings.TrimSpace(item.AgentID), strings.TrimSpace(item.ID), fmt.Sprintf("subagent-%d", i+1))
				out = append(out, devinSubagentHeadSpec{
					subagentID: subID,
					headNodeID: nid,
					role:       cmp.Or(strings.TrimSpace(item.Role), strings.TrimSpace(item.Type), "subagent"),
				})
			}
		}
	}
	return out
}

// resolveDevinSubagentOwners builds a node_id -> subagent owner map for one
// session by walking parent_node_id links from sessions.subagent_heads while
// keeping nodes on the root spine owned by the root session. It fails when it
// cannot read every link: a missing link moves a node to another owner, and the
// caller records each node once.
func resolveDevinSubagentOwners(ctx context.Context, db *sql.DB, sess devinSessionInfoRow) (map[int64]devinSubagentOwner, error) {
	specs := parseDevinSubagentHeads(sess.subagentHeads)
	if len(specs) == 0 {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT node_id, parent_node_id FROM message_nodes WHERE session_id = ?`, sess.id)
	if err != nil {
		return nil, fmt.Errorf("read the parent links of the Devin nodes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	parentOf := make(map[int64]int64)
	hasChild := make(map[int64]bool)
	var allNodes []int64
	for rows.Next() {
		var nodeID int64
		var parentID sql.NullInt64
		if err := rows.Scan(&nodeID, &parentID); err != nil {
			continue
		}
		allNodes = append(allNodes, nodeID)
		if parentID.Valid && parentID.Int64 > 0 {
			parentOf[nodeID] = parentID.Int64
			hasChild[parentID.Int64] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the parent links of the Devin nodes: %w", err)
	}

	subHeads := make(map[int64]bool, len(specs))
	for _, s := range specs {
		subHeads[s.headNodeID] = true
	}

	// Mark root spine nodes so subagent chains that fork off a root node stop
	// at the fork point.
	rootSpine := make(map[int64]bool)
	markRootAncestors := func(start int64) {
		cur := start
		for cur > 0 && !rootSpine[cur] {
			rootSpine[cur] = true
			cur = parentOf[cur]
		}
	}
	if sess.headNodeID > 0 {
		markRootAncestors(sess.headNodeID)
	} else {
		for _, nodeID := range allNodes {
			if !hasChild[nodeID] && !subHeads[nodeID] {
				markRootAncestors(nodeID)
			}
		}
	}

	owners := make(map[int64]devinSubagentOwner)
	for _, s := range specs {
		cur := s.headNodeID
		visited := make(map[int64]bool)
		for cur > 0 && !visited[cur] && !rootSpine[cur] {
			visited[cur] = true
			owners[cur] = devinSubagentOwner{subagentID: s.subagentID, role: s.role}
			cur = parentOf[cur]
		}
	}
	return owners, nil
}

func loadDevinSessionInfo(ctx context.Context, db *sql.DB, cols devinSessionSchemaCols, sessionID string) devinSessionInfoRow {
	selectCols := `id, COALESCE(working_directory, ''), COALESCE(model, ''), COALESCE(last_activity_at, 0)`
	if cols.hasTotalACUCost {
		selectCols += `, COALESCE(total_acu_cost, 0)`
	}
	if cols.hasSubagentHeads {
		selectCols += `, COALESCE(subagent_heads, '')`
	}
	if cols.hasHeadNodeID {
		selectCols += `, COALESCE(head_node_id, 0)`
	}
	query := `SELECT ` + selectCols + ` FROM sessions WHERE id = ?`
	var (
		row        devinSessionInfoRow
		lastActive int64
	)
	dest := []any{&row.id, &row.workingDir, &row.model, &lastActive}
	if cols.hasTotalACUCost {
		dest = append(dest, &row.totalACUCost)
	}
	if cols.hasSubagentHeads {
		dest = append(dest, &row.subagentHeads)
	}
	if cols.hasHeadNodeID {
		dest = append(dest, &row.headNodeID)
	}
	if err := db.QueryRowContext(ctx, query, sessionID).Scan(dest...); err != nil {
		return devinSessionInfoRow{id: sessionID}
	}
	if lastActive > 0 {
		row.lastActivity = time.Unix(lastActive, 0).UTC()
	}
	return row
}

func parseDevinMessageNode(
	sessionID string,
	nodeID int64,
	createdAt int64,
	metadataRaw string,
	chatMessageRaw string,
	sess devinSessionInfoRow,
	subagentOwners map[int64]devinSubagentOwner,
	fallbackModel string,
	fallbackWorkingDir string,
) (agent.UsageRecord, bool) {
	trimmed := bytes.TrimSpace([]byte(metadataRaw))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return agent.UsageRecord{}, false
	}
	var meta struct {
		Model        string          `json:"model"`
		ModelID      string          `json:"model_id"`
		ModelIDCam   string          `json:"modelId"`
		AgentID      string          `json:"agent_id"`
		AgentIDCam   string          `json:"agentId"`
		SubagentID   string          `json:"subagent_id"`
		SubagentCam  string          `json:"subagentId"`
		SubagentRole string          `json:"subagent_role"`
		SubRoleCam   string          `json:"subagentRole"`
		Metrics      json.RawMessage `json:"metrics"`
		Usage        json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(trimmed, &meta) != nil {
		return agent.UsageRecord{}, false
	}

	var chatModel string
	if cm := bytes.TrimSpace([]byte(chatMessageRaw)); len(cm) > 0 && cm[0] == '{' {
		var msg struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(cm, &msg) == nil {
			chatModel = strings.TrimSpace(msg.Model)
		}
	}

	agentSessionID := sessionID
	var parentSessionID, subagentRole string
	explicitSubID := cmp.Or(strings.TrimSpace(meta.SubagentID), strings.TrimSpace(meta.SubagentCam), strings.TrimSpace(meta.AgentID), strings.TrimSpace(meta.AgentIDCam))
	if explicitSubID != "" && explicitSubID != devinRootAgentID {
		parentSessionID = sessionID
		agentSessionID = sessionID + ":" + explicitSubID
		subagentRole = cmp.Or(strings.TrimSpace(meta.SubagentRole), strings.TrimSpace(meta.SubRoleCam), "subagent")
	} else if owner, ok := subagentOwners[nodeID]; ok {
		parentSessionID = sessionID
		agentSessionID = sessionID + ":" + owner.subagentID
		subagentRole = cmp.Or(strings.TrimSpace(meta.SubagentRole), strings.TrimSpace(meta.SubRoleCam), owner.role, "subagent")
	}

	modelID := cmp.Or(
		strings.TrimSpace(meta.Model),
		strings.TrimSpace(meta.ModelID),
		strings.TrimSpace(meta.ModelIDCam),
		chatModel,
		strings.TrimSpace(sess.model),
		strings.TrimSpace(fallbackModel),
	)
	workingDir := cmp.Or(strings.TrimSpace(sess.workingDir), strings.TrimSpace(fallbackWorkingDir))
	occurredAt := time.Now().UTC()
	if createdAt > 0 {
		if createdAt > 1e12 {
			occurredAt = time.UnixMilli(createdAt).UTC()
		} else {
			occurredAt = time.Unix(createdAt, 0).UTC()
		}
	}

	// Canonical dedup_key shared between live capture and ScanUsageHistory.
	dedupKey := sessionID + ":" + strconv.FormatInt(nodeID, 10)
	return parseDevinUsageMetrics(
		trimmed,
		dedupKey,
		agentSessionID,
		parentSessionID,
		subagentRole,
		modelID,
		workingDir,
		occurredAt,
	)
}

func readDevinLiveSessionNodes(
	dbPath, sessionID string,
	afterNodeID int64,
	fallbackModel, fallbackWorkingDir string,
) ([]agent.UsageRecord, int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), devinUsageDBTimeout)
	defer cancel()
	db, err := sqlitedb.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return nil, afterNodeID, err
	}
	defer func() { _ = db.Close() }()

	cols := inspectDevinSessionsSchema(ctx, db)
	sess := loadDevinSessionInfo(ctx, db, cols, sessionID)
	subagentOwners, err := resolveDevinSubagentOwners(ctx, db, sess)
	if err != nil {
		return nil, afterNodeID, err
	}

	rows, err := db.QueryContext(ctx, `
SELECT node_id, COALESCE(created_at, 0), COALESCE(metadata, ''), COALESCE(chat_message, '')
FROM message_nodes
WHERE session_id = ? AND node_id > ?
ORDER BY node_id ASC`, sessionID, afterNodeID)
	if err != nil {
		return nil, afterNodeID, err
	}
	defer func() { _ = rows.Close() }()

	var (
		records   []agent.UsageRecord
		maxNodeID = afterNodeID
	)
	for rows.Next() {
		var (
			nodeID      int64
			createdAt   int64
			metadata    string
			chatMessage string
		)
		if err := rows.Scan(&nodeID, &createdAt, &metadata, &chatMessage); err != nil {
			continue
		}
		rec, ok := parseDevinMessageNode(sessionID, nodeID, createdAt, metadata, chatMessage, sess, subagentOwners, fallbackModel, fallbackWorkingDir)
		if !ok {
			continue
		}
		records = append(records, rec)
		if nodeID > maxNodeID {
			maxNodeID = nodeID
		}
	}
	return records, maxNodeID, rows.Err()
}

// ScanUsageHistory incrementally scans `<data>/devin/cli/sessions.db`
// (`message_nodes.metadata.metrics`, `total_acu_cost`, `subagent_heads`) via
// sqlitedb.OpenReadOnly, using canonical dedup_key = session_id + ":" + node_id.
func (devinProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	sq := q.StoredSessionQuery()
	var accountIdentityKey string
	if quota, found := readDevinQuota(devinCacheDir(sq)); found {
		if acct := quota.accountInfo(); acct != nil {
			accountIdentityKey = acct.IdentityKey
			if emitAccount != nil {
				if err := emitAccount(*acct); err != nil {
					return agent.UsageScanResult{}, err
				}
			}
		}
	}

	dbPath := devinStorePath(sq)
	if dbPath == "" {
		return agent.UsageScanResult{}, nil
	}
	info, err := os.Stat(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return agent.UsageScanResult{}, nil
		}
		return agent.UsageScanResult{}, err
	}
	if !info.Mode().IsRegular() {
		return agent.UsageScanResult{}, nil
	}

	cursor := q.Cursors[dbPath]
	lastRowID := max(0, cursor.LastRowID)

	db, err := sqlitedb.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return agent.UsageScanResult{}, err
	}
	defer func() { _ = db.Close() }()

	if tableMax, maxErr := sqlitedb.MaxRowID(ctx, db, "message_nodes", "row_id"); maxErr == nil && tableMax < lastRowID {
		lastRowID = 0
	}

	cols := inspectDevinSessionsSchema(ctx, db)

	// OpenReadOnly caps the pool at MaxOpenConns(1), so drain and close the
	// message_nodes cursor completely before issuing session/subagent queries.
	type rawNodeRow struct {
		rowID       int64
		sessionID   string
		nodeID      int64
		createdAt   int64
		metadata    string
		chatMessage string
	}
	var rawNodes []rawNodeRow
	maxRowID := lastRowID
	if err := func() error {
		rows, err := db.QueryContext(ctx, `
SELECT row_id, session_id, node_id, COALESCE(created_at, 0), COALESCE(metadata, ''), COALESCE(chat_message, '')
FROM message_nodes
WHERE row_id > ?
ORDER BY row_id ASC`, lastRowID)
		if err != nil {
			return fmt.Errorf("query devin message_nodes for usage scan: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var n rawNodeRow
			if err := rows.Scan(&n.rowID, &n.sessionID, &n.nodeID, &n.createdAt, &n.metadata, &n.chatMessage); err != nil {
				continue
			}
			if n.rowID > maxRowID {
				maxRowID = n.rowID
			}
			if n.sessionID == "" {
				continue
			}
			rawNodes = append(rawNodes, n)
		}
		return rows.Err()
	}(); err != nil {
		return agent.UsageScanResult{}, err
	}

	sessionCache := make(map[string]devinSessionInfoRow)
	subagentCache := make(map[string]map[int64]devinSubagentOwner)
	getSession := func(sessionID string) (devinSessionInfoRow, map[int64]devinSubagentOwner, error) {
		if s, ok := sessionCache[sessionID]; ok {
			return s, subagentCache[sessionID], nil
		}
		s := loadDevinSessionInfo(ctx, db, cols, sessionID)
		owners, err := resolveDevinSubagentOwners(ctx, db, s)
		if err != nil {
			return devinSessionInfoRow{}, nil, err
		}
		sessionCache[sessionID] = s
		subagentCache[sessionID] = owners
		return s, owners, nil
	}

	type pendingBatch struct {
		records  []agent.UsageRecord
		hasACU   bool
		sessInfo devinSessionInfoRow
	}
	batches := make(map[string]*pendingBatch)
	var sessionOrder []string

	for _, n := range rawNodes {
		if ctx.Err() != nil {
			return agent.UsageScanResult{}, ctx.Err()
		}
		sess, owners, err := getSession(n.sessionID)
		if err != nil {
			return agent.UsageScanResult{}, err
		}
		rec, ok := parseDevinMessageNode(n.sessionID, n.nodeID, n.createdAt, n.metadata, n.chatMessage, sess, owners, "", accountIdentityKey)
		if !ok {
			continue
		}
		b := batches[n.sessionID]
		if b == nil {
			b = &pendingBatch{sessInfo: sess}
			batches[n.sessionID] = b
			sessionOrder = append(sessionOrder, n.sessionID)
		}
		if rec.CreditsAmountMicros > 0 {
			b.hasACU = true
		}
		b.records = append(b.records, rec)
	}

	emittedSessions := make(map[string]bool, len(sessionOrder))
	for _, sessionID := range sessionOrder {
		b := batches[sessionID]
		emittedSessions[sessionID] = true
		for _, rec := range b.records {
			if err := emit(rec); err != nil {
				return agent.UsageScanResult{}, err
			}
		}
		// If the session carries cumulative total_acu_cost but individual
		// message_nodes had no per-node acu_cost, emit a stable monotonic
		// session_acu record so incremental scans update totals instead of
		// re-attributing cumulative ACU onto every new batch.
		if !b.hasACU && b.sessInfo.totalACUCost > 0 && len(b.records) > 0 {
			hasEarlierACU := false
			if lastRowID > 0 {
				var dummy int
				qErr := db.QueryRowContext(ctx,
					`SELECT 1 FROM message_nodes WHERE session_id = ? AND row_id <= ? AND (metadata LIKE '%acu_cost%' OR metadata LIKE '%acuCost%' OR metadata LIKE '%"acus"%') LIMIT 1`,
					sessionID, lastRowID,
				).Scan(&dummy)
				hasEarlierACU = qErr == nil
			}
			if !hasEarlierACU {
				lastRoot := b.records[len(b.records)-1]
				for i := len(b.records) - 1; i >= 0; i-- {
					if b.records[i].ParentSessionID == "" {
						lastRoot = b.records[i]
						break
					}
				}
				if err := emit(agent.UsageRecord{
					DedupKey:            sessionID + ":session_acu",
					AgentSessionID:      sessionID,
					AccountIdentityKey:  accountIdentityKey,
					ModelID:             lastRoot.ModelID,
					WorkingDir:          lastRoot.WorkingDir,
					OccurredAt:          lastRoot.OccurredAt,
					CostSource:          leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY,
					CreditsAmountMicros: providerkit.FloatToMicros(b.sessInfo.totalACUCost),
					CreditsUnit:         devinCreditsUnitACU,
					UpdateIfHigher:      true,
				}); err != nil {
					return agent.UsageScanResult{}, err
				}
			}
		}
	}

	// On initial scan, also emit session-level total_acu_cost for sessions that
	// have total_acu_cost > 0 but no metric-bearing message_nodes rows.
	if cols.hasTotalACUCost && lastRowID == 0 {
		sRows, err := db.QueryContext(ctx, `
SELECT id, COALESCE(working_directory, ''), COALESCE(model, ''), COALESCE(last_activity_at, 0), COALESCE(total_acu_cost, 0)
FROM sessions
WHERE COALESCE(total_acu_cost, 0) > 0
ORDER BY last_activity_at ASC`)
		if err != nil {
			return agent.UsageScanResult{}, fmt.Errorf("query devin sessions for usage scan: %w", err)
		}
		defer func() { _ = sRows.Close() }()
		for sRows.Next() {
			if ctx.Err() != nil {
				return agent.UsageScanResult{}, ctx.Err()
			}
			var (
				sid, workDir, model string
				lastActive          int64
				totalACU            float64
			)
			if err := sRows.Scan(&sid, &workDir, &model, &lastActive, &totalACU); err != nil {
				continue
			}
			if sid == "" || emittedSessions[sid] || totalACU <= 0 || math.IsNaN(totalACU) || math.IsInf(totalACU, 0) {
				continue
			}
			occurredAt := q.Now()
			if lastActive > 0 {
				occurredAt = time.Unix(lastActive, 0).UTC()
			}
			if err := emit(agent.UsageRecord{
				DedupKey:            sid + ":session_acu",
				AgentSessionID:      sid,
				AccountIdentityKey:  accountIdentityKey,
				ModelID:             strings.TrimSpace(model),
				WorkingDir:          strings.TrimSpace(workDir),
				OccurredAt:          occurredAt,
				CostSource:          leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY,
				CreditsAmountMicros: providerkit.FloatToMicros(totalACU),
				CreditsUnit:         devinCreditsUnitACU,
				UpdateIfHigher:      true,
			}); err != nil {
				return agent.UsageScanResult{}, err
			}
		}
		if err := sRows.Err(); err != nil {
			return agent.UsageScanResult{}, fmt.Errorf("iterate devin sessions for usage scan: %w", err)
		}
	}

	updated := agent.UsageScanCursor{
		SourcePath:  dbPath,
		LastRowID:   maxRowID,
		FileMtimeNS: info.ModTime().UnixNano(),
	}
	if updated == cursor {
		return agent.UsageScanResult{}, nil
	}
	return agent.UsageScanResult{UpdatedCursors: []agent.UsageScanCursor{updated}}, nil
}

// RefreshUsageQuota implements agent.LiveQuotaRefresher by calling Devin's
// `_cognition.ai/billingInformation` RPC and falling back to the cached
// `user_status.<hash>.bin` file when the method is unsupported.
func (a *Agent) RefreshUsageQuota(ctx context.Context) (agent.UsageQuotaPollResult, error) {
	raw, err := a.SendRequestContext(ctx, devinBillingInfoMethod, json.RawMessage(`{}`), a.APITimeout())
	if err != nil {
		if providerkit.HasJSONRPCErrorCode(err, -32601) && a.storeQuery != nil {
			if quota, found := readDevinQuota(devinCacheDir(a.storeQuery())); found {
				return agent.UsageQuotaPollResult{
					Account:   quota.accountInfo(),
					Snapshots: quota.usageObservations(),
				}, nil
			}
		}
		return agent.UsageQuotaPollResult{DisableStatelessFallback: true}, err
	}
	return parseDevinBillingInfo(raw, a.Clock().Now().UTC())
}

// PollUsageQuota implements agent.Provider.PollUsageQuota by reading Devin's
// cached `user_status.<hash>.bin` state (tagged DISK_CACHE).
func (devinProvider) PollUsageQuota(_ context.Context, q agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
	quota, found := readDevinQuota(devinCacheDir(q))
	if !found {
		return agent.UsageQuotaPollResult{}, nil
	}
	return agent.UsageQuotaPollResult{
		Account:   quota.accountInfo(),
		Snapshots: quota.usageObservations(),
	}, nil
}

func parseDevinBillingInfo(raw []byte, observedAt time.Time) (agent.UsageQuotaPollResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return agent.UsageQuotaPollResult{}, nil
	}
	var info struct {
		OrgID           string   `json:"orgId"`
		OrgIDSnake      string   `json:"org_id"`
		TeamID          string   `json:"teamId"`
		TeamIDSnake     string   `json:"team_id"`
		OrgName         string   `json:"orgName"`
		OrgNameSnake    string   `json:"org_name"`
		Email           string   `json:"email"`
		PlanName        string   `json:"planName"`
		PlanNameSnake   string   `json:"plan_name"`
		PlanTier        string   `json:"planTier"`
		PlanTierSnake   string   `json:"plan_tier"`
		ACUUsed         *float64 `json:"acuUsed"`
		ACUUsedSnake    *float64 `json:"acu_used"`
		ACULimit        *float64 `json:"acuLimit"`
		ACULimitSnake   *float64 `json:"acu_limit"`
		ACURemaining    *float64 `json:"acuRemaining"`
		ACURemainingSnk *float64 `json:"acu_remaining"`
		USDUsed         *float64 `json:"usdUsed"`
		USDUsedSnake    *float64 `json:"usd_used"`
		USDLimit        *float64 `json:"usdLimit"`
		USDLimitSnake   *float64 `json:"usd_limit"`
		IsUsingOverage  bool     `json:"isUsingOverage"`
		OverageSnake    bool     `json:"is_using_overage"`
		CycleResetAt    string   `json:"cycleResetAt"`
		CycleResetSnk   string   `json:"cycle_reset_at"`
		DailyRemaining  *int64   `json:"dailyRemaining"`
		DailyRemSnake   *int64   `json:"daily_remaining"`
		DailyResetUnix  int64    `json:"dailyResetUnix"`
		DailyResetSnk   int64    `json:"daily_reset_unix"`
		WeeklyRemaining *int64   `json:"weeklyRemaining"`
		WeeklyRemSnake  *int64   `json:"weekly_remaining"`
		WeeklyResetUnix int64    `json:"weeklyResetUnix"`
		WeeklyResetSnk  int64    `json:"weekly_reset_unix"`
	}
	if err := json.Unmarshal(trimmed, &info); err != nil {
		return agent.UsageQuotaPollResult{}, fmt.Errorf("decode Devin billing information: %w", err)
	}

	orgID := strings.TrimSpace(cmp.Or(info.OrgID, info.OrgIDSnake))
	teamID := strings.TrimSpace(cmp.Or(info.TeamID, info.TeamIDSnake))
	orgName := strings.TrimSpace(cmp.Or(info.OrgName, info.OrgNameSnake, orgID, teamID))
	planTier := strings.TrimSpace(cmp.Or(info.PlanTier, info.PlanTierSnake, info.PlanName, info.PlanNameSnake))
	emailHash := providerkit.HashEmailForIdentity(info.Email)
	emailRedacted := providerkit.RedactEmail(info.Email)
	overage := info.IsUsingOverage || info.OverageSnake

	var result agent.UsageQuotaPollResult
	var identityKey string
	switch {
	case orgID != "" && teamID != "":
		identityKey = "devin:org:" + orgID + ":team:" + teamID
	case orgID != "":
		identityKey = "devin:org:" + orgID
	case emailHash != "":
		identityKey = "devin:" + emailHash
	case teamID != "":
		identityKey = "devin:team:" + teamID
	case planTier != "":
		identityKey = "devin:default"
	}
	if identityKey != "" {
		result.Account = &agent.UsageAccountInfo{
			IdentityKey:   identityKey,
			DisplayLabel:  cmp.Or(emailRedacted, orgName, planTier, "Devin"),
			EmailRedacted: emailRedacted,
			PlanTier:      planTier,
			OrgName:       orgName,
		}
	}

	var cycleReset *time.Time
	if s := strings.TrimSpace(cmp.Or(info.CycleResetAt, info.CycleResetSnk)); s != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			u := t.UTC()
			cycleReset = &u
		}
	}

	provenance := leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC
	acuUsed, hasACUUsed := firstFloat64(info.ACUUsed, info.ACUUsedSnake)
	acuLimit, hasACULimit := firstFloat64(info.ACULimit, info.ACULimitSnake)
	acuRem, hasACURem := firstFloat64(info.ACURemaining, info.ACURemainingSnk)
	if !hasACULimit && hasACUUsed && hasACURem {
		acuLimit = acuUsed + acuRem
		hasACULimit = true
	}
	if !hasACUUsed && hasACULimit && hasACURem {
		acuUsed = max(0, acuLimit-acuRem)
		hasACUUsed = true
	}
	if hasACUUsed || hasACULimit || hasACURem {
		var remMicrosPtr *int64
		if hasACURem {
			v := providerkit.FloatToMicros(acuRem)
			remMicrosPtr = &v
		}
		obs := agent.UsageQuotaObservation{
			BucketKey:             "acu",
			PrimitiveKind:         leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
			Label:                 "ACU Credits",
			AmountUsedMicros:      providerkit.FloatToMicros(acuUsed),
			AmountLimitMicros:     providerkit.FloatToMicros(acuLimit),
			AmountRemainingMicros: remMicrosPtr,
			AmountCurrency:        devinCreditsUnitACU,
			ResetsAt:              cycleReset,
			IsUsingOverage:        overage,
			SourceProvenance:      provenance,
			ObservedAt:            observedAt,
		}
		if obs.AmountLimitMicros > 0 {
			util := float64(obs.AmountUsedMicros) / float64(obs.AmountLimitMicros)
			obs.Utilization = &util
			obs.Status = devinQuotaStatusForUtilization(util)
		} else if remMicrosPtr != nil && *remMicrosPtr == 0 {
			obs.Status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
		} else {
			obs.Status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
		}
		result.Snapshots = append(result.Snapshots, obs)
	}

	usdUsed, hasUSDUsed := firstFloat64(info.USDUsed, info.USDUsedSnake)
	usdLimit, hasUSDLimit := firstFloat64(info.USDLimit, info.USDLimitSnake)
	if hasUSDUsed || hasUSDLimit {
		obs := agent.UsageQuotaObservation{
			BucketKey:         "usd_credits",
			PrimitiveKind:     leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
			Label:             "USD Credits",
			AmountUsedMicros:  providerkit.FloatToMicros(usdUsed),
			AmountLimitMicros: providerkit.FloatToMicros(usdLimit),
			AmountCurrency:    "USD",
			ResetsAt:          cycleReset,
			IsUsingOverage:    overage,
			SourceProvenance:  provenance,
			ObservedAt:        observedAt,
		}
		if obs.AmountLimitMicros > 0 {
			util := float64(obs.AmountUsedMicros) / float64(obs.AmountLimitMicros)
			obs.Utilization = &util
			obs.Status = devinQuotaStatusForUtilization(util)
		} else {
			obs.Status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
		}
		result.Snapshots = append(result.Snapshots, obs)
	}

	addWindow := func(bucketKey, rateType, label string, rem *int64, resetUnix, durationSecs int64) {
		if rem == nil || resetUnix <= 0 || *rem < 0 || *rem > 100 {
			return
		}
		util := float64(100-*rem) / 100
		resetsAt := time.Unix(resetUnix, 0).UTC()
		result.Snapshots = append(result.Snapshots, agent.UsageQuotaObservation{
			BucketKey:          bucketKey,
			PrimitiveKind:      leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
			Label:              label,
			RateLimitType:      rateType,
			Utilization:        &util,
			Status:             devinQuotaStatusForUtilization(util),
			ResetsAt:           &resetsAt,
			IsUsingOverage:     overage,
			SourceProvenance:   provenance,
			WindowDurationSecs: durationSecs,
			ObservedAt:         observedAt,
		})
	}
	dailyRem := info.DailyRemaining
	if dailyRem == nil {
		dailyRem = info.DailyRemSnake
	}
	weeklyRem := info.WeeklyRemaining
	if weeklyRem == nil {
		weeklyRem = info.WeeklyRemSnake
	}
	addWindow(devinQuotaDaily, devinQuotaDaily, "Daily Quota", dailyRem, cmp.Or(info.DailyResetUnix, info.DailyResetSnk), int64((24 * time.Hour).Seconds()))
	addWindow(contracts.RateLimitTypeSevenDay, contracts.RateLimitTypeSevenDay, "Weekly Quota", weeklyRem, cmp.Or(info.WeeklyResetUnix, info.WeeklyResetSnk), int64((7 * 24 * time.Hour).Seconds()))

	return result, nil
}
