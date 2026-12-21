package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// ScanUsageHistory incrementally scans OpenCode's native SQLite database
// (session_v2, session_message, credential) via sqlitedb.OpenReadOnly,
// skipping forked prefix copies and deduping by session_v2.id + ":" + session_message.id.
func (opencodeProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	if emit == nil {
		return agent.UsageScanResult{}, nil
	}
	dbPath := opencodeDBPath(q.StoredSessionQuery())
	if dbPath == "" {
		return agent.UsageScanResult{}, nil
	}
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return agent.UsageScanResult{}, nil
	}

	db, err := sqlitedb.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return agent.UsageScanResult{}, err
	}
	defer func() { _ = db.Close() }()

	hasMessages, err := sqlitedb.TableExists(ctx, db, "session_message")
	if err != nil || !hasMessages {
		return agent.UsageScanResult{}, err
	}

	credentials, err := loadOpenCodeSQLiteCredentials(ctx, db)
	if err != nil {
		return agent.UsageScanResult{}, err
	}

	cursor := q.Cursors[dbPath]
	startRowID := cursor.LastRowID
	maxTableRowID, err := sqlitedb.MaxRowID(ctx, db, "session_message", "rowid")
	if err != nil {
		return agent.UsageScanResult{}, err
	}
	if maxTableRowID < startRowID {
		startRowID = 0
	}

	forkBoundaries, err := loadOpenCodeForkBoundaries(ctx, db)
	if err != nil {
		return agent.UsageScanResult{}, err
	}

	msgCols, err := sqlitedb.TableColumns(ctx, db, "session_message")
	if err != nil {
		return agent.UsageScanResult{}, err
	}
	hasSessions, err := sqlitedb.TableExists(ctx, db, "session_v2")
	if err != nil {
		return agent.UsageScanResult{}, err
	}
	var sessionCols map[string]bool
	if hasSessions {
		sessionCols, err = sqlitedb.TableColumns(ctx, db, "session_v2")
		if err != nil {
			return agent.UsageScanResult{}, err
		}
	}

	joinClause := ""
	parentExpr := "''"
	dirExpr := "''"
	sessionAgentExpr := "''"
	sessionWorkspaceExpr := "''"
	sessionCreatedExpr := "0"
	sessionForkSourceExpr := "''"
	if hasSessions {
		joinClause = " LEFT JOIN session_v2 s ON s.id = m.session_id"
		if sessionCols["parent_id"] {
			parentExpr = "COALESCE(s.parent_id, '')"
		}
		if sessionCols["directory"] {
			dirExpr = "COALESCE(s.directory, '')"
		}
		if sessionCols["agent"] {
			sessionAgentExpr = "COALESCE(s.agent, '')"
		}
		if sessionCols["workspace_id"] {
			sessionWorkspaceExpr = "COALESCE(s.workspace_id, '')"
		}
		if sessionCols["time_created"] {
			sessionCreatedExpr = "COALESCE(s.time_created, 0)"
		}
		sessionForkSourceExpr = sqlitedb.FirstColumnExpr(sessionCols, "s", "''", "fork_source_id", "forked_from_id", "fork_parent_id")
	}

	// Preload previously scanned message IDs in a single O(N) pass instead of
	// running a correlated EXISTS subquery per row on an unindexed id column.
	seenMsgIDs := make(map[string]struct{})
	if msgCols["id"] && startRowID > 0 {
		idRows, idErr := db.QueryContext(ctx, `SELECT DISTINCT id FROM session_message WHERE rowid <= ? AND id IS NOT NULL AND id <> ''`, startRowID)
		if idErr != nil {
			return agent.UsageScanResult{}, idErr
		}
		for idRows.Next() {
			var existingID string
			if scanErr := idRows.Scan(&existingID); scanErr != nil {
				_ = idRows.Close()
				return agent.UsageScanResult{}, scanErr
			}
			seenMsgIDs[existingID] = struct{}{}
		}
		if err := idRows.Err(); err != nil {
			_ = idRows.Close()
			return agent.UsageScanResult{}, err
		}
		_ = idRows.Close()
	}

	selectCols := []string{
		"m.rowid",
		sqlitedb.FirstColumnExpr(msgCols, "m", "''", "id"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "''", "session_id"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "''", "type", "role"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "''", "data"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "0", "time_created"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "''", "credential_id"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "''", "provider_id"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "''", "model_id"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "0.0", "cost"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "0", "forked", "is_fork_copy"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "''", "copied_from_session_id", "source_session_id", "origin_session_id", "source_message_id"),
		parentExpr,
		dirExpr,
		sessionAgentExpr,
		sessionWorkspaceExpr,
		sessionCreatedExpr,
		sessionForkSourceExpr,
	}
	query := "SELECT " + strings.Join(selectCols, ", ") + " FROM session_message m" + joinClause + " WHERE m.rowid > ? ORDER BY m.rowid ASC"

	rows, err := db.QueryContext(ctx, query, startRowID)
	if err != nil {
		return agent.UsageScanResult{}, err
	}
	defer func() { _ = rows.Close() }()

	now := q.Now()
	emittedAccounts := map[string]bool{}
	emitAccountOnce := func(info agent.UsageAccountInfo) error {
		if emitAccount == nil || info.IdentityKey == "" || emittedAccounts[info.IdentityKey] {
			return nil
		}
		emittedAccounts[info.IdentityKey] = true
		return emitAccount(info)
	}

	maxSeen := startRowID
	for rows.Next() {
		var (
			rowID             int64
			msgID             string
			sessionID         string
			msgType           string
			dataStr           string
			msgCreatedMS      int64
			credIDCol         string
			providerIDCol     string
			modelIDCol        string
			costCol           float64
			forkedCol         int64
			copiedFromCol     string
			parentID          string
			workingDir        string
			sessionAgent      string
			sessionWorkspace  string
			sessionCreatedMS  int64
			sessionForkSource string
		)
		if err := rows.Scan(
			&rowID, &msgID, &sessionID, &msgType, &dataStr, &msgCreatedMS,
			&credIDCol, &providerIDCol, &modelIDCol, &costCol,
			&forkedCol, &copiedFromCol,
			&parentID, &workingDir, &sessionAgent, &sessionWorkspace, &sessionCreatedMS, &sessionForkSource,
		); err != nil {
			return agent.UsageScanResult{}, err
		}
		if rowID > maxSeen {
			maxSeen = rowID
		}
		if sessionID == "" || msgID == "" {
			continue
		}
		// Skip forked prefix copies:
		// 1. Messages at or before the session's msg_fork_notice_* boundary.
		boundary, hasBoundary := forkBoundaries[sessionID]
		if hasBoundary && rowID <= boundary {
			seenMsgIDs[msgID] = struct{}{}
			continue
		}
		// 2. Duplicate message IDs copied verbatim from an earlier session.
		if _, dup := seenMsgIDs[msgID]; dup {
			continue
		}
		seenMsgIDs[msgID] = struct{}{}
		// 3. Explicit copied/forked row markers.
		if forkedCol != 0 || strings.TrimSpace(copiedFromCol) != "" {
			continue
		}
		// 4. Messages whose native creation timestamp predates the forked session itself.
		isForkSession := sessionForkSource != "" || hasBoundary
		if isForkSession && msgCreatedMS > 0 && sessionCreatedMS > 0 && msgCreatedMS < sessionCreatedMS {
			continue
		}

		parsed, ok := parseOpenCodeStoredMessageUsage(openCodeStoredRow{
			msgID:            msgID,
			sessionID:        sessionID,
			msgType:          msgType,
			dataStr:          dataStr,
			msgCreatedMS:     msgCreatedMS,
			credIDCol:        credIDCol,
			providerIDCol:    providerIDCol,
			modelIDCol:       modelIDCol,
			costCol:          costCol,
			parentID:         parentID,
			workingDir:       workingDir,
			sessionAgent:     sessionAgent,
			sessionWorkspace: sessionWorkspace,
			sessionCreatedMS: sessionCreatedMS,
			isForkSession:    isForkSession,
		}, now)
		if !ok {
			continue
		}

		if parsed.credentialID != "" {
			if acct, found := credentials[parsed.credentialID]; found {
				if err := emitAccountOnce(acct); err != nil {
					return agent.UsageScanResult{}, err
				}
			}
		} else if parsed.workspaceAcct != nil {
			if err := emitAccountOnce(*parsed.workspaceAcct); err != nil {
				return agent.UsageScanResult{}, err
			}
		}

		if err := emit(parsed.record); err != nil {
			return agent.UsageScanResult{}, err
		}
	}
	if err := rows.Err(); err != nil {
		return agent.UsageScanResult{}, err
	}

	// Emit discovered credentials even if no new messages arrived in this pass.
	for _, acct := range credentials {
		if err := emitAccountOnce(acct); err != nil {
			return agent.UsageScanResult{}, err
		}
	}

	if maxSeen > startRowID || maxTableRowID < cursor.LastRowID {
		if maxSeen < startRowID {
			maxSeen = maxTableRowID
		}
		return agent.UsageScanResult{
			UpdatedCursors: []agent.UsageScanCursor{{
				SourcePath: dbPath,
				LastRowID:  maxSeen,
			}},
		}, nil
	}
	return agent.UsageScanResult{}, nil
}

