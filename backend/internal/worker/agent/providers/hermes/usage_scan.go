package hermes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	hermesMessagesCursorSuffix = "#messages"
	// usageCommitSlack is the longest time between the timestamp of a usage row and
	// its commit. Hermes takes the timestamp first, so another write can move the
	// time of the database file past it before the row is visible. A row that a scan
	// reads twice changes nothing, because its record replaces the former one.
	usageCommitSlack = time.Minute
)

// ScanUsageHistory incrementally scans <profileHome>/state.db's
// session_model_usage and messages tables via sqlitedb.OpenReadOnly.
func (hermesProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	_ func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	home := profileHome(q.StoredSessionQuery())
	if home == "" {
		return agent.UsageScanResult{}, nil
	}
	dbPath := filepath.Join(home, "state.db")
	info, err := os.Stat(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return agent.UsageScanResult{}, nil
		}
		return agent.UsageScanResult{}, err
	}

	db, err := sqlitedb.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return agent.UsageScanResult{}, err
	}
	defer func() { _ = db.Close() }()

	var updated []agent.UsageScanCursor
	sessionsWithModelUsage := map[string]bool{}

	if cols, err := sqlitedb.TableColumns(ctx, db, "session_model_usage"); err == nil && len(cols) > 0 {
		cursor := q.Cursors[dbPath]
		startRowID := cursor.LastRowID
		reset := false
		if tableMax, maxErr := sqlitedb.MaxRowID(ctx, db, "session_model_usage", "rowid"); maxErr == nil && tableMax < startRowID {
			startRowID = 0
			reset = true
		}
		filter := usageRowFilter{afterRowID: startRowID}
		if startRowID > 0 && cursor.FileMtimeNS > 0 {
			filter.changedSince = time.Unix(0, cursor.FileMtimeNS).Add(-usageCommitSlack)
		}
		records, maxRowID, err := querySessionModelUsageRows(ctx, db, cols, filter)
		if err != nil {
			return agent.UsageScanResult{}, err
		}
		for _, rec := range records {
			if err := emit(rec); err != nil {
				return agent.UsageScanResult{UpdatedCursors: updated}, err
			}
		}
		if maxRowID > cursor.LastRowID || reset || info.ModTime().UnixNano() != cursor.FileMtimeNS {
			updated = append(updated, agent.UsageScanCursor{
				SourcePath:  dbPath,
				LastRowID:   maxRowID,
				FileMtimeNS: info.ModTime().UnixNano(),
			})
		}
		// Record every session that already has rows in session_model_usage so
		// fallback message scanning never double-counts those sessions.
		if sids, err := queryDistinctModelUsageSessions(ctx, db); err == nil {
			sessionsWithModelUsage = sids
		}
	}

	if msgCols, err := sqlitedb.TableColumns(ctx, db, "messages"); err == nil && len(msgCols) > 0 && hasMessageUsageColumns(msgCols) {
		msgKey := dbPath + hermesMessagesCursorSuffix
		msgCursor := q.Cursors[msgKey]
		startMsgRowID := msgCursor.LastRowID
		msgReset := false
		if tableMax, maxErr := sqlitedb.MaxRowID(ctx, db, "messages", "rowid"); maxErr == nil && tableMax < startMsgRowID {
			startMsgRowID = 0
			msgReset = true
		}
		records, maxRowID, err := queryMessagesUsageRows(ctx, db, msgCols, startMsgRowID, sessionsWithModelUsage)
		if err != nil {
			return agent.UsageScanResult{UpdatedCursors: updated}, err
		}
		for _, rec := range records {
			if err := emit(rec); err != nil {
				return agent.UsageScanResult{UpdatedCursors: updated}, err
			}
		}
		if maxRowID > msgCursor.LastRowID || msgReset {
			updated = append(updated, agent.UsageScanCursor{
				SourcePath:  msgKey,
				LastRowID:   maxRowID,
				FileMtimeNS: info.ModTime().UnixNano(),
			})
		}
	}

	return agent.UsageScanResult{UpdatedCursors: updated}, nil
}

