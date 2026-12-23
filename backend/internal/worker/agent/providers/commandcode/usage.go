package commandcode

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	commandCodeDefaultAPIBaseURL = "https://api.commandcode.ai"
	commandCodeStagingAPIBaseURL = "https://api.staging.commandcode.ai"
	commandCodeLocalAPIBaseURL   = "http://localhost:3000"
	commandCodeQuotaHTTPTimeout  = 15 * time.Second
)

func (a *Agent) recordModelRequestUsage(seq json.RawMessage, event nativeEvent) {
	a.recordUsage(event.Usage)
	if event.Usage == nil || event.Usage.Input < 0 || event.Usage.Output < 0 ||
		event.Usage.CacheRead < 0 || event.Usage.CacheWrite < 0 || event.Usage.ReasoningTokens < 0 {
		return
	}
	a.Mu.Lock()
	sessionID := a.sessionID
	fallbackModel := a.model
	workingDir := a.workingDir
	turnID := a.turnID
	a.Mu.Unlock()

	modelID := cmp.Or(strings.TrimSpace(event.Usage.Model), strings.TrimSpace(event.Model), strings.TrimSpace(fallbackModel))
	entryID := cmp.Or(
		strings.TrimSpace(event.EntryID),
		strings.TrimSpace(event.RequestID),
		strings.TrimSpace(event.ID),
		commandCodeSeqKey(seq, turnID),
	)
	rec := buildCommandCodeUsageRecord(
		commandCodeDedupKey(sessionID, entryID),
		sessionID,
		"",
		"",
		modelID,
		workingDir,
		parseCommandCodeTimestamp(event.Timestamp, a.nowUTC()),
		*event.Usage,
		event.DurationMS,
	)
	if rec.TotalTokens() == 0 {
		return
	}
	a.Mu.Lock()
	a.turnRecordedUsage = true
	a.Mu.Unlock()
	if a.sink != nil {
		a.sink.RecordUsage(rec)
	}
}

type commandCodeRunEndResult struct {
	EntryID    string       `json:"entryId"`
	ID         string       `json:"id"`
	Model      string       `json:"model"`
	DurationMS int64        `json:"durationMs"`
	Usage      *nativeUsage `json:"usage"`
	TokensUsed *int64       `json:"tokensUsed"`
}

func (a *Agent) recordRunEndUsage(seq json.RawMessage, event nativeEvent) {
	var parsed commandCodeRunEndResult
	if len(event.Result) > 0 {
		_ = json.Unmarshal(event.Result, &parsed)
	}
	usage := parsed.Usage
	if usage == nil {
		usage = event.Usage
	}
	if usage == nil {
		if parsed.TokensUsed != nil && *parsed.TokensUsed > 0 {
			usage = &nativeUsage{Input: *parsed.TokensUsed}
		} else if u, ok := decodeFlexibleUsage(event.TokensUsed); ok {
			usage = &u
		}
	}
	if usage == nil || usage.Input < 0 || usage.Output < 0 ||
		usage.CacheRead < 0 || usage.CacheWrite < 0 || usage.ReasoningTokens < 0 {
		return
	}

	explicitEntryID := cmp.Or(strings.TrimSpace(parsed.EntryID), strings.TrimSpace(parsed.ID), strings.TrimSpace(event.EntryID), strings.TrimSpace(event.RequestID), strings.TrimSpace(event.ID))
	a.Mu.Lock()
	sessionID := a.sessionID
	fallbackModel := a.model
	workingDir := a.workingDir
	turnID := a.turnID
	alreadyRecorded := a.turnRecordedUsage
	a.Mu.Unlock()

	// Avoid double-counting when model_request_end already recorded this turn
	// and run_end carries no distinct entry identity.
	if alreadyRecorded && explicitEntryID == "" {
		return
	}
	entryID := explicitEntryID
	if entryID == "" {
		entryID = "run_end:" + commandCodeSeqKey(seq, turnID)
	}
	modelID := cmp.Or(strings.TrimSpace(usage.Model), strings.TrimSpace(parsed.Model), strings.TrimSpace(event.Model), strings.TrimSpace(fallbackModel))
	latency := parsed.DurationMS
	if latency <= 0 {
		latency = event.DurationMS
	}
	rec := buildCommandCodeUsageRecord(
		commandCodeDedupKey(sessionID, entryID),
		sessionID,
		"",
		"",
		modelID,
		workingDir,
		parseCommandCodeTimestamp(event.Timestamp, a.nowUTC()),
		*usage,
		latency,
	)
	if rec.TotalTokens() == 0 {
		return
	}
	if a.sink != nil {
		a.sink.RecordUsage(rec)
	}
}

func (a *Agent) recordSubagentStopUsage(event nativeEvent, state *childState) {
	if event.ToolCallID == "" {
		return
	}
	var usage nativeUsage
	hasUsage := false
	if event.Usage != nil && event.Usage.Input >= 0 && event.Usage.Output >= 0 &&
		event.Usage.CacheRead >= 0 && event.Usage.CacheWrite >= 0 && event.Usage.ReasoningTokens >= 0 {
		usage = *event.Usage
		hasUsage = true
	} else if parsed, ok := decodeFlexibleUsage(event.TokensUsed); ok {
		usage = parsed
		hasUsage = true
	}
	if !hasUsage {
		return
	}

	a.Mu.Lock()
	sessionID := a.sessionID
	fallbackModel := a.model
	workingDir := a.workingDir
	var childSessionID, subagentRole string
	if state != nil {
		childSessionID = state.childID
		subagentRole = cmp.Or(strings.TrimSpace(event.SubagentType), strings.TrimSpace(state.subagentType), strings.TrimSpace(state.label))
	} else {
		subagentRole = cmp.Or(strings.TrimSpace(event.SubagentType), strings.TrimSpace(event.Description))
	}
	a.Mu.Unlock()

	if childSessionID == "" {
		childSessionID = event.ToolCallID
	}
	modelID := cmp.Or(strings.TrimSpace(usage.Model), strings.TrimSpace(event.Model), strings.TrimSpace(fallbackModel))
	rec := buildCommandCodeUsageRecord(
		commandCodeDedupKey(sessionID, event.ToolCallID),
		childSessionID,
		sessionID,
		subagentRole,
		modelID,
		workingDir,
		parseCommandCodeTimestamp(event.Timestamp, a.nowUTC()),
		usage,
		event.DurationMS,
	)
	if rec.TotalTokens() == 0 {
		return
	}
	if a.sink != nil {
		a.sink.RecordUsage(rec)
	}
}

