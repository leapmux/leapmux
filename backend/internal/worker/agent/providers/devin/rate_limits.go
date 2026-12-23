package devin

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Devin sends no quota to an ACP client. Its CLI stores the state of the account when a
// process starts, in `<cache>/devin/cli/user_status.<hash>.bin`, and it never updates the
// file while the process runs. LeapMux reads the file once after the session opens and
// tags its quota observations as DISK_CACHE so the UI shows startup staleness accurately.
//
// The file also holds the name and the email address of the account. This code never
// stores, logs, or forwards raw email or name values: email is immediately converted into
// a SHA-256 identity hash and a redacted display form, and name is ignored completely.
// Errors about the file state no content of it.

// devinUserStatusPattern matches the account state of each account.
const devinUserStatusPattern = "user_status.*.bin"

// devinUserStatusReadLimit is the longest account state that LeapMux reads.
const devinUserStatusReadLimit = 1 << 20

// The fields of `exa.codeium_common_pb.UserStatus`, `PlanStatus`, `PlanInfo`, and
// `DevinPlanInfo` that hold non-secret quota and plan metadata, from the message types
// that Devin Desktop 3.17.20+ ships.
const (
	devinUserStatusTeamID     protowire.Number = 2
	devinUserStatusEmail      protowire.Number = 7
	devinUserStatusPlanStatus protowire.Number = 13
	devinUserStatusOrgID      protowire.Number = 24

	devinPlanInfoField          protowire.Number = 1
	devinPlanAvailablePrompt    protowire.Number = 4
	devinPlanAvailableFlow      protowire.Number = 5
	devinPlanUsedPrompt         protowire.Number = 6
	devinPlanUsedFlow           protowire.Number = 7
	devinPlanAvailableFlex      protowire.Number = 8
	devinPlanUsedFlex           protowire.Number = 9
	devinPlanOverageEnabled     protowire.Number = 10
	devinPlanDailyRemaining     protowire.Number = 14
	devinPlanWeeklyRemaining    protowire.Number = 15
	devinPlanDailyResetUnix     protowire.Number = 17
	devinPlanWeeklyResetUnix    protowire.Number = 18
	devinPlanDevinPlanInfoField protowire.Number = 19

	devinPlanInfoPlanName      protowire.Number = 2
	devinPlanInfoMonthlyPrompt protowire.Number = 11
	devinPlanInfoMonthlyFlow   protowire.Number = 12
	devinPlanInfoMonthlyFlex   protowire.Number = 13

	devinDevinPlanName       protowire.Number = 1
	devinDevinPlanOrgID      protowire.Number = 2
	devinDevinPlanTeamID     protowire.Number = 3
	devinDevinPlanACUUsed    protowire.Number = 4
	devinDevinPlanACULimit   protowire.Number = 5
	devinDevinPlanUSDUsed    protowire.Number = 6
	devinDevinPlanUSDLimit   protowire.Number = 7
	devinDevinPlanOverage    protowire.Number = 8
	devinDevinPlanCycleReset protowire.Number = 9
)

// devinQuotaDaily is the type of the daily window. The browser knows no standard word for
// it, and it shows the label.
const devinQuotaDaily = "daily"

// devinQuotaTimeLayout is the time of the value in the label of a window.
const devinQuotaTimeLayout = "2006-01-02 15:04 UTC"

// devinQuota is the non-secret quota and account metadata of one cached Devin account state.
type devinQuota struct {
	fetchedAt                       time.Time
	dailyRemaining, weeklyRemaining int64
	dailyReset, weeklyReset         int64

	identityDigest string
	emailHash      string
	emailRedacted  string
	orgID          string
	teamID         string
	planTier       string

	availablePromptCredits int64
	usedPromptCredits      int64
	monthlyPromptCredits   int64
	availableFlowCredits   int64
	usedFlowCredits        int64
	monthlyFlowCredits     int64
	availableFlexCredits   int64
	usedFlexCredits        int64
	monthlyFlexCredits     int64

	acuUsedMicros  int64
	acuLimitMicros int64
	usdUsedMicros  int64
	usdLimitMicros int64
	isUsingOverage bool
	cycleResetUnix int64
}

// devinCacheDir returns the cache directory of the CLI, or "" when it is unknown.
func devinCacheDir(q agent.StoredSessionQuery) string {
	if dir := q.Env("XDG_CACHE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "devin", "cli")
	}
	if home := q.Home(); home != "" {
		return filepath.Join(home, ".cache", "devin", "cli")
	}
	return ""
}

