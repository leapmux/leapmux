package zcode

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	zcodeModelUsageCursorSuffix = "#model_usage"
	zcodeLegacyMsgCursorSuffix  = "#message"
)

// ScanUsageHistory incrementally scans ZCode's native session database
// (model_usage, with pre-migration message fallback) via sqlitedb.OpenReadOnly
// using last_rowid cursors.
func (p zcodeProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	if emit == nil {
		return agent.UsageScanResult{}, nil
	}
	sq := q.StoredSessionQuery()
	dbPath, err := zcodeSessionDBPath(ctx, sq, p.storageQuery)
	if err != nil {
		if errors.Is(err, shellwrap.ErrNoCandidate) || errors.Is(err, os.ErrNotExist) {
			return agent.UsageScanResult{}, nil
		}
		return agent.UsageScanResult{}, err
	}
	if dbPath == "" {
		return agent.UsageScanResult{}, nil
	}
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return agent.UsageScanResult{}, nil
	}

	var accountKey string
	if home := q.HomeDir; home != "" {
		store := newZCodeCredentialStore(home, q.Getenv)
		if creds, credErr := store.readContext(ctx); credErr == nil {
			selection, _ := loadZCodeAccountSelection(home)
			if acct, _, ok := extractZCodeUsageAccount(creds, selection); ok {
				accountKey = acct.IdentityKey
				if emitAccount != nil {
					if err := emitAccount(acct); err != nil {
						return agent.UsageScanResult{}, err
					}
				}
			}
		}
	}

	db, err := sqlitedb.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return agent.UsageScanResult{}, err
	}
	defer func() { _ = db.Close() }()

	now := q.Now()
	hasModelUsage, err := sqlitedb.TableExists(ctx, db, "model_usage")
	if err != nil {
		return agent.UsageScanResult{}, err
	}
	useModelUsage := false
	if hasModelUsage {
		var count int64
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM model_usage LIMIT 1`).Scan(&count); err == nil && count > 0 {
			useModelUsage = true
		}
	}

	if useModelUsage {
		cursorKey := dbPath + zcodeModelUsageCursorSuffix
		cursor := q.Cursors[cursorKey]
		startRowID := cursor.LastRowID
		var maxTableRowID int64
		if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(rowid), 0) FROM model_usage`).Scan(&maxTableRowID); err != nil {
			return agent.UsageScanResult{}, err
		}
		if maxTableRowID < startRowID {
			startRowID = 0
		}
		records, maxSeen, err := queryZCodeModelUsageRows(ctx, db, "", startRowID, "", accountKey, now)
		if err != nil {
			return agent.UsageScanResult{}, err
		}
		for _, rec := range records {
			if err := emit(rec); err != nil {
				return agent.UsageScanResult{}, err
			}
		}
		if maxSeen > startRowID || maxTableRowID < cursor.LastRowID {
			if maxSeen < startRowID {
				maxSeen = maxTableRowID
			}
			return agent.UsageScanResult{
				UpdatedCursors: []agent.UsageScanCursor{{
					SourcePath: cursorKey,
					LastRowID:  maxSeen,
				}},
			}, nil
		}
		return agent.UsageScanResult{}, nil
	}

	hasMessage, err := sqlitedb.TableExists(ctx, db, "message")
	if err != nil || !hasMessage {
		return agent.UsageScanResult{}, err
	}
	cursorKey := dbPath + zcodeLegacyMsgCursorSuffix
	cursor := q.Cursors[cursorKey]
	startRowID := cursor.LastRowID
	var maxTableRowID int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(rowid), 0) FROM message`).Scan(&maxTableRowID); err != nil {
		return agent.UsageScanResult{}, err
	}
	if maxTableRowID < startRowID {
		startRowID = 0
	}
	maxSeen, err := scanZCodeLegacyMessages(ctx, db, startRowID, accountKey, now, emit)
	if err != nil {
		return agent.UsageScanResult{}, err
	}
	if maxSeen > startRowID || maxTableRowID < cursor.LastRowID {
		if maxSeen < startRowID {
			maxSeen = maxTableRowID
		}
		return agent.UsageScanResult{
			UpdatedCursors: []agent.UsageScanCursor{{
				SourcePath: cursorKey,
				LastRowID:  maxSeen,
			}},
		}, nil
	}
	return agent.UsageScanResult{}, nil
}

// PollUsageQuota fetches ZCode Coding Plan quota limits (/api/monitor/usage/quota/limit)
// and Start Plan billing balances (/api/v1/zcode-plan/billing/balance) using
// non-interactive credentials. Locked OS Keychain items are skipped cleanly
// without triggering any OS unlock prompt.
func (p zcodeProvider) PollUsageQuota(ctx context.Context, q agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
	home := q.Home()
	if home == "" {
		return agent.UsageQuotaPollResult{}, nil
	}
	store := newZCodeCredentialStore(home, q.Env)
	identity := zcodeClientIdentity{
		appVersion: zcodeUnknownAppVersion,
		deviceMid:  loadZCodeDeviceMid(home),
	}
	return pollZCodeUsageQuota(ctx, zcodeQuotaPollConfig{
		homeDir:     home,
		credentials: store,
		identity:    identity,
		httpClient:  zcodeStartPlanHTTPClient,
		endpoints:   zcodeProductionAccountEndpoints,
		now:         time.Now().UTC(),
	})
}

// RefreshUsageQuota implements agent.LiveQuotaRefresher on a running ZCode Agent.
func (a *Agent) RefreshUsageQuota(ctx context.Context) (agent.UsageQuotaPollResult, error) {
	endpoints := zcodeProductionAccountEndpoints
	if a.projectTokens != nil {
		endpoints = a.projectTokens.endpoints
	}
	res, err := pollZCodeUsageQuota(ctx, zcodeQuotaPollConfig{
		homeDir:     a.homeDir,
		credentials: a.credentials,
		identity:    a.identity,
		httpClient:  a.startPlanHTTP,
		endpoints:   endpoints,
		now:         a.Clock().Now().UTC(),
	})
	if err != nil {
		res.DisableStatelessFallback = true
	}
	return res, err
}

type zcodeQuotaPollConfig struct {
	homeDir     string
	credentials zcodeCredentialStore
	identity    zcodeClientIdentity
	httpClient  *http.Client
	endpoints   zcodeAccountEndpoints
	now         time.Time
}

func pollZCodeUsageQuota(ctx context.Context, cfg zcodeQuotaPollConfig) (agent.UsageQuotaPollResult, error) {
	now := cfg.now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	client := cfg.httpClient
	if client == nil {
		client = zcodeStartPlanHTTPClient
	}
	endpoints := cfg.endpoints
	if endpoints.zai == "" && endpoints.bigModel == "" {
		endpoints = zcodeProductionAccountEndpoints
	}

	var creds zcodeCredentials
	if cfg.credentials.path != "" {
		readCreds, err := cfg.credentials.readContext(ctx)
		if err != nil {
			if errors.Is(err, errZCodeCredentialStoreUnavailable) {
				// Never prompt or fail background polling when keyring is locked.
				return agent.UsageQuotaPollResult{}, nil
			}
			return agent.UsageQuotaPollResult{}, err
		}
		creds = readCreds
	}

	selection, _ := loadZCodeAccountSelection(cfg.homeDir)
	providers, _ := loadZCodeRegistryProviders(cfg.homeDir)

	var result agent.UsageQuotaPollResult
	acct, family, hasAcct := extractZCodeUsageAccount(creds, selection)
	if hasAcct {
		acctCopy := acct
		result.Account = &acctCopy
	}
	if family == "" {
		family = resolveZCodePreferredFamily(creds, selection)
	}

	// Collect credentials without invoking any interactive OS Keychain unlock.
	session, _, sessionErr := creds.session(family)
	if sessionErr != nil && !errors.Is(sessionErr, errZCodeCredentialStoreUnavailable) {
		// Keep independently readable tokens even when another field failed.
		_ = sessionErr
	}

	codingCredential := session.accessToken
	codingBaseURL := ""
	startPlanCredential := session.zcodeJWT
	startPlanBaseURL := ""

	codingLegacyID := "builtin:" + family + "-coding-plan"
	startPlanLegacyID := "builtin:" + family + "-start-plan"
	for _, prov := range providers {
		switch prov.ProviderID {
		case codingLegacyID:
			if codingBaseURL == "" {
				codingBaseURL = strings.TrimSpace(prov.BaseURL)
			}
			if codingCredential == "" {
				if key, ok := prov.inlineAPIKey(); ok {
					codingCredential = key
				}
			}
		case startPlanLegacyID:
			if startPlanBaseURL == "" {
				startPlanBaseURL = strings.TrimSpace(prov.BaseURL)
			}
			if startPlanCredential == "" {
				if key, ok := prov.inlineAPIKey(); ok {
					startPlanCredential = key
				}
			}
		}
	}

	origin, originErr := endpoints.origin(family)
	if codingBaseURL == "" && originErr == nil {
		codingBaseURL = origin
	}
	if startPlanBaseURL == "" && originErr == nil {
		startPlanBaseURL = origin
	}

	// If the OS keyring is locked and no non-keyring credential is available, skip cleanly.
	if codingCredential == "" && startPlanCredential == "" {
		return result, nil
	}

	var firstErr error
	if codingCredential != "" && codingBaseURL != "" {
		obs, planTier, retryAfter, err := fetchZCodeCodingPlanQuotaLimit(ctx, client, codingBaseURL, codingCredential, cfg.identity, now)
		if !retryAfter.IsZero() && retryAfter.After(result.RetryAfter) {
			result.RetryAfter = retryAfter
		}
		if err != nil {
			firstErr = err
		} else {
			result.Snapshots = append(result.Snapshots, obs...)
			if planTier != "" && result.Account != nil && result.Account.PlanTier == "" {
				result.Account.PlanTier = planTier
			}
		}
	}

	if startPlanCredential != "" && startPlanBaseURL != "" {
		balanceURL, urlErr := zcodeStartPlanBalanceURL(startPlanBaseURL, cfg.identity.appVersion)
		if urlErr == nil {
			reply, reqErr := sendZCodeBalanceRequest(ctx, client, balanceURL, startPlanCredential, cfg.identity)
			if !reply.retryAfter.IsZero() && reply.retryAfter.After(result.RetryAfter) {
				result.RetryAfter = reply.retryAfter
			}
			if reqErr != nil {
				if firstErr == nil {
					firstErr = reqErr
				}
			} else if reply.status >= 200 && reply.status <= 299 {
				obs, planName, parseErr := zcodeStartPlanBalanceObservations(reply.body, reply.dateSeconds, now)
				if parseErr != nil {
					if firstErr == nil {
						firstErr = parseErr
					}
				} else {
					result.Snapshots = append(result.Snapshots, obs...)
					if planName != "" && result.Account != nil && result.Account.PlanTier == "" {
						result.Account.PlanTier = planName
					}
				}
			} else if firstErr == nil {
				firstErr = fmt.Errorf("billing/balance returned HTTP %d: %s", reply.status, strings.TrimSpace(string(reply.body)))
			}
		}
	}

	if len(result.Snapshots) == 0 && firstErr != nil {
		return result, firstErr
	}
	return result, nil
}

func resolveZCodePreferredFamily(creds zcodeCredentials, selection zcodeAccountSelection) string {
	if active, err := creds.get(zcodeCredentialActiveProvider); err == nil && (active == zcodeFamilyZAI || active == zcodeFamilyBigModel) {
		return active
	}
	if selection.domain == zcodeFamilyZAI || selection.domain == zcodeFamilyBigModel {
		return selection.domain
	}
	return zcodeFamilyZAI
}

// extractZCodeUsageAccount extracts canonical non-secret account metadata from
// oauth:*:user_info without triggering an interactive Keychain prompt.
func extractZCodeUsageAccount(creds zcodeCredentials, selection zcodeAccountSelection) (agent.UsageAccountInfo, string, bool) {
	families := make([]string, 0, 3)
	addFamily := func(f string) {
		if f != zcodeFamilyZAI && f != zcodeFamilyBigModel {
			return
		}
		for _, existing := range families {
			if existing == f {
				return
			}
		}
		families = append(families, f)
	}
	if active, err := creds.get(zcodeCredentialActiveProvider); err == nil {
		addFamily(active)
	}
	addFamily(selection.domain)
	addFamily(zcodeFamilyZAI)
	addFamily(zcodeFamilyBigModel)

	for _, family := range families {
		profile, err := creds.get(zcodeOAuthUserInfoKey(family))
		if err != nil || profile == "" {
			continue
		}
		acct, ok := parseZCodeUserInfoAccount(family, profile)
		if !ok {
			continue
		}
		if token, tokenErr := creds.get(zcodeOAuthAccessTokenKey(family)); tokenErr == nil && token != "" {
			acct.AuthMode = "oauth"
		} else if jwt, jwtErr := creds.startPlanJWT(family); jwtErr == nil && jwt != "" {
			acct.AuthMode = "start_plan"
		}
		return acct, family, true
	}
	return agent.UsageAccountInfo{}, "", false
}

func parseZCodeUserInfoAccount(family, profile string) (agent.UsageAccountInfo, bool) {
	var fields map[string]any
	if json.Unmarshal([]byte(profile), &fields) != nil || fields == nil {
		return agent.UsageAccountInfo{}, false
	}
	userID := zcodeTrimJSString(zcodeProfileAccountID(family, profile))
	email, _ := fields["email"].(string)
	email = strings.TrimSpace(email)

	var identityKey string
	switch {
	case userID != "" && userID != "unknown":
		identityKey = "zcode:" + family + ":" + userID
	case email != "":
		if hash := providerkit.HashEmailForIdentity(email); hash != "" {
			identityKey = "zcode:" + family + ":email:" + hash
		}
	default:
		return agent.UsageAccountInfo{}, false
	}

	displayName := ""
	for _, key := range []string{"displayName", "name", "username"} {
		if val, ok := fields[key].(string); ok {
			if trimmed := strings.TrimSpace(val); trimmed != "" {
				displayName = trimmed
				break
			}
		}
	}
	if displayName == "" {
		displayName = "ZCode (" + family + ")"
	}
	orgName, _ := fields["organizationName"].(string)
	if orgName == "" {
		orgName, _ = fields["orgName"].(string)
	}

	return agent.UsageAccountInfo{
		IdentityKey:   identityKey,
		DisplayLabel:  displayName,
		EmailRedacted: providerkit.RedactEmail(email),
		OrgName:       strings.TrimSpace(orgName),
	}, true
}

func zcodeSessionMaxUsageRowID(ctx context.Context, dbPath, sessionID string) (int64, error) {
	if dbPath == "" || sessionID == "" {
		return 0, nil
	}
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	db, err := sqlitedb.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()

	hasModelUsage, err := sqlitedb.TableExists(ctx, db, "model_usage")
	if err != nil || !hasModelUsage {
		return 0, err
	}
	hasSession, err := sqlitedb.TableExists(ctx, db, "session")
	if err != nil {
		return 0, err
	}
	var maxRowID int64
	if hasSession {
		err = db.QueryRowContext(ctx, `
			SELECT COALESCE(MAX(m.rowid), 0)
			FROM model_usage m
			LEFT JOIN session s ON s.id = m.session_id
			WHERE m.session_id = ? OR s.parent_id = ?`, sessionID, sessionID).Scan(&maxRowID)
	} else {
		err = db.QueryRowContext(ctx, `
			SELECT COALESCE(MAX(rowid), 0)
			FROM model_usage
			WHERE session_id = ?`, sessionID).Scan(&maxRowID)
	}
	return maxRowID, err
}

func readZCodeLiveModelUsage(
	ctx context.Context,
	dbPath, sessionID string,
	afterRowID int64,
	defaultWorkingDir, accountKey string,
	now time.Time,
) ([]agent.UsageRecord, int64, error) {
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return nil, afterRowID, nil
	}
	db, err := sqlitedb.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return nil, afterRowID, err
	}
	defer func() { _ = db.Close() }()

	hasModelUsage, err := sqlitedb.TableExists(ctx, db, "model_usage")
	if err != nil || !hasModelUsage {
		return nil, afterRowID, err
	}
	return queryZCodeModelUsageRows(ctx, db, sessionID, afterRowID, defaultWorkingDir, accountKey, now)
}

func queryZCodeModelUsageRows(
	ctx context.Context,
	db *sql.DB,
	sessionFilter string,
	afterRowID int64,
	defaultWorkingDir, accountKey string,
	now time.Time,
) ([]agent.UsageRecord, int64, error) {
	cols, err := sqlitedb.TableColumns(ctx, db, "model_usage")
	if err != nil {
		return nil, afterRowID, err
	}
	hasSession, err := sqlitedb.TableExists(ctx, db, "session")
	if err != nil {
		return nil, afterRowID, err
	}
	var sessionCols map[string]bool
	if hasSession {
		sessionCols, err = sqlitedb.TableColumns(ctx, db, "session")
		if err != nil {
			return nil, afterRowID, err
		}
	}

	parentExpr := "''"
	dirExpr := "''"
	joinClause := ""
	if hasSession {
		joinClause = " LEFT JOIN session s ON s.id = m.session_id"
		if sessionCols["parent_id"] {
			parentExpr = "COALESCE(s.parent_id, '')"
		}
		if sessionCols["directory"] {
			dirExpr = "COALESCE(s.directory, '')"
		}
	}

	selectCols := []string{
		"m.rowid",
		sqlitedb.FirstColumnExpr(cols, "m", "''", "session_id"),
		sqlitedb.FirstColumnExpr(cols, "m", "''", "query_source"),
		sqlitedb.FirstColumnExpr(cols, "m", "''", "logical_request_id"),
		sqlitedb.FirstColumnExpr(cols, "m", "0", "attempt_index"),
		sqlitedb.FirstColumnExpr(cols, "m", "''", "provider_id"),
		sqlitedb.FirstColumnExpr(cols, "m", "''", "model_id", "model"),
		sqlitedb.FirstColumnExpr(cols, "m", "''", "serving_model_id"),
		sqlitedb.FirstColumnExpr(cols, "m", "0", "input_tokens"),
		sqlitedb.FirstColumnExpr(cols, "m", "0", "uncached_input_tokens"),
		sqlitedb.FirstColumnExpr(cols, "m", "0", "cache_read_tokens", "cache_read_input_tokens"),
		sqlitedb.FirstColumnExpr(cols, "m", "0", "cache_write_tokens", "cache_creation_input_tokens", "cache_write_input_tokens"),
		sqlitedb.FirstColumnExpr(cols, "m", "0", "output_tokens"),
		sqlitedb.FirstColumnExpr(cols, "m", "0", "reasoning_tokens"),
		sqlitedb.FirstColumnExpr(cols, "m", "0", "total_tokens"),
		sqlitedb.FirstColumnExpr(cols, "m", "0.0", "cost_usd", "cost"),
		sqlitedb.FirstColumnExpr(cols, "m", "0", "cost_usd_micros"),
		sqlitedb.FirstColumnExpr(cols, "m", "''", "currency", "cost_currency"),
		sqlitedb.FirstColumnExpr(cols, "m", "0", "latency_ms", "duration_ms"),
		sqlitedb.FirstColumnExpr(cols, "m", "0", "ttft_ms"),
		sqlitedb.FirstColumnExpr(cols, "m", "0", "time_created", "created_at", "timestamp"),
		parentExpr,
		dirExpr,
	}
	query := "SELECT " + strings.Join(selectCols, ", ") + " FROM model_usage m" + joinClause + " WHERE m.rowid > ?"

	args := []any{afterRowID}
	if sessionFilter != "" {
		if hasSession && sessionCols["parent_id"] {
			query += ` AND (m.session_id = ? OR s.parent_id = ?)`
			args = append(args, sessionFilter, sessionFilter)
		} else {
			query += ` AND m.session_id = ?`
			args = append(args, sessionFilter)
		}
	}
	query += ` ORDER BY m.rowid ASC`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, afterRowID, err
	}
	defer func() { _ = rows.Close() }()

	maxRowID := afterRowID
	var records []agent.UsageRecord
	for rows.Next() {
		var (
			rowID         int64
			sessionID     string
			querySource   string
			logicalReqID  string
			attemptIndex  int64
			providerID    string
			modelID       string
			servingModel  string
			inputTokens   int64
			uncachedCol   int64
			cacheRead     int64
			cacheWrite    int64
			outputTokens  int64
			reasoning     int64
			totalTokens   int64
			costUSD       float64
			costMicrosCol int64
			currency      string
			latencyMS     int64
			ttftMS        int64
			createdRaw    any
			parentID      string
			workingDir    string
		)
		if err := rows.Scan(
			&rowID, &sessionID, &querySource, &logicalReqID, &attemptIndex,
			&providerID, &modelID, &servingModel,
			&inputTokens, &uncachedCol, &cacheRead, &cacheWrite,
			&outputTokens, &reasoning, &totalTokens,
			&costUSD, &costMicrosCol, &currency,
			&latencyMS, &ttftMS, &createdRaw,
			&parentID, &workingDir,
		); err != nil {
			return nil, maxRowID, err
		}
		if rowID > maxRowID {
			maxRowID = rowID
		}

		var uncachedInput int64
		if cols["uncached_input_tokens"] && (uncachedCol > 0 || inputTokens == 0) {
			uncachedInput = max(0, uncachedCol)
		} else {
			uncachedInput = providerkit.NormalizeCacheInclusiveInput(inputTokens, cacheRead, cacheWrite)
		}
		nonReasoningOutput := max(0, outputTokens)
		reasoningTokens := max(0, reasoning)
		if reasoningTokens > 0 {
			// If total_tokens proves output_tokens already includes reasoning_tokens
			// (or total_tokens is omitted and output >= reasoning), subtract reasoning
			// so the five buckets remain mutually exclusive.
			if (totalTokens > 0 && inputTokens+outputTokens == totalTokens) ||
				(totalTokens == 0 && outputTokens >= reasoningTokens) {
				nonReasoningOutput = providerkit.NormalizeReasoningInclusiveOutput(outputTokens, reasoningTokens)
			}
		}

		costMicros := int64(0)
		costSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
		curr := strings.ToUpper(strings.TrimSpace(currency))
		if curr == "" || curr == zcodeUsageCurrencyUSD {
			if costMicrosCol > 0 {
				costMicros = costMicrosCol
				costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
			} else if !math.IsNaN(costUSD) && !math.IsInf(costUSD, 0) && costUSD > 0 {
				costMicros = int64(math.Round(costUSD * 1_000_000))
				costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
			}
		}

		if uncachedInput == 0 && cacheRead == 0 && cacheWrite == 0 && nonReasoningOutput == 0 && reasoningTokens == 0 && costMicros == 0 {
			continue
		}

		dedupKey := zcodeCanonicalModelUsageDedupKey(querySource, logicalReqID, attemptIndex, sessionID, rowID)
		fullModelID := zcodeCompositeModelID(providerID, modelID)
		if workingDir == "" {
			workingDir = defaultWorkingDir
		}
		occurredAt := parseZCodeSQLiteTime(createdRaw, now)

		subagentRole := ""
		if parentID != "" && querySource != "" && querySource != "main_turn" {
			subagentRole = querySource
		}

		records = append(records, agent.UsageRecord{
			DedupKey:                 dedupKey,
			AgentSessionID:           sessionID,
			ParentSessionID:          parentID,
			SubagentRole:             subagentRole,
			AccountIdentityKey:       accountKey,
			ModelID:                  fullModelID,
			ServingModelID:           strings.TrimSpace(servingModel),
			WorkingDir:               workingDir,
			OccurredAt:               occurredAt,
			UncachedInputTokens:      uncachedInput,
			CacheReadTokens:          max(0, cacheRead),
			CacheWriteTokens:         max(0, cacheWrite),
			NonReasoningOutputTokens: nonReasoningOutput,
			ReasoningTokens:          reasoningTokens,
			CostUSDMicros:            costMicros,
			CostSource:               costSource,
			LatencyMS:                max(0, latencyMS),
			TTFTMS:                   max(0, ttftMS),
		})
	}
	return records, maxRowID, rows.Err()
}

func zcodeCanonicalModelUsageDedupKey(querySource, logicalRequestID string, attemptIndex int64, sessionID string, rowID int64) string {
	querySource = strings.TrimSpace(querySource)
	logicalRequestID = strings.TrimSpace(logicalRequestID)
	if logicalRequestID != "" {
		return querySource + ":" + logicalRequestID + ":" + strconv.FormatInt(attemptIndex, 10)
	}
	return sessionID + ":rowid:" + strconv.FormatInt(rowID, 10)
}

func zcodeCompositeModelID(providerID, modelID string) string {
	providerID = strings.TrimSpace(providerID)
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return ""
	}
	if providerID != "" && !strings.Contains(modelID, "/") {
		return providerID + "/" + modelID
	}
	return modelID
}

func parseZCodeSQLiteTime(raw any, fallback time.Time) time.Time {
	switch v := raw.(type) {
	case int64:
		if v <= 0 {
			return fallback
		}
		if v >= 1e12 {
			return time.UnixMilli(v).UTC()
		}
		return time.Unix(v, 0).UTC()
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return fallback
		}
		if v >= 1e12 {
			return time.UnixMilli(int64(v)).UTC()
		}
		return time.Unix(int64(v), 0).UTC()
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return fallback
		}
		if parsed, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return parsed.UTC()
		}
		if parsed, err := time.Parse("2006-01-02 15:04:05", s); err == nil {
			return parsed.UTC()
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
			if n >= 1e12 {
				return time.UnixMilli(n).UTC()
			}
			return time.Unix(n, 0).UTC()
		}
	case time.Time:
		if !v.IsZero() {
			return v.UTC()
		}
	}
	return fallback
}

// scanZCodeLegacyMessages scans pre-migration ZCode message rows when the
// model_usage table does not yet exist (or has no rows).
func scanZCodeLegacyMessages(
	ctx context.Context,
	db *sql.DB,
	afterRowID int64,
	accountKey string,
	now time.Time,
	emit func(agent.UsageRecord) error,
) (int64, error) {
	msgCols, err := sqlitedb.TableColumns(ctx, db, "message")
	if err != nil {
		return afterRowID, err
	}
	hasSession, err := sqlitedb.TableExists(ctx, db, "session")
	if err != nil {
		return afterRowID, err
	}
	var sessionCols map[string]bool
	if hasSession {
		sessionCols, err = sqlitedb.TableColumns(ctx, db, "session")
		if err != nil {
			return afterRowID, err
		}
	}

	parentExpr := "''"
	dirExpr := "''"
	joinClause := ""
	if hasSession {
		joinClause = " LEFT JOIN session s ON s.id = m.session_id"
		if sessionCols["parent_id"] {
			parentExpr = "COALESCE(s.parent_id, '')"
		}
		if sessionCols["directory"] {
			dirExpr = "COALESCE(s.directory, '')"
		}
	}

	query := fmt.Sprintf(`
		SELECT m.rowid, %s, %s, %s, %s, %s, %s
		FROM message m%s
		WHERE m.rowid > ?
		ORDER BY m.rowid ASC`,
		sqlitedb.FirstColumnExpr(msgCols, "m", "''", "id"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "''", "session_id"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "''", "data"),
		sqlitedb.FirstColumnExpr(msgCols, "m", "0", "time_created"),
		parentExpr,
		dirExpr,
		joinClause,
	)

	rows, err := db.QueryContext(ctx, query, afterRowID)
	if err != nil {
		return afterRowID, err
	}
	defer func() { _ = rows.Close() }()

	maxRowID := afterRowID
	for rows.Next() {
		var (
			rowID      int64
			msgID      string
			sessionID  string
			dataStr    string
			createdRaw any
			parentID   string
			workingDir string
		)
		if err := rows.Scan(&rowID, &msgID, &sessionID, &dataStr, &createdRaw, &parentID, &workingDir); err != nil {
			return maxRowID, err
		}
		if rowID > maxRowID {
			maxRowID = rowID
		}
		rec, ok := parseZCodeLegacyMessageRecord(msgID, sessionID, parentID, workingDir, accountKey, dataStr, createdRaw, now)
		if !ok {
			continue
		}
		if err := emit(rec); err != nil {
			return maxRowID, err
		}
	}
	return maxRowID, rows.Err()
}

func parseZCodeLegacyMessageRecord(
	msgID, sessionID, parentID, workingDir, accountKey, dataStr string,
	createdRaw any,
	now time.Time,
) (agent.UsageRecord, bool) {
	if strings.TrimSpace(dataStr) == "" || sessionID == "" || msgID == "" {
		return agent.UsageRecord{}, false
	}
	var payload struct {
		Role       string  `json:"role"`
		Type       string  `json:"type"`
		ProviderID string  `json:"providerID"`
		ModelID    string  `json:"modelID"`
		Cost       float64 `json:"cost"`
		Currency   string  `json:"currency"`
		Tokens     *struct {
			Input     int64 `json:"input"`
			Output    int64 `json:"output"`
			Reasoning int64 `json:"reasoning"`
			Cache     struct {
				Read  int64 `json:"read"`
				Write int64 `json:"write"`
			} `json:"cache"`
		} `json:"tokens"`
		Usage *zcodeUsage `json:"usage"`
		Time  struct {
			Created   int64 `json:"created"`
			Completed int64 `json:"completed"`
		} `json:"time"`
	}
	if json.Unmarshal([]byte(dataStr), &payload) != nil {
		return agent.UsageRecord{}, false
	}
	if payload.Role != "" && payload.Role != "assistant" {
		return agent.UsageRecord{}, false
	}
	if payload.Role == "" && payload.Type != "" && payload.Type != "assistant" {
		return agent.UsageRecord{}, false
	}

	var uncached, cacheRead, cacheWrite, nonReasoning, reasoning int64
	switch {
	case payload.Tokens != nil:
		uncached = max(0, payload.Tokens.Input)
		cacheRead = max(0, payload.Tokens.Cache.Read)
		cacheWrite = max(0, payload.Tokens.Cache.Write)
		nonReasoning = max(0, payload.Tokens.Output)
		reasoning = max(0, payload.Tokens.Reasoning)
	case payload.Usage != nil:
		uncached = providerkit.NormalizeCacheInclusiveInput(
			payload.Usage.InputTokens,
			payload.Usage.CacheReadTokens,
			payload.Usage.CacheWriteTokens,
		)
		cacheRead = max(0, payload.Usage.CacheReadTokens)
		cacheWrite = max(0, payload.Usage.CacheWriteTokens)
		nonReasoning = max(0, payload.Usage.OutputTokens)
	default:
		return agent.UsageRecord{}, false
	}

	var costMicros int64
	costSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	curr := strings.ToUpper(strings.TrimSpace(payload.Currency))
	if (curr == "" || curr == zcodeUsageCurrencyUSD) && !math.IsNaN(payload.Cost) && !math.IsInf(payload.Cost, 0) && payload.Cost > 0 {
		costMicros = int64(math.Round(payload.Cost * 1_000_000))
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
	}
	if uncached == 0 && cacheRead == 0 && cacheWrite == 0 && nonReasoning == 0 && reasoning == 0 && costMicros == 0 {
		return agent.UsageRecord{}, false
	}

	occurredAt := parseZCodeSQLiteTime(createdRaw, now)
	if payload.Time.Completed > 0 {
		occurredAt = parseZCodeSQLiteTime(payload.Time.Completed, occurredAt)
	} else if payload.Time.Created > 0 {
		occurredAt = parseZCodeSQLiteTime(payload.Time.Created, occurredAt)
	}

	var latencyMS int64
	if payload.Time.Created > 0 && payload.Time.Completed > payload.Time.Created {
		latencyMS = payload.Time.Completed - payload.Time.Created
	}

	return agent.UsageRecord{
		DedupKey:                 sessionID + ":" + msgID,
		AgentSessionID:           sessionID,
		ParentSessionID:          parentID,
		AccountIdentityKey:       accountKey,
		ModelID:                  zcodeCompositeModelID(payload.ProviderID, payload.ModelID),
		WorkingDir:               workingDir,
		OccurredAt:               occurredAt,
		UncachedInputTokens:      uncached,
		CacheReadTokens:          cacheRead,
		CacheWriteTokens:         cacheWrite,
		NonReasoningOutputTokens: nonReasoning,
		ReasoningTokens:          reasoning,
		CostUSDMicros:            costMicros,
		CostSource:               costSource,
		LatencyMS:                latencyMS,
	}, true
}
