package deepseekharness

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

var _ agent.LiveQuotaRefresher = (*Agent)(nil)

type nativeAssistantUsage struct {
	InputTokensCamel     int64 `json:"inputTokens"`
	InputTokensSnake     int64 `json:"input_tokens"`
	OutputTokensCamel    int64 `json:"outputTokens"`
	OutputTokensSnake    int64 `json:"output_tokens"`
	CacheReadCamel       int64 `json:"cacheReadTokens"`
	CacheReadInputCamel  int64 `json:"cacheReadInputTokens"`
	CacheReadSnake       int64 `json:"cache_read_tokens"`
	CacheHitSnake        int64 `json:"cache_hit_tokens"`
	PromptCacheHitSnake  int64 `json:"prompt_cache_hit_tokens"`
	CacheWriteCamel      int64 `json:"cacheWriteTokens"`
	CacheWriteInputCamel int64 `json:"cacheCreationInputTokens"`
	CacheWriteSnake      int64 `json:"cache_write_tokens"`
	CacheCreationSnake   int64 `json:"cache_creation_tokens"`
	ReasoningTokensCamel int64 `json:"reasoningTokens"`
	ReasoningTokensSnake int64 `json:"reasoning_tokens"`
}

func (u nativeAssistantUsage) buckets() (uncachedInput, cacheRead, cacheWrite, nonReasoningOutput, reasoning int64) {
	// DeepSeek Harness reports cache-exclusive inputTokens and reasoning-exclusive outputTokens.
	uncachedInput = firstPositiveDSH(u.InputTokensCamel, u.InputTokensSnake)
	cacheRead = firstPositiveDSH(u.CacheReadCamel, u.CacheReadInputCamel, u.CacheReadSnake, u.CacheHitSnake, u.PromptCacheHitSnake)
	cacheWrite = firstPositiveDSH(u.CacheWriteCamel, u.CacheWriteInputCamel, u.CacheWriteSnake, u.CacheCreationSnake)
	nonReasoningOutput = firstPositiveDSH(u.OutputTokensCamel, u.OutputTokensSnake)
	reasoning = firstPositiveDSH(u.ReasoningTokensCamel, u.ReasoningTokensSnake)
	return uncachedInput, cacheRead, cacheWrite, nonReasoningOutput, reasoning
}

func firstPositiveDSH(values ...int64) int64 {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}