func (a *Agent) nowUTC() time.Time {
	if a.clock != nil {
		return a.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func decodeFlexibleUsage(raw json.RawMessage) (nativeUsage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nativeUsage{}, false
	}
	var total int64
	if json.Unmarshal(trimmed, &total) == nil && total > 0 {
		return nativeUsage{Input: total}, true
	}
	var u nativeUsage
	if json.Unmarshal(trimmed, &u) == nil {
		if u.Input < 0 || u.Output < 0 || u.CacheRead < 0 || u.CacheWrite < 0 || u.ReasoningTokens < 0 {
			return nativeUsage{}, false
		}
		if u.Input > 0 || u.Output > 0 || u.CacheRead > 0 || u.CacheWrite > 0 || u.ReasoningTokens > 0 {
			return u, true
		}
	}
	return nativeUsage{}, false
}

func buildCommandCodeUsageRecord(
	dedupKey string,
	agentSessionID string,
	parentSessionID string,
	subagentRole string,
	modelID string,
	workingDir string,
	occurredAt time.Time,
	usage nativeUsage,
	latencyMS int64,
) agent.UsageRecord {
	// Command Code inputTokens is cache-exclusive.
	return agent.UsageRecord{
		DedupKey:                 dedupKey,
		AgentSessionID:           agentSessionID,
		ParentSessionID:          parentSessionID,
		SubagentRole:             subagentRole,
		ModelID:                  modelID,
		WorkingDir:               workingDir,
		OccurredAt:               occurredAt,
		UncachedInputTokens:      max(0, usage.Input),
		CacheReadTokens:          max(0, usage.CacheRead),
		CacheWriteTokens:         max(0, usage.CacheWrite),
		NonReasoningOutputTokens: max(0, usage.Output),
		ReasoningTokens:          max(0, usage.ReasoningTokens),
		CostSource:               leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
		LatencyMS:                max(0, latencyMS),
	}
}

func commandCodeDedupKey(sessionID, entryID string) string {
	sessionID = strings.TrimSpace(sessionID)
	entryID = strings.TrimSpace(entryID)
	if sessionID != "" {
		return sessionID + ":" + entryID
	}
	return entryID
}

func commandCodeSeqKey(seq json.RawMessage, turnID string) string {
	var seqNum uint64
	if len(seq) > 0 && json.Unmarshal(seq, &seqNum) == nil && seqNum > 0 {
		return "seq:" + strconv.FormatUint(seqNum, 10)
	}
	if strings.TrimSpace(turnID) != "" {
		return "turn:" + strings.TrimSpace(turnID)
	}
	return "event"
}

func parseCommandCodeTimestamp(raw json.RawMessage, fallback time.Time) time.Time {
	return providerkit.ParseFlexibleTimestamp(raw, fallback)
}

// --- Auth & Active Quota Polling ---

type commandCodeAuthFile struct {
	UserID      string `json:"userId"`
	UserIDSnake string `json:"user_id"`
	UserName    string `json:"userName"`
	Username    string `json:"username"`
	Name        string `json:"name"`
	Email       string `json:"email"`
	PlanTier    string `json:"planTier"`
	Plan        string `json:"plan"`
	OrgName     string `json:"orgName"`
	AuthMode    string `json:"authMode"`
	AuthModeSnk string `json:"auth_mode"`
	BYOK        bool   `json:"byok"`
	IsBYOK      bool   `json:"isByok"`
	APIKey      string `json:"apiKey"`
	AccessToken string `json:"accessToken"`
	TokenSnake  string `json:"access_token"`
	Token       string `json:"token"`
	APIBaseURL  string `json:"apiBaseUrl"`
	BaseURL     string `json:"baseUrl"`
}

func (a commandCodeAuthFile) token() string {
	return cmp.Or(strings.TrimSpace(a.AccessToken), strings.TrimSpace(a.TokenSnake), strings.TrimSpace(a.Token))
}

func (a commandCodeAuthFile) isBYOK() bool {
	if a.BYOK || a.IsBYOK {
		return true
	}
	mode := cmp.Or(strings.TrimSpace(a.AuthMode), strings.TrimSpace(a.AuthModeSnk))
	if strings.EqualFold(mode, "byok") {
		return true
	}
	return strings.TrimSpace(a.APIKey) != "" && a.token() == ""
}

func readCommandCodeAuth(home string) (commandCodeAuthFile, bool) {
	if home == "" {
		return commandCodeAuthFile{}, false
	}
	raw, err := regularfile.Read(filepath.Join(home, ".commandcode", "auth.json"), regularfile.ConfigLimit)
	if err != nil {
		return commandCodeAuthFile{}, false
	}
	var auth commandCodeAuthFile
	if json.Unmarshal(raw, &auth) != nil {
		return commandCodeAuthFile{}, false
	}
	return auth, true
}

func commandCodeAccountFromAuth(auth commandCodeAuthFile) *agent.UsageAccountInfo {
	userID := cmp.Or(strings.TrimSpace(auth.UserID), strings.TrimSpace(auth.UserIDSnake))
	userName := cmp.Or(strings.TrimSpace(auth.UserName), strings.TrimSpace(auth.Username), strings.TrimSpace(auth.Name))
	email := strings.TrimSpace(auth.Email)
	authMode := cmp.Or(strings.TrimSpace(auth.AuthMode), strings.TrimSpace(auth.AuthModeSnk))
	if auth.isBYOK() {
		authMode = "byok"
	} else if authMode == "" && auth.token() != "" {
		authMode = "hosted"
	}

	identityKey := ""
	switch {
	case userID != "":
		identityKey = "commandcode:" + userID
	case email != "":
		identityKey = "commandcode:email:" + providerkit.HashEmailForIdentity(email)
	case userName != "":
		identityKey = "commandcode:user:" + strings.ToLower(userName)
	case authMode == "byok":
		identityKey = "commandcode:byok"
	default:
		return nil
	}

	redactedEmail := providerkit.RedactEmail(email)
	displayLabel := cmp.Or(userName, redactedEmail, userID)
	if displayLabel == "" && authMode == "byok" {
		displayLabel = "BYOK"
	}
	return &agent.UsageAccountInfo{
		IdentityKey:   identityKey,
		DisplayLabel:  displayLabel,
		EmailRedacted: redactedEmail,
		PlanTier:      cmp.Or(strings.TrimSpace(auth.PlanTier), strings.TrimSpace(auth.Plan)),
		AuthMode:      authMode,
		OrgName:       strings.TrimSpace(auth.OrgName),
	}
}

func resolveCommandCodeAPIBaseURL(q agent.StoredSessionQuery, auth commandCodeAuthFile) string {
	if base := strings.TrimSpace(q.Env("COMMANDCODE_API_BASE_URL")); base != "" {
		return strings.TrimRight(base, "/")
	}
	if base := strings.TrimSpace(q.Env("COMMANDCODE_API_URL")); base != "" {
		return strings.TrimRight(base, "/")
	}
	if base := cmp.Or(strings.TrimSpace(auth.APIBaseURL), strings.TrimSpace(auth.BaseURL)); base != "" {
		return strings.TrimRight(base, "/")
	}
	switch strings.TrimSpace(q.Env("COMMANDCODE_API_ENV")) {
	case "local":
		return commandCodeLocalAPIBaseURL
	case "staging":
		return commandCodeStagingAPIBaseURL
	default:
		return commandCodeDefaultAPIBaseURL
	}
}

// PollUsageQuota reads non-secret ~/.commandcode/auth.json metadata and queries
// /v1/whoami?limits=1 and /v1/billing/credits for rolling window limits, credit
// pools, and MOAT savings.
func (commandcodeProvider) PollUsageQuota(ctx context.Context, q agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
	home := userHome(q)
	auth, ok := readCommandCodeAuth(home)
	if !ok {
		return agent.UsageQuotaPollResult{}, nil
	}
	acct := commandCodeAccountFromAuth(auth)
	token := auth.token()
	if token == "" {
		return agent.UsageQuotaPollResult{Account: acct}, nil
	}
	baseURL := resolveCommandCodeAPIBaseURL(q, auth)
	client := &http.Client{Timeout: commandCodeQuotaHTTPTimeout}
	return pollCommandCodeQuotaHTTP(ctx, client, baseURL, token, acct, time.Now().UTC())
}

type commandCodeHTTPError struct {
	statusCode int
	retryAfter time.Time
	message    string
}

func (e *commandCodeHTTPError) Error() string { return e.message }

func pollCommandCodeQuotaHTTP(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	token string,
	baseAcct *agent.UsageAccountInfo,
	now time.Time,
) (agent.UsageQuotaPollResult, error) {
	var result agent.UsageQuotaPollResult
	result.Account = baseAcct

	var (
		whoamiBody  []byte
		whoamiErr   error
		creditsBody []byte
		creditsErr  error
		wg          sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		whoamiBody, whoamiErr = fetchCommandCodeJSON(ctx, client, baseURL+"/v1/whoami?limits=1", token, now)
	}()
	go func() {
		defer wg.Done()
		creditsBody, creditsErr = fetchCommandCodeJSON(ctx, client, baseURL+"/v1/billing/credits", token, now)
	}()
	wg.Wait()

	var retryAfter time.Time
	for _, err := range []error{whoamiErr, creditsErr} {
		var httpErr *commandCodeHTTPError
		if errors.As(err, &httpErr) && !httpErr.retryAfter.IsZero() && httpErr.retryAfter.After(retryAfter) {
			retryAfter = httpErr.retryAfter
		}
	}
	result.RetryAfter = retryAfter

	if whoamiErr != nil && creditsErr != nil {
		return result, whoamiErr
	}

	if whoamiErr == nil {
		parsedAcct, windowObs := parseCommandCodeWhoami(whoamiBody, baseAcct, now)
		if parsedAcct != nil {
			result.Account = parsedAcct
		}
		result.Snapshots = append(result.Snapshots, windowObs...)
	}
	if creditsErr == nil {
		creditObs := parseCommandCodeBillingCredits(creditsBody, now)
		result.Snapshots = append(result.Snapshots, creditObs...)
	}
	return result, nil
}

func fetchCommandCodeJSON(ctx context.Context, client *http.Client, url, token string, now time.Time) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		retryAfter := parseRetryAfterHeader(resp.Header.Get("Retry-After"), now)
		return nil, &commandCodeHTTPError{
			statusCode: resp.StatusCode,
			retryAfter: retryAfter,
			message:    fmt.Sprintf("commandcode billing API rate limited (%d)", resp.StatusCode),
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &commandCodeHTTPError{
			statusCode: resp.StatusCode,
			message:    fmt.Sprintf("commandcode billing API returned HTTP %d", resp.StatusCode),
		}
	}
	return body, nil
}