type openCodeStoredRow struct {
	msgID            string
	sessionID        string
	msgType          string
	dataStr          string
	msgCreatedMS     int64
	credIDCol        string
	providerIDCol    string
	modelIDCol       string
	costCol          float64
	parentID         string
	workingDir       string
	sessionAgent     string
	sessionWorkspace string
	sessionCreatedMS int64
	isForkSession    bool
}

type openCodeParsedStoredUsage struct {
	record        agent.UsageRecord
	credentialID  string
	workspaceAcct *agent.UsageAccountInfo
}

func parseOpenCodeStoredMessageUsage(row openCodeStoredRow, now time.Time) (openCodeParsedStoredUsage, bool) {
	if strings.TrimSpace(row.dataStr) == "" {
		return openCodeParsedStoredUsage{}, false
	}
	var data struct {
		Type            string                  `json:"type"`
		Role            string                  `json:"role"`
		Agent           string                  `json:"agent"`
		CredentialID    string                  `json:"credentialID"`
		CredentialSnake string                  `json:"credential_id"`
		Model           *openCodeModelRef       `json:"model"`
		ProviderID      string                  `json:"providerID"`
		ModelID         string                  `json:"modelID"`
		Cost            *float64                `json:"cost"`
		Tokens          json.RawMessage         `json:"tokens"`
		Workspace       *openCodeUsageWorkspace `json:"workspace"`
		Forked          bool                    `json:"forked"`
		ForkedFrom      string                  `json:"forkedFrom"`
		CopiedFrom      string                  `json:"copiedFrom"`
		SourceSessionID string                  `json:"sourceSessionID"`
		Time            struct {
			Created   *float64 `json:"created"`
			Completed *float64 `json:"completed"`
		} `json:"time"`
	}
	if json.Unmarshal([]byte(row.dataStr), &data) != nil {
		return openCodeParsedStoredUsage{}, false
	}
	if data.Forked || strings.TrimSpace(data.ForkedFrom) != "" ||
		strings.TrimSpace(data.CopiedFrom) != "" || strings.TrimSpace(data.SourceSessionID) != "" {
		return openCodeParsedStoredUsage{}, false
	}

	kind := strings.TrimSpace(data.Type)
	if kind == "" {
		kind = strings.TrimSpace(data.Role)
	}
	if kind == "" {
		kind = strings.TrimSpace(row.msgType)
	}
	if kind != "" && kind != "assistant" {
		return openCodeParsedStoredUsage{}, false
	}

	// Skip copied pre-fork rows whose JSON timestamp predates session_v2.time_created.
	msgCreatedMS := row.msgCreatedMS
	if data.Time.Created != nil && finite(*data.Time.Created) && *data.Time.Created > 0 {
		msgCreatedMS = int64(*data.Time.Created)
	}
	if row.isForkSession && msgCreatedMS > 0 && row.sessionCreatedMS > 0 && msgCreatedMS < row.sessionCreatedMS {
		return openCodeParsedStoredUsage{}, false
	}

	if !providerkit.RawPresent(data.Tokens) {
		return openCodeParsedStoredUsage{}, false
	}
	buckets, err := openCodeDetailedUsageCounts(data.Tokens)
	if err != nil {
		return openCodeParsedStoredUsage{}, false
	}

	costMicros := int64(0)
	costSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	if data.Cost != nil && finite(*data.Cost) && *data.Cost > 0 {
		costMicros = providerkit.FloatToMicros(*data.Cost)
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
	} else if finite(row.costCol) && row.costCol > 0 {
		costMicros = providerkit.FloatToMicros(row.costCol)
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
	}
	if buckets.total() == 0 && costMicros == 0 {
		return openCodeParsedStoredUsage{}, false
	}

	modelID := ""
	if data.Model != nil {
		modelID = openCodeModelKey(*data.Model)
		if modelID == "" {
			modelID = strings.TrimSpace(data.Model.ID)
		}
	}
	if modelID == "" {
		prov := strings.TrimSpace(data.ProviderID)
		if prov == "" {
			prov = strings.TrimSpace(row.providerIDCol)
		}
		mod := strings.TrimSpace(data.ModelID)
		if mod == "" {
			mod = strings.TrimSpace(row.modelIDCol)
		}
		if prov != "" && mod != "" && !strings.Contains(mod, "/") {
			modelID = prov + "/" + mod
		} else {
			modelID = mod
		}
	}

	credentialID := strings.TrimSpace(data.CredentialID)
	if credentialID == "" {
		credentialID = strings.TrimSpace(data.CredentialSnake)
	}
	if credentialID == "" {
		credentialID = strings.TrimSpace(row.credIDCol)
	}

	var (
		accountKey    string
		workspaceAcct *agent.UsageAccountInfo
	)
	if credentialID != "" {
		accountKey = openCodeCredentialIdentityKey(credentialID)
	} else if data.Workspace != nil && strings.TrimSpace(data.Workspace.ID) != "" {
		wsID := strings.TrimSpace(data.Workspace.ID)
		wsName := strings.TrimSpace(data.Workspace.Name)
		displayLabel := wsName
		if displayLabel == "" {
			displayLabel = "OpenCode (" + wsID + ")"
		}
		accountKey = openCodeWorkspaceIdentityKey(wsID)
		workspaceAcct = &agent.UsageAccountInfo{
			IdentityKey:  accountKey,
			DisplayLabel: displayLabel,
			OrgName:      wsName,
			AuthMode:     "console",
		}
	} else if wsID := strings.TrimSpace(row.sessionWorkspace); wsID != "" {
		accountKey = openCodeWorkspaceIdentityKey(wsID)
	}

	occurredAt := now.UTC()
	var completedMS int64
	if data.Time.Completed != nil && finite(*data.Time.Completed) && *data.Time.Completed > 0 {
		completedMS = int64(*data.Time.Completed)
	}
	switch {
	case completedMS > 0:
		occurredAt = openCodeEpochToTime(completedMS)
	case msgCreatedMS > 0:
		occurredAt = openCodeEpochToTime(msgCreatedMS)
	}

	var latencyMS int64
	if msgCreatedMS > 0 && completedMS > msgCreatedMS {
		latencyMS = completedMS - msgCreatedMS
	}

	parentSessionID := strings.TrimSpace(row.parentID)
	subagentRole := ""
	if parentSessionID != "" {
		subagentRole = strings.TrimSpace(data.Agent)
		if subagentRole == "" {
			subagentRole = strings.TrimSpace(row.sessionAgent)
		}
	}

	return openCodeParsedStoredUsage{
		record: agent.UsageRecord{
			DedupKey:                 row.sessionID + ":" + row.msgID,
			AgentSessionID:           row.sessionID,
			ParentSessionID:          parentSessionID,
			SubagentRole:             subagentRole,
			AccountIdentityKey:       accountKey,
			ModelID:                  modelID,
			WorkingDir:               row.workingDir,
			OccurredAt:               occurredAt,
			UncachedInputTokens:      buckets.UncachedInput,
			CacheReadTokens:          buckets.CacheRead,
			CacheWriteTokens:         buckets.CacheWrite,
			NonReasoningOutputTokens: buckets.NonReasoningOutput,
			ReasoningTokens:          buckets.Reasoning,
			CostUSDMicros:            costMicros,
			CostSource:               costSource,
			LatencyMS:                latencyMS,
		},
		credentialID:  credentialID,
		workspaceAcct: workspaceAcct,
	}, true
}