// readSessionModelUsage reads the usage rows of sessionID. Each record holds the
// total of its row. available reports whether state.db and its
// session_model_usage table exist.
func readSessionModelUsage(ctx context.Context, dbPath, sessionID string) (records []agent.UsageRecord, available bool, err error) {
	if _, statErr := os.Stat(dbPath); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, statErr
	}
	db, err := sqlitedb.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = db.Close() }()

	cols, err := sqlitedb.TableColumns(ctx, db, "session_model_usage")
	if err != nil || len(cols) == 0 {
		return nil, false, err
	}
	records, _, err = querySessionModelUsageRows(ctx, db, cols, usageRowFilter{sessionID: sessionID})
	return records, true, err
}

func pickColumnExpr(alias string, cols map[string]bool, fallback string, candidates ...string) (string, string) {
	for _, c := range candidates {
		if cols[c] {
			return alias + "." + c, c
		}
	}
	return fallback, ""
}

// usageRowFilter selects rows of session_model_usage. The zero value selects
// every row.
type usageRowFilter struct {
	// sessionID selects the rows of one session.
	sessionID string
	// afterRowID selects the rows that a former scan did not see. Hermes adds the
	// usage of a later request to the row of its session, model, and task, which
	// keeps the row ID, so changedSince also selects each row that grew.
	afterRowID   int64
	changedSince time.Time
}