func parseRetryAfterHeader(value string, now time.Time) time.Time {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return time.Time{}
	}
	if secs, err := strconv.Atoi(trimmed); err == nil && secs > 0 {
		return now.Add(time.Duration(secs) * time.Second).UTC()
	}
	if parsed, err := http.ParseTime(trimmed); err == nil {
		return parsed.UTC()
	}
	return time.Time{}
}

type commandCodeWindowLimit struct {
	Window             string          `json:"window"`
	Type               string          `json:"type"`
	Name               string          `json:"name"`
	Period             string          `json:"period"`
	ID                 string          `json:"id"`
	Utilization        *float64        `json:"utilization"`
	Percent            *float64        `json:"percent"`
	Percentage         *float64        `json:"percentage"`
	UsedPercent        *float64        `json:"usedPercent"`
	Used               *float64        `json:"used"`
	Limit              *float64        `json:"limit"`
	Remaining          *float64        `json:"remaining"`
	Status             string          `json:"status"`
	ResetsAt           json.RawMessage `json:"resetsAt"`
	ResetsAtSnake      json.RawMessage `json:"resets_at"`
	ResetAt            json.RawMessage `json:"resetAt"`
	WindowDurationSecs int64           `json:"windowDurationSecs"`
	DurationSecs       int64           `json:"durationSecs"`
}