// recordAssistantUsage extracts token usage strictly once per assistant/message
// event (outside the per-block persistence loop), calls RecordUsage deduped by
// sessionID:seq, and broadcasts context_usage on the root stream.
// The caller holds dispatchMu and must NOT hold a.Mu.
func (a *Agent) recordAssistantUsage(stream *sessionStream, event sessionEvent, data assistantMessageEventData) {
	if event.Seq == nil || *event.Seq < 0 {
		return
	}
	usage := data.Usage
	if usage == nil {
		usage = data.Message.Usage
	}
	if usage == nil {
		return
	}
	uncachedInput, cacheRead, cacheWrite, nonReasoningOutput, reasoning := usage.buckets()
	total := uncachedInput + cacheRead + cacheWrite + nonReasoningOutput + reasoning
	if total <= 0 {
		return
	}

	a.Mu.Lock()
	fallbackModel := a.selection.Model
	fallbackProvider := a.selection.Provider
	accountIdentityKey := a.accountIdentityKey
	workingDir := a.workingDir
	subagentRole := ""
	if stream.childAgentID != "" {
		if child := a.children[stream.sessionID]; child != nil {
			subagentRole = cmp.Or(strings.TrimSpace(child.descriptor.Label), strings.TrimSpace(child.descriptor.Name), strings.TrimSpace(child.descriptor.Mode))
		} else if desc, ok := a.childCatalog[stream.sessionID]; ok {
			subagentRole = cmp.Or(strings.TrimSpace(desc.Label), strings.TrimSpace(desc.Name), strings.TrimSpace(desc.Mode))
		}
	}
	a.Mu.Unlock()

	model := cmp.Or(strings.TrimSpace(data.Model), strings.TrimSpace(data.Message.Model), strings.TrimSpace(stream.model), strings.TrimSpace(fallbackModel))
	provider := cmp.Or(strings.TrimSpace(data.Provider), strings.TrimSpace(stream.provider), strings.TrimSpace(fallbackProvider))
	servingModel := formatDSHServingModel(provider, model)

	occurredAt := a.Clock().Now().UTC()
	if event.Time > 0 {
		occurredAt = time.UnixMilli(event.Time).UTC()
	}

	rec := agent.UsageRecord{
		DedupKey:                 dshDedupKey(stream.sessionID, *event.Seq),
		AgentSessionID:           stream.sessionID,
		ParentSessionID:          stream.parentSessionID,
		SubagentRole:             subagentRole,
		AccountIdentityKey:       accountIdentityKey,
		ModelID:                  model,
		ServingModelID:           servingModel,
		WorkingDir:               workingDir,
		OccurredAt:               occurredAt,
		UncachedInputTokens:      uncachedInput,
		CacheReadTokens:          cacheRead,
		CacheWriteTokens:         cacheWrite,
		NonReasoningOutputTokens: nonReasoningOutput,
		ReasoningTokens:          reasoning,
		CostSource:               leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
	}

	if a.sink != nil {
		a.sink.RecordUsage(rec)
		if stream.childAgentID == "" {
			ctxUsage := providerkit.ContextUsageMap(providerkit.ContextTokenCounts{
				Input:      uncachedInput,
				CacheRead:  cacheRead,
				CacheWrite: cacheWrite,
				Output:     nonReasoningOutput + reasoning,
			})
			if contextTokens := uncachedInput + cacheRead + cacheWrite; contextTokens > 0 {
				ctxUsage[contracts.ContextUsageFieldContextTokens] = contextTokens
			}
			if stream.contextWindow > 0 {
				ctxUsage[contracts.ContextUsageFieldContextWindow] = stream.contextWindow
			}
			a.sink.BroadcastSessionInfo(map[string]any{
				contracts.SessionInfoKeyContextUsage: ctxUsage,
			})
		}
	}
}

func (a *Agent) recordQuotaError(observedAt time.Time) {
	if a.sink == nil {
		return
	}
	a.Mu.Lock()
	identityKey := a.accountIdentityKey
	a.Mu.Unlock()
	a.sink.RecordUsageQuota(identityKey, []agent.UsageQuotaObservation{
		{
			BucketKey:        "quota",
			PrimitiveKind:    leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
			Label:            "DeepSeek Quota",
			RateLimitType:    "quota",
			Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED,
			SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_REACTIVE_ERROR,
			ObservedAt:       observedAt,
		},
	})
}

func dshDedupKey(sessionID string, seq int64) string {
	return strings.TrimSpace(sessionID) + ":" + strconv.FormatInt(seq, 10)
}

func formatDSHServingModel(provider, model string) string {
	if provider == "" || model == "" {
		return ""
	}
	if strings.Contains(model, "/") {
		return model
	}
	return provider + "/" + model
}

// --- Live Quota Refresher (account/getBalance + account/getProfile) ---

// flexFloat64 decodes either a JSON number (12.5) or a JSON numeric string ("12.50").
type flexFloat64 struct {
	value float64
	set   bool
}

func (f *flexFloat64) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var num float64
	if json.Unmarshal(trimmed, &num) == nil {
		if !math.IsNaN(num) && !math.IsInf(num, 0) {
			f.value = num
			f.set = true
		}
		return nil
	}
	var str string
	if json.Unmarshal(trimmed, &str) == nil {
		parsed, err := strconv.ParseFloat(strings.TrimSpace(str), 64)
		if err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
			f.value = parsed
			f.set = true
		}
	}
	return nil
}

