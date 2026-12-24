package ohmypi

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

const (
	ompUsageCLITimeout   = 10 * time.Second
	ompUsageCLIMaxOutput = 2 << 20
)

// ompCanonicalIdentityKey builds a deterministic, non-secret cross-Worker
// identity key for a routed Oh My Pi credential or provider.
func ompCanonicalIdentityKey(provider, accountID, email, orgID string, credID int64) string {
	prov := strings.ToLower(strings.TrimSpace(provider))
	acctID := strings.TrimSpace(accountID)
	org := strings.TrimSpace(orgID)
	emailHash := providerkit.HashEmailForIdentity(email)

	switch {
	case prov != "" && org != "" && acctID != "":
		return fmt.Sprintf("omp:%s:%s:%s", prov, org, acctID)
	case prov != "" && acctID != "":
		return fmt.Sprintf("omp:%s:%s", prov, acctID)
	case prov != "" && emailHash != "":
		return fmt.Sprintf("omp:%s:email:%s", prov, emailHash)
	case prov != "" && credID > 0:
		return fmt.Sprintf("omp:%s:cred:%d", prov, credID)
	case prov != "":
		return "omp:" + prov
	case acctID != "":
		return "omp:" + acctID
	case emailHash != "":
		return "omp:email:" + emailHash
	default:
		return "omp:default"
	}
}

