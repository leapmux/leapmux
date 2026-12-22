package qoder

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var _ agent.LiveQuotaRefresher = (*Agent)(nil)

// usageInfoTimeout limits a daemon.get_usage_info request. Qoder reads the account
// quota service, or a cached reply of the last 15 seconds.
const usageInfoTimeout = 30 * time.Second

// qoderControlSubtypeAccountInfo queries Qoder's daemon for authenticated
// account metadata (userId, organizationName, subscriptionType).
const qoderControlSubtypeAccountInfo = "daemon.account_info"

// The account quotas of a daemon.get_usage_info reply, by Qoder's own names. Each
// becomes one rate-limit window of that name.
const (
	qoderQuotaUser      = "user_quota"
	qoderQuotaAddOn     = "add_on_quota"
	qoderQuotaOrg       = "org_resource_package"
	qoderQuotaDedicated = "dedicated_resource_package"
	qoderQuotaAccount   = "account"
)

// qoderUsageReply is the part of a daemon.get_usage_info reply that LeapMux reads.
// Qoder reports `usage` as null when the quota service does not answer.
type qoderUsageReply struct {
	Usage *qoderQuotaUsage `json:"usage"`
}

// qoderQuotaUsage is Qoder's normalized account quota. Each percentage is a
// percent, from 0 upward.
//
// The reply also states `expiresAt`. LeapMux shows no reset time in the chat
// rate-limit bar from it: Qoder 1.1.78 gives it no meaning of its own, its
// `/usage` view shows the plan's end date instead, and the field can hold the
// end of the current credits rather than a reset. Dedicated resource packages
// stay out of chat rate-limit windows (their time is an expiry, and each applies
// to some models only) while being persisted into Usage quota snapshots.
type qoderQuotaUsage struct {
	UserID                    string                  `json:"userId"`
	UserType                  string                  `json:"userType"`
	OrganizationName          string                  `json:"organizationName"`
	SubscriptionType          string                  `json:"subscriptionType"`
	ExpiresAt                 *int64                  `json:"expiresAt"`
	IsQuotaExceeded           bool                    `json:"isQuotaExceeded"`
	UserQuota                 *qoderQuota             `json:"userQuota"`
	AddOnQuota                *qoderQuota             `json:"addOnQuota"`
	OrgResourcePackage        *qoderQuota             `json:"orgResourcePackage"`
	DedicatedResourcePackages []qoderDedicatedPackage `json:"dedicatedResourcePackages"`
}

type qoderQuota struct {
	Total      *float64 `json:"total"`
	Cap        *float64 `json:"cap"`
	Used       *float64 `json:"used"`
	Remaining  *float64 `json:"remaining"`
	Percentage *float64 `json:"percentage"`
	Unit       string   `json:"unit"`
	Available  *bool    `json:"available"`
	ExpiresAt  *int64   `json:"expiresAt"`
}

type qoderDedicatedPackage struct {
	ID          string   `json:"id"`
	PackageID   string   `json:"packageId"`
	Name        string   `json:"name"`
	PackageName string   `json:"packageName"`
	Model       string   `json:"model"`
	ModelName   string   `json:"modelName"`
	Total       *float64 `json:"total"`
	Cap         *float64 `json:"cap"`
	Used        *float64 `json:"used"`
	Remaining   *float64 `json:"remaining"`
	Percentage  *float64 `json:"percentage"`
	Unit        string   `json:"unit"`
	ExpiresAt   *int64   `json:"expiresAt"`
}

type qoderAccountInfoFields struct {
	UserIDSnake           string `json:"user_id"`
	UserIDCamel           string `json:"userId"`
	UserName              string `json:"userName"`
	Username              string `json:"username"`
	Name                  string `json:"name"`
	Email                 string `json:"email"`
	OrganizationNameCamel string `json:"organizationName"`
	OrganizationNameSnake string `json:"organization_name"`
	OrgName               string `json:"orgName"`
	SubscriptionTypeCamel string `json:"subscriptionType"`
	SubscriptionTypeSnake string `json:"subscription_type"`
	PlanType              string `json:"planType"`
	UserType              string `json:"userType"`
	AuthMode              string `json:"authMode"`
}