type dshBalanceInfo struct {
	Currency        string      `json:"currency"`
	TotalBalance    flexFloat64 `json:"totalBalance"`
	TotalSnake      flexFloat64 `json:"total_balance"`
	Total           flexFloat64 `json:"total"`
	ToppedUpBalance flexFloat64 `json:"toppedUpBalance"`
	ToppedUpSnake   flexFloat64 `json:"topped_up_balance"`
	NormalBalance   flexFloat64 `json:"normalBalance"`
	NormalSnake     flexFloat64 `json:"normal_balance"`
	Normal          flexFloat64 `json:"normal"`
	GrantedBalance  flexFloat64 `json:"grantedBalance"`
	GrantedSnake    flexFloat64 `json:"granted_balance"`
	BonusBalance    flexFloat64 `json:"bonusBalance"`
	BonusSnake      flexFloat64 `json:"bonus_balance"`
	Bonus           flexFloat64 `json:"bonus"`
}

func firstNonNegFlexFloat(fields ...flexFloat64) (float64, bool) {
	for _, f := range fields {
		if f.set && f.value >= 0 {
			return f.value, true
		}
	}
	return 0, false
}

func (b dshBalanceInfo) normalAmount() (float64, bool) {
	return firstNonNegFlexFloat(b.NormalBalance, b.NormalSnake, b.Normal, b.ToppedUpBalance, b.ToppedUpSnake)
}

func (b dshBalanceInfo) bonusAmount() (float64, bool) {
	return firstNonNegFlexFloat(b.BonusBalance, b.BonusSnake, b.Bonus, b.GrantedBalance, b.GrantedSnake)
}

func (b dshBalanceInfo) totalAmount() (float64, bool) {
	return firstNonNegFlexFloat(b.TotalBalance, b.TotalSnake, b.Total)
}

type dshBalanceResponse struct {
	IsAvailable      *bool            `json:"isAvailable"`
	IsAvailableSnake *bool            `json:"is_available"`
	BalanceInfos     []dshBalanceInfo `json:"balanceInfos"`
	BalanceInfosSnk  []dshBalanceInfo `json:"balance_infos"`
	Balances         []dshBalanceInfo `json:"balances"`
	Wallets          json.RawMessage  `json:"wallets"`
	CNY              *dshBalanceInfo  `json:"CNY"`
	USD              *dshBalanceInfo  `json:"USD"`
}

type dshProfileResponse struct {
	ID               string `json:"id"`
	UserID           string `json:"userId"`
	UserIDSnake      string `json:"user_id"`
	AccountID        string `json:"accountId"`
	AccountIDSnake   string `json:"account_id"`
	UID              string `json:"uid"`
	Name             string `json:"name"`
	UserName         string `json:"userName"`
	Username         string `json:"username"`
	Nickname         string `json:"nickname"`
	Email            string `json:"email"`
	Plan             string `json:"plan"`
	PlanTier         string `json:"planTier"`
	Tier             string `json:"tier"`
	OrgName          string `json:"orgName"`
	OrganizationName string `json:"organizationName"`
	AuthMode         string `json:"authMode"`
}