// ompAgentDBPath resolves Oh My Pi's agent.db path (`~/.omp/agent/agent.db` by
// default), honoring OMP_PROFILE, PI_PROFILE, PI_CONFIG_DIR, PI_CODING_AGENT_DIR,
// and XDG_DATA_HOME.
func ompAgentDBPath(q agent.StoredSessionQuery) string {
	profile, ok := activeProfile(q)
	if !ok {
		return ""
	}
	var defaultAgentDir string
	if home := q.Home(); home != "" {
		configDir := q.Env(envConfigDir)
		if configDir == "" {
			configDir = defaultConfigDirName
		}
		configRoot := filepath.Join(home, configDir)
		if profile != "" {
			configRoot = filepath.Join(configRoot, "profiles", profile)
		}
		defaultAgentDir = filepath.Join(configRoot, "agent")
	}
	agentDir := defaultAgentDir
	if profile == "" {
		if override := q.Env(envAgentDir); override != "" {
			agentDir = resolveAgainst(q.WorkingDir, override)
		}
	}
	if agentDir != "" {
		candidate := filepath.Join(agentDir, "agent.db")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if agentDir == defaultAgentDir {
		if dataRoot := xdgDataRoot(q, profile); dataRoot != "" {
			candidate := filepath.Join(dataRoot, "agent.db")
			if _, err := os.Stat(candidate); err == nil {
				return candidate
			}
		}
	}
	if agentDir == "" {
		return ""
	}
	return filepath.Join(agentDir, "agent.db")
}

// PollUsageQuota queries `omp usage --json` via providerkit.RunCLI (gracefully
// skipping when the CLI is absent or fails) and reads `~/.omp/agent/agent.db`
// read-only via sqlitedb.OpenReadOnly (`auth_credentials`, `usage_history`,
// `auth_credential_blocks`), mapping routed OAuth credentials to canonical
// non-secret identity keys.
func (ompProvider) PollUsageQuota(ctx context.Context, q agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
	var result agent.UsageQuotaPollResult
	now := time.Now().UTC()

	byBucket := make(map[string]agent.UsageQuotaObservation)
	var bucketOrder []string
	addObs := func(obs agent.UsageQuotaObservation) {
		key := strings.TrimSpace(obs.BucketKey)
		if key == "" {
			return
		}
		if _, exists := byBucket[key]; !exists {
			bucketOrder = append(bucketOrder, key)
			byBucket[key] = obs
		}
	}

	// 1. Read routed credentials, cached usage_history, and active blocks from agent.db.
	var credsByID map[int64]ompCredentialMeta
	var credsByProvider map[string]ompCredentialMeta
	var dbAccounts []agent.UsageAccountInfo
	var dbSnapshots []agent.UsageQuotaObservation
	if dbPath := ompAgentDBPath(q); dbPath != "" {
		if _, statErr := os.Stat(dbPath); statErr == nil {
			if db, err := sqlitedb.OpenReadOnly(ctx, dbPath); err == nil {
				defer func() { _ = db.Close() }()
				credsByID, credsByProvider, dbAccounts = readOMPCredentials(ctx, db)
				dbSnapshots = append(dbSnapshots, readOMPUsageHistory(ctx, db, credsByID, credsByProvider, now)...)
				dbSnapshots = append(dbSnapshots, readOMPCredentialBlocks(ctx, db, credsByID, now)...)
			}
		}
	}

	// 2. Run `omp usage --json` via providerkit.RunCLI (best-effort; skip if missing).
	var cliAccount *agent.UsageAccountInfo
	if cliOut, ok := runOMPUsageCLI(ctx, q); ok {
		parsedAccount, parsedSnaps := parseOMPUsageJSON(cliOut, credsByID, credsByProvider, now, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_HTTP)
		cliAccount = parsedAccount
		for _, snap := range parsedSnaps {
			addObs(snap)
		}
	}

	// 3. Merge agent.db snapshots (live CLI snapshots win for matching bucket keys).
	for _, snap := range dbSnapshots {
		addObs(snap)
	}

	// 4. Resolve canonical account metadata (prefer active OAuth credential from agent.db,
	// falling back to CLI-reported account).
	for _, acct := range dbAccounts {
		if strings.EqualFold(acct.AuthMode, "oauth") {
			a := acct
			result.Account = &a
			break
		}
	}
	if result.Account == nil && cliAccount != nil {
		result.Account = cliAccount
	}
	if result.Account == nil && len(dbAccounts) > 0 {
		a := dbAccounts[0]
		result.Account = &a
	}

	if len(bucketOrder) > 0 {
		result.Snapshots = make([]agent.UsageQuotaObservation, 0, len(bucketOrder))
		for _, k := range bucketOrder {
			result.Snapshots = append(result.Snapshots, byBucket[k])
		}
	}
	return result, nil
}

func runOMPUsageCLI(ctx context.Context, q agent.StoredSessionQuery) ([]byte, bool) {
	// Avoid hitting a host-installed `omp` binary when a unit test supplies a
	// lookup-only fixture environment (`Getenv != nil`, `EnvEntries == nil`) with
	// no explicit RuntimeLocator and no PATH entry.
	if q.RuntimeLocator == nil && q.EnvEntries == nil && q.Getenv != nil && strings.TrimSpace(q.Env("PATH")) == "" {
		return nil, false
	}
	locator := ompLocator
	if q.RuntimeLocator != nil {
		locator = *q.RuntimeLocator
	}
	run := providerkit.CLIRun{
		Locator:    locator,
		Label:      "Oh My Pi",
		Shell:      q.Shell,
		LoginShell: q.LoginShell,
		Args:       []string{"usage", "--json"},
		WorkingDir: q.WorkingDir,
		Timeout:    ompUsageCLITimeout,
		MaxOutput:  ompUsageCLIMaxOutput,
	}
	if env := q.Environ(); env != nil {
		run.Env = func([]string) []string { return env }
	}
	out, err := providerkit.RunCLI(ctx, run)
	if err != nil {
		return nil, false
	}
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 {
		return nil, false
	}
	return trimmed, true
}

type ompCredentialMeta struct {
	ID       int64
	Provider string
	Account  agent.UsageAccountInfo
}

func ompTableColumns(ctx context.Context, db *sql.DB, table string) map[string]bool {
	cols, err := sqlitedb.TableColumns(ctx, db, table)
	if err != nil {
		return map[string]bool{}
	}
	return cols
}

func readOMPCredentials(ctx context.Context, db *sql.DB) (map[int64]ompCredentialMeta, map[string]ompCredentialMeta, []agent.UsageAccountInfo) {
	byID := make(map[int64]ompCredentialMeta)
	byProvider := make(map[string]ompCredentialMeta)
	cols := ompTableColumns(ctx, db, "auth_credentials")
	if len(cols) == 0 {
		return byID, byProvider, nil
	}

	colExpr := func(candidates ...string) string {
		for _, c := range candidates {
			if cols[c] {
				return c
			}
		}
		return "''"
	}
	intExpr := func(candidates ...string) string {
		for _, c := range candidates {
			if cols[c] {
				return c
			}
		}
		return "0"
	}

	query := fmt.Sprintf(
		"SELECT %s, %s, %s, %s, %s, %s, %s, %s, %s, %s FROM auth_credentials ORDER BY rowid ASC",
		intExpr("id", "rowid"),
		colExpr("provider"),
		colExpr("credential_type", "type", "auth_mode"),
		colExpr("email"),
		colExpr("account_id"),
		colExpr("org_id", "organization_id"),
		colExpr("org_name", "organization_name"),
		colExpr("plan_tier", "plan"),
		colExpr("data", "payload", "metadata", "credential"),
		intExpr("disabled"),
	)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return byID, byProvider, nil
	}
	defer func() { _ = rows.Close() }()

	var accounts []agent.UsageAccountInfo
	for rows.Next() {
		var (
			credID    int64
			provider  sql.NullString
			credType  sql.NullString
			email     sql.NullString
			accountID sql.NullString
			orgID     sql.NullString
			orgName   sql.NullString
			planTier  sql.NullString
			dataJSON  sql.NullString
			disabled  sql.NullInt64
		)
		if err := rows.Scan(&credID, &provider, &credType, &email, &accountID, &orgID, &orgName, &planTier, &dataJSON, &disabled); err != nil {
			continue
		}
		if disabled.Valid && disabled.Int64 != 0 {
			continue
		}
		prov := strings.TrimSpace(provider.String)
		authMode := strings.TrimSpace(credType.String)
		rawEmail := strings.TrimSpace(email.String)
		acctID := strings.TrimSpace(accountID.String)
		oID := strings.TrimSpace(orgID.String)
		oName := strings.TrimSpace(orgName.String)
		plan := strings.TrimSpace(planTier.String)

		// Extract only non-secret identity metadata from the JSON blob; ignore tokens/keys.
		if trimmed := strings.TrimSpace(dataJSON.String); strings.HasPrefix(trimmed, "{") {
			var blob struct {
				Type             string `json:"type"`
				Email            string `json:"email"`
				AccountID        string `json:"accountId"`
				AccountIDSnake   string `json:"account_id"`
				OrgID            string `json:"orgId"`
				OrganizationID   string `json:"organizationId"`
				OrgName          string `json:"orgName"`
				OrganizationName string `json:"organizationName"`
				Plan             string `json:"plan"`
				PlanTier         string `json:"planTier"`
				SubscriptionType string `json:"subscriptionType"`
				Login            string `json:"login"`
				User             *struct {
					Email string `json:"email"`
					ID    string `json:"id"`
					Login string `json:"login"`
				} `json:"user"`
			}
			if json.Unmarshal([]byte(trimmed), &blob) == nil {
				authMode = cmp.Or(authMode, strings.TrimSpace(blob.Type))
				rawEmail = cmp.Or(rawEmail, strings.TrimSpace(blob.Email))
				acctID = cmp.Or(acctID, strings.TrimSpace(blob.AccountID), strings.TrimSpace(blob.AccountIDSnake), strings.TrimSpace(blob.Login))
				oID = cmp.Or(oID, strings.TrimSpace(blob.OrgID), strings.TrimSpace(blob.OrganizationID))
				oName = cmp.Or(oName, strings.TrimSpace(blob.OrgName), strings.TrimSpace(blob.OrganizationName))
				plan = cmp.Or(plan, strings.TrimSpace(blob.PlanTier), strings.TrimSpace(blob.Plan), strings.TrimSpace(blob.SubscriptionType))
				if blob.User != nil {
					rawEmail = cmp.Or(rawEmail, strings.TrimSpace(blob.User.Email))
					acctID = cmp.Or(acctID, strings.TrimSpace(blob.User.ID), strings.TrimSpace(blob.User.Login))
				}
			}
		}

		identityKey := ompCanonicalIdentityKey(prov, acctID, rawEmail, oID, credID)
		redacted := providerkit.RedactEmail(rawEmail)
		displayLabel := prov
		switch {
		case prov != "" && redacted != "":
			displayLabel = prov + " · " + redacted
		case prov != "" && plan != "":
			displayLabel = prov + " · " + plan
		case displayLabel == "":
			displayLabel = cmp.Or(redacted, "Oh My Pi")
		}
		info := agent.UsageAccountInfo{
			IdentityKey:   identityKey,
			DisplayLabel:  displayLabel,
			EmailRedacted: redacted,
			PlanTier:      plan,
			AuthMode:      authMode,
			OrgName:       oName,
		}
		meta := ompCredentialMeta{ID: credID, Provider: prov, Account: info}
		if credID > 0 {
			byID[credID] = meta
		}
		provKey := strings.ToLower(prov)
		if provKey != "" {
			if existing, exists := byProvider[provKey]; !exists || (!strings.EqualFold(existing.Account.AuthMode, "oauth") && strings.EqualFold(authMode, "oauth")) {
				byProvider[provKey] = meta
			}
		}
		accounts = append(accounts, info)
	}
	// A part of the rows looks complete, so report none, as for a query that fails.
	if rows.Err() != nil {
		return map[int64]ompCredentialMeta{}, map[string]ompCredentialMeta{}, nil
	}
	return byID, byProvider, accounts
}