type qoderAccountInfoReply struct {
	qoderAccountInfoFields
	Account *qoderAccountInfoFields `json:"account"`
	User    *qoderAccountInfoFields `json:"user"`
}

func (r *qoderAccountInfoReply) fields() qoderAccountInfoFields {
	if r == nil {
		return qoderAccountInfoFields{}
	}
	f := r.qoderAccountInfoFields
	for _, nested := range []*qoderAccountInfoFields{r.Account, r.User} {
		if nested == nil {
			continue
		}
		f.UserIDCamel = cmp.Or(f.UserIDCamel, nested.UserIDCamel)
		f.UserIDSnake = cmp.Or(f.UserIDSnake, nested.UserIDSnake)
		f.UserName = cmp.Or(f.UserName, nested.UserName)
		f.Username = cmp.Or(f.Username, nested.Username)
		f.Name = cmp.Or(f.Name, nested.Name)
		f.Email = cmp.Or(f.Email, nested.Email)
		f.OrganizationNameCamel = cmp.Or(f.OrganizationNameCamel, nested.OrganizationNameCamel)
		f.OrganizationNameSnake = cmp.Or(f.OrganizationNameSnake, nested.OrganizationNameSnake)
		f.OrgName = cmp.Or(f.OrgName, nested.OrgName)
		f.SubscriptionTypeCamel = cmp.Or(f.SubscriptionTypeCamel, nested.SubscriptionTypeCamel)
		f.SubscriptionTypeSnake = cmp.Or(f.SubscriptionTypeSnake, nested.SubscriptionTypeSnake)
		f.PlanType = cmp.Or(f.PlanType, nested.PlanType)
		f.UserType = cmp.Or(f.UserType, nested.UserType)
		f.AuthMode = cmp.Or(f.AuthMode, nested.AuthMode)
	}
	return f
}

// qoderRateLimitValues converts the account quota into rate-limit windows.
func qoderRateLimitValues(usage *qoderQuotaUsage) map[string]any {
	values := map[string]any{}
	for _, quota := range []struct {
		name  string
		quota *qoderQuota
	}{
		{qoderQuotaUser, usage.UserQuota},
		{qoderQuotaAddOn, usage.AddOnQuota},
		{qoderQuotaOrg, usage.OrgResourcePackage},
	} {
		if info := qoderQuotaWindow(quota.name, quota.quota); info != nil {
			values[quota.name] = info
		}
	}
	if usage.IsQuotaExceeded {
		values[qoderQuotaAccount] = map[string]any{
			contracts.RateLimitFieldRateLimitType: qoderQuotaAccount,
			contracts.RateLimitFieldStatus:        contracts.RateLimitStatusExceeded,
		}
	}
	return values
}

// qoderQuotaWindow is one window, or nil for an absent quota or a percentage
// that is not a number from 0 upward. Use above 100 percent is overage, so it
// keeps its value and reads as exceeded.
func qoderQuotaWindow(name string, quota *qoderQuota) map[string]any {
	if quota == nil || quota.Percentage == nil {
		return nil
	}
	percent := *quota.Percentage
	if math.IsNaN(percent) || math.IsInf(percent, 0) || percent < 0 {
		return nil
	}
	utilization := percent / 100
	return map[string]any{
		contracts.RateLimitFieldRateLimitType: name,
		contracts.RateLimitFieldUtilization:   utilization,
		contracts.RateLimitFieldStatus:        providerkit.RateLimitStatusForUtilization(utilization),
	}
}