// RefreshUsageQuota implements agent.LiveQuotaRefresher by calling
// account/getBalance and account/getProfile over the active native RPC endpoint.
func (a *Agent) RefreshUsageQuota(ctx context.Context) (agent.UsageQuotaPollResult, error) {
	if err := ctx.Err(); err != nil {
		return agent.UsageQuotaPollResult{}, err
	}
	var (
		balanceRaw json.RawMessage
		balanceErr error
		profileRaw json.RawMessage
		profileErr error
		wg         sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		balanceErr = a.rpc.call(ctx, "account/getBalance", nil, &balanceRaw)
	}()
	go func() {
		defer wg.Done()
		profileErr = a.rpc.call(ctx, "account/getProfile", nil, &profileRaw)
	}()
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return agent.UsageQuotaPollResult{}, err
	}
	if balanceErr != nil && profileErr != nil {
		return agent.UsageQuotaPollResult{}, balanceErr
	}

	var acct *agent.UsageAccountInfo
	if profileErr == nil && len(profileRaw) > 0 {
		acct = parseDSHProfile(profileRaw)
		if acct != nil {
			a.Mu.Lock()
			a.accountIdentityKey = acct.IdentityKey
			a.Mu.Unlock()
		}
	}

	var snapshots []agent.UsageQuotaObservation
	if balanceErr == nil && len(balanceRaw) > 0 {
		snapshots = parseDSHBalance(balanceRaw, a.Clock().Now().UTC())
	}
	return agent.UsageQuotaPollResult{
		Account:   acct,
		Snapshots: snapshots,
	}, nil
}

func parseDSHProfile(raw json.RawMessage) *agent.UsageAccountInfo {
	var resp dshProfileResponse
	if json.Unmarshal(raw, &resp) != nil {
		return nil
	}
	// Also support wrapped {"profile": {...}} or {"account": {...}}.
	if resp.ID == "" && resp.UserID == "" && resp.UserIDSnake == "" && resp.AccountID == "" && resp.Email == "" {
		var wrapped struct {
			Profile *dshProfileResponse `json:"profile"`
			Account *dshProfileResponse `json:"account"`
			User    *dshProfileResponse `json:"user"`
		}
		if json.Unmarshal(raw, &wrapped) == nil {
			for _, candidate := range []*dshProfileResponse{wrapped.Profile, wrapped.Account, wrapped.User} {
				if candidate != nil {
					resp = *candidate
					break
				}
			}
		}
	}

	accountID := cmp.Or(
		strings.TrimSpace(resp.AccountID),
		strings.TrimSpace(resp.AccountIDSnake),
		strings.TrimSpace(resp.UserID),
		strings.TrimSpace(resp.UserIDSnake),
		strings.TrimSpace(resp.ID),
		strings.TrimSpace(resp.UID),
	)
	email := strings.TrimSpace(resp.Email)
	identityKey := ""
	switch {
	case accountID != "":
		identityKey = "deepseek:" + accountID
	case email != "":
		identityKey = "deepseek:email:" + providerkit.HashEmailForIdentity(email)
	default:
		return nil
	}

	redactedEmail := providerkit.RedactEmail(email)
	displayLabel := cmp.Or(
		strings.TrimSpace(resp.Nickname),
		strings.TrimSpace(resp.UserName),
		strings.TrimSpace(resp.Username),
		strings.TrimSpace(resp.Name),
		redactedEmail,
		accountID,
	)
	return &agent.UsageAccountInfo{
		IdentityKey:   identityKey,
		DisplayLabel:  displayLabel,
		EmailRedacted: redactedEmail,
		PlanTier:      cmp.Or(strings.TrimSpace(resp.PlanTier), strings.TrimSpace(resp.Plan), strings.TrimSpace(resp.Tier)),
		AuthMode:      strings.TrimSpace(resp.AuthMode),
		OrgName:       cmp.Or(strings.TrimSpace(resp.OrganizationName), strings.TrimSpace(resp.OrgName)),
	}
}