type commandCodeWhoamiResponse struct {
	UserID           string          `json:"userId"`
	ID               string          `json:"id"`
	UserName         string          `json:"userName"`
	Username         string          `json:"username"`
	Name             string          `json:"name"`
	Email            string          `json:"email"`
	Plan             string          `json:"plan"`
	PlanTier         string          `json:"planTier"`
	Tier             string          `json:"tier"`
	OrgName          string          `json:"orgName"`
	OrganizationName string          `json:"organizationName"`
	AuthMode         string          `json:"authMode"`
	WindowLimits     json.RawMessage `json:"windowLimits"`
	Limits           json.RawMessage `json:"limits"`
	MOATSavings      *float64        `json:"moatSavings"`
	MOATSavingsUSD   *float64        `json:"moatSavingsUsd"`
	MOATSavingsSnake *float64        `json:"moat_savings"`
}

func parseCommandCodeWhoami(raw []byte, baseAcct *agent.UsageAccountInfo, now time.Time) (*agent.UsageAccountInfo, []agent.UsageQuotaObservation) {
	var resp commandCodeWhoamiResponse
	if json.Unmarshal(raw, &resp) != nil {
		return baseAcct, nil
	}
	var acct *agent.UsageAccountInfo
	if baseAcct != nil {
		cp := *baseAcct
		acct = &cp
	}
	userID := cmp.Or(strings.TrimSpace(resp.UserID), strings.TrimSpace(resp.ID))
	email := strings.TrimSpace(resp.Email)
	userName := cmp.Or(strings.TrimSpace(resp.UserName), strings.TrimSpace(resp.Username), strings.TrimSpace(resp.Name))
	if userID != "" || email != "" || userName != "" {
		if acct == nil {
			acct = &agent.UsageAccountInfo{}
		}
		if userID != "" {
			acct.IdentityKey = "commandcode:" + userID
		} else if acct.IdentityKey == "" && email != "" {
			acct.IdentityKey = "commandcode:email:" + providerkit.HashEmailForIdentity(email)
		} else if acct.IdentityKey == "" && userName != "" {
			acct.IdentityKey = "commandcode:user:" + strings.ToLower(userName)
		}
		if email != "" {
			acct.EmailRedacted = providerkit.RedactEmail(email)
		}
		acct.DisplayLabel = cmp.Or(userName, acct.DisplayLabel, acct.EmailRedacted, userID)
		acct.PlanTier = cmp.Or(strings.TrimSpace(resp.PlanTier), strings.TrimSpace(resp.Plan), strings.TrimSpace(resp.Tier), acct.PlanTier)
		acct.OrgName = cmp.Or(strings.TrimSpace(resp.OrganizationName), strings.TrimSpace(resp.OrgName), acct.OrgName)
		acct.AuthMode = cmp.Or(strings.TrimSpace(resp.AuthMode), acct.AuthMode, "hosted")
	}

	limitsRaw := resp.WindowLimits
	if len(bytes.TrimSpace(limitsRaw)) == 0 {
		limitsRaw = resp.Limits
	}
	obs := parseCommandCodeWindowLimits(limitsRaw, now)

	if moat := firstPositiveFloatPtr(resp.MOATSavingsUSD, resp.MOATSavings, resp.MOATSavingsSnake); moat != nil {
		obs = append(obs, commandCodeMOATObservation(*moat, now))
	}
	return acct, obs
}

func parseCommandCodeWindowLimits(raw json.RawMessage, now time.Time) []agent.UsageQuotaObservation {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}

	var entries []commandCodeWindowLimit
	switch trimmed[0] {
	case '[':
		_ = json.Unmarshal(trimmed, &entries)
	case '{':
		var byKey map[string]commandCodeWindowLimit
		if json.Unmarshal(trimmed, &byKey) == nil {
			keys := make([]string, 0, len(byKey))
			for k := range byKey {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				entry := byKey[k]
				if entry.Window == "" && entry.Type == "" && entry.Name == "" {
					entry.Window = k
				}
				entries = append(entries, entry)
			}
		}
	}

	var obs []agent.UsageQuotaObservation
	for _, entry := range entries {
		if item, ok := buildCommandCodeWindowObservation(entry, now); ok {
			obs = append(obs, item)
		}
	}
	return obs
}