func querySessionModelUsageRows(ctx context.Context, db *sql.DB, cols map[string]bool, filter usageRowFilter) ([]agent.UsageRecord, int64, error) {
	sessCols, _ := sqlitedb.TableColumns(ctx, db, "sessions")

	providerExpr, _ := pickColumnExpr("u", cols, "''", "provider")
	modelExpr, _ := pickColumnExpr("u", cols, "''", "model", "model_id")
	servingModelExpr, _ := pickColumnExpr("u", cols, "''", "serving_model", "serving_model_id")
	inputExpr, inputCol := pickColumnExpr("u", cols, "0", "input_tokens", "prompt_tokens")
	outputExpr, _ := pickColumnExpr("u", cols, "0", "output_tokens", "completion_tokens")
	cacheReadExpr, cacheReadCol := pickColumnExpr("u", cols, "0", "cache_read_tokens", "cache_read_input_tokens", "cached_tokens")
	cacheWriteExpr, _ := pickColumnExpr("u", cols, "0", "cache_write_tokens", "cache_creation_tokens", "cache_creation_input_tokens")
	reasoningExpr, _ := pickColumnExpr("u", cols, "0", "reasoning_tokens")
	costExpr, _ := pickColumnExpr("u", cols, "NULL", "cost_usd", "estimated_cost_usd")
	if cols["actual_cost_usd"] {
		// Hermes shows the billed cost, and its estimate only when no bill arrived.
		costExpr = fmt.Sprintf("COALESCE(NULLIF(u.actual_cost_usd, 0), %s)", costExpr)
	}
	tsExpr, _ := pickColumnExpr("u", cols, "NULL", "first_seen", "timestamp", "created_at", "updated_at")
	latencyExpr, _ := pickColumnExpr("u", cols, "0", "latency_ms", "duration_ms")
	ttftExpr, _ := pickColumnExpr("u", cols, "0", "ttft_ms")

	joinSQL := ""
	cwdExpr := "''"
	parentExpr := "''"
	sourceExpr := "''"
	if sessCols["id"] {
		joinSQL = " LEFT JOIN sessions s ON s.id = u.session_id"
		if sessCols["cwd"] {
			cwdExpr = "COALESCE(s.cwd, '')"
		}
		if sessCols["parent_session_id"] {
			parentExpr = "COALESCE(s.parent_session_id, '')"
		}
		if sessCols["source"] {
			sourceExpr = "COALESCE(s.source, '')"
		}
	}

	var conds []string
	var args []any
	if !filter.changedSince.IsZero() && cols["last_seen"] {
		conds = append(conds, "(u.rowid > ? OR u.last_seen >= ?)")
		args = append(args, filter.afterRowID, float64(filter.changedSince.UnixNano())/float64(time.Second))
	} else {
		conds = append(conds, "u.rowid > ?")
		args = append(args, filter.afterRowID)
	}
	if filter.sessionID != "" {
		if sessCols["id"] && sessCols["chat_id"] {
			conds = append(conds, "(u.session_id = ? OR u.session_id IN (SELECT id FROM sessions WHERE chat_id = ?))")
			args = append(args, filter.sessionID, filter.sessionID)
		} else {
			conds = append(conds, "u.session_id = ?")
			args = append(args, filter.sessionID)
		}
	}

	query := fmt.Sprintf(`
SELECT u.rowid,
       COALESCE(u.session_id, ''),
       COALESCE(%s, ''),
       COALESCE(%s, ''),
       COALESCE(%s, ''),
       COALESCE(%s, 0),
       COALESCE(%s, 0),
       COALESCE(%s, 0),
       COALESCE(%s, 0),
       COALESCE(%s, 0),
       %s,
       %s,
       COALESCE(%s, 0),
       COALESCE(%s, 0),
       %s,
       %s,
       %s
FROM session_model_usage u%s
WHERE %s
ORDER BY u.rowid ASC`,
		providerExpr, modelExpr, servingModelExpr,
		inputExpr, outputExpr, cacheReadExpr, cacheWriteExpr, reasoningExpr,
		costExpr, tsExpr, latencyExpr, ttftExpr,
		cwdExpr, parentExpr, sourceExpr,
		joinSQL, strings.Join(conds, " AND "),
	)

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, filter.afterRowID, err
	}
	defer func() { _ = rows.Close() }()

	maxRowID := filter.afterRowID
	var records []agent.UsageRecord
	for rows.Next() {
		var (
			rowID        int64
			sessID       string
			provider     string
			model        string
			servingModel string
			inputTok     int64
			outputTok    int64
			cacheRead    int64
			cacheWrite   int64
			reasoning    int64
			costUSD      sql.NullFloat64
			rawTS        any
			latencyMS    int64
			ttftMS       int64
			cwd          string
			parentID     string
			source       string
		)
		if err := rows.Scan(
			&rowID, &sessID, &provider, &model, &servingModel,
			&inputTok, &outputTok, &cacheRead, &cacheWrite, &reasoning,
			&costUSD, &rawTS, &latencyMS, &ttftMS, &cwd, &parentID, &source,
		); err != nil {
			return nil, maxRowID, err
		}
		maxRowID = max(maxRowID, rowID)
		if strings.TrimSpace(sessID) == "" {
			continue
		}
		uncachedInput := max(0, inputTok)
		cacheRead = max(0, cacheRead)
		cacheWrite = max(0, cacheWrite)
		if inputCol == "prompt_tokens" && cacheReadCol == "cached_tokens" {
			uncachedInput = providerkit.NormalizeCacheInclusiveInput(uncachedInput, cacheRead, cacheWrite)
		}
		nonReasoningOut := max(0, outputTok)
		reasoning = max(0, reasoning)

		costMicros := int64(0)
		costSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
		if costUSD.Valid && !math.IsNaN(costUSD.Float64) && !math.IsInf(costUSD.Float64, 0) && costUSD.Float64 > 0 {
			costMicros = providerkit.FloatToMicros(costUSD.Float64)
			costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
		}
		if uncachedInput == 0 && cacheRead == 0 && cacheWrite == 0 && nonReasoningOut == 0 && reasoning == 0 && costMicros == 0 {
			continue
		}

		modelID := strings.TrimSpace(model)
		if provider = strings.TrimSpace(provider); provider != "" && modelID != "" && !strings.Contains(modelID, "/") {
			modelID = provider + "/" + modelID
		}
		subagentRole := ""
		if source == "subagent" || parentID != "" {
			subagentRole = "subagent"
		}

		records = append(records, agent.UsageRecord{
			DedupKey:                 formatSessionRowDedupKey(sessID, rowID),
			AgentSessionID:           sessID,
			ParentSessionID:          parentID,
			SubagentRole:             subagentRole,
			ModelID:                  modelID,
			ServingModelID:           strings.TrimSpace(servingModel),
			WorkingDir:               cwd,
			OccurredAt:               parseFlexibleTimestamp(rawTS),
			UncachedInputTokens:      uncachedInput,
			CacheReadTokens:          cacheRead,
			CacheWriteTokens:         cacheWrite,
			NonReasoningOutputTokens: nonReasoningOut,
			ReasoningTokens:          reasoning,
			CostUSDMicros:            costMicros,
			CostSource:               costSource,
			LatencyMS:                max(0, latencyMS),
			TTFTMS:                   max(0, ttftMS),
			// The row holds the total of its session, model, and task.
			UpdateIfHigher: true,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, maxRowID, err
	}
	return records, maxRowID, nil
}

func queryDistinctModelUsageSessions(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, "SELECT DISTINCT session_id FROM session_model_usage WHERE session_id IS NOT NULL AND session_id <> ''")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	seen := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		seen[id] = true
	}
	return seen, rows.Err()
}