func parseDSHBalance(raw json.RawMessage, observedAt time.Time) []agent.UsageQuotaObservation {
	var resp dshBalanceResponse
	if json.Unmarshal(raw, &resp) != nil {
		return nil
	}
	isAvailable := true
	if resp.IsAvailable != nil {
		isAvailable = *resp.IsAvailable
	} else if resp.IsAvailableSnake != nil {
		isAvailable = *resp.IsAvailableSnake
	}

	var infos []dshBalanceInfo
	switch {
	case len(resp.BalanceInfos) > 0:
		infos = resp.BalanceInfos
	case len(resp.BalanceInfosSnk) > 0:
		infos = resp.BalanceInfosSnk
	case len(resp.Balances) > 0:
		infos = resp.Balances
	}
	if len(infos) == 0 && len(bytes.TrimSpace(resp.Wallets)) > 0 {
		trimmed := bytes.TrimSpace(resp.Wallets)
		switch trimmed[0] {
		case '[':
			_ = json.Unmarshal(trimmed, &infos)
		case '{':
			var byCurrency map[string]dshBalanceInfo
			if json.Unmarshal(trimmed, &byCurrency) == nil {
				currencies := make([]string, 0, len(byCurrency))
				for c := range byCurrency {
					currencies = append(currencies, c)
				}
				slices.Sort(currencies)
				for _, c := range currencies {
					info := byCurrency[c]
					if info.Currency == "" {
						info.Currency = c
					}
					infos = append(infos, info)
				}
			}
		}
	}
	if len(infos) == 0 {
		if resp.CNY != nil {
			info := *resp.CNY
			if info.Currency == "" {
				info.Currency = "CNY"
			}
			infos = append(infos, info)
		}
		if resp.USD != nil {
			info := *resp.USD
			if info.Currency == "" {
				info.Currency = "USD"
			}
			infos = append(infos, info)
		}
	}

	var obs []agent.UsageQuotaObservation
	for _, info := range infos {
		currency := strings.ToUpper(strings.TrimSpace(info.Currency))
		if currency == "" {
			continue
		}
		lowerCurr := strings.ToLower(currency)
		normal, hasNormal := info.normalAmount()
		bonus, hasBonus := info.bonusAmount()
		total, hasTotal := info.totalAmount()

		if !hasNormal && !hasBonus && hasTotal {
			normal = total
			hasNormal = true
		}

		if hasNormal {
			status := dshWalletStatus(isAvailable, normal)
			remMicros := providerkit.FloatToMicros(normal)
			obs = append(obs, agent.UsageQuotaObservation{
				BucketKey:             lowerCurr + "_normal",
				PrimitiveKind:         leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
				Label:                 currency + " Balance",
				RateLimitType:         "credit_balance",
				AmountRemainingMicros: &remMicros,
				AmountCurrency:        currency,
				Status:                status,
				SourceProvenance:      leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
				ObservedAt:            observedAt,
			})
		}
		if hasBonus {
			status := dshWalletStatus(isAvailable, bonus)
			remMicros := providerkit.FloatToMicros(bonus)
			obs = append(obs, agent.UsageQuotaObservation{
				BucketKey:             lowerCurr + "_bonus",
				PrimitiveKind:         leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
				Label:                 currency + " Bonus Balance",
				RateLimitType:         "credit_balance",
				AmountRemainingMicros: &remMicros,
				AmountCurrency:        currency,
				Status:                status,
				SourceProvenance:      leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
				ObservedAt:            observedAt,
			})
		}
	}
	return obs
}

func dshWalletStatus(isAvailable bool, balance float64) leapmuxv1.UsageQuotaStatus {
	if !isAvailable || balance <= 0 {
		return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED
	}
	return leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
}

// --- Incremental Local History Scanner ---