func buildCommandCodeWindowObservation(entry commandCodeWindowLimit, now time.Time) (agent.UsageQuotaObservation, bool) {
	rawName := cmp.Or(strings.TrimSpace(entry.Window), strings.TrimSpace(entry.Type), strings.TrimSpace(entry.Name), strings.TrimSpace(entry.Period), strings.TrimSpace(entry.ID))
	if rawName == "" {
		return agent.UsageQuotaObservation{}, false
	}
	bucketKey, label, inferredSecs := normalizeCommandCodeWindow(rawName)
	durationSecs := entry.WindowDurationSecs
	if durationSecs <= 0 {
		durationSecs = entry.DurationSecs
	}
	if durationSecs <= 0 {
		durationSecs = inferredSecs
	}

	var utilPtr *float64
	if entry.Utilization != nil && isValidNonNegativeFloatCC(*entry.Utilization) {
		u := *entry.Utilization
		utilPtr = &u
	} else if pct := firstValidNonNegativeFloatPtr(entry.Percent, entry.Percentage, entry.UsedPercent); pct != nil {
		u := *pct / 100
		utilPtr = &u
	} else if entry.Used != nil && entry.Limit != nil && isValidNonNegativeFloatCC(*entry.Used) && isValidNonNegativeFloatCC(*entry.Limit) && *entry.Limit > 0 {
		u := *entry.Used / *entry.Limit
		utilPtr = &u
	}

	if utilPtr == nil && entry.Used == nil && entry.Limit == nil && entry.Status == "" {
		return agent.UsageQuotaObservation{}, false
	}

	status := parseCommandCodeQuotaStatus(entry.Status, utilPtr)
	var resetsAt *time.Time
	for _, candidate := range []json.RawMessage{entry.ResetsAt, entry.ResetsAtSnake, entry.ResetAt} {
		if len(bytes.TrimSpace(candidate)) > 0 {
			ts := parseCommandCodeTimestamp(candidate, time.Time{})
			if !ts.IsZero() {
				resetsAt = &ts
				break
			}
		}
	}

	var usedMicros, limitMicros int64
	if entry.Used != nil && isValidNonNegativeFloatCC(*entry.Used) {
		usedMicros = floatToMicrosCC(*entry.Used)
	}
	if entry.Limit != nil && isValidNonNegativeFloatCC(*entry.Limit) {
		limitMicros = floatToMicrosCC(*entry.Limit)
	}

	return agent.UsageQuotaObservation{
		BucketKey:          bucketKey,
		PrimitiveKind:      leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
		Label:              label,
		RateLimitType:      bucketKey,
		Utilization:        utilPtr,
		AmountUsedMicros:   usedMicros,
		AmountLimitMicros:  limitMicros,
		Status:             status,
		ResetsAt:           resetsAt,
		SourceProvenance:   leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_HTTP,
		WindowDurationSecs: durationSecs,
		ObservedAt:         now,
	}, true
}

func normalizeCommandCodeWindow(raw string) (bucketKey, label string, durationSecs int64) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch lower {
	case "5h", "5_hour", "5hour", "five_hour", "fivehour":
		return "5h", "5h Window", 5 * 3600
	case "daily", "1d", "24h", "day":
		return "daily", "Daily Window", 24 * 3600
	case "weekly", "7d", "week":
		return "weekly", "Weekly Window", 7 * 24 * 3600
	default:
		return lower, raw, 0
	}
}

type commandCodeCreditPool struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Label     string          `json:"label"`
	Type      string          `json:"type"`
	Used      *float64        `json:"used"`
	Limit     *float64        `json:"limit"`
	Total     *float64        `json:"total"`
	Remaining *float64        `json:"remaining"`
	Balance   *float64        `json:"balance"`
	Currency  string          `json:"currency"`
	Unit      string          `json:"unit"`
	ExpiresAt json.RawMessage `json:"expiresAt"`
}

type commandCodeBillingCreditsResponse struct {
	Currency         string                  `json:"currency"`
	Unit             string                  `json:"unit"`
	Balance          *float64                `json:"balance"`
	Remaining        *float64                `json:"remaining"`
	Used             *float64                `json:"used"`
	Total            *float64                `json:"total"`
	Limit            *float64                `json:"limit"`
	Pools            []commandCodeCreditPool `json:"pools"`
	CreditPools      []commandCodeCreditPool `json:"creditPools"`
	Balances         []commandCodeCreditPool `json:"balances"`
	MOATSavings      *float64                `json:"moatSavings"`
	MOATSavingsUSD   *float64                `json:"moatSavingsUsd"`
	MOATSavingsSnake *float64                `json:"moat_savings"`
	MOAT             *struct {
		SavingsUSD *float64 `json:"savingsUsd"`
		Savings    *float64 `json:"savings"`
	} `json:"moat"`
}

func parseCommandCodeBillingCredits(raw []byte, now time.Time) []agent.UsageQuotaObservation {
	var resp commandCodeBillingCreditsResponse
	if json.Unmarshal(raw, &resp) != nil {
		return nil
	}
	defaultCurrency := cmp.Or(strings.TrimSpace(resp.Currency), strings.TrimSpace(resp.Unit), "USD")

	var pools []commandCodeCreditPool
	switch {
	case len(resp.Pools) > 0:
		pools = resp.Pools
	case len(resp.CreditPools) > 0:
		pools = resp.CreditPools
	case len(resp.Balances) > 0:
		pools = resp.Balances
	}

	var obs []agent.UsageQuotaObservation
	for i, pool := range pools {
		if item, ok := buildCommandCodeCreditPoolObservation(pool, i, defaultCurrency, now); ok {
			obs = append(obs, item)
		}
	}
	if len(pools) == 0 && (resp.Balance != nil || resp.Remaining != nil || resp.Limit != nil || resp.Total != nil || resp.Used != nil) {
		topPool := commandCodeCreditPool{
			ID:        "credits",
			Name:      "Credits",
			Used:      resp.Used,
			Limit:     resp.Limit,
			Total:     resp.Total,
			Remaining: resp.Remaining,
			Balance:   resp.Balance,
			Currency:  defaultCurrency,
		}
		if item, ok := buildCommandCodeCreditPoolObservation(topPool, 0, defaultCurrency, now); ok {
			obs = append(obs, item)
		}
	}

	var moatPtr *float64
	if resp.MOAT != nil {
		moatPtr = firstPositiveFloatPtr(resp.MOAT.SavingsUSD, resp.MOAT.Savings)
	}
	if moatPtr == nil {
		moatPtr = firstPositiveFloatPtr(resp.MOATSavingsUSD, resp.MOATSavings, resp.MOATSavingsSnake)
	}
	if moatPtr != nil {
		obs = append(obs, commandCodeMOATObservation(*moatPtr, now))
	}
	return obs
}