func hasMessageUsageColumns(cols map[string]bool) bool {
	return cols["session_id"] && (cols["input_tokens"] || cols["output_tokens"] || cols["prompt_tokens"] || cols["usage"] || cols["cost_usd"])
}

func queryMessagesUsageRows(ctx context.Context, db *sql.DB, cols map[string]bool, afterRowID int64, skipSessions map[string]bool) ([]agent.UsageRecord, int64, error) {
	sessCols, _ := sqlitedb.TableColumns(ctx, db, "sessions")

	roleFilter := ""
	if cols["role"] {
		roleFilter = " AND m.role = 'assistant'"
	}
	modelExpr, _ := pickColumnExpr("m", cols, "''", "model", "model_id")
	inputExpr, _ := pickColumnExpr("m", cols, "0", "input_tokens", "prompt_tokens")
	outputExpr, _ := pickColumnExpr("m", cols, "0", "output_tokens", "completion_tokens")
	cacheReadExpr, _ := pickColumnExpr("m", cols, "0", "cache_read_tokens", "cache_read_input_tokens", "cached_tokens")
	cacheWriteExpr, _ := pickColumnExpr("m", cols, "0", "cache_write_tokens", "cache_creation_tokens")
	reasoningExpr, _ := pickColumnExpr("m", cols, "0", "reasoning_tokens")
	costExpr, _ := pickColumnExpr("m", cols, "NULL", "cost_usd", "estimated_cost_usd")
	usageJSONExpr, _ := pickColumnExpr("m", cols, "''", "usage")
	tsExpr, _ := pickColumnExpr("m", cols, "NULL", "timestamp", "created_at")

	joinSQL := ""
	cwdExpr := "''"
	parentExpr := "''"
	sourceExpr := "''"
	if sessCols["id"] {
		joinSQL = " LEFT JOIN sessions s ON s.id = m.session_id"
		if sessCols["cwd"] {
			cwdExpr = "COALESCE(s.cwd, '')"
		}
		if sessCols["parent_session_id"] {
			parentExpr = "COALESCE(s.parent_session_id, '')"
		}
		if sessCols["source"] {
			sourceExpr = "COALESCE(s.source, '')"
		}
	}

	query := fmt.Sprintf(`
SELECT m.rowid,
       COALESCE(m.session_id, ''),
       COALESCE(%s, ''),
       COALESCE(%s, 0),
       COALESCE(%s, 0),
       COALESCE(%s, 0),
       COALESCE(%s, 0),
       COALESCE(%s, 0),
       %s,
       COALESCE(%s, ''),
       %s,
       %s,
       %s,
       %s
FROM messages m%s
WHERE m.rowid > ?%s
ORDER BY m.rowid ASC`,
		modelExpr, inputExpr, outputExpr, cacheReadExpr, cacheWriteExpr, reasoningExpr,
		costExpr, usageJSONExpr, tsExpr, cwdExpr, parentExpr, sourceExpr,
		joinSQL, roleFilter,
	)

	rows, err := db.QueryContext(ctx, query, afterRowID)
	if err != nil {
		return nil, afterRowID, err
	}
	defer func() { _ = rows.Close() }()

	maxRowID := afterRowID
	var records []agent.UsageRecord
	for rows.Next() {
		var (
			rowID      int64
			sessID     string
			model      string
			inputTok   int64
			outputTok  int64
			cacheRead  int64
			cacheWrite int64
			reasoning  int64
			costUSD    sql.NullFloat64
			usageJSON  string
			rawTS      any
			cwd        string
			parentID   string
			source     string
		)
		if err := rows.Scan(
			&rowID, &sessID, &model,
			&inputTok, &outputTok, &cacheRead, &cacheWrite, &reasoning,
			&costUSD, &usageJSON, &rawTS, &cwd, &parentID, &source,
		); err != nil {
			return nil, maxRowID, err
		}
		maxRowID = max(maxRowID, rowID)
		if strings.TrimSpace(sessID) == "" || skipSessions[sessID] {
			continue
		}
		if strings.TrimSpace(usageJSON) != "" {
			var parsed usageCounts
			if json.Unmarshal([]byte(usageJSON), &parsed) == nil {
				if inputTok == 0 {
					if v, ok := parsed.inputTokens(); ok {
						inputTok = v
					}
				}
				if outputTok == 0 {
					if v, ok := parsed.outputTokens(); ok {
						outputTok = v
					}
				}
				if cacheRead == 0 {
					if v, ok := parsed.cacheReadTokens(); ok {
						cacheRead = v
					}
				}
				if cacheWrite == 0 {
					if v, ok := parsed.cacheWriteTokens(); ok {
						cacheWrite = v
					}
				}
				if reasoning == 0 {
					if v, ok := parsed.reasoningTokens(); ok {
						reasoning = v
					}
				}
				if !costUSD.Valid && validNonNegativeCost(parsed.CostUSD) {
					costUSD = sql.NullFloat64{Float64: *parsed.CostUSD, Valid: true}
				}
			}
		}

		inputTok = max(0, inputTok)
		outputTok = max(0, outputTok)
		cacheRead = max(0, cacheRead)
		cacheWrite = max(0, cacheWrite)
		reasoning = max(0, reasoning)

		costMicros := int64(0)
		costSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
		if costUSD.Valid && !math.IsNaN(costUSD.Float64) && !math.IsInf(costUSD.Float64, 0) && costUSD.Float64 > 0 {
			costMicros = providerkit.FloatToMicros(costUSD.Float64)
			costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
		}
		if inputTok == 0 && outputTok == 0 && cacheRead == 0 && cacheWrite == 0 && reasoning == 0 && costMicros == 0 {
			continue
		}
		subagentRole := ""
		if source == "subagent" || parentID != "" {
			subagentRole = "subagent"
		}
		records = append(records, agent.UsageRecord{
			DedupKey:                 sessID + ":msg:" + strconv.FormatInt(rowID, 10),
			AgentSessionID:           sessID,
			ParentSessionID:          parentID,
			SubagentRole:             subagentRole,
			ModelID:                  strings.TrimSpace(model),
			WorkingDir:               cwd,
			OccurredAt:               parseFlexibleTimestamp(rawTS),
			UncachedInputTokens:      inputTok,
			CacheReadTokens:          cacheRead,
			CacheWriteTokens:         cacheWrite,
			NonReasoningOutputTokens: outputTok,
			ReasoningTokens:          reasoning,
			CostUSDMicros:            costMicros,
			CostSource:               costSource,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, maxRowID, err
	}
	return records, maxRowID, nil
}

func parseFlexibleTimestamp(raw any) time.Time {
	switch v := raw.(type) {
	case time.Time:
		return v.UTC()
	case float64:
		return unixFlexibleFloat(v)
	case int64:
		return unixFlexibleInt(v)
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return time.Time{}
		}
		if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
			return parsed.UTC()
		}
		if parsed, err := time.Parse("2006-01-02 15:04:05", trimmed); err == nil {
			return parsed.UTC()
		}
		if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return unixFlexibleFloat(f)
		}
	case []byte:
		return parseFlexibleTimestamp(string(v))
	}
	return time.Time{}
}

func unixFlexibleFloat(v float64) time.Time {
	if t, ok := providerkit.UnixFloatToTime(v); ok {
		return t
	}
	return time.Time{}
}

func unixFlexibleInt(v int64) time.Time {
	if t, ok := providerkit.UnixIntToTime(v); ok {
		return t
	}
	return time.Time{}
}