// ScanUsageHistory incrementally scans DeepSeek Harness session logs at
// `<home>/sessions/*/*/session.v4.jsonl[.zstd]`, reusing zstd decompression and
// deduplicating every assistant/message by (session.id, event.seq).
func (deepseekHarnessProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	_ func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	home := harnessHome(q.StoredSessionQuery())
	if !filepath.IsAbs(home) {
		return agent.UsageScanResult{}, nil
	}
	rootPath := filepath.Join(home, "sessions")
	root, err := sessionstore.OpenArchiveRoot(rootPath)
	if errors.Is(err, os.ErrNotExist) {
		return agent.UsageScanResult{}, nil
	}
	if err != nil {
		return agent.UsageScanResult{}, err
	}
	defer func() { _ = root.Close() }()

	projects, err := os.ReadDir(rootPath)
	if err != nil {
		return agent.UsageScanResult{}, err
	}

	var result agent.UsageScanResult
	for _, project := range projects {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if !project.IsDir() {
			continue
		}
		sessions, err := os.ReadDir(filepath.Join(rootPath, project.Name()))
		if err != nil {
			continue
		}
		for _, session := range sessions {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			if !session.IsDir() {
				continue
			}
			for _, leaf := range []string{"session.v4.jsonl.zstd", "session.v4.jsonl"} {
				parts := []string{project.Name(), session.Name(), leaf}
				info, err := root.Stat(filepath.Join(parts...))
				if err != nil || !info.Mode().IsRegular() {
					continue
				}
				fullPath := filepath.Join(rootPath, project.Name(), session.Name(), leaf)
				cursor, changed, err := scanDSHSessionFile(ctx, root, parts, fullPath, info, q.Cursors[fullPath], emit)
				if err != nil {
					if changed {
						result.UpdatedCursors = append(result.UpdatedCursors, cursor)
					}
					if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
						return result, err
					}
					var emitErr dshScanEmitError
					if errors.As(err, &emitErr) {
						return result, emitErr.err
					}
					break
				}
				if changed {
					result.UpdatedCursors = append(result.UpdatedCursors, cursor)
				}
				break
			}
		}
	}
	return result, nil
}