func buildCommandCodeCreditPoolObservation(pool commandCodeCreditPool, idx int, defaultCurrency string, now time.Time) (agent.UsageQuotaObservation, bool) {
	keyPart := cmp.Or(strings.TrimSpace(pool.ID), strings.TrimSpace(pool.Type), strings.TrimSpace(pool.Name), strconv.Itoa(idx))
	bucketKey := "credit_pool:" + strings.ToLower(strings.ReplaceAll(keyPart, " ", "_"))
	label := cmp.Or(strings.TrimSpace(pool.Label), strings.TrimSpace(pool.Name), keyPart)
	currency := cmp.Or(strings.TrimSpace(pool.Currency), strings.TrimSpace(pool.Unit), defaultCurrency)

	var used, limit float64
	hasUsed := false
	hasLimit := false

	if pool.Used != nil && isValidNonNegativeFloatCC(*pool.Used) {
		used = *pool.Used
		hasUsed = true
	}
	for _, ptr := range []*float64{pool.Limit, pool.Total} {
		if ptr != nil && isValidNonNegativeFloatCC(*ptr) {
			limit = *ptr
			hasLimit = true
			break
		}
	}
	remPtr := firstValidNonNegativeFloatPtr(pool.Remaining, pool.Balance)
	if !hasLimit && remPtr != nil && hasUsed {
		limit = used + *remPtr
		hasLimit = true
	}
	if !hasUsed && hasLimit && remPtr != nil {
		used = max(0, limit-*remPtr)
		hasUsed = true
	}
	if !hasLimit && !hasUsed && remPtr == nil {
		return agent.UsageQuotaObservation{}, false
	}

	var utilPtr *float64
	if hasLimit && limit > 0 && hasUsed {
		if u, ok := providerkit.SafeUtilization(used, limit); ok {
			utilPtr = &u
		}
	}
	var remMicrosPtr *int64
	if remPtr != nil {
		v := providerkit.FloatToMicros(*remPtr)
		remMicrosPtr = &v
	}
	status := parseCommandCodeQuotaStatus("", utilPtr)
	if utilPtr == nil {
		switch {
		case remPtr != nil:
			if *remPtr > 0 {
				status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
			} else {
				status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
			}
		case hasLimit:
			if limit > 0 {
				status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
			} else {
				status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
			}
		}
	}

	var resetsAt *time.Time
	if len(bytes.TrimSpace(pool.ExpiresAt)) > 0 {
		ts := parseCommandCodeTimestamp(pool.ExpiresAt, time.Time{})
		if !ts.IsZero() {
			resetsAt = &ts
		}
	}

	return agent.UsageQuotaObservation{
		BucketKey:             bucketKey,
		PrimitiveKind:         leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
		Label:                 label,
		RateLimitType:         "credit_pool",
		Utilization:           utilPtr,
		AmountUsedMicros:      providerkit.FloatToMicros(used),
		AmountLimitMicros:     providerkit.FloatToMicros(limit),
		AmountRemainingMicros: remMicrosPtr,
		AmountCurrency:        currency,
		Status:                status,
		ResetsAt:              resetsAt,
		SourceProvenance:      leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_HTTP,
		ObservedAt:            now,
	}, true
}

func commandCodeMOATObservation(savingsUSD float64, now time.Time) agent.UsageQuotaObservation {
	remMicros := providerkit.FloatToMicros(savingsUSD)
	return agent.UsageQuotaObservation{
		BucketKey:             "moat_savings",
		PrimitiveKind:         leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
		Label:                 "MOAT Savings",
		RateLimitType:         "moat_savings",
		AmountRemainingMicros: &remMicros,
		AmountCurrency:        "USD",
		Status:                leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
		SourceProvenance:      leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_HTTP,
		ObservedAt:            now,
	}
}

func parseCommandCodeQuotaStatus(raw string, utilPtr *float64) leapmuxv1.UsageQuotaStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "exceeded", "rejected", "blocked", "limited", "rate_limited":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
	case "warning", "allowed_warning":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED_WARNING
	case "allowed", "ok", "active":
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
	}
	if utilPtr == nil {
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNKNOWN
	}
	return providerkit.UsageQuotaStatusForUtilization(*utilPtr)
}

func firstValidNonNegativeFloatPtr(ptrs ...*float64) *float64 {
	for _, p := range ptrs {
		if p != nil && isValidNonNegativeFloatCC(*p) {
			return p
		}
	}
	return nil
}

func firstPositiveFloatPtr(ptrs ...*float64) *float64 {
	for _, p := range ptrs {
		if p != nil && isValidNonNegativeFloatCC(*p) && *p > 0 {
			return p
		}
	}
	return nil
}