func readOMPCredentialBlocks(ctx context.Context, db *sql.DB, credsByID map[int64]ompCredentialMeta, now time.Time) []agent.UsageQuotaObservation {
	cols := ompTableColumns(ctx, db, "auth_credential_blocks")
	if len(cols) == 0 {
		return nil
	}
	colExpr := func(candidates ...string) string {
		for _, c := range candidates {
			if cols[c] {
				return c
			}
		}
		return "''"
	}
	intExpr := func(candidates ...string) string {
		for _, c := range candidates {
			if cols[c] {
				return c
			}
		}
		return "0"
	}

	query := fmt.Sprintf(
		"SELECT %s, %s, %s, %s, %s FROM auth_credential_blocks ORDER BY rowid DESC",
		intExpr("credential_id"),
		colExpr("provider"),
		colExpr("model", "bucket", "scope"),
		colExpr("reason"),
		colExpr("blocked_until", "expires_at", "until", "reset_at", "resets_at"),
	)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	seen := make(map[string]struct{})
	var out []agent.UsageQuotaObservation
	for rows.Next() {
		var (
			credID       sql.NullInt64
			provider     sql.NullString
			scope        sql.NullString
			reason       sql.NullString
			blockedUntil sql.NullString
		)
		if err := rows.Scan(&credID, &provider, &scope, &reason, &blockedUntil); err != nil {
			continue
		}
		prov := strings.TrimSpace(provider.String)
		if prov == "" && credID.Valid {
			if meta, ok := credsByID[credID.Int64]; ok {
				prov = meta.Provider
			}
		}
		provKey := strings.ToLower(cmp.Or(prov, "default"))
		var resetsAt *time.Time
		if t, ok := ompParseFlexibleTime(blockedUntil.String); ok {
			resetsAt = &t
		}
		bucket := provKey + ":credential_block"
		if s := strings.TrimSpace(scope.String); s != "" {
			bucket += ":" + strings.ToLower(s)
		} else if credID.Valid && credID.Int64 > 0 {
			bucket += ":" + strconv.FormatInt(credID.Int64, 10)
		}
		if _, dup := seen[bucket]; dup {
			continue
		}
		seen[bucket] = struct{}{}
		util := 1.0
		label := fmt.Sprintf("%s rate limit", cmp.Or(prov, "Oh My Pi"))
		if r := strings.TrimSpace(reason.String); r != "" {
			label += " (" + r + ")"
		}
		out = append(out, agent.UsageQuotaObservation{
			BucketKey:        bucket,
			PrimitiveKind:    leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
			Label:            label,
			RateLimitType:    "credential_block",
			Utilization:      &util,
			Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED,
			ResetsAt:         resetsAt,
			SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_DISK_CACHE,
			ObservedAt:       now,
		})
	}
	// A part of the rows looks complete, so report none, as for a query that fails.
	if rows.Err() != nil {
		return nil
	}
	return out
}

func readOMPUsageHistory(
	ctx context.Context,
	db *sql.DB,
	credsByID map[int64]ompCredentialMeta,
	credsByProvider map[string]ompCredentialMeta,
	now time.Time,
) []agent.UsageQuotaObservation {
	cols := ompTableColumns(ctx, db, "usage_history")
	if len(cols) == 0 {
		return nil
	}
	colExpr := func(candidates ...string) string {
		for _, c := range candidates {
			if cols[c] {
				return c
			}
		}
		return "''"
	}
	numExpr := func(candidates ...string) string {
		for _, c := range candidates {
			if cols[c] {
				return c
			}
		}
		return "NULL"
	}

	hasJSONCol := cols["data"] || cols["payload"] || cols["report_json"] || cols["raw_json"]
	jsonExpr := "''"
	if hasJSONCol {
		jsonExpr = colExpr("data", "payload", "report_json", "raw_json")
	}
	tsExpr := colExpr("observed_at", "fetched_at", "timestamp", "created_at")

	query := fmt.Sprintf(
		"SELECT %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s FROM usage_history ORDER BY rowid DESC LIMIT 200",
		numExpr("credential_id"),
		colExpr("provider"),
		colExpr("bucket", "bucket_key", "window_id", "window", "limit_id", "rate_limit_type"),
		colExpr("label"),
		numExpr("utilization"),
		numExpr("used_percent", "percent_used"),
		numExpr("used", "amount_used", "cost_usd"),
		numExpr("limit_amount", "amount_limit", "quota_limit"),
		colExpr("currency"),
		colExpr("status"),
		colExpr("resets_at", "reset_at"),
		numExpr("window_seconds", "window_duration_secs"),
		jsonExpr,
		tsExpr,
	)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	seen := make(map[string]struct{})
	var out []agent.UsageQuotaObservation
	for rows.Next() {
		var (
			credID      sql.NullInt64
			provider    sql.NullString
			bucket      sql.NullString
			label       sql.NullString
			utilization sql.NullFloat64
			usedPercent sql.NullFloat64
			amountUsed  sql.NullFloat64
			amountLimit sql.NullFloat64
			currency    sql.NullString
			status      sql.NullString
			resetsAtRaw sql.NullString
			windowSecs  sql.NullInt64
			extraCol    sql.NullString
			observedRaw sql.NullString
		)
		if err := rows.Scan(&credID, &provider, &bucket, &label, &utilization, &usedPercent, &amountUsed, &amountLimit, &currency, &status, &resetsAtRaw, &windowSecs, &extraCol, &observedRaw); err != nil {
			continue
		}

		observedAt := now
		if t, ok := ompParseFlexibleTime(observedRaw.String); ok {
			observedAt = t
		}

		if hasJSONCol && strings.TrimSpace(extraCol.String) != "" {
			_, snaps := parseOMPUsageJSON([]byte(extraCol.String), credsByID, credsByProvider, observedAt, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_DISK_CACHE)
			for _, s := range snaps {
				if _, dup := seen[s.BucketKey]; !dup {
					seen[s.BucketKey] = struct{}{}
					out = append(out, s)
				}
			}
			if len(snaps) > 0 {
				continue
			}
		}

		prov := strings.TrimSpace(provider.String)
		if prov == "" && credID.Valid {
			if meta, ok := credsByID[credID.Int64]; ok {
				prov = meta.Provider
			}
		}
		if prov == "" && !utilization.Valid && !usedPercent.Valid && !amountUsed.Valid && !amountLimit.Valid {
			continue
		}

		var utilPtr *float64
		switch {
		case utilization.Valid && !math.IsNaN(utilization.Float64):
			u := ompNormalizeUtilization(utilization.Float64)
			utilPtr = &u
		case usedPercent.Valid && !math.IsNaN(usedPercent.Float64):
			u := ompNormalizeUtilization(usedPercent.Float64 / 100.0)
			utilPtr = &u
		case amountUsed.Valid && amountLimit.Valid && amountLimit.Float64 > 0:
			u := ompNormalizeUtilization(amountUsed.Float64 / amountLimit.Float64)
			utilPtr = &u
		}

		windowName := cmp.Or(strings.TrimSpace(bucket.String), "usage")
		provPrefix := strings.ToLower(cmp.Or(prov, "omp"))
		bucketKey := windowName
		if !strings.HasPrefix(strings.ToLower(bucketKey), provPrefix+":") {
			bucketKey = provPrefix + ":" + bucketKey
		}
		if _, dup := seen[bucketKey]; dup {
			continue
		}
		seen[bucketKey] = struct{}{}

		var resetsAt *time.Time
		if t, ok := ompParseFlexibleTime(resetsAtRaw.String); ok {
			resetsAt = &t
		}

		primitive := leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW
		if amountLimit.Valid && amountLimit.Float64 > 0 && windowSecs.Int64 == 0 && !utilization.Valid && !usedPercent.Valid {
			primitive = leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE
		}
		obs := agent.UsageQuotaObservation{
			BucketKey:          bucketKey,
			PrimitiveKind:      primitive,
			Label:              cmp.Or(strings.TrimSpace(label.String), strings.TrimSpace(prov+" "+windowName)),
			RateLimitType:      windowName,
			Utilization:        utilPtr,
			AmountUsedMicros:   ompUSDToMicros(amountUsed.Float64),
			AmountLimitMicros:  ompUSDToMicros(amountLimit.Float64),
			AmountCurrency:     strings.TrimSpace(currency.String),
			Status:             ompResolveQuotaStatus(status.String, utilPtr),
			ResetsAt:           resetsAt,
			SourceProvenance:   leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_DISK_CACHE,
			WindowDurationSecs: max(0, windowSecs.Int64),
			ObservedAt:         observedAt,
		}
		out = append(out, obs)
	}
	// A part of the rows looks complete, so report none, as for a query that fails.
	if rows.Err() != nil {
		return nil
	}
	return out
}