func qoderQuotaObservations(usage *qoderQuotaUsage, observedAt time.Time) []agent.UsageQuotaObservation {
	if usage == nil {
		return nil
	}
	obs := make([]agent.UsageQuotaObservation, 0, 4+len(usage.DedicatedResourcePackages))
	for _, entry := range []struct {
		bucketKey string
		label     string
		quota     *qoderQuota
	}{
		{qoderQuotaUser, "User Quota", usage.UserQuota},
		{qoderQuotaAddOn, "Add-on Quota", usage.AddOnQuota},
		{qoderQuotaOrg, "Org Resource Package", usage.OrgResourcePackage},
	} {
		if item, ok := qoderCreditObservation(entry.bucketKey, entry.bucketKey, entry.label, entry.quota, observedAt); ok {
			obs = append(obs, item)
		}
	}
	for i, pkg := range usage.DedicatedResourcePackages {
		keyPart := cmp.Or(strings.TrimSpace(pkg.ID), strings.TrimSpace(pkg.PackageID), strings.TrimSpace(pkg.Name), strings.TrimSpace(pkg.PackageName), strings.TrimSpace(pkg.Model), strings.TrimSpace(pkg.ModelName))
		if keyPart == "" {
			keyPart = strconv.Itoa(i)
		}
		labelName := cmp.Or(strings.TrimSpace(pkg.Name), strings.TrimSpace(pkg.PackageName), strings.TrimSpace(pkg.Model), strings.TrimSpace(pkg.ModelName), keyPart)
		quota := &qoderQuota{
			Total:      pkg.Total,
			Cap:        pkg.Cap,
			Used:       pkg.Used,
			Remaining:  pkg.Remaining,
			Percentage: pkg.Percentage,
			Unit:       pkg.Unit,
			ExpiresAt:  pkg.ExpiresAt,
		}
		if item, ok := qoderCreditObservation(qoderQuotaDedicated+":"+keyPart, qoderQuotaDedicated, "Dedicated: "+labelName, quota, observedAt); ok {
			obs = append(obs, item)
		}
	}
	if len(obs) == 0 && usage.IsQuotaExceeded {
		obs = append(obs, agent.UsageQuotaObservation{
			BucketKey:        qoderQuotaAccount,
			PrimitiveKind:    leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
			Label:            "Account Quota",
			RateLimitType:    qoderQuotaAccount,
			AmountCurrency:   qoderCreditsUnit,
			Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED,
			SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
			ObservedAt:       observedAt,
		})
	}
	return obs
}

func qoderCreditObservation(bucketKey, rateLimitType, label string, quota *qoderQuota, observedAt time.Time) (agent.UsageQuotaObservation, bool) {
	if quota == nil {
		return agent.UsageQuotaObservation{}, false
	}
	var used float64
	hasUsed := false
	if quota.Used != nil && isValidNonNegativeFloat(*quota.Used) {
		used = *quota.Used
		hasUsed = true
	}

	var limit float64
	hasLimit := false
	for _, ptr := range []*float64{quota.Total, quota.Cap} {
		if ptr != nil && isValidNonNegativeFloat(*ptr) {
			limit = *ptr
			hasLimit = true
			break
		}
	}
	if !hasLimit && quota.Remaining != nil && isValidNonNegativeFloat(*quota.Remaining) {
		limit = used + *quota.Remaining
		hasLimit = true
	}
	if !hasUsed && hasLimit && quota.Remaining != nil && isValidNonNegativeFloat(*quota.Remaining) {
		used = max(0, limit-*quota.Remaining)
		hasUsed = true
	}

	var utilPtr *float64
	if quota.Percentage != nil && isValidNonNegativeFloat(*quota.Percentage) {
		u := *quota.Percentage / 100
		utilPtr = &u
	} else if hasLimit && limit > 0 && hasUsed {
		u := used / limit
		utilPtr = &u
	}

	if utilPtr == nil && !hasLimit && !hasUsed {
		return agent.UsageQuotaObservation{}, false
	}

	currency := strings.TrimSpace(quota.Unit)
	if currency == "" || strings.EqualFold(currency, "credits") {
		currency = qoderCreditsUnit
	}

	status := leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNKNOWN
	if utilPtr != nil {
		status = qoderUsageQuotaStatus(*utilPtr)
	} else if hasLimit {
		status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED
	}

	var resetsAt *time.Time
	if quota.ExpiresAt != nil && *quota.ExpiresAt > 0 {
		if t, ok := providerkit.UnixIntToTime(*quota.ExpiresAt); ok {
			resetsAt = &t
		}
	}

	return agent.UsageQuotaObservation{
		BucketKey:         bucketKey,
		PrimitiveKind:     leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
		Label:             label,
		RateLimitType:     rateLimitType,
		Utilization:       utilPtr,
		AmountUsedMicros:  floatToMicros(used),
		AmountLimitMicros: floatToMicros(limit),
		AmountCurrency:    currency,
		Status:            status,
		ResetsAt:          resetsAt,
		SourceProvenance:  leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
		ObservedAt:        observedAt,
	}, true
}