func scanDSHSessionFile(
	ctx context.Context,
	root sessionstore.ArchiveRoot,
	parts []string,
	fullPath string,
	info os.FileInfo,
	prev agent.UsageScanCursor,
	emit func(agent.UsageRecord) error,
) (agent.UsageScanCursor, bool, error) {
	size := info.Size()
	mtimeNS := info.ModTime().UnixNano()
	if prev.SourcePath == fullPath && prev.ByteOffset == size && prev.FileMtimeNS == mtimeNS && prev.GuardHash != "" {
		return prev, false, nil
	}
	guardHash, err := providerkit.FileGuardHash(fullPath)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	if prev.SourcePath == fullPath && prev.ByteOffset == size && prev.FileMtimeNS == mtimeNS && prev.GuardHash == guardHash {
		return prev, false, nil
	}

	raw, err := sessionstore.ReadRegularFileWithoutSymlinkAncestors(root, maxStoredSessionBytes, parts...)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	if strings.HasSuffix(parts[2], ".zstd") {
		decoder, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(maxStoredSessionBytes))
		if err != nil {
			return agent.UsageScanCursor{}, false, err
		}
		raw, err = decoder.DecodeAll(raw, nil)
		decoder.Close()
		if err != nil || len(raw) > maxStoredSessionBytes {
			return agent.UsageScanCursor{}, false, err
		}
	}

	// LastRowID stores highest emitted seq + 1 so seq == 0 is distinguishable from unset.
	minEmitSeq := int64(0)
	if prev.SourcePath == fullPath && prev.GuardHash != "" && prev.LastRowID > 0 && prev.ByteOffset > 0 && prev.ByteOffset <= size {
		if providerkit.FileGuardMatches(fullPath, prev.ByteOffset, prev.GuardHash, guardHash) {
			minEmitSeq = prev.LastRowID
		}
	}

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), maxStoredSessionBytes)
	if !scanner.Scan() {
		return agent.UsageScanCursor{}, false, scanner.Err()
	}

	var header struct {
		Type    string `json:"type"`
		Version int    `json:"version"`
		ID      string `json:"id"`
		CWD     string `json:"cwd"`
		Parent  string `json:"parentSession"`
		Origin  string `json:"origin"`
	}
	if json.Unmarshal(scanner.Bytes(), &header) != nil || header.Type != "session" || header.Version != 4 || header.ID == "" {
		return agent.UsageScanCursor{}, false, nil
	}

	var activeProvider, activeModel, subagentRole string
	highestRowID := minEmitSeq
	fallbackTime := info.ModTime().UTC()

	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return agent.UsageScanCursor{
				SourcePath:  fullPath,
				ByteOffset:  size,
				FileMtimeNS: mtimeNS,
				GuardHash:   guardHash,
				LastRowID:   highestRowID,
			}, highestRowID != minEmitSeq, err
		}
		var event sessionEvent
		if json.Unmarshal(scanner.Bytes(), &event) != nil || event.Type == "" {
			continue
		}
		switch event.Type {
		case contracts.DeepseekHarnessEventRequestContext:
			var reqCtx struct {
				Provider string `json:"provider"`
				Model    string `json:"model"`
			}
			if json.Unmarshal(event.Data, &reqCtx) == nil {
				if p := strings.TrimSpace(reqCtx.Provider); p != "" {
					activeProvider = p
				}
				if m := strings.TrimSpace(reqCtx.Model); m != "" {
					activeModel = m
				}
			}
		case "subagent/descriptor":
			var desc struct {
				Label string `json:"label"`
				Name  string `json:"name"`
				Mode  string `json:"mode"`
			}
			if json.Unmarshal(event.Data, &desc) == nil {
				subagentRole = cmp.Or(strings.TrimSpace(desc.Label), strings.TrimSpace(desc.Name), strings.TrimSpace(desc.Mode), subagentRole)
			}
		case contracts.DeepseekHarnessEventAssistantMessage:
			if event.Seq == nil || *event.Seq < 0 || *event.Seq < minEmitSeq {
				continue
			}
			var data assistantMessageEventData
			if json.Unmarshal(event.Data, &data) != nil {
				continue
			}
			usage := data.Usage
			if usage == nil {
				usage = data.Message.Usage
			}
			if usage == nil {
				continue
			}
			uncachedInput, cacheRead, cacheWrite, nonReasoningOutput, reasoning := usage.buckets()
			if uncachedInput+cacheRead+cacheWrite+nonReasoningOutput+reasoning <= 0 {
				continue
			}
			model := cmp.Or(strings.TrimSpace(data.Model), strings.TrimSpace(data.Message.Model), activeModel)
			provider := cmp.Or(strings.TrimSpace(data.Provider), activeProvider)
			occurredAt := fallbackTime
			if event.Time > 0 {
				occurredAt = time.UnixMilli(event.Time).UTC()
			}
			rec := agent.UsageRecord{
				DedupKey:                 dshDedupKey(header.ID, *event.Seq),
				AgentSessionID:           header.ID,
				ParentSessionID:          strings.TrimSpace(header.Parent),
				SubagentRole:             subagentRole,
				ModelID:                  model,
				ServingModelID:           formatDSHServingModel(provider, model),
				WorkingDir:               strings.TrimSpace(header.CWD),
				OccurredAt:               occurredAt,
				UncachedInputTokens:      uncachedInput,
				CacheReadTokens:          cacheRead,
				CacheWriteTokens:         cacheWrite,
				NonReasoningOutputTokens: nonReasoningOutput,
				ReasoningTokens:          reasoning,
				CostSource:               leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
			}
			if err := emit(rec); err != nil {
				return agent.UsageScanCursor{
					SourcePath:  fullPath,
					ByteOffset:  size,
					FileMtimeNS: mtimeNS,
					GuardHash:   guardHash,
					LastRowID:   highestRowID,
				}, highestRowID != minEmitSeq, dshScanEmitError{err: err}
			}
			if next := *event.Seq + 1; next > highestRowID {
				highestRowID = next
			}
		}
	}

	return agent.UsageScanCursor{
		SourcePath:  fullPath,
		ByteOffset:  size,
		FileMtimeNS: mtimeNS,
		GuardHash:   guardHash,
		LastRowID:   highestRowID,
	}, true, scanner.Err()
}

type dshScanEmitError struct {
	err error
}

func (e dshScanEmitError) Error() string { return e.err.Error() }
func (e dshScanEmitError) Unwrap() error { return e.err }
