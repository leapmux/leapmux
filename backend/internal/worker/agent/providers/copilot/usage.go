package copilot

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
	"go.yaml.in/yaml/v4"
)

const (
	// copilotCreditsUnitAIC is the native AI Credits unit reported by GitHub Copilot
	// (1e9 nano-AIU = 1 AIC = 1_000_000 micro-AIC).
	copilotCreditsUnitAIC = "AIC"

	// copilotSessionStoreDBFile is Copilot's cross-session SQLite index under COPILOT_HOME.
	copilotSessionStoreDBFile = "session-store.db"

	// copilotSessionEventsFile is the per-session JSONL event log under session-state/<id>/.
	copilotSessionEventsFile = "events.jsonl"

	// copilotEventSessionUsageRecord is the persisted per-turn usage event written
	// into session-state/<id>/events.jsonl by Copilot CLI.
	copilotEventSessionUsageRecord = "session.usage_record"
)

var _ agent.LiveQuotaRefresher = (*Agent)(nil)

// copilotNanoAiu decodes a non-negative integer count of nano-AIU whether the
// runtime serialized it as an integer or as a floating-point number (as Copilot
// does in session.usage_checkpoint).
type copilotNanoAiu struct {
	value int64
}

func (n *copilotNanoAiu) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if i, err := strconv.ParseInt(string(trimmed), 10, 64); err == nil {
		n.value = i
		return nil
	}
	f, err := strconv.ParseFloat(string(trimmed), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Errorf("invalid nano-AIU value: %s", string(trimmed))
	}
	if f >= float64(math.MaxInt64) {
		n.value = math.MaxInt64
		return nil
	}
	n.value = int64(math.Round(f))
	return nil
}

func (a *Agent) currentAccountIdentityKey() string {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.accountIdentityKey
}

func (a *Agent) setAccountIdentityKey(key string) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	a.stateMu.Lock()
	a.accountIdentityKey = key
	a.stateMu.Unlock()
}

type copilotUsageAccounting struct {
	SourceSessionID string `json:"sourceSessionId"`
	Sequence        *int64 `json:"sequence"`
	UsageID         string `json:"usageId"`
}

type copilotUsagePayload struct {
	Model              string                  `json:"model"`
	CopilotUsageModel  string                  `json:"copilotUsageModel"`
	InputTokens        *int64                  `json:"inputTokens"`
	OutputTokens       *int64                  `json:"outputTokens"`
	CacheReadTokens    *int64                  `json:"cacheReadTokens"`
	CacheWriteTokens   *int64                  `json:"cacheWriteTokens"`
	ReasoningTokens    *int64                  `json:"reasoningTokens"`
	Duration           *float64                `json:"duration"`
	DurationMs         *float64                `json:"durationMs"`
	TimeToFirstTokenMs *float64                `json:"timeToFirstTokenMs"`
	OutputTtftMs       *float64                `json:"outputTtftMs"`
	TotalNanoAiu       *copilotNanoAiu         `json:"totalNanoAiu"`
	Accounting         *copilotUsageAccounting `json:"accounting"`
	Timestamp          string                  `json:"timestamp"`
	CopilotUsage       *struct {
		TotalNanoAiu *copilotNanoAiu `json:"totalNanoAiu"`
		Model        string          `json:"model"`
		TokenDetails []struct {
			Model string `json:"model"`
		} `json:"tokenDetails"`
	} `json:"copilotUsage"`
}

func nonNegInt64Ptr(v *int64) int64 {
	if v == nil || *v <= 0 {
		return 0
	}
	return *v
}

func nonNegMillisPtr(v *float64) int64 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) || *v <= 0 {
		return 0
	}
	return int64(math.Round(*v))
}

func copilotCreditsFromNanoAiu(nanoAiu int64) (int64, string, leapmuxv1.UsageCostSource) {
	if nanoAiu <= 0 {
		return 0, "", leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	}
	micros := nanoAiu / 1000
	if micros <= 0 {
		return 0, "", leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	}
	return micros, copilotCreditsUnitAIC, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY
}

func copilotPayloadNanoAiu(p copilotUsagePayload) int64 {
	if p.TotalNanoAiu != nil && p.TotalNanoAiu.value > 0 {
		return p.TotalNanoAiu.value
	}
	if p.CopilotUsage != nil && p.CopilotUsage.TotalNanoAiu != nil && p.CopilotUsage.TotalNanoAiu.value > 0 {
		return p.CopilotUsage.TotalNanoAiu.value
	}
	return 0
}

func copilotPayloadServingModel(p copilotUsagePayload) string {
	if trimmed := strings.TrimSpace(p.CopilotUsageModel); trimmed != "" {
		return trimmed
	}
	if p.CopilotUsage != nil {
		if trimmed := strings.TrimSpace(p.CopilotUsage.Model); trimmed != "" {
			return trimmed
		}
		for _, detail := range p.CopilotUsage.TokenDetails {
			if trimmed := strings.TrimSpace(detail.Model); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func parseCopilotTimestamp(raw string) time.Time {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}
	}
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return ts.UTC()
	}
	if ts, err := time.Parse("2006-01-02 15:04:05", trimmed); err == nil {
		return ts.UTC()
	}
	return time.Time{}
}