type ompCLIWindow struct {
	ID            string          `json:"id"`
	Key           string          `json:"key"`
	Bucket        string          `json:"bucket"`
	Type          string          `json:"type"`
	Kind          string          `json:"kind"`
	Label         string          `json:"label"`
	Name          string          `json:"name"`
	Utilization   *float64        `json:"utilization"`
	UsedPercent   *float64        `json:"usedPercent"`
	PercentUsed   *float64        `json:"percentUsed"`
	UsedPctSnake  *float64        `json:"used_percent"`
	Percent       *float64        `json:"percent"`
	Used          *float64        `json:"used"`
	Limit         *float64        `json:"limit"`
	Currency      string          `json:"currency"`
	Status        string          `json:"status"`
	ResetsAt      json.RawMessage `json:"resetsAt"`
	ResetAt       json.RawMessage `json:"resetAt"`
	ResetsAtSnake json.RawMessage `json:"resets_at"`
	WindowSecs    int64           `json:"windowSeconds"`
	WindowDurSecs int64           `json:"windowDurationSecs"`
	WindowMins    int64           `json:"windowDurationMins"`
}

type ompCLIReport struct {
	Provider     string `json:"provider"`
	CredentialID int64  `json:"credentialId"`
	AccountID    string `json:"accountId"`
	Email        string `json:"email"`
	OrgID        string `json:"orgId"`
	OrgName      string `json:"orgName"`
	Plan         string `json:"plan"`
	PlanTier     string `json:"planTier"`
	AuthMode     string `json:"authMode"`
	Account      *struct {
		ID       string `json:"id"`
		Email    string `json:"email"`
		OrgID    string `json:"orgId"`
		OrgName  string `json:"orgName"`
		Plan     string `json:"plan"`
		PlanTier string `json:"planTier"`
		AuthMode string `json:"authMode"`
	} `json:"account"`
	Status      string          `json:"status"`
	Utilization *float64        `json:"utilization"`
	UsedPercent *float64        `json:"usedPercent"`
	ResetsAt    json.RawMessage `json:"resetsAt"`
	Windows     []ompCLIWindow  `json:"windows"`
	Limits      []ompCLIWindow  `json:"limits"`
	Quotas      []ompCLIWindow  `json:"quotas"`
	Amount      *struct {
		Used     float64 `json:"used"`
		Limit    float64 `json:"limit"`
		Currency string  `json:"currency"`
	} `json:"amount"`
}

func parseOMPUsageJSON(
	raw []byte,
	credsByID map[int64]ompCredentialMeta,
	credsByProvider map[string]ompCredentialMeta,
	observedAt time.Time,
	provenance leapmuxv1.UsageQuotaProvenance,
) (*agent.UsageAccountInfo, []agent.UsageQuotaObservation) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}

	var reports []ompCLIReport
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &reports); err != nil {
			return nil, nil
		}
	} else {
		var wrapper struct {
			Providers []ompCLIReport `json:"providers"`
			Reports   []ompCLIReport `json:"reports"`
			Accounts  []ompCLIReport `json:"accounts"`
			Entries   []ompCLIReport `json:"entries"`
			ompCLIReport
		}
		if err := json.Unmarshal(trimmed, &wrapper); err != nil {
			return nil, nil
		}
		switch {
		case len(wrapper.Providers) > 0:
			reports = wrapper.Providers
		case len(wrapper.Reports) > 0:
			reports = wrapper.Reports
		case len(wrapper.Accounts) > 0:
			reports = wrapper.Accounts
		case len(wrapper.Entries) > 0:
			reports = wrapper.Entries
		default:
			reports = []ompCLIReport{wrapper.ompCLIReport}
		}
	}

	var primaryAccount *agent.UsageAccountInfo
	var out []agent.UsageQuotaObservation
	for _, rep := range reports {
		prov := strings.TrimSpace(rep.Provider)
		if prov == "" && rep.CredentialID > 0 {
			if meta, ok := credsByID[rep.CredentialID]; ok {
				prov = meta.Provider
			}
		}

		email := strings.TrimSpace(rep.Email)
		acctID := strings.TrimSpace(rep.AccountID)
		orgID := strings.TrimSpace(rep.OrgID)
		orgName := strings.TrimSpace(rep.OrgName)
		plan := cmp.Or(strings.TrimSpace(rep.PlanTier), strings.TrimSpace(rep.Plan))
		authMode := strings.TrimSpace(rep.AuthMode)
		if rep.Account != nil {
			email = cmp.Or(email, strings.TrimSpace(rep.Account.Email))
			acctID = cmp.Or(acctID, strings.TrimSpace(rep.Account.ID))
			orgID = cmp.Or(orgID, strings.TrimSpace(rep.Account.OrgID))
			orgName = cmp.Or(orgName, strings.TrimSpace(rep.Account.OrgName))
			plan = cmp.Or(plan, strings.TrimSpace(rep.Account.PlanTier), strings.TrimSpace(rep.Account.Plan))
			authMode = cmp.Or(authMode, strings.TrimSpace(rep.Account.AuthMode))
		}

		if primaryAccount == nil && (prov != "" || acctID != "" || email != "") {
			if rep.CredentialID > 0 {
				if meta, ok := credsByID[rep.CredentialID]; ok {
					a := meta.Account
					primaryAccount = &a
				}
			}
			if primaryAccount == nil {
				if meta, ok := credsByProvider[strings.ToLower(prov)]; ok {
					a := meta.Account
					primaryAccount = &a
				}
			}
			if primaryAccount == nil {
				redacted := providerkit.RedactEmail(email)
				label := prov
				if prov != "" && redacted != "" {
					label = prov + " · " + redacted
				} else if label == "" {
					label = cmp.Or(redacted, "Oh My Pi")
				}
				primaryAccount = &agent.UsageAccountInfo{
					IdentityKey:   ompCanonicalIdentityKey(prov, acctID, email, orgID, rep.CredentialID),
					DisplayLabel:  label,
					EmailRedacted: redacted,
					PlanTier:      plan,
					AuthMode:      authMode,
					OrgName:       orgName,
				}
			}
		}

		provKey := strings.ToLower(cmp.Or(prov, "omp"))
		windows := make([]ompCLIWindow, 0, len(rep.Windows)+len(rep.Limits)+len(rep.Quotas))
		windows = append(windows, rep.Windows...)
		windows = append(windows, rep.Limits...)
		windows = append(windows, rep.Quotas...)

		for i, w := range windows {
			wKey := cmp.Or(strings.TrimSpace(w.ID), strings.TrimSpace(w.Key), strings.TrimSpace(w.Bucket), strings.TrimSpace(w.Type), fmt.Sprintf("window_%d", i))
			bucketKey := wKey
			if !strings.HasPrefix(strings.ToLower(bucketKey), provKey+":") {
				bucketKey = provKey + ":" + wKey
			}
			utilPtr := ompExtractWindowUtilization(w)
			var resetsAt *time.Time
			for _, rawTS := range []json.RawMessage{w.ResetsAt, w.ResetAt, w.ResetsAtSnake} {
				if t, ok := ompParseTimestamp(rawTS); ok {
					resetsAt = &t
					break
				}
			}
			durSecs := w.WindowDurSecs
			if durSecs <= 0 {
				durSecs = w.WindowSecs
			}
			if durSecs <= 0 && w.WindowMins > 0 {
				durSecs = w.WindowMins * 60
			}
			primitive := ompResolveQuotaPrimitive(w.Kind, w.Type, w.Limit != nil && *w.Limit > 0 && durSecs == 0 && utilPtr == nil)
			var usedMicros, limitMicros int64
			if w.Used != nil {
				usedMicros = ompUSDToMicros(*w.Used)
			}
			if w.Limit != nil {
				limitMicros = ompUSDToMicros(*w.Limit)
			}
			out = append(out, agent.UsageQuotaObservation{
				BucketKey:          bucketKey,
				PrimitiveKind:      primitive,
				Label:              cmp.Or(strings.TrimSpace(w.Label), strings.TrimSpace(w.Name), strings.TrimSpace(prov+" "+wKey)),
				RateLimitType:      wKey,
				Utilization:        utilPtr,
				AmountUsedMicros:   usedMicros,
				AmountLimitMicros:  limitMicros,
				AmountCurrency:     strings.TrimSpace(w.Currency),
				Status:             ompResolveQuotaStatus(cmp.Or(w.Status, rep.Status), utilPtr),
				ResetsAt:           resetsAt,
				SourceProvenance:   provenance,
				WindowDurationSecs: max(0, durSecs),
				ObservedAt:         observedAt,
			})
		}

		if len(windows) == 0 && (rep.Utilization != nil || rep.UsedPercent != nil) {
			var util float64
			if rep.Utilization != nil {
				util = ompNormalizeUtilization(*rep.Utilization)
			} else {
				util = ompNormalizeUtilization(*rep.UsedPercent / 100.0)
			}
			var resetsAt *time.Time
			if t, ok := ompParseTimestamp(rep.ResetsAt); ok {
				resetsAt = &t
			}
			out = append(out, agent.UsageQuotaObservation{
				BucketKey:        provKey + ":primary",
				PrimitiveKind:    leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
				Label:            cmp.Or(prov, "Oh My Pi"),
				RateLimitType:    "primary",
				Utilization:      &util,
				Status:           ompResolveQuotaStatus(rep.Status, &util),
				ResetsAt:         resetsAt,
				SourceProvenance: provenance,
				ObservedAt:       observedAt,
			})
		}

		if rep.Amount != nil && (rep.Amount.Used > 0 || rep.Amount.Limit > 0) {
			primitive := leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE
			if rep.Amount.Limit <= 0 {
				primitive = leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_PAYG_SPEND
			}
			var utilPtr *float64
			if rep.Amount.Limit > 0 {
				u := ompNormalizeUtilization(rep.Amount.Used / rep.Amount.Limit)
				utilPtr = &u
			}
			out = append(out, agent.UsageQuotaObservation{
				BucketKey:         provKey + ":balance",
				PrimitiveKind:     primitive,
				Label:             cmp.Or(prov+" Balance", "Balance"),
				Utilization:       utilPtr,
				AmountUsedMicros:  ompUSDToMicros(rep.Amount.Used),
				AmountLimitMicros: ompUSDToMicros(rep.Amount.Limit),
				AmountCurrency:    cmp.Or(strings.TrimSpace(rep.Amount.Currency), "USD"),
				Status:            ompResolveQuotaStatus(rep.Status, utilPtr),
				SourceProvenance:  provenance,
				ObservedAt:        observedAt,
			})
		}
	}
	return primaryAccount, out
}