// readDevinQuota returns the newest quota in the cache directory. found is false when no
// readable file states one.
func readDevinQuota(cacheDir string) (newest devinQuota, found bool) {
	if cacheDir == "" {
		return devinQuota{}, false
	}
	paths, err := filepath.Glob(filepath.Join(cacheDir, devinUserStatusPattern))
	if err != nil {
		return devinQuota{}, false
	}
	for _, path := range paths {
		quota, err := readDevinQuotaFile(path)
		if err != nil {
			slog.Debug("devin account state not readable", "error", err)
			continue
		}
		if !found || quota.fetchedAt.After(newest.fetchedAt) {
			newest, found = quota, true
		}
	}
	return newest, found
}

func readDevinQuotaFile(path string) (devinQuota, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return devinQuota{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > devinUserStatusReadLimit {
		return devinQuota{}, errors.New("the account state is no regular file of a plausible size")
	}
	raw, err := regularfile.Read(path, devinUserStatusReadLimit)
	if err != nil {
		return devinQuota{}, err
	}
	return decodeDevinQuota(raw)
}

// decodeDevinQuota decodes the quota and non-secret plan/account fields of one
// account state. Raw email and display name never leave this function.
func decodeDevinQuota(raw []byte) (devinQuota, error) {
	var file struct {
		IdentityDigest string `json:"identity_digest"`
		OrgID          string `json:"org_id"`
		TeamID         string `json:"team_id"`
		FetchedAtSecs  int64  `json:"fetched_at_secs"`
		Payload        string `json:"payload"`
	}
	if json.Unmarshal(raw, &file) != nil {
		return devinQuota{}, errors.New("the account state is no JSON object")
	}
	payload, err := base64.StdEncoding.DecodeString(file.Payload)
	if err != nil {
		return devinQuota{}, errors.New("the account state holds no base64 payload")
	}

	quota := devinQuota{
		fetchedAt:      time.Unix(file.FetchedAtSecs, 0).UTC(),
		identityDigest: strings.TrimSpace(file.IdentityDigest),
		orgID:          strings.TrimSpace(file.OrgID),
		teamID:         strings.TrimSpace(file.TeamID),
	}

	var plan []byte
	msg := payload
	for len(msg) > 0 {
		number, wireType, size := protowire.ConsumeTag(msg)
		if size < 0 {
			return devinQuota{}, errors.New("the account state is malformed")
		}
		msg = msg[size:]
		if wireType == protowire.BytesType {
			value, size := protowire.ConsumeBytes(msg)
			if size < 0 {
				return devinQuota{}, errors.New("the account state is malformed")
			}
			msg = msg[size:]
			switch number {
			case devinUserStatusPlanStatus:
				plan = value
			case devinUserStatusEmail:
				// Immediately hash and redact; never retain or log the raw email.
				rawEmail := strings.TrimSpace(string(value))
				if rawEmail != "" {
					quota.emailHash = providerkit.HashEmailForIdentity(rawEmail)
					quota.emailRedacted = providerkit.RedactEmail(rawEmail)
				}
			case devinUserStatusTeamID:
				if s := safeProtoString(value); s != "" && quota.teamID == "" {
					quota.teamID = s
				}
			case devinUserStatusOrgID:
				if s := safeProtoString(value); s != "" && quota.orgID == "" {
					quota.orgID = s
				}
			default:
			}
			continue
		}
		if size = protowire.ConsumeFieldValue(number, wireType, msg); size < 0 {
			return devinQuota{}, errors.New("the account state is malformed")
		}
		msg = msg[size:]
	}

	if len(plan) == 0 {
		return quota, nil
	}

	varintFields := map[protowire.Number]*int64{
		devinPlanAvailablePrompt: &quota.availablePromptCredits,
		devinPlanAvailableFlow:   &quota.availableFlowCredits,
		devinPlanUsedPrompt:      &quota.usedPromptCredits,
		devinPlanUsedFlow:        &quota.usedFlowCredits,
		devinPlanAvailableFlex:   &quota.availableFlexCredits,
		devinPlanUsedFlex:        &quota.usedFlexCredits,
		devinPlanDailyRemaining:  &quota.dailyRemaining,
		devinPlanWeeklyRemaining: &quota.weeklyRemaining,
		devinPlanDailyResetUnix:  &quota.dailyReset,
		devinPlanWeeklyResetUnix: &quota.weeklyReset,
	}
	for len(plan) > 0 {
		number, wireType, size := protowire.ConsumeTag(plan)
		if size < 0 {
			return devinQuota{}, errors.New("the plan status is malformed")
		}
		plan = plan[size:]
		switch wireType {
		case protowire.VarintType:
			value, size := protowire.ConsumeVarint(plan)
			if size < 0 {
				return devinQuota{}, errors.New("the plan status is malformed")
			}
			plan = plan[size:]
			if number == devinPlanOverageEnabled {
				quota.isUsingOverage = quota.isUsingOverage || value != 0
			} else if field := varintFields[number]; field != nil {
				*field = int64(value)
			}
		case protowire.BytesType:
			value, size := protowire.ConsumeBytes(plan)
			if size < 0 {
				return devinQuota{}, errors.New("the plan status is malformed")
			}
			plan = plan[size:]
			switch number {
			case devinPlanInfoField:
				decodeDevinPlanInfoBytes(value, &quota)
			case devinPlanDevinPlanInfoField:
				decodeDevinNestedPlanInfoBytes(value, &quota)
			default:
			}
		default:
			if size = protowire.ConsumeFieldValue(number, wireType, plan); size < 0 {
				return devinQuota{}, errors.New("the plan status is malformed")
			}
			plan = plan[size:]
		}
	}
	return quota, nil
}

// decodeDevinPlanInfoBytes decodes PlanInfo fields best-effort, leaving quota
// untouched when the nested bytes are not a valid PlanInfo protobuf message.
func decodeDevinPlanInfoBytes(raw []byte, quota *devinQuota) {
	var (
		planName                            string
		monthlyPrompt, monthlyFlow, monFlex int64
	)
	buf := raw
	for len(buf) > 0 {
		number, wireType, size := protowire.ConsumeTag(buf)
		if size < 0 {
			return
		}
		buf = buf[size:]
		switch wireType {
		case protowire.BytesType:
			val, size := protowire.ConsumeBytes(buf)
			if size < 0 {
				return
			}
			buf = buf[size:]
			if number == devinPlanInfoPlanName {
				planName = safeProtoString(val)
			}
		case protowire.VarintType:
			val, size := protowire.ConsumeVarint(buf)
			if size < 0 {
				return
			}
			buf = buf[size:]
			switch number {
			case devinPlanInfoMonthlyPrompt:
				monthlyPrompt = int64(val)
			case devinPlanInfoMonthlyFlow:
				monthlyFlow = int64(val)
			case devinPlanInfoMonthlyFlex:
				monFlex = int64(val)
			default:
			}
		default:
			if size = protowire.ConsumeFieldValue(number, wireType, buf); size < 0 {
				return
			}
			buf = buf[size:]
		}
	}
	if planName != "" && quota.planTier == "" {
		quota.planTier = planName
	}
	if monthlyPrompt > 0 {
		quota.monthlyPromptCredits = monthlyPrompt
	}
	if monthlyFlow > 0 {
		quota.monthlyFlowCredits = monthlyFlow
	}
	if monFlex > 0 {
		quota.monthlyFlexCredits = monFlex
	}
}

// decodeDevinNestedPlanInfoBytes decodes DevinPlanInfo (ACU/USD caps, overage,
// plan tier, org_id, team_id) best-effort.
func decodeDevinNestedPlanInfoBytes(raw []byte, quota *devinQuota) {
	var (
		planTier, orgID, teamID string
		acuUsed, acuLimit       int64
		usdUsed, usdLimit       int64
		overage                 bool
		cycleResetUnix          int64
	)
	buf := raw
	for len(buf) > 0 {
		number, wireType, size := protowire.ConsumeTag(buf)
		if size < 0 {
			return
		}
		buf = buf[size:]
		switch wireType {
		case protowire.BytesType:
			val, size := protowire.ConsumeBytes(buf)
			if size < 0 {
				return
			}
			buf = buf[size:]
			switch number {
			case devinDevinPlanName:
				planTier = safeProtoString(val)
			case devinDevinPlanOrgID:
				orgID = safeProtoString(val)
			case devinDevinPlanTeamID:
				teamID = safeProtoString(val)
			default:
			}
		case protowire.Fixed64Type:
			bits, size := protowire.ConsumeFixed64(buf)
			if size < 0 {
				return
			}
			buf = buf[size:]
			f := math.Float64frombits(bits)
			if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
				continue
			}
			micros := int64(math.Round(f * 1e6))
			switch number {
			case devinDevinPlanACUUsed:
				acuUsed = micros
			case devinDevinPlanACULimit:
				acuLimit = micros
			case devinDevinPlanUSDUsed:
				usdUsed = micros
			case devinDevinPlanUSDLimit:
				usdLimit = micros
			default:
			}
		case protowire.VarintType:
			val, size := protowire.ConsumeVarint(buf)
			if size < 0 {
				return
			}
			buf = buf[size:]
			switch number {
			case devinDevinPlanACUUsed:
				acuUsed = int64(val)
			case devinDevinPlanACULimit:
				acuLimit = int64(val)
			case devinDevinPlanUSDUsed:
				usdUsed = int64(val)
			case devinDevinPlanUSDLimit:
				usdLimit = int64(val)
			case devinDevinPlanOverage:
				overage = val != 0
			case devinDevinPlanCycleReset:
				cycleResetUnix = int64(val)
			default:
			}
		default:
			if size = protowire.ConsumeFieldValue(number, wireType, buf); size < 0 {
				return
			}
			buf = buf[size:]
		}
	}
	if planTier != "" {
		quota.planTier = planTier
	}
	if orgID != "" {
		quota.orgID = orgID
	}
	if teamID != "" {
		quota.teamID = teamID
	}
	if acuUsed > 0 {
		quota.acuUsedMicros = acuUsed
	}
	if acuLimit > 0 {
		quota.acuLimitMicros = acuLimit
	}
	if usdUsed > 0 {
		quota.usdUsedMicros = usdUsed
	}
	if usdLimit > 0 {
		quota.usdLimitMicros = usdLimit
	}
	if overage {
		quota.isUsingOverage = true
	}
	if cycleResetUnix > 0 {
		quota.cycleResetUnix = cycleResetUnix
	}
}