func buildCopilotUsageRecord(
	p copilotUsagePayload,
	sessionID string,
	agentID string,
	subagentRole string,
	workingDir string,
	accountIdentityKey string,
	eventID string,
	eventTimestamp string,
	fallbackSeq func() uint64,
) (agent.UsageRecord, bool) {
	input := nonNegInt64Ptr(p.InputTokens)
	output := nonNegInt64Ptr(p.OutputTokens)
	cacheRead := nonNegInt64Ptr(p.CacheReadTokens)
	cacheWrite := nonNegInt64Ptr(p.CacheWriteTokens)
	reasoning := nonNegInt64Ptr(p.ReasoningTokens)
	nanoAiu := copilotPayloadNanoAiu(p)

	if input == 0 && output == 0 && cacheRead == 0 && cacheWrite == 0 && reasoning == 0 && nanoAiu <= 0 {
		return agent.UsageRecord{}, false
	}

	uncachedInput := providerkit.NormalizeCacheInclusiveInput(input, cacheRead, cacheWrite)
	nonReasoningOutput := providerkit.NormalizeReasoningInclusiveOutput(output, reasoning)
	creditsMicros, creditsUnit, costSource := copilotCreditsFromNanoAiu(nanoAiu)

	var dedupKey string
	if p.Accounting != nil && p.Accounting.Sequence != nil && *p.Accounting.Sequence > 0 {
		srcSession := sessionstore.FirstNonBlank(p.Accounting.SourceSessionID, sessionID)
		if srcSession != "" {
			dedupKey = fmt.Sprintf("%s:%d", srcSession, *p.Accounting.Sequence)
		}
	}
	if dedupKey == "" {
		dedupKey = strings.TrimSpace(eventID)
	}
	if dedupKey == "" && fallbackSeq != nil {
		prefix := sessionstore.FirstNonBlank(sessionID, agentID, "copilot")
		dedupKey = fmt.Sprintf("%s:%d", prefix, fallbackSeq())
	}
	if dedupKey == "" {
		return agent.UsageRecord{}, false
	}

	agentSessionID := strings.TrimSpace(sessionID)
	var parentSessionID string
	if trimmedAgent := strings.TrimSpace(agentID); trimmedAgent != "" {
		parentSessionID = agentSessionID
		agentSessionID = trimmedAgent
	}

	latencyMS := nonNegMillisPtr(p.Duration)
	if latencyMS == 0 {
		latencyMS = nonNegMillisPtr(p.DurationMs)
	}
	ttftMS := nonNegMillisPtr(p.TimeToFirstTokenMs)
	if ttftMS == 0 {
		ttftMS = nonNegMillisPtr(p.OutputTtftMs)
	}

	occurredAt := parseCopilotTimestamp(sessionstore.FirstNonBlank(p.Timestamp, eventTimestamp))
	model := strings.TrimSpace(p.Model)
	servingModel := copilotPayloadServingModel(p)
	if servingModel == model {
		servingModel = ""
	}

	return agent.UsageRecord{
		DedupKey:                 dedupKey,
		AgentSessionID:           agentSessionID,
		ParentSessionID:          parentSessionID,
		SubagentRole:             strings.TrimSpace(subagentRole),
		AccountIdentityKey:       strings.TrimSpace(accountIdentityKey),
		ModelID:                  model,
		ServingModelID:           servingModel,
		WorkingDir:               strings.TrimSpace(workingDir),
		OccurredAt:               occurredAt,
		UncachedInputTokens:      uncachedInput,
		CacheReadTokens:          cacheRead,
		CacheWriteTokens:         cacheWrite,
		NonReasoningOutputTokens: nonReasoningOutput,
		ReasoningTokens:          reasoning,
		CostSource:               costSource,
		CreditsAmountMicros:      creditsMicros,
		CreditsUnit:              creditsUnit,
		LatencyMS:                latencyMS,
		TTFTMS:                   ttftMS,
	}, true
}

// reportNativeUsage extracts durable 5-bucket tokens and AI Credits from one
// assistant.usage event for either the root session or a subagent.
// The caller holds outputMu.
func (a *Agent) reportNativeUsage(sink agent.ProviderServices, child *copilotNativeChild, event copilotEvent) {
	var payload copilotUsagePayload
	if json.Unmarshal(event.Data, &payload) != nil {
		return
	}
	var role string
	if child != nil {
		role = child.role
	}
	rec, ok := buildCopilotUsageRecord(
		payload,
		a.currentNativeSessionID(),
		event.AgentID,
		role,
		a.opts.WorkingDir,
		a.currentAccountIdentityKey(),
		event.ID,
		event.Timestamp,
		func() uint64 {
			a.usageSeq++
			return a.usageSeq
		},
	)
	if !ok {
		return
	}
	sink.RecordUsage(rec)
}

func normalizeGitHubHost(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "github.com"
	}
	if strings.Contains(trimmed, "://") {
		if parsed, err := url.Parse(trimmed); err == nil && parsed.Host != "" {
			trimmed = parsed.Host
		}
	}
	trimmed = strings.TrimRight(trimmed, "/")
	if trimmed == "" {
		return "github.com"
	}
	return strings.ToLower(trimmed)
}