func qoderUsageQuotaStatus(utilization float64) leapmuxv1.UsageQuotaStatus {
	return providerkit.UsageQuotaStatusForUtilization(utilization)
}

func qoderBuildAccountInfo(usage *qoderQuotaUsage, acctReply *qoderAccountInfoReply) *agent.UsageAccountInfo {
	f := acctReply.fields()
	var usageUserID, usageOrg, usageSub, usageUserType string
	if usage != nil {
		usageUserID = strings.TrimSpace(usage.UserID)
		usageOrg = strings.TrimSpace(usage.OrganizationName)
		usageSub = strings.TrimSpace(usage.SubscriptionType)
		usageUserType = strings.TrimSpace(usage.UserType)
	}
	userID := cmp.Or(strings.TrimSpace(f.UserIDCamel), strings.TrimSpace(f.UserIDSnake), usageUserID)
	email := strings.TrimSpace(f.Email)
	identityKey := ""
	switch {
	case userID != "":
		identityKey = "qoder:" + userID
	case email != "":
		identityKey = "qoder:email:" + providerkit.HashEmailForIdentity(email)
	default:
		return nil
	}
	redactedEmail := providerkit.RedactEmail(email)
	displayLabel := cmp.Or(strings.TrimSpace(f.UserName), strings.TrimSpace(f.Username), strings.TrimSpace(f.Name), redactedEmail, userID)
	orgName := cmp.Or(strings.TrimSpace(f.OrganizationNameCamel), strings.TrimSpace(f.OrganizationNameSnake), strings.TrimSpace(f.OrgName), usageOrg)
	planTier := cmp.Or(strings.TrimSpace(f.SubscriptionTypeCamel), strings.TrimSpace(f.SubscriptionTypeSnake), strings.TrimSpace(f.PlanType), usageSub, strings.TrimSpace(f.UserType), usageUserType)
	authMode := strings.TrimSpace(f.AuthMode)
	return &agent.UsageAccountInfo{
		IdentityKey:   identityKey,
		DisplayLabel:  displayLabel,
		EmailRedacted: redactedEmail,
		PlanTier:      planTier,
		AuthMode:      authMode,
		OrgName:       orgName,
	}
}

// requestUsageRefresh asks the refresh loop for the account quota. It never
// waits: a request while another one waits joins it. An agent without a
// running process has no loop, and the request does nothing.
func (a *Agent) requestUsageRefresh() {
	if a.usageRefresh == nil {
		return
	}
	select {
	case a.usageRefresh <- struct{}{}:
	default:
	}
}

// refreshUsageLoop sends one daemon.get_usage_info at a time until the process ends.
func (a *Agent) refreshUsageLoop() {
	for {
		select {
		case <-a.usageRefresh:
			a.refreshUsage()
		case <-a.ProcessDone():
			return
		case <-a.Context().Done():
			return
		}
	}
}