func safeProtoString(raw []byte) string {
	if !utf8.Valid(raw) {
		return ""
	}
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return ""
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return ""
		}
	}
	return s
}

// values returns the quota windows in the form that the browser shows. A window without
// a reset time is a window that the plan does not have: the encoding omits a remaining
// share of zero, so the share alone cannot tell an empty window from no window.
func (quota devinQuota) values() map[string]any {
	values := map[string]any{}
	add := func(kind, label string, remaining, reset int64) {
		if reset <= 0 || remaining < 0 || remaining > 100 {
			return
		}
		utilization := float64(100-remaining) / 100
		values[kind] = map[string]any{
			contracts.RateLimitFieldRateLimitType: kind,
			contracts.RateLimitFieldLabel:         fmt.Sprintf("%s quota at %s", label, quota.fetchedAt.Format(devinQuotaTimeLayout)),
			contracts.RateLimitFieldUtilization:   utilization,
			contracts.RateLimitFieldStatus:        providerkit.RateLimitStatusForUtilization(utilization),
			contracts.RateLimitFieldResetsAt:      reset,
		}
	}
	add(devinQuotaDaily, "Daily", quota.dailyRemaining, quota.dailyReset)
	add(contracts.RateLimitTypeSevenDay, "Weekly", quota.weeklyRemaining, quota.weeklyReset)
	return values
}