// parseCopilotGitHubAuthStatus decodes the response of session.gitHubAuth.getStatus
// into canonical non-secret account metadata.
func parseCopilotGitHubAuthStatus(raw json.RawMessage) *agent.UsageAccountInfo {
	var status struct {
		IsAuthenticated     *bool  `json:"isAuthenticated"`
		Authenticated       *bool  `json:"authenticated"`
		AuthType            string `json:"authType"`
		AuthTypeSnake       string `json:"auth_type"`
		Host                string `json:"host"`
		Login               string `json:"login"`
		Username            string `json:"username"`
		User                string `json:"user"`
		Email               string `json:"email"`
		CopilotPlan         string `json:"copilotPlan"`
		CopilotPlanSnake    string `json:"copilot_plan"`
		Plan                string `json:"plan"`
		PlanTier            string `json:"planTier"`
		Organization        string `json:"organization"`
		OrgName             string `json:"orgName"`
		TokenBasedBilling   *bool  `json:"token_based_billing"`
		TokenBasedBillingCC *bool  `json:"tokenBasedBilling"`
		Account             *struct {
			Host                string `json:"host"`
			Login               string `json:"login"`
			Username            string `json:"username"`
			Email               string `json:"email"`
			CopilotPlan         string `json:"copilotPlan"`
			CopilotPlanSnake    string `json:"copilot_plan"`
			Plan                string `json:"plan"`
			Organization        string `json:"organization"`
			OrgName             string `json:"orgName"`
			AuthType            string `json:"authType"`
			TokenBasedBilling   *bool  `json:"token_based_billing"`
			TokenBasedBillingCC *bool  `json:"tokenBasedBilling"`
		} `json:"account"`
	}
	if json.Unmarshal(raw, &status) != nil {
		return nil
	}
	if status.IsAuthenticated != nil && !*status.IsAuthenticated {
		return nil
	}
	if status.Authenticated != nil && !*status.Authenticated {
		return nil
	}

	var nestedHost, nestedLogin, nestedEmail, nestedPlan, nestedOrg, nestedAuthType string
	var nestedTokenBilling *bool
	if status.Account != nil {
		nestedHost = status.Account.Host
		nestedLogin = sessionstore.FirstNonBlank(status.Account.Login, status.Account.Username)
		nestedEmail = status.Account.Email
		nestedPlan = sessionstore.FirstNonBlank(status.Account.CopilotPlan, status.Account.CopilotPlanSnake, status.Account.Plan)
		nestedOrg = sessionstore.FirstNonBlank(status.Account.Organization, status.Account.OrgName)
		nestedAuthType = status.Account.AuthType
		if status.Account.TokenBasedBilling != nil {
			nestedTokenBilling = status.Account.TokenBasedBilling
		} else {
			nestedTokenBilling = status.Account.TokenBasedBillingCC
		}
	}

	login := sessionstore.FirstNonBlank(status.Login, status.Username, status.User, nestedLogin)
	if login == "" {
		return nil
	}
	host := normalizeGitHubHost(sessionstore.FirstNonBlank(status.Host, nestedHost))
	identityKey := fmt.Sprintf("copilot:gh:%s:%s", host, strings.ToLower(login))
	displayLabel := login
	if host != "github.com" {
		displayLabel = login + "@" + host
	}

	planTier := sessionstore.FirstNonBlank(status.CopilotPlan, status.CopilotPlanSnake, status.Plan, status.PlanTier, nestedPlan)
	orgName := sessionstore.FirstNonBlank(status.Organization, status.OrgName, nestedOrg)
	email := sessionstore.FirstNonBlank(status.Email, nestedEmail)
	authMode := sessionstore.FirstNonBlank(status.AuthType, status.AuthTypeSnake, nestedAuthType)

	tokenBasedBilling := false
	switch {
	case status.TokenBasedBilling != nil:
		tokenBasedBilling = *status.TokenBasedBilling
	case status.TokenBasedBillingCC != nil:
		tokenBasedBilling = *status.TokenBasedBillingCC
	case nestedTokenBilling != nil:
		tokenBasedBilling = *nestedTokenBilling
	}
	if tokenBasedBilling {
		authMode = "token_based_billing"
	}

	return &agent.UsageAccountInfo{
		IdentityKey:   identityKey,
		DisplayLabel:  displayLabel,
		EmailRedacted: providerkit.RedactEmail(email),
		PlanTier:      planTier,
		AuthMode:      authMode,
		OrgName:       orgName,
	}
}

// RefreshUsageQuota queries live GitHub Copilot account and quota state over
// the active native JSON-RPC connection.
func (a *Agent) RefreshUsageQuota(ctx context.Context) (agent.UsageQuotaPollResult, error) {
	a.sessionMu.RLock()
	defer a.sessionMu.RUnlock()
	if a.IsStopped() {
		return agent.UsageQuotaPollResult{}, fmt.Errorf("the Copilot process is stopped")
	}
	sessionID := a.currentNativeSessionID()
	if sessionID == "" {
		return agent.UsageQuotaPollResult{}, fmt.Errorf("the Copilot session is unavailable")
	}
	timeout := a.APITimeout()
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	var result agent.UsageQuotaPollResult
	now := time.Now().UTC()

	var (
		quotaErr error
		authErr  error
		authAcct *agent.UsageAccountInfo
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		quotaRaw, err := a.requestSessionContext(ctx, sessionID, "quota.refresh", nil, timeout)
		if err == nil {
			result.Snapshots = parseCopilotQuotaObservations(quotaRaw, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)
		} else {
			quotaErr = err
		}
		if len(result.Snapshots) == 0 && ctx.Err() == nil {
			getRaw, getErr := a.requestSessionContext(ctx, sessionID, "quota.get", nil, timeout)
			if getErr == nil {
				quotaErr = nil
				result.Snapshots = parseCopilotQuotaObservations(getRaw, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, now)
			} else if quotaErr == nil {
				quotaErr = getErr
			}
		}
	}()
	go func() {
		defer wg.Done()
		if ctx.Err() != nil {
			return
		}
		authRaw, err := a.requestSessionContext(ctx, sessionID, "gitHubAuth.getStatus", nil, timeout)
		if err != nil {
			authErr = err
		} else if acct := parseCopilotGitHubAuthStatus(authRaw); acct != nil {
			a.setAccountIdentityKey(acct.IdentityKey)
			authAcct = acct
		}
	}()
	wg.Wait()
	result.Account = authAcct

	if ctx.Err() != nil {
		return agent.UsageQuotaPollResult{}, ctx.Err()
	}
	if quotaErr != nil && result.Account == nil && len(result.Snapshots) == 0 {
		if authErr != nil {
			return agent.UsageQuotaPollResult{}, errors.Join(quotaErr, authErr)
		}
		return agent.UsageQuotaPollResult{}, quotaErr
	}
	if quotaErr != nil {
		slog.Debug("Copilot quota RPC failed while auth status succeeded", "agent_id", a.AgentID(), "error", quotaErr)
	}
	if authErr != nil {
		slog.Debug("Copilot gitHubAuth.getStatus RPC failed", "agent_id", a.AgentID(), "error", authErr)
	}
	return result, nil
}