func openCodeEpochToTime(value int64) time.Time {
	if value >= 1e12 {
		return time.UnixMilli(value).UTC()
	}
	return time.Unix(value, 0).UTC()
}

func loadOpenCodeForkBoundaries(ctx context.Context, db *sql.DB) (map[string]int64, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT session_id, MAX(rowid)
		FROM session_message
		WHERE id LIKE 'msg_fork_notice_%'
		GROUP BY session_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	boundaries := map[string]int64{}
	for rows.Next() {
		var (
			sessionID string
			maxRowID  int64
		)
		if err := rows.Scan(&sessionID, &maxRowID); err != nil {
			return nil, err
		}
		if sessionID != "" && maxRowID > 0 {
			boundaries[sessionID] = maxRowID
		}
	}
	return boundaries, rows.Err()
}

// loadOpenCodeSQLiteCredentials extracts non-secret credential metadata from
// opencode.db's credential table. Secret fields (tokens, API keys) are never read.
func loadOpenCodeSQLiteCredentials(ctx context.Context, db *sql.DB) (map[string]agent.UsageAccountInfo, error) {
	hasCreds, err := sqlitedb.TableExists(ctx, db, "credential")
	if err != nil || !hasCreds {
		return nil, err
	}
	cols, err := sqlitedb.TableColumns(ctx, db, "credential")
	if err != nil {
		return nil, err
	}
	if !cols["id"] {
		return nil, nil
	}

	query := fmt.Sprintf(`
		SELECT %s, %s, %s, %s, %s, %s, %s, %s
		FROM credential`,
		sqlitedb.FirstColumnExpr(cols, "credential", "''", "id"),
		sqlitedb.FirstColumnExpr(cols, "credential", "''", "provider_id", "provider"),
		sqlitedb.FirstColumnExpr(cols, "credential", "''", "type", "kind", "auth_mode"),
		sqlitedb.FirstColumnExpr(cols, "credential", "''", "label", "name", "account_name"),
		sqlitedb.FirstColumnExpr(cols, "credential", "''", "email"),
		sqlitedb.FirstColumnExpr(cols, "credential", "''", "plan_tier"),
		sqlitedb.FirstColumnExpr(cols, "credential", "''", "org_name", "workspace_name"),
		sqlitedb.FirstColumnExpr(cols, "credential", "''", "data"),
	)

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := map[string]agent.UsageAccountInfo{}
	for rows.Next() {
		var id, providerID, authMode, label, email, planTier, orgName, dataStr string
		if err := rows.Scan(&id, &providerID, &authMode, &label, &email, &planTier, &orgName, &dataStr); err != nil {
			return nil, err
		}
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if strings.TrimSpace(dataStr) != "" {
			var meta struct {
				Type          string `json:"type"`
				Label         string `json:"label"`
				Name          string `json:"name"`
				Email         string `json:"email"`
				PlanTier      string `json:"planTier"`
				OrgName       string `json:"orgName"`
				WorkspaceName string `json:"workspaceName"`
			}
			if json.Unmarshal([]byte(dataStr), &meta) == nil {
				if authMode == "" {
					authMode = meta.Type
				}
				if label == "" {
					label = meta.Label
				}
				if label == "" {
					label = meta.Name
				}
				if email == "" {
					email = meta.Email
				}
				if planTier == "" {
					planTier = meta.PlanTier
				}
				if orgName == "" {
					orgName = meta.OrgName
				}
				if orgName == "" {
					orgName = meta.WorkspaceName
				}
			}
		}
		displayLabel := strings.TrimSpace(label)
		if displayLabel == "" {
			if p := strings.TrimSpace(providerID); p != "" {
				displayLabel = p + " (" + id + ")"
			} else {
				displayLabel = id
			}
		}
		out[id] = agent.UsageAccountInfo{
			IdentityKey:   openCodeCredentialIdentityKey(id),
			DisplayLabel:  displayLabel,
			EmailRedacted: providerkit.RedactEmail(email),
			PlanTier:      strings.TrimSpace(planTier),
			AuthMode:      strings.TrimSpace(authMode),
			OrgName:       strings.TrimSpace(orgName),
		}
	}
	return out, rows.Err()
}