// refreshUsage reads the account quota and publishes its windows. A refused
// request, a reply without a quota, or a malformed reply publishes nothing, so
// the last state stays.
func (a *Agent) refreshUsage() {
	reply, err := a.fetchUsageInfo(usageInfoTimeout)
	if err != nil {
		slog.Debug("qoder could not read the account quota", "agent_id", a.AgentID(), "error", err)
		return
	}
	if reply.Usage == nil {
		return
	}
	providerkit.ReplaceRateLimits(a.sink, qoderRateLimitValues(reply.Usage))

	var identityKey string
	if acct := qoderBuildAccountInfo(reply.Usage, nil); acct != nil {
		identityKey = acct.IdentityKey
		a.mu.Lock()
		a.accountIdentityKey = identityKey
		a.mu.Unlock()
		a.sink.RecordUsageAccount(*acct)
	}
	if obs := qoderQuotaObservations(reply.Usage, a.Clock().Now().UTC()); len(obs) > 0 {
		for i := range obs {
			obs[i].CompleteSnapshot = true
		}
		a.sink.RecordUsageQuota(identityKey, obs)
	}
}

// RefreshUsageQuota implements agent.LiveQuotaRefresher by querying both
// daemon.get_usage_info and daemon.account_info over the active SDK control channel.
func (a *Agent) RefreshUsageQuota(ctx context.Context) (agent.UsageQuotaPollResult, error) {
	if err := ctx.Err(); err != nil {
		return agent.UsageQuotaPollResult{}, err
	}
	timeout := usageInfoTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining < timeout {
			timeout = remaining
		}
	}

	var (
		usageReply qoderUsageReply
		usageErr   error
		acctReply  qoderAccountInfoReply
		acctErr    error
		wg         sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		usageReply, usageErr = a.fetchUsageInfo(timeout)
	}()
	go func() {
		defer wg.Done()
		acctReply, acctErr = a.fetchAccountInfo(timeout)
	}()
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return agent.UsageQuotaPollResult{}, err
	}
	if usageErr != nil && acctErr != nil {
		return agent.UsageQuotaPollResult{}, usageErr
	}

	var usage *qoderQuotaUsage
	if usageErr == nil {
		usage = usageReply.Usage
	}
	var acctInfo *agent.UsageAccountInfo
	if acctErr == nil {
		acctInfo = qoderBuildAccountInfo(usage, &acctReply)
	} else {
		acctInfo = qoderBuildAccountInfo(usage, nil)
	}
	if acctInfo != nil {
		a.mu.Lock()
		a.accountIdentityKey = acctInfo.IdentityKey
		a.mu.Unlock()
	}

	var snapshots []agent.UsageQuotaObservation
	if usage != nil {
		snapshots = qoderQuotaObservations(usage, a.Clock().Now().UTC())
		if a.sink != nil {
			providerkit.ReplaceRateLimits(a.sink, qoderRateLimitValues(usage))
		}
	}
	return agent.UsageQuotaPollResult{
		Account:   acctInfo,
		Snapshots: snapshots,
	}, nil
}

func (a *Agent) fetchUsageInfo(timeout time.Duration) (qoderUsageReply, error) {
	body, err := json.Marshal(map[string]any{"subtype": contracts.QoderControlRequestSubtypeGetUsageInfo})
	if err != nil {
		return qoderUsageReply{}, err
	}
	result, err := a.sendControlAndWait(string(body), timeout)
	if err != nil {
		return qoderUsageReply{}, err
	}
	var reply qoderUsageReply
	if err := json.Unmarshal(result.RawResponse, &reply); err != nil {
		return qoderUsageReply{}, fmt.Errorf("qoder: unreadable account quota: %w", err)
	}
	return reply, nil
}

func (a *Agent) fetchAccountInfo(timeout time.Duration) (qoderAccountInfoReply, error) {
	body, err := json.Marshal(map[string]any{"subtype": qoderControlSubtypeAccountInfo})
	if err != nil {
		return qoderAccountInfoReply{}, err
	}
	result, err := a.sendControlAndWait(string(body), timeout)
	if err != nil {
		return qoderAccountInfoReply{}, err
	}
	var reply qoderAccountInfoReply
	if err := json.Unmarshal(result.RawResponse, &reply); err != nil {
		return qoderAccountInfoReply{}, fmt.Errorf("qoder: unreadable account info: %w", err)
	}
	return reply, nil
}