func ompExtractWindowUtilization(w ompCLIWindow) *float64 {
	switch {
	case w.Utilization != nil && !math.IsNaN(*w.Utilization):
		u := ompNormalizeUtilization(*w.Utilization)
		return &u
	case w.UsedPercent != nil && !math.IsNaN(*w.UsedPercent):
		u := ompNormalizeUtilization(*w.UsedPercent / 100.0)
		return &u
	case w.PercentUsed != nil && !math.IsNaN(*w.PercentUsed):
		u := ompNormalizeUtilization(*w.PercentUsed / 100.0)
		return &u
	case w.UsedPctSnake != nil && !math.IsNaN(*w.UsedPctSnake):
		u := ompNormalizeUtilization(*w.UsedPctSnake / 100.0)
		return &u
	case w.Percent != nil && !math.IsNaN(*w.Percent):
		u := ompNormalizeUtilization(*w.Percent / 100.0)
		return &u
	case w.Used != nil && w.Limit != nil && *w.Limit > 0:
		u := ompNormalizeUtilization(*w.Used / *w.Limit)
		return &u
	default:
		return nil
	}
}

func ompNormalizeUtilization(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 1.0 && v <= 100.0 {
		v = v / 100.0
	}
	if v > 1.0 {
		return 1.0
	}
	return v
}

func ompResolveQuotaPrimitive(kind, typ string, isBalance bool) leapmuxv1.UsageQuotaPrimitive {
	combined := strings.ToLower(strings.TrimSpace(cmp.Or(kind, typ)))
	switch {
	case strings.Contains(combined, "credit") || strings.Contains(combined, "balance") || strings.Contains(combined, "budget"):
		return leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE
	case strings.Contains(combined, "payg") || strings.Contains(combined, "spend"):
		return leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_PAYG_SPEND
	case isBalance:
		return leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE
	default:
		return leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW
	}
}

func ompResolveQuotaStatus(raw string, util *float64) leapmuxv1.UsageQuotaStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "exceeded", "exhausted", "rate_limited", "blocked", "limit_reached":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
	case "warning", "allowed_warning", "approaching":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING
	case "ok", "allowed", "active", "healthy":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
	}
	if util != nil {
		return providerkit.UsageQuotaStatusForUtilization(*util)
	}
	return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNKNOWN
}

func ompParseFlexibleTime(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse("2006-01-02 15:04:05", trimmed); err == nil {
		return t.UTC(), true
	}
	if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil && n > 0 {
		return ompUnixToTime(n), true
	}
	return time.Time{}, false
}