// ScanUsageHistory incrementally reads GitHub Copilot's ~/.copilot/session-store.db
// (assistant_usage_events by last_rowid) and ~/.copilot/session-state/<id>/events.jsonl
// (per-turn usage_record events and, when no per-turn rows exist, only the latest
// usage_checkpoint), deduplicated by (sourceSessionId, sequence).
func (copilotProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	_ func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	if ctx.Err() != nil {
		return agent.UsageScanResult{}, ctx.Err()
	}
	home := copilotHome(q.StoredSessionQuery())
	if home == "" {
		return agent.UsageScanResult{}, nil
	}

	var updatedCursors []agent.UsageScanCursor
	seenKeys := make(map[string]struct{})
	emitOnce := func(rec agent.UsageRecord) error {
		if rec.DedupKey == "" {
			return nil
		}
		if !rec.UpdateIfHigher {
			if _, dup := seenKeys[rec.DedupKey]; dup {
				return nil
			}
		}
		if err := emit(rec); err != nil {
			return err
		}
		seenKeys[rec.DedupKey] = struct{}{}
		return nil
	}

	stateDir := filepath.Join(home, copilotSessionStateDirName)
	dbSessions, dbCursor, err := scanCopilotSessionStoreDB(ctx, filepath.Join(home, copilotSessionStoreDBFile), stateDir, q.Cursors, emitOnce)
	if err != nil {
		return agent.UsageScanResult{UpdatedCursors: updatedCursors}, err
	}
	if dbCursor != nil {
		updatedCursors = append(updatedCursors, *dbCursor)
	}

	fileCursors, err := scanCopilotSessionStateEvents(ctx, stateDir, dbSessions, q.Cursors, emitOnce)
	if err != nil {
		return agent.UsageScanResult{UpdatedCursors: append(updatedCursors, fileCursors...)}, err
	}
	updatedCursors = append(updatedCursors, fileCursors...)

	return agent.UsageScanResult{UpdatedCursors: updatedCursors}, nil
}