func isValidNonNegativeFloatCC(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func floatToMicrosCC(v float64) int64 {
	return providerkit.FloatToMicros(v)
}

// --- Incremental Local History Scanner ---

// ScanUsageHistory incrementally scans Command Code's native JSONL transcripts
// under `~/.commandcode/projects/*/*.jsonl` (excluding `*.checkpoints.jsonl`).
func (commandcodeProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	home := userHome(q.StoredSessionQuery())
	if home == "" {
		return agent.UsageScanResult{}, nil
	}

	var accountIdentityKey string
	if auth, ok := readCommandCodeAuth(home); ok {
		if acct := commandCodeAccountFromAuth(auth); acct != nil {
			accountIdentityKey = acct.IdentityKey
			if emitAccount != nil {
				if err := emitAccount(*acct); err != nil {
					return agent.UsageScanResult{}, err
				}
			}
		}
	}

	projectsDir := filepath.Join(home, ".commandcode", "projects")
	projectDirs, err := os.ReadDir(projectsDir)
	if errors.Is(err, os.ErrNotExist) {
		return agent.UsageScanResult{}, nil
	}
	if err != nil {
		return agent.UsageScanResult{}, err
	}

	var result agent.UsageScanResult
	for _, dir := range projectDirs {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if !dir.IsDir() {
			continue
		}
		projectPath := filepath.Join(projectsDir, dir.Name())
		files, err := os.ReadDir(projectPath)
		if err != nil {
			continue
		}
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			if !isCommandCodeUsageTranscript(file) {
				continue
			}
			filePath := filepath.Join(projectPath, file.Name())
			cursor, changed, err := scanCommandCodeFile(ctx, filePath, accountIdentityKey, q.Cursors[filePath], emit)
			if err != nil {
				if changed {
					result.UpdatedCursors = append(result.UpdatedCursors, cursor)
				}
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return result, err
				}
				var emitErr commandCodeScanEmitError
				if errors.As(err, &emitErr) {
					return result, emitErr.err
				}
				continue
			}
			if changed {
				result.UpdatedCursors = append(result.UpdatedCursors, cursor)
			}
		}
	}
	return result, nil
}

func isCommandCodeUsageTranscript(entry os.DirEntry) bool {
	if entry.IsDir() {
		return false
	}
	name := entry.Name()
	return strings.HasSuffix(name, ".jsonl") && !strings.HasSuffix(name, ".checkpoints.jsonl")
}

type commandCodeScanUsage struct {
	InputCamel      int64  `json:"inputTokens"`
	InputSnake      int64  `json:"input_tokens"`
	OutputCamel     int64  `json:"outputTokens"`
	OutputSnake     int64  `json:"output_tokens"`
	CacheReadCamel  int64  `json:"cacheReadTokens"`
	CacheReadSnake  int64  `json:"cache_read_tokens"`
	CacheReadAnthr  int64  `json:"cache_read_input_tokens"`
	CacheWriteCamel int64  `json:"cacheWriteTokens"`
	CacheWriteSnake int64  `json:"cache_write_tokens"`
	CacheWriteAnthr int64  `json:"cache_creation_input_tokens"`
	ReasoningCamel  int64  `json:"reasoningTokens"`
	ReasoningSnake  int64  `json:"reasoning_tokens"`
	Model           string `json:"model"`
	Effort          string `json:"effort"`
}

func (u commandCodeScanUsage) toNative() nativeUsage {
	return nativeUsage{
		Input:           firstPositiveCC(u.InputCamel, u.InputSnake),
		Output:          firstPositiveCC(u.OutputCamel, u.OutputSnake),
		CacheRead:       firstPositiveCC(u.CacheReadCamel, u.CacheReadSnake, u.CacheReadAnthr),
		CacheWrite:      firstPositiveCC(u.CacheWriteCamel, u.CacheWriteSnake, u.CacheWriteAnthr),
		ReasoningTokens: firstPositiveCC(u.ReasoningCamel, u.ReasoningSnake),
		Model:           u.Model,
		Effort:          u.Effort,
	}
}

func firstPositiveCC(values ...int64) int64 {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}

type commandCodeScanRecord struct {
	Type            string                `json:"type"`
	ID              string                `json:"id"`
	EntryID         string                `json:"entryId"`
	ToolCallID      string                `json:"toolCallId"`
	Cwd             string                `json:"cwd"`
	Model           string                `json:"model"`
	Timestamp       json.RawMessage       `json:"timestamp"`
	DurationMS      int64                 `json:"durationMs"`
	ParentSessionID string                `json:"parentSessionId"`
	SubagentType    string                `json:"subagentType"`
	Usage           *commandCodeScanUsage `json:"usage"`
	TokensUsed      json.RawMessage       `json:"tokensUsed"`
	Message         *struct {
		ID    string                `json:"id"`
		Role  string                `json:"role"`
		Model string                `json:"model"`
		Usage *commandCodeScanUsage `json:"usage"`
	} `json:"message"`
}