// ScanUsageHistory incrementally scans Oh My Pi's native JSONL transcripts
// under sessionsRoot (`**/*.jsonl`) and `~/.omp/agent/agent.db` (`client_usage`),
// deduplicating forked branches by entry.id and tracking byte-offset +
// FileGuardHash cursors for files and LastRowID for `client_usage`.
func (ompProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	var result agent.UsageScanResult
	sq := q.StoredSessionQuery()

	seenDedup := make(map[string]struct{})
	emittedAccounts := make(map[string]struct{})
	var credsByID map[int64]ompCredentialMeta
	var credsByProvider map[string]ompCredentialMeta

	// 1. Open agent.db read-only (if present) and load credentials for account
	// enrichment before scanning JSONL and client_usage.
	var db *sql.DB
	dbPath := ompAgentDBPath(sq)
	if dbPath != "" {
		if _, statErr := os.Stat(dbPath); statErr == nil {
			if opened, err := sqlitedb.OpenReadOnly(ctx, dbPath); err == nil {
				db = opened
				defer func() { _ = db.Close() }()
				var accounts []agent.UsageAccountInfo
				credsByID, credsByProvider, accounts = readOMPCredentials(ctx, db)
				if emitAccount != nil {
					for _, acct := range accounts {
						if _, sent := emittedAccounts[acct.IdentityKey]; sent {
							continue
						}
						emittedAccounts[acct.IdentityKey] = struct{}{}
						if err := emitAccount(acct); err != nil {
							return result, err
						}
					}
				}
			}
		}
	}

	// 2. Incrementally scan sessionsRoot `**/*.jsonl` first so richer session /
	// subagent metadata wins if an entry.id also appears in client_usage.
	if root := ompScanSessionsRoot(sq); root != "" {
		files, err := collectOMPScanFiles(root)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return result, err
			}
		} else {
			stemToSessionID := make(map[string]string)
			for _, f := range files {
				if ctx.Err() != nil {
					return result, ctx.Err()
				}
				cursor, updated, sessionID, scanErr := scanOMPTranscriptFile(
					ctx, f, q, stemToSessionID, credsByProvider, seenDedup, emittedAccounts, emit, emitAccount,
				)
				if !f.isSubagent && sessionID != "" {
					stem := strings.TrimSuffix(filepath.Base(f.path), ".jsonl")
					stemToSessionID[filepath.Join(filepath.Dir(f.path), stem)] = sessionID
				}
				if updated {
					result.UpdatedCursors = append(result.UpdatedCursors, cursor)
				}
				if scanErr != nil {
					return result, scanErr
				}
			}
		}
	}

	// 3. Incrementally scan agent.db `client_usage` by LastRowID.
	if db != nil {
		cursor, updated, err := scanOMPClientUsageTable(ctx, db, dbPath, q, credsByID, credsByProvider, seenDedup, emit)
		if updated {
			result.UpdatedCursors = append(result.UpdatedCursors, cursor)
		}
		if err != nil {
			return result, err
		}
	}

	return result, nil
}

func ompScanSessionsRoot(sq agent.StoredSessionQuery) string {
	if flat := sq.Env(envSessionDir); flat != "" {
		return resolveAgainst(sq.WorkingDir, flat)
	}
	return sessionsRoot(sq, sq.WorkingDir)
}

type ompScanFile struct {
	path           string
	depth          int
	isSubagent     bool
	parentStemPath string
	parentStem     string
	subagentRole   string
}