// accountInfo returns canonical non-secret account metadata derived from
// user_status.<hash>.bin, or nil when no account identity is present.
func (quota devinQuota) accountInfo() *agent.UsageAccountInfo {
	var identityKey string
	switch {
	case quota.orgID != "" && quota.teamID != "":
		identityKey = "devin:org:" + quota.orgID + ":team:" + quota.teamID
	case quota.orgID != "":
		identityKey = "devin:org:" + quota.orgID
	case quota.identityDigest != "":
		identityKey = "devin:" + quota.identityDigest
	case quota.emailHash != "":
		identityKey = "devin:" + quota.emailHash
	case quota.teamID != "":
		identityKey = "devin:team:" + quota.teamID
	case quota.planTier != "":
		identityKey = "devin:default"
	default:
		return nil
	}
	orgLabel := cmp.Or(quota.orgID, quota.teamID)
	display := cmp.Or(quota.emailRedacted, quota.planTier, orgLabel, "Devin")
	return &agent.UsageAccountInfo{
		IdentityKey:   identityKey,
		DisplayLabel:  display,
		EmailRedacted: quota.emailRedacted,
		PlanTier:      quota.planTier,
		OrgName:       orgLabel,
	}
}

// usageObservations converts cached quota windows, ACU/USD caps, and credit
// balances into UsageQuotaObservation entries tagged as DISK_CACHE.
func (quota devinQuota) usageObservations() []agent.UsageQuotaObservation {
	var out []agent.UsageQuotaObservation
	observedAt := quota.fetchedAt
	provenance := leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_DISK_CACHE

	addWindow := func(bucketKey, rateType, label string, remaining, reset, durationSecs int64) {
		if reset <= 0 || remaining < 0 || remaining > 100 {
			return
		}
		util := float64(100-remaining) / 100
		resetsAt := time.Unix(reset, 0).UTC()
		out = append(out, agent.UsageQuotaObservation{
			BucketKey:          bucketKey,
			PrimitiveKind:      leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
			Label:              label,
			RateLimitType:      rateType,
			Utilization:        &util,
			Status:             devinQuotaStatusForUtilization(util),
			ResetsAt:           &resetsAt,
			IsUsingOverage:     quota.isUsingOverage,
			SourceProvenance:   provenance,
			WindowDurationSecs: durationSecs,
			ObservedAt:         observedAt,
		})
	}
	addWindow(devinQuotaDaily, devinQuotaDaily, "Daily Quota", quota.dailyRemaining, quota.dailyReset, int64((24 * time.Hour).Seconds()))
	addWindow(contracts.RateLimitTypeSevenDay, contracts.RateLimitTypeSevenDay, "Weekly Quota", quota.weeklyRemaining, quota.weeklyReset, int64((7 * 24 * time.Hour).Seconds()))

	var cycleReset *time.Time
	if quota.cycleResetUnix > 0 {
		t := time.Unix(quota.cycleResetUnix, 0).UTC()
		cycleReset = &t
	}

	if quota.acuUsedMicros > 0 || quota.acuLimitMicros > 0 {
		obs := agent.UsageQuotaObservation{
			BucketKey:         "acu",
			PrimitiveKind:     leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
			Label:             "ACU Credits",
			AmountUsedMicros:  max(0, quota.acuUsedMicros),
			AmountLimitMicros: max(0, quota.acuLimitMicros),
			AmountCurrency:    "ACU",
			ResetsAt:          cycleReset,
			IsUsingOverage:    quota.isUsingOverage,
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
		out = append(out, obs)
	}

	if quota.usdUsedMicros > 0 || quota.usdLimitMicros > 0 {
		obs := agent.UsageQuotaObservation{
			BucketKey:         "usd_credits",
			PrimitiveKind:     leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
			Label:             "USD Credits",
			AmountUsedMicros:  max(0, quota.usdUsedMicros),
			AmountLimitMicros: max(0, quota.usdLimitMicros),
			AmountCurrency:    "USD",
			ResetsAt:          cycleReset,
			IsUsingOverage:    quota.isUsingOverage,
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
		out = append(out, obs)
	}

	addCredits := func(bucketKey, label string, used, available, monthly int64) {
		limit := monthly
		if limit <= 0 && (used > 0 || available > 0) {
			limit = max(0, used) + max(0, available)
		}
		if used <= 0 && limit <= 0 {
			return
		}
		obs := agent.UsageQuotaObservation{
			BucketKey:         bucketKey,
			PrimitiveKind:     leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
			Label:             label,
			AmountUsedMicros:  max(0, used) * 1e6,
			AmountLimitMicros: max(0, limit) * 1e6,
			AmountCurrency:    "credits",
			ResetsAt:          cycleReset,
			IsUsingOverage:    quota.isUsingOverage,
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
		out = append(out, obs)
	}
	addCredits("prompt_credits", "Prompt Credits", quota.usedPromptCredits, quota.availablePromptCredits, quota.monthlyPromptCredits)
	addCredits("flow_credits", "Flow Credits", quota.usedFlowCredits, quota.availableFlowCredits, quota.monthlyFlowCredits)
	addCredits("flex_credits", "Flex Credits", quota.usedFlexCredits, quota.availableFlexCredits, quota.monthlyFlexCredits)

	return out
}

func devinQuotaStatusForUtilization(util float64) leapmuxv1.UsageQuotaStatus {
	return providerkit.UsageQuotaStatusForUtilization(util)
}

// reportQuota publishes the quota that the CLI stored when this process started.
func (a *Agent) reportQuota() {
	quota, found := readDevinQuota(devinCacheDir(a.storeQuery()))
	if !found {
		return
	}
	values := quota.values()
	if len(values) > 0 {
		providerkit.ReplaceRateLimits(a.Sink(), values)
	}
	acct := quota.accountInfo()
	var identityKey string
	if acct != nil {
		identityKey = acct.IdentityKey
		a.Sink().RecordUsageAccount(*acct)
	}
	if observations := quota.usageObservations(); len(observations) > 0 {
		a.Sink().RecordUsageQuota(identityKey, observations)
	}
}