func scanCommandCodeFile(
	ctx context.Context,
	path string,
	accountIdentityKey string,
	prev agent.UsageScanCursor,
	emit func(agent.UsageRecord) error,
) (agent.UsageScanCursor, bool, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return agent.UsageScanCursor{}, false, err
	}
	size := info.Size()
	mtimeNS := info.ModTime().UnixNano()
	if prev.SourcePath == path && prev.ByteOffset == size && prev.FileMtimeNS == mtimeNS && prev.GuardHash != "" {
		return prev, false, nil
	}
	guardHash, err := providerkit.FileGuardHash(path)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	if prev.SourcePath == path && prev.ByteOffset == size && prev.FileMtimeNS == mtimeNS && prev.GuardHash == guardHash {
		return prev, false, nil
	}

	startOffset := int64(0)
	if prev.SourcePath == path && prev.GuardHash != "" && prev.ByteOffset > 0 && prev.ByteOffset <= size {
		if providerkit.FileGuardMatches(path, prev.ByteOffset, prev.GuardHash, guardHash) {
			startOffset = prev.ByteOffset
		}
	}

	f, _, err := regularfile.Open(path)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	defer func() { _ = f.Close() }()

	// Always read session header from line 0 to learn sessionID and workingDir.
	sessionID := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	workingDir := ""
	headerReader := bufio.NewReader(f)
	if firstLine, err := headerReader.ReadBytes('\n'); len(firstLine) > 0 && (err == nil || errors.Is(err, io.EOF)) {
		var hdr struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Cwd  string `json:"cwd"`
		}
		if json.Unmarshal(bytes.TrimSpace(firstLine), &hdr) == nil && hdr.Type == "session" {
			if strings.TrimSpace(hdr.ID) != "" {
				sessionID = strings.TrimSpace(hdr.ID)
			}
			workingDir = strings.TrimSpace(hdr.Cwd)
		}
	}

	if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	reader := bufio.NewReader(f)
	offset := startOffset
	modTime := info.ModTime().UTC()

	cursorHashForOffset := func(off int64) string {
		if off < size {
			if h, hErr := providerkit.FileGuardHashPrefix(path, off); hErr == nil {
				return h
			}
		}
		return guardHash
	}

	for {
		if err := ctx.Err(); err != nil {
			return agent.UsageScanCursor{
				SourcePath:  path,
				ByteOffset:  offset,
				FileMtimeNS: mtimeNS,
				GuardHash:   cursorHashForOffset(offset),
			}, offset != startOffset, err
		}
		lineStart := offset
		rawLine, readErr := reader.ReadBytes('\n')
		if len(rawLine) == 0 && readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return agent.UsageScanCursor{}, false, readErr
		}
		trimmed := bytes.TrimSpace(rawLine)
		if len(trimmed) == 0 {
			offset += int64(len(rawLine))
			if errors.Is(readErr, io.EOF) {
				break
			}
			continue
		}

		var rec commandCodeScanRecord
		if err := json.Unmarshal(trimmed, &rec); err != nil {
			if errors.Is(readErr, io.EOF) && !bytes.HasSuffix(rawLine, []byte("\n")) {
				break
			}
			offset += int64(len(rawLine))
			if errors.Is(readErr, io.EOF) {
				break
			}
			continue
		}

		if rec.Type == "session" {
			if strings.TrimSpace(rec.ID) != "" {
				sessionID = strings.TrimSpace(rec.ID)
			}
			if strings.TrimSpace(rec.Cwd) != "" {
				workingDir = strings.TrimSpace(rec.Cwd)
			}
		} else if usageRec, ok := commandCodeRecordFromScanLine(rec, sessionID, workingDir, accountIdentityKey, lineStart, modTime); ok {
			if err := emit(usageRec); err != nil {
				return agent.UsageScanCursor{
					SourcePath:  path,
					ByteOffset:  offset,
					FileMtimeNS: mtimeNS,
					GuardHash:   cursorHashForOffset(offset),
				}, offset != startOffset, commandCodeScanEmitError{err: err}
			}
		}

		offset += int64(len(rawLine))
		if errors.Is(readErr, io.EOF) {
			break
		}
	}

	return agent.UsageScanCursor{
		SourcePath:  path,
		ByteOffset:  offset,
		FileMtimeNS: mtimeNS,
		GuardHash:   cursorHashForOffset(offset),
	}, true, nil
}

type commandCodeScanEmitError struct {
	err error
}

func (e commandCodeScanEmitError) Error() string { return e.err.Error() }
func (e commandCodeScanEmitError) Unwrap() error { return e.err }

func commandCodeRecordFromScanLine(
	rec commandCodeScanRecord,
	sessionID string,
	workingDir string,
	accountIdentityKey string,
	lineOffset int64,
	fallbackTime time.Time,
) (agent.UsageRecord, bool) {
	var usage nativeUsage
	var hasUsage bool
	var modelID string
	var entryID string
	var agentSessionID = sessionID
	var parentSessionID = strings.TrimSpace(rec.ParentSessionID)
	var subagentRole = strings.TrimSpace(rec.SubagentType)

	switch rec.Type {
	case "message":
		if rec.Message == nil || rec.Message.Role != "assistant" {
			return agent.UsageRecord{}, false
		}
		if rec.Message.Usage != nil {
			usage = rec.Message.Usage.toNative()
			hasUsage = true
		} else if rec.Usage != nil {
			usage = rec.Usage.toNative()
			hasUsage = true
		}
		modelID = cmp.Or(strings.TrimSpace(usage.Model), strings.TrimSpace(rec.Message.Model), strings.TrimSpace(rec.Model))
		entryID = cmp.Or(strings.TrimSpace(rec.EntryID), strings.TrimSpace(rec.ID), strings.TrimSpace(rec.Message.ID), fmt.Sprintf("offset:%d", lineOffset))
	case contracts.CommandCodeEventModelRequestEnd:
		if rec.Usage != nil {
			usage = rec.Usage.toNative()
			hasUsage = true
		}
		modelID = cmp.Or(strings.TrimSpace(usage.Model), strings.TrimSpace(rec.Model))
		entryID = cmp.Or(strings.TrimSpace(rec.EntryID), strings.TrimSpace(rec.ID), fmt.Sprintf("offset:%d", lineOffset))
	case contracts.CommandCodeEventSubagentStop:
		if rec.Usage != nil {
			usage = rec.Usage.toNative()
			hasUsage = true
		} else if parsed, ok := decodeFlexibleUsage(rec.TokensUsed); ok {
			usage = parsed
			hasUsage = true
		}
		modelID = cmp.Or(strings.TrimSpace(usage.Model), strings.TrimSpace(rec.Model))
		entryID = cmp.Or(strings.TrimSpace(rec.ToolCallID), strings.TrimSpace(rec.EntryID), strings.TrimSpace(rec.ID), fmt.Sprintf("offset:%d", lineOffset))
		if parentSessionID == "" {
			parentSessionID = sessionID
		}
		if rec.ToolCallID != "" {
			agentSessionID = rec.ToolCallID
		}
	default:
		return agent.UsageRecord{}, false
	}

	if !hasUsage {
		return agent.UsageRecord{}, false
	}
	out := buildCommandCodeUsageRecord(
		commandCodeDedupKey(sessionID, entryID),
		agentSessionID,
		parentSessionID,
		subagentRole,
		modelID,
		workingDir,
		parseCommandCodeTimestamp(rec.Timestamp, fallbackTime),
		usage,
		rec.DurationMS,
	)
	out.AccountIdentityKey = accountIdentityKey
	if out.TotalTokens() == 0 {
		return agent.UsageRecord{}, false
	}
	return out, true
}