func collectOMPScanFiles(root string) ([]ompScanFile, error) {
	if _, err := os.Stat(root); err != nil {
		return nil, err
	}
	var paths []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if isSessionFile(d) {
			paths = append(paths, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	rootFileSet := make(map[string]bool, len(paths))
	for _, p := range paths {
		rootFileSet[p] = true
	}

	files := make([]ompScanFile, 0, len(paths))
	for _, p := range paths {
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			continue
		}
		parts := strings.Split(rel, string(filepath.Separator))
		depth := len(parts)
		sf := ompScanFile{path: p, depth: depth}

		// Detect subagent transcripts:
		//  - `<bucket>/<parentStem>/<index>-<Agent>.jsonl` (sibling `<parentStem>.jsonl` or `<ts>_<id>` dir)
		//  - `<bucket>/<parentStem>/tasks/<task>.jsonl`
		dir := filepath.Dir(p)
		dirBase := filepath.Base(dir)
		parentCandidate := dir
		if dirBase == "tasks" && depth >= 3 {
			parentCandidate = filepath.Dir(dir)
		}
		parentBase := filepath.Base(parentCandidate)
		isChildDir := parentCandidate != root && (rootFileSet[parentCandidate+".jsonl"] ||
			(dirBase == "tasks" && depth >= 3) ||
			(depth >= 3 && strings.Contains(parentBase, "_") && !strings.HasPrefix(parentBase, "-")))
		if isChildDir {
			sf.isSubagent = true
			sf.parentStemPath = parentCandidate
			sf.parentStem = parentBase
			sf.subagentRole = ompSubagentRoleFromFileName(filepath.Base(p))
		}
		files = append(files, sf)
	}

	// Sort shallower paths (root sessions) before deeper paths (subagents), and
	// lexicographically within the same depth so earlier sessions precede forks.
	sort.Slice(files, func(i, j int) bool {
		if files[i].isSubagent != files[j].isSubagent {
			return !files[i].isSubagent
		}
		if files[i].depth != files[j].depth {
			return files[i].depth < files[j].depth
		}
		return files[i].path < files[j].path
	})
	return files, nil
}

func ompSubagentRoleFromFileName(name string) string {
	stem := strings.TrimSuffix(strings.TrimSpace(name), ".jsonl")
	if stem == "" {
		return "subagent"
	}
	// Strip leading numeric index prefix such as `0-Scout` -> `Scout`.
	if prefix, rest, ok := strings.Cut(stem, "-"); ok && rest != "" {
		if _, err := strconv.Atoi(prefix); err == nil {
			return rest
		}
	}
	return stem
}

type ompTranscriptHeader struct {
	Type            string `json:"type"`
	ID              string `json:"id"`
	Cwd             string `json:"cwd"`
	ParentSessionID string `json:"parentSessionId"`
	Role            string `json:"role"`
	Agent           string `json:"agent"`
	Name            string `json:"name"`
}

type ompTranscriptLine struct {
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	EntryID    string          `json:"entryId"`
	Timestamp  json.RawMessage `json:"timestamp"`
	DurationMs int64           `json:"durationMs"`
	Provider   string          `json:"provider"`
	ModelID    string          `json:"modelId"`
	Message    *struct {
		ID         string          `json:"id"`
		EntryID    string          `json:"entryId"`
		Role       string          `json:"role"`
		Provider   string          `json:"provider"`
		API        string          `json:"api"`
		Model      string          `json:"model"`
		ResponseID string          `json:"responseId"`
		Timestamp  json.RawMessage `json:"timestamp"`
		DurationMs int64           `json:"durationMs"`
		LatencyMs  int64           `json:"latencyMs"`
		Usage      *assistantUsage `json:"usage"`
	} `json:"message"`
}

func readOMPTranscriptMeta(path string) (sessionID, cwd, parentSessionID, subagentRole, modelProvider, modelID string) {
	lines, _, err := sessionstore.JSONLHead(path, sessionstore.JSONLProbeBytes)
	if err != nil {
		return ompSessionIDFromFileName(filepath.Base(path)), "", "", "", "", ""
	}
	for _, line := range lines {
		var hdr ompTranscriptHeader
		if json.Unmarshal(line, &hdr) != nil {
			continue
		}
		switch hdr.Type {
		case "session":
			if sessionID == "" {
				sessionID = strings.TrimSpace(hdr.ID)
			}
			if cwd == "" {
				cwd = strings.TrimSpace(hdr.Cwd)
			}
			if parentSessionID == "" {
				parentSessionID = strings.TrimSpace(hdr.ParentSessionID)
			}
			if subagentRole == "" {
				subagentRole = cmp.Or(strings.TrimSpace(hdr.Role), strings.TrimSpace(hdr.Agent), strings.TrimSpace(hdr.Name))
			}
		case "model_change":
			var mc struct {
				Provider string `json:"provider"`
				ModelID  string `json:"modelId"`
			}
			if json.Unmarshal(line, &mc) == nil {
				if mc.Provider != "" {
					modelProvider = strings.TrimSpace(mc.Provider)
				}
				if mc.ModelID != "" {
					modelID = strings.TrimSpace(mc.ModelID)
				}
			}
		}
	}
	if sessionID == "" {
		sessionID = ompSessionIDFromFileName(filepath.Base(path))
	}
	return sessionID, cwd, parentSessionID, subagentRole, modelProvider, modelID
}

func scanOMPTranscriptFile(
	ctx context.Context,
	sf ompScanFile,
	q agent.UsageScanQuery,
	stemToSessionID map[string]string,
	credsByProvider map[string]ompCredentialMeta,
	seenDedup map[string]struct{},
	emittedAccounts map[string]struct{},
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanCursor, bool, string, error) {
	info, err := os.Stat(sf.path)
	if err != nil || !info.Mode().IsRegular() {
		return agent.UsageScanCursor{}, false, "", nil
	}
	size := info.Size()
	mtimeNS := info.ModTime().UnixNano()

	prev, hasPrev := q.Cursors[sf.path]
	if hasPrev && prev.ByteOffset == size && prev.FileMtimeNS == mtimeNS && prev.GuardHash != "" {
		return prev, false, ompSessionIDFromFileName(filepath.Base(sf.path)), nil
	}

	sessionID, cwd, headerParentID, headerRole, activeProvider, activeModel := readOMPTranscriptMeta(sf.path)

	startOffset := int64(0)
	if hasPrev && prev.ByteOffset > 0 && prev.ByteOffset <= size && prev.GuardHash != "" {
		prefixHash, hashErr := providerkit.FileGuardHashPrefix(sf.path, prev.ByteOffset)
		if hashErr == nil && prefixHash == prev.GuardHash {
			if prev.ByteOffset == size {
				return agent.UsageScanCursor{
					SourcePath:  sf.path,
					ByteOffset:  size,
					FileMtimeNS: mtimeNS,
					GuardHash:   prefixHash,
				}, true, sessionID, nil
			}
			startOffset = prev.ByteOffset
		}
	}

	var parentSessionID, subagentRole string
	if sf.isSubagent {
		parentSessionID = cmp.Or(
			stemToSessionID[sf.parentStemPath],
			headerParentID,
			ompSessionIDFromFileName(sf.parentStem),
		)
		subagentRole = cmp.Or(headerRole, sf.subagentRole)
	}

	f, _, err := regularfile.Open(sf.path)
	if err != nil {
		return agent.UsageScanCursor{}, false, sessionID, nil
	}
	defer func() { _ = f.Close() }()

	if startOffset > 0 {
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			return agent.UsageScanCursor{}, false, sessionID, nil
		}
	}

	reader := bufio.NewReaderSize(f, 64*1024)
	offset := startOffset
	var lineSeq uint64
	for {
		if ctx.Err() != nil {
			return agent.UsageScanCursor{}, false, sessionID, ctx.Err()
		}
		rawLine, readErr := reader.ReadBytes('\n')
		if len(rawLine) == 0 && errors.Is(readErr, io.EOF) {
			break
		}
		hasNewline := len(rawLine) > 0 && rawLine[len(rawLine)-1] == '\n'
		trimmed := bytes.TrimSpace(rawLine)
		if len(trimmed) == 0 {
			offset += int64(len(rawLine))
			if errors.Is(readErr, io.EOF) {
				break
			}
			if readErr != nil {
				return agent.UsageScanCursor{}, false, sessionID, readErr
			}
			continue
		}

		var entry ompTranscriptLine
		if unmarshalErr := json.Unmarshal(trimmed, &entry); unmarshalErr != nil {
			if !hasNewline && errors.Is(readErr, io.EOF) {
				break
			}
			offset += int64(len(rawLine))
			if errors.Is(readErr, io.EOF) {
				break
			}
			continue
		}

		lineSeq++
		switch entry.Type {
		case "session":
			var hdr ompTranscriptHeader
			if json.Unmarshal(trimmed, &hdr) == nil {
				if id := strings.TrimSpace(hdr.ID); id != "" {
					sessionID = id
				}
				if c := strings.TrimSpace(hdr.Cwd); c != "" {
					cwd = c
				}
				if sf.isSubagent && parentSessionID == "" && strings.TrimSpace(hdr.ParentSessionID) != "" {
					parentSessionID = strings.TrimSpace(hdr.ParentSessionID)
				}
			}
		case "model_change":
			if p := strings.TrimSpace(entry.Provider); p != "" {
				activeProvider = p
			}
			if m := strings.TrimSpace(entry.ModelID); m != "" {
				activeModel = m
			}
		case "message":
			if entry.Message != nil && entry.Message.Role == "assistant" && entry.Message.Usage != nil && entry.Message.Usage.hasUsage() {
				usage := *entry.Message.Usage
				provider := cmp.Or(strings.TrimSpace(entry.Message.Provider), activeProvider)
				model := cmp.Or(strings.TrimSpace(entry.Message.Model), activeModel)
				if provider == "" && strings.Contains(model, "/") {
					provider, _ = splitModelID(model)
				}

				entryID := cmp.Or(
					strings.TrimSpace(entry.ID),
					strings.TrimSpace(entry.EntryID),
					strings.TrimSpace(entry.Message.EntryID),
					strings.TrimSpace(entry.Message.ID),
				)
				msgTime, hasMsgTime := ompParseTimestamp(entry.Message.Timestamp)
				if !hasMsgTime {
					msgTime, hasMsgTime = ompParseTimestamp(entry.Timestamp)
				}
				occurredAt := info.ModTime().UTC()
				if hasMsgTime {
					occurredAt = msgTime
				} else if occurredAt.IsZero() {
					occurredAt = q.Now()
				}

				durationMs := entry.Message.DurationMs
				if durationMs <= 0 {
					durationMs = entry.Message.LatencyMs
				}
				if durationMs <= 0 {
					durationMs = entry.DurationMs
				}

				dedupKey := ompDedupKey(entryID, sessionID, entry.Message.ResponseID, msgTime, hasMsgTime, occurredAt, uint64(offset)+lineSeq)
				if _, dup := seenDedup[dedupKey]; !dup {
					seenDedup[dedupKey] = struct{}{}
					var accountKey string
					if meta, ok := credsByProvider[strings.ToLower(provider)]; ok {
						accountKey = meta.Account.IdentityKey
					} else if provider != "" {
						accountKey = ompCanonicalIdentityKey(provider, "", "", "", 0)
						if emitAccount != nil {
							if _, sent := emittedAccounts[accountKey]; !sent {
								emittedAccounts[accountKey] = struct{}{}
								if err := emitAccount(agent.UsageAccountInfo{
									IdentityKey:  accountKey,
									DisplayLabel: "Oh My Pi (" + provider + ")",
									AuthMode:     cmp.Or(strings.TrimSpace(entry.Message.API), "routed"),
								}); err != nil {
									return agent.UsageScanCursor{}, false, sessionID, err
								}
							}
						}
					}
					if emit != nil {
						rec := ompBuildUsageRecord(ompUsageRecordParams{
							DedupKey:        dedupKey,
							SessionID:       sessionID,
							ParentSessionID: parentSessionID,
							SubagentRole:    subagentRole,
							AccountKey:      accountKey,
							Provider:        provider,
							API:             entry.Message.API,
							Model:           model,
							WorkingDir:      cwd,
							OccurredAt:      occurredAt,
							DurationMs:      durationMs,
							Usage:           usage,
						})
						if err := emit(rec); err != nil {
							return agent.UsageScanCursor{}, false, sessionID, err
						}
					}
				}
			}
		}

		offset += int64(len(rawLine))
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return agent.UsageScanCursor{}, false, sessionID, readErr
		}
	}

	guardHash, err := providerkit.FileGuardHashPrefix(sf.path, offset)
	if err != nil {
		return agent.UsageScanCursor{}, false, sessionID, nil
	}
	return agent.UsageScanCursor{
		SourcePath:  sf.path,
		ByteOffset:  offset,
		FileMtimeNS: mtimeNS,
		GuardHash:   guardHash,
	}, true, sessionID, nil
}