func scanCopilotSessionStoreDB(
	ctx context.Context,
	dbPath string,
	stateDir string,
	cursors map[string]agent.UsageScanCursor,
	emit func(agent.UsageRecord) error,
) (map[string]struct{}, *agent.UsageScanCursor, error) {
	dbSessions := make(map[string]struct{})
	info, err := os.Stat(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return dbSessions, nil, nil
		}
		return dbSessions, nil, err
	}
	if info.IsDir() {
		return dbSessions, nil, nil
	}

	db, err := sqlitedb.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return dbSessions, nil, err
	}
	defer func() { _ = db.Close() }()

	exists, err := sqlitedb.TableExists(ctx, db, "assistant_usage_events")
	if err != nil || !exists {
		return dbSessions, nil, err
	}
	cols, err := sqlitedb.TableColumns(ctx, db, "assistant_usage_events")
	if err != nil {
		return dbSessions, nil, err
	}
	if !cols["session_id"] {
		return dbSessions, nil, nil
	}

	// Track every session that has per-turn rows in assistant_usage_events so
	// events.jsonl checkpoints never double-count turns even on incremental runs.
	sessRows, err := db.QueryContext(ctx, `SELECT DISTINCT session_id FROM assistant_usage_events WHERE session_id IS NOT NULL AND session_id != ''`)
	if err != nil {
		return dbSessions, nil, err
	}
	for sessRows.Next() {
		var sid string
		if scanErr := sessRows.Scan(&sid); scanErr == nil && sid != "" {
			dbSessions[sid] = struct{}{}
		}
	}
	if err := sessRows.Err(); err != nil {
		_ = sessRows.Close()
		return dbSessions, nil, err
	}
	_ = sessRows.Close()

	prev := cursors[dbPath]
	lastRowID := prev.LastRowID

	var maxRowID int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(rowid), 0) FROM assistant_usage_events`).Scan(&maxRowID); err != nil {
		return dbSessions, nil, err
	}
	reset := false
	if maxRowID < lastRowID {
		lastRowID = 0
		reset = true
	}
	if maxRowID == lastRowID && !reset && prev.SourcePath == dbPath {
		return dbSessions, nil, nil
	}

	colOrEmpty := func(name string) string {
		if cols[name] {
			return "COALESCE(" + name + ", '')"
		}
		return "''"
	}
	colOrZero := func(name string) string {
		if cols[name] {
			return "COALESCE(" + name + ", 0)"
		}
		return "0"
	}

	hasSessionsCwd := false
	if ok, tblErr := sqlitedb.TableExists(ctx, db, "sessions"); tblErr == nil && ok {
		if sCols, colErr := sqlitedb.TableColumns(ctx, db, "sessions"); colErr == nil && sCols["id"] && sCols["cwd"] {
			hasSessionsCwd = true
		}
	}

	orderCol := "rowid"
	if cols["id"] {
		orderCol = "id"
	}

	joinClause := ""
	cwdExpr := "''"
	if hasSessionsCwd {
		joinClause = "LEFT JOIN sessions s ON s.id = n.session_id"
		cwdExpr = "COALESCE(s.cwd, '')"
	}

	query := fmt.Sprintf(`
		WITH numbered AS (
			SELECT
				rowid AS row_id,
				session_id,
				%s AS source_session_id,
				%s AS explicit_sequence,
				%s AS agent_id,
				%s AS model,
				%s AS copilot_usage_model,
				%s AS input_tokens,
				%s AS output_tokens,
				%s AS cache_read_tokens,
				%s AS cache_write_tokens,
				%s AS reasoning_tokens,
				%s AS total_nano_aiu,
				%s AS duration_ms,
				%s AS time_to_first_token_ms,
				%s AS output_ttft_ms,
				%s AS created_at,
				ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY %s ASC) AS row_seq
			FROM assistant_usage_events
		)
		SELECT
			n.row_id,
			n.session_id,
			n.source_session_id,
			n.explicit_sequence,
			n.agent_id,
			n.model,
			n.copilot_usage_model,
			n.input_tokens,
			n.output_tokens,
			n.cache_read_tokens,
			n.cache_write_tokens,
			n.reasoning_tokens,
			n.total_nano_aiu,
			n.duration_ms,
			n.time_to_first_token_ms,
			n.output_ttft_ms,
			n.created_at,
			n.row_seq,
			%s AS cwd
		FROM numbered n
		%s
		WHERE n.row_id > ?
		ORDER BY n.row_id ASC`,
		colOrEmpty("source_session_id"),
		colOrZero("sequence"),
		colOrEmpty("agent_id"),
		colOrEmpty("model"),
		colOrEmpty("copilot_usage_model"),
		colOrZero("input_tokens"),
		colOrZero("output_tokens"),
		colOrZero("cache_read_tokens"),
		colOrZero("cache_write_tokens"),
		colOrZero("reasoning_tokens"),
		colOrZero("total_nano_aiu"),
		colOrZero("duration_ms"),
		colOrZero("time_to_first_token_ms"),
		colOrZero("output_ttft_ms"),
		colOrEmpty("created_at"),
		orderCol,
		cwdExpr,
		joinClause,
	)

	rows, err := db.QueryContext(ctx, query, lastRowID)
	if err != nil {
		return dbSessions, nil, err
	}
	defer func() { _ = rows.Close() }()

	workspaceCwdCache := make(map[string]string)
	newLastRowID := lastRowID
	for rows.Next() {
		if ctx.Err() != nil {
			return dbSessions, nil, ctx.Err()
		}
		var (
			rowID             int64
			sessionID         string
			sourceSessionID   string
			explicitSequence  int64
			agentID           string
			model             string
			copilotUsageModel string
			inputTokens       int64
			outputTokens      int64
			cacheReadTokens   int64
			cacheWriteTokens  int64
			reasoningTokens   int64
			totalNanoAiu      float64
			durationMS        float64
			ttftMS            float64
			outputTTFTMS      float64
			createdAt         string
			rowSeq            int64
			cwd               string
		)
		if err := rows.Scan(
			&rowID,
			&sessionID,
			&sourceSessionID,
			&explicitSequence,
			&agentID,
			&model,
			&copilotUsageModel,
			&inputTokens,
			&outputTokens,
			&cacheReadTokens,
			&cacheWriteTokens,
			&reasoningTokens,
			&totalNanoAiu,
			&durationMS,
			&ttftMS,
			&outputTTFTMS,
			&createdAt,
			&rowSeq,
			&cwd,
		); err != nil {
			return dbSessions, nil, err
		}

		sessionID = strings.TrimSpace(sessionID)
		if sessionID == "" {
			newLastRowID = rowID
			continue
		}
		sourceSession := sessionstore.FirstNonBlank(sourceSessionID, sessionID)
		seq := explicitSequence
		if seq <= 0 {
			seq = rowSeq
		}
		if seq <= 0 {
			seq = rowID
		}

		var nanoAiu int64
		if !math.IsNaN(totalNanoAiu) && !math.IsInf(totalNanoAiu, 0) && totalNanoAiu > 0 {
			nanoAiu = int64(math.Round(totalNanoAiu))
		}
		if inputTokens <= 0 && outputTokens <= 0 && cacheReadTokens <= 0 && cacheWriteTokens <= 0 && reasoningTokens <= 0 && nanoAiu <= 0 {
			newLastRowID = rowID
			continue
		}

		cwd = strings.TrimSpace(cwd)
		if cwd == "" && stateDir != "" {
			if cached, ok := workspaceCwdCache[sessionID]; ok {
				cwd = cached
			} else {
				_, wsCwd := readCopilotWorkspaceMeta(filepath.Join(stateDir, sessionID))
				workspaceCwdCache[sessionID] = wsCwd
				cwd = wsCwd
			}
		}

		uncachedInput := providerkit.NormalizeCacheInclusiveInput(max(0, inputTokens), max(0, cacheReadTokens), max(0, cacheWriteTokens))
		nonReasoningOutput := providerkit.NormalizeReasoningInclusiveOutput(max(0, outputTokens), max(0, reasoningTokens))
		creditsMicros, creditsUnit, costSource := copilotCreditsFromNanoAiu(nanoAiu)

		agentSessionID := sessionID
		var parentSessionID string
		if trimmedAgent := strings.TrimSpace(agentID); trimmedAgent != "" {
			parentSessionID = sessionID
			agentSessionID = trimmedAgent
		}

		ttft := ttftMS
		if ttft <= 0 {
			ttft = outputTTFTMS
		}
		model = strings.TrimSpace(model)
		servingModel := strings.TrimSpace(copilotUsageModel)
		if servingModel == model {
			servingModel = ""
		}

		rec := agent.UsageRecord{
			DedupKey:                 fmt.Sprintf("%s:%d", sourceSession, seq),
			AgentSessionID:           agentSessionID,
			ParentSessionID:          parentSessionID,
			ModelID:                  model,
			ServingModelID:           servingModel,
			WorkingDir:               cwd,
			OccurredAt:               parseCopilotTimestamp(createdAt),
			UncachedInputTokens:      uncachedInput,
			CacheReadTokens:          max(0, cacheReadTokens),
			CacheWriteTokens:         max(0, cacheWriteTokens),
			NonReasoningOutputTokens: nonReasoningOutput,
			ReasoningTokens:          max(0, reasoningTokens),
			CostSource:               costSource,
			CreditsAmountMicros:      creditsMicros,
			CreditsUnit:              creditsUnit,
			LatencyMS:                nonNegMillisPtr(&durationMS),
			TTFTMS:                   nonNegMillisPtr(&ttft),
		}
		if err := emit(rec); err != nil {
			var cursor *agent.UsageScanCursor
			if newLastRowID > lastRowID || reset {
				cursor = &agent.UsageScanCursor{
					SourcePath:  dbPath,
					FileMtimeNS: info.ModTime().UnixNano(),
					LastRowID:   newLastRowID,
				}
			}
			return dbSessions, cursor, err
		}
		newLastRowID = rowID
	}
	if err := rows.Err(); err != nil {
		return dbSessions, nil, err
	}

	if newLastRowID != prev.LastRowID || reset || prev.SourcePath != dbPath {
		return dbSessions, &agent.UsageScanCursor{
			SourcePath:  dbPath,
			FileMtimeNS: info.ModTime().UnixNano(),
			LastRowID:   newLastRowID,
		}, nil
	}
	return dbSessions, nil, nil
}

func readCopilotWorkspaceMeta(sessionDir string) (id, cwd string) {
	var ws copilotWorkspace
	path := filepath.Join(sessionDir, copilotWorkspaceFileName)
	if err := sessionstore.ReadSidecarFile(path, sessionstore.MaxSidecarBytes, func(data []byte) error {
		return yaml.Unmarshal(data, &ws)
	}); err != nil {
		return "", ""
	}
	return strings.TrimSpace(ws.ID), strings.TrimSpace(ws.Cwd)
}

type copilotJSONLEvent struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	AgentID   string          `json:"agentId"`
	Timestamp string          `json:"timestamp"`
	Data      json.RawMessage `json:"data"`
}

func scanCopilotSessionStateEvents(
	ctx context.Context,
	stateDir string,
	dbSessions map[string]struct{},
	cursors map[string]agent.UsageScanCursor,
	emit func(agent.UsageRecord) error,
) ([]agent.UsageScanCursor, error) {
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	dirNames := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			dirNames = append(dirNames, entry.Name())
		}
	}
	sort.Strings(dirNames)

	var updatedCursors []agent.UsageScanCursor
	for _, dirName := range dirNames {
		if ctx.Err() != nil {
			return updatedCursors, ctx.Err()
		}
		sessionDir := filepath.Join(stateDir, dirName)
		eventsPath := filepath.Join(sessionDir, copilotSessionEventsFile)
		cursor, err := scanCopilotEventsFile(ctx, eventsPath, sessionDir, dirName, dbSessions, cursors[eventsPath], emit)
		if err != nil {
			return updatedCursors, err
		}
		if cursor != nil {
			updatedCursors = append(updatedCursors, *cursor)
		}
	}
	return updatedCursors, nil
}

func scanCopilotEventsFile(
	ctx context.Context,
	eventsPath string,
	sessionDir string,
	dirName string,
	dbSessions map[string]struct{},
	prev agent.UsageScanCursor,
	emit func(agent.UsageRecord) error,
) (*agent.UsageScanCursor, error) {
	info, err := os.Stat(eventsPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if info.IsDir() || info.Size() == 0 {
		return nil, nil
	}

	mtimeNS := info.ModTime().UnixNano()
	if prev.SourcePath == eventsPath &&
		prev.FileMtimeNS == mtimeNS &&
		prev.ByteOffset == info.Size() &&
		prev.GuardHash != "" {
		return nil, nil
	}

	guardHash, err := providerkit.FileGuardHash(eventsPath)
	if err != nil {
		return nil, err
	}
	if prev.SourcePath == eventsPath &&
		prev.FileMtimeNS == mtimeNS &&
		prev.ByteOffset == info.Size() &&
		prev.GuardHash == guardHash {
		return nil, nil
	}

	wsID, cwd := readCopilotWorkspaceMeta(sessionDir)
	sessionID := sessionstore.FirstNonBlank(wsID, dirName)
	_, hasDBRows := dbSessions[sessionID]
	if !hasDBRows && dirName != sessionID {
		_, hasDBRows = dbSessions[dirName]
	}

	startOffset := int64(0)
	hasPerTurn := false
	if prev.SourcePath == eventsPath && prev.ByteOffset > 0 && prev.ByteOffset <= info.Size() && prev.GuardHash != "" {
		if providerkit.FileGuardMatches(eventsPath, prev.ByteOffset, prev.GuardHash, guardHash) {
			startOffset = prev.ByteOffset
			hasPerTurn = prev.LastRowID > 0
		}
	}

	file, _, err := regularfile.Open(eventsPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	if startOffset > 0 {
		if _, err := file.Seek(startOffset, io.SeekStart); err != nil {
			return nil, err
		}
	}

	reader := bufio.NewReader(file)
	offset := startOffset
	var latestCheckpoint *copilotJSONLEvent

	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lineOffset := offset
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			hasNewline := line[len(line)-1] == '\n'
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				offset += int64(len(line))
			} else {
				var ev copilotJSONLEvent
				unmarshalErr := json.Unmarshal(trimmed, &ev)
				if unmarshalErr != nil {
					if !hasNewline && errors.Is(readErr, io.EOF) {
						// Partial trailing line from a live writer; leave offset before it.
						break
					}
					offset += int64(len(line))
				} else {
					offset += int64(len(line))
					switch ev.Type {
					case copilotEventSessionUsageRecord, contracts.CopilotEventAssistantUsage:
						payload, ok := decodeCopilotJSONLUsagePayload(ev.Data)
						if ok {
							rec, valid := buildCopilotUsageRecord(
								payload,
								sessionID,
								ev.AgentID,
								"",
								cwd,
								"",
								ev.ID,
								ev.Timestamp,
								func() uint64 {
									// Anchor fallback sequence on byte offset so incremental
									// resumes never collide with keys from earlier scans.
									return uint64(lineOffset) + 1
								},
							)
							if valid {
								hasPerTurn = true
								if rec.OccurredAt.IsZero() {
									rec.OccurredAt = info.ModTime().UTC()
								}
								if err := emit(rec); err != nil {
									return nil, err
								}
							}
						}
					case contracts.CopilotEventSessionUsageCheckpoint:
						evCopy := ev
						latestCheckpoint = &evCopy
					}
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}

	if !hasDBRows && !hasPerTurn && latestCheckpoint != nil {
		for _, rec := range copilotCheckpointRecords(*latestCheckpoint, sessionID, cwd, info.ModTime().UTC()) {
			if err := emit(rec); err != nil {
				return nil, err
			}
		}
	}

	var perTurnFlag int64
	if hasPerTurn {
		perTurnFlag = 1
	}
	finalHash := guardHash
	if offset < info.Size() {
		if h, hErr := providerkit.FileGuardHashPrefix(eventsPath, offset); hErr == nil {
			finalHash = h
		}
	}
	return &agent.UsageScanCursor{
		SourcePath:  eventsPath,
		ByteOffset:  offset,
		FileMtimeNS: mtimeNS,
		GuardHash:   finalHash,
		LastRowID:   perTurnFlag,
	}, nil
}

func decodeCopilotJSONLUsagePayload(data json.RawMessage) (copilotUsagePayload, bool) {
	var wrapper struct {
		Usage json.RawMessage `json:"usage"`
	}
	raw := data
	if json.Unmarshal(data, &wrapper) == nil {
		if trimmed := bytes.TrimSpace(wrapper.Usage); len(trimmed) > 0 && trimmed[0] == '{' {
			raw = trimmed
		}
	}
	var payload copilotUsagePayload
	if json.Unmarshal(raw, &payload) != nil {
		return copilotUsagePayload{}, false
	}
	return payload, true
}

type copilotCheckpointTokenUsage struct {
	InputTokens      *int64 `json:"inputTokens"`
	OutputTokens     *int64 `json:"outputTokens"`
	CacheReadTokens  *int64 `json:"cacheReadTokens"`
	CacheWriteTokens *int64 `json:"cacheWriteTokens"`
	ReasoningTokens  *int64 `json:"reasoningTokens"`
}

type copilotCheckpointModelMetrics struct {
	Usage        copilotCheckpointTokenUsage `json:"usage"`
	TotalNanoAiu *copilotNanoAiu             `json:"totalNanoAiu"`
}

type copilotCheckpointProviderMetric struct {
	ModelID string                        `json:"modelId"`
	Metrics copilotCheckpointModelMetrics `json:"metrics"`
}

// copilotCheckpointRecords converts the single latest session.usage_checkpoint
// into one UsageRecord per model (or one aggregate record when model breakdowns
// are absent).
func copilotCheckpointRecords(ev copilotJSONLEvent, sessionID, cwd string, fallbackTime time.Time) []agent.UsageRecord {
	var data struct {
		Model              string          `json:"model"`
		InputTokens        *int64          `json:"inputTokens"`
		OutputTokens       *int64          `json:"outputTokens"`
		CacheReadTokens    *int64          `json:"cacheReadTokens"`
		CacheWriteTokens   *int64          `json:"cacheWriteTokens"`
		ReasoningTokens    *int64          `json:"reasoningTokens"`
		TotalNanoAiu       *copilotNanoAiu `json:"totalNanoAiu"`
		AccountingSnapshot *struct {
			ModelMetrics         map[string]copilotCheckpointModelMetrics `json:"modelMetrics"`
			ProviderModelMetrics []copilotCheckpointProviderMetric        `json:"providerModelMetrics"`
			TotalNanoAiu         *copilotNanoAiu                          `json:"totalNanoAiu"`
			CurrentModel         string                                   `json:"currentModel"`
		} `json:"accountingSnapshot"`
		ProviderModelMetrics      []copilotCheckpointProviderMetric `json:"providerModelMetrics"`
		UsageAccountingWatermarks map[string]int64                  `json:"usageAccountingWatermarks"`
	}
	if json.Unmarshal(ev.Data, &data) != nil {
		return nil
	}

	occurredAt := parseCopilotTimestamp(ev.Timestamp)
	if occurredAt.IsZero() {
		occurredAt = fallbackTime
	}

	buildMetricRecord := func(model string, u copilotCheckpointTokenUsage, nano *copilotNanoAiu, _ bool) (agent.UsageRecord, bool) {
		input := nonNegInt64Ptr(u.InputTokens)
		output := nonNegInt64Ptr(u.OutputTokens)
		cacheRead := nonNegInt64Ptr(u.CacheReadTokens)
		cacheWrite := nonNegInt64Ptr(u.CacheWriteTokens)
		reasoning := nonNegInt64Ptr(u.ReasoningTokens)
		var nanoVal int64
		if nano != nil && nano.value > 0 {
			nanoVal = nano.value
		}
		if input == 0 && output == 0 && cacheRead == 0 && cacheWrite == 0 && reasoning == 0 && nanoVal <= 0 {
			return agent.UsageRecord{}, false
		}
		uncachedInput := providerkit.NormalizeCacheInclusiveInput(input, cacheRead, cacheWrite)
		nonReasoningOutput := providerkit.NormalizeReasoningInclusiveOutput(output, reasoning)
		creditsMicros, creditsUnit, costSource := copilotCreditsFromNanoAiu(nanoVal)

		model = strings.TrimSpace(model)
		// Checkpoints report cumulative session totals, so keep a stable
		// per-session/per-model key with UpdateIfHigher rather than varying by
		// watermark sequence (which would double-count across incremental scans).
		dedupKey := sessionID + ":checkpoint"
		if model != "" {
			dedupKey = fmt.Sprintf("%s:checkpoint:%s", sessionID, model)
		}

		return agent.UsageRecord{
			DedupKey:                 dedupKey,
			AgentSessionID:           sessionID,
			ModelID:                  model,
			WorkingDir:               strings.TrimSpace(cwd),
			OccurredAt:               occurredAt,
			UncachedInputTokens:      uncachedInput,
			CacheReadTokens:          cacheRead,
			CacheWriteTokens:         cacheWrite,
			NonReasoningOutputTokens: nonReasoningOutput,
			ReasoningTokens:          reasoning,
			CostSource:               costSource,
			CreditsAmountMicros:      creditsMicros,
			CreditsUnit:              creditsUnit,
			UpdateIfHigher:           true,
		}, true
	}

	if data.AccountingSnapshot != nil && len(data.AccountingSnapshot.ModelMetrics) > 0 {
		models := make([]string, 0, len(data.AccountingSnapshot.ModelMetrics))
		for m := range data.AccountingSnapshot.ModelMetrics {
			models = append(models, m)
		}
		sort.Strings(models)
		multiple := len(models) > 1
		records := make([]agent.UsageRecord, 0, len(models))
		for _, m := range models {
			metric := data.AccountingSnapshot.ModelMetrics[m]
			if rec, ok := buildMetricRecord(m, metric.Usage, metric.TotalNanoAiu, multiple); ok {
				records = append(records, rec)
			}
		}
		if len(records) > 0 {
			return records
		}
	}

	providerMetrics := data.ProviderModelMetrics
	if len(providerMetrics) == 0 && data.AccountingSnapshot != nil {
		providerMetrics = data.AccountingSnapshot.ProviderModelMetrics
	}
	if len(providerMetrics) > 0 {
		sorted := slices.Clone(providerMetrics)
		slices.SortFunc(sorted, func(a, b copilotCheckpointProviderMetric) int {
			return cmp.Compare(a.ModelID, b.ModelID)
		})
		multiple := len(sorted) > 1
		records := make([]agent.UsageRecord, 0, len(sorted))
		for _, entry := range sorted {
			if rec, ok := buildMetricRecord(entry.ModelID, entry.Metrics.Usage, entry.Metrics.TotalNanoAiu, multiple); ok {
				records = append(records, rec)
			}
		}
		if len(records) > 0 {
			return records
		}
	}

	nano := data.TotalNanoAiu
	if nano == nil && data.AccountingSnapshot != nil {
		nano = data.AccountingSnapshot.TotalNanoAiu
	}
	model := data.Model
	if model == "" && data.AccountingSnapshot != nil {
		model = data.AccountingSnapshot.CurrentModel
	}
	if rec, ok := buildMetricRecord(model, copilotCheckpointTokenUsage{
		InputTokens:      data.InputTokens,
		OutputTokens:     data.OutputTokens,
		CacheReadTokens:  data.CacheReadTokens,
		CacheWriteTokens: data.CacheWriteTokens,
		ReasoningTokens:  data.ReasoningTokens,
	}, nano, false); ok {
		return []agent.UsageRecord{rec}
	}
	return nil
}