func scanOMPClientUsageTable(
	ctx context.Context,
	db *sql.DB,
	dbPath string,
	q agent.UsageScanQuery,
	credsByID map[int64]ompCredentialMeta,
	credsByProvider map[string]ompCredentialMeta,
	seenDedup map[string]struct{},
	emit func(agent.UsageRecord) error,
) (agent.UsageScanCursor, bool, error) {
	cols := ompTableColumns(ctx, db, "client_usage")
	if len(cols) == 0 {
		return agent.UsageScanCursor{}, false, nil
	}

	cursorKey := dbPath + "#client_usage"
	prev := q.Cursors[cursorKey]
	startRowID := prev.LastRowID
	reset := false
	if tableMax, maxErr := sqlitedb.MaxRowID(ctx, db, "client_usage", "rowid"); maxErr == nil && tableMax < startRowID {
		startRowID = 0
		reset = true
	}

	colExpr := func(candidates ...string) string {
		for _, c := range candidates {
			if cols[c] {
				return c
			}
		}
		return "''"
	}
	intExpr := func(candidates ...string) string {
		for _, c := range candidates {
			if cols[c] {
				return c
			}
		}
		return "0"
	}
	floatExpr := func(candidates ...string) string {
		for _, c := range candidates {
			if cols[c] {
				return c
			}
		}
		return "0.0"
	}

	query := fmt.Sprintf(
		"SELECT rowid, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s FROM client_usage WHERE rowid > ? ORDER BY rowid ASC",
		colExpr("entry_id", "request_id", "id"),
		colExpr("session_id"),
		colExpr("parent_session_id"),
		colExpr("subagent_role", "role", "source"),
		colExpr("provider"),
		colExpr("api"),
		colExpr("model", "model_id"),
		intExpr("credential_id"),
		colExpr("cwd", "working_dir"),
		intExpr("input_tokens", "input"),
		intExpr("output_tokens", "output"),
		intExpr("reasoning_tokens", "reasoning", "thinking_tokens"),
		intExpr("cache_read_tokens", "cache_read"),
		intExpr("cache_write_tokens", "cache_write"),
		floatExpr("cost_usd", "total_cost", "cost_total", "cost"),
		intExpr("cost_usd_micros"),
		intExpr("duration_ms", "latency_ms"),
		intExpr("ttft_ms"),
		colExpr("occurred_at", "timestamp", "created_at"),
	)
	rows, err := db.QueryContext(ctx, query, startRowID)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	defer func() { _ = rows.Close() }()

	maxRowID := startRowID
	for rows.Next() {
		if ctx.Err() != nil {
			return agent.UsageScanCursor{}, false, ctx.Err()
		}
		var (
			rowID           int64
			entryID         sql.NullString
			sessionID       sql.NullString
			parentSessionID sql.NullString
			subagentRole    sql.NullString
			provider        sql.NullString
			api             sql.NullString
			model           sql.NullString
			credID          sql.NullInt64
			workingDir      sql.NullString
			inputTokens     sql.NullInt64
			outputTokens    sql.NullInt64
			reasoningTokens sql.NullInt64
			cacheRead       sql.NullInt64
			cacheWrite      sql.NullInt64
			costUSD         sql.NullFloat64
			costMicrosCol   sql.NullInt64
			durationMs      sql.NullInt64
			ttftMs          sql.NullInt64
			tsRaw           sql.NullString
		)
		if err := rows.Scan(
			&rowID, &entryID, &sessionID, &parentSessionID, &subagentRole,
			&provider, &api, &model, &credID, &workingDir,
			&inputTokens, &outputTokens, &reasoningTokens, &cacheRead, &cacheWrite,
			&costUSD, &costMicrosCol, &durationMs, &ttftMs, &tsRaw,
		); err != nil {
			continue
		}
		if rowID > maxRowID {
			maxRowID = rowID
		}

		usage := assistantUsage{
			Input:      inputTokens.Int64,
			Output:     outputTokens.Int64,
			Reasoning:  reasoningTokens.Int64,
			CacheRead:  cacheRead.Int64,
			CacheWrite: cacheWrite.Int64,
		}
		usage.Cost.Total = costUSD.Float64
		if !usage.hasUsage() && costMicrosCol.Int64 <= 0 {
			continue
		}

		dedupKey := strings.TrimSpace(entryID.String)
		// If the primary `id` column is purely numeric (autoincrement PK), qualify it
		// so it never collides with JSONL entry IDs.
		if dedupKey == "" || (!cols["entry_id"] && !cols["request_id"] && isAllDigits(dedupKey)) {
			dedupKey = fmt.Sprintf("client_usage:rowid:%d", rowID)
		}
		if _, dup := seenDedup[dedupKey]; dup {
			continue
		}
		seenDedup[dedupKey] = struct{}{}

		prov := strings.TrimSpace(provider.String)
		mod := strings.TrimSpace(model.String)
		if prov == "" && strings.Contains(mod, "/") {
			prov, _ = splitModelID(mod)
		}

		var accountKey string
		if credID.Valid && credID.Int64 > 0 {
			if meta, ok := credsByID[credID.Int64]; ok {
				accountKey = meta.Account.IdentityKey
				prov = cmp.Or(prov, meta.Provider)
			}
		}
		if accountKey == "" && prov != "" {
			if meta, ok := credsByProvider[strings.ToLower(prov)]; ok {
				accountKey = meta.Account.IdentityKey
			} else {
				accountKey = ompCanonicalIdentityKey(prov, "", "", "", credID.Int64)
			}
		}

		occurredAt := q.Now()
		if t, ok := ompParseFlexibleTime(tsRaw.String); ok {
			occurredAt = t
		}

		rec := ompBuildUsageRecord(ompUsageRecordParams{
			DedupKey:        dedupKey,
			SessionID:       sessionID.String,
			ParentSessionID: parentSessionID.String,
			SubagentRole:    subagentRole.String,
			AccountKey:      accountKey,
			Provider:        prov,
			API:             api.String,
			Model:           mod,
			WorkingDir:      workingDir.String,
			OccurredAt:      occurredAt,
			DurationMs:      durationMs.Int64,
			Usage:           usage,
		})
		if costMicrosCol.Int64 > 0 && rec.CostUSDMicros == 0 {
			rec.CostUSDMicros = costMicrosCol.Int64
			rec.CostSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
		}
		rec.TTFTMS = max(0, ttftMs.Int64)

		if emit != nil {
			if err := emit(rec); err != nil {
				return agent.UsageScanCursor{}, false, err
			}
		}
	}

	if err := rows.Err(); err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	if maxRowID > prev.LastRowID || reset {
		return agent.UsageScanCursor{
			SourcePath: cursorKey,
			LastRowID:  maxRowID,
		}, true, nil
	}
	return agent.UsageScanCursor{}, false, nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
