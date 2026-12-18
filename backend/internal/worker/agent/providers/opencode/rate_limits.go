package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// openCodeUsageLimitsRoute reports the OpenCode Go allowance and the Console
// budgets of the OpenCode Console workspace that the location is signed in to
// (packages/protocol/src/groups/usage.ts of OpenCode 2.5.1). It is
// experimental. Its data is null without a Console sign-in, and it states no
// Go allowance for a workspace without a Go plan. OpenCode keeps no copy: each
// read asks the Console, and waits up to 15 seconds for it.
const openCodeUsageLimitsRoute = "/api/experimental/usage/limits"

// openCodeUsageReadTimeout limits one read of the route.
const openCodeUsageReadTimeout = 30 * time.Second

// openCodeGoPlan keys the windows of the OpenCode Go allowance.
const openCodeGoPlan = "opencode-go"

// openCodeBudgetKey keys the monthly budgets of the Console workspace, and
// openCodeBudgetType is the type of their windows. Each budget states its own
// label, so the browser draws no heading from the type.
const (
	openCodeBudgetKey  = "opencode-budget"
	openCodeBudgetType = "monthly_budget"
)

// openCodeBudgetCurrency is the currency of a budget: the Console states every
// amount in US dollars (Money.USD in packages/schema/src/money.ts).
const openCodeBudgetCurrency = "USD"

// openCodeBudgetListedNames limits the names that the label of a budget lists.
const openCodeBudgetListedNames = 3

// openCodeUsageMeter is one window of the Go allowance
// (packages/schema/src/usage-limits.ts).
type openCodeUsageMeter struct {
	// Percent is the used share of the window, from 0 to 100.
	Percent *float64 `json:"percent"`
	// Limited means that Go refuses requests until the window resets.
	Limited bool `json:"limited"`
	// ResetsAt is in milliseconds since the Unix epoch.
	ResetsAt *float64 `json:"resetsAt"`
}

// openCodeUsageBudget is one monthly spend limit that the Console workspace
// sets on the member (Budget in packages/schema/src/usage-limits.ts).
type openCodeUsageBudget struct {
	ID string `json:"id"`
	// Limit and Spent are dollars. Spent is the member's spend this month, the
	// pooled spend of a combined budget, or the most on one model of a budget
	// per model.
	Limit *float64 `json:"limit"`
	Spent *float64 `json:"spent"`
	// Scope is `each` or `combined`, Per is `set` or `model`, and Coverage is
	// `all` or `models`.
	Scope    string `json:"scope"`
	Per      string `json:"per"`
	Coverage string `json:"coverage"`
	Models   []struct {
		Name string `json:"name"`
	} `json:"models"`
	Vendors           []string `json:"vendors"`
	InputPriceAtLeast *float64 `json:"inputPriceAtLeast"`
	// ResetsAt is in milliseconds since the Unix epoch.
	ResetsAt *float64 `json:"resetsAt"`
}

type openCodeUsageLimits struct {
	Go *struct {
		Rolling *openCodeUsageMeter `json:"rolling"`
		Weekly  *openCodeUsageMeter `json:"weekly"`
		Monthly *openCodeUsageMeter `json:"monthly"`
	} `json:"go"`
	Budgets []openCodeUsageBudget `json:"budgets"`
}

// readOpenCodeUsageLimits reads the reply of the route. A null data object is
// a location without a sign-in, and reads as no limits.
func readOpenCodeUsageLimits(raw []byte) (*openCodeUsageLimits, error) {
	var reply struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, fmt.Errorf("decode the OpenCode usage limits: %w", err)
	}
	// A null data object keeps its bytes; only an absent one is empty.
	if len(reply.Data) == 0 {
		return nil, errors.New("the OpenCode usage limits reply has no data")
	}
	var limits *openCodeUsageLimits
	if err := json.Unmarshal(reply.Data, &limits); err != nil {
		return nil, fmt.Errorf("decode the OpenCode usage limits: %w", err)
	}
	if limits != nil && limits.Go != nil {
		for _, meter := range []*openCodeUsageMeter{limits.Go.Rolling, limits.Go.Weekly, limits.Go.Monthly} {
			if meter == nil || meter.Percent == nil || meter.ResetsAt == nil ||
				!finite(*meter.Percent) || *meter.Percent < 0 || !finite(*meter.ResetsAt) {
				return nil, errors.New("the OpenCode Go allowance has an incomplete window")
			}
		}
	}
	if limits != nil {
		for _, budget := range limits.Budgets {
			if budget.ID == "" || budget.Limit == nil || budget.Spent == nil || budget.ResetsAt == nil ||
				!finite(*budget.Limit) || *budget.Limit < 0 || !finite(*budget.Spent) || *budget.Spent < 0 || !finite(*budget.ResetsAt) {
				return nil, errors.New("the OpenCode Console budget is incomplete")
			}
		}
	}
	return limits, nil
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

// openCodeRateLimitValues converts the Go allowance and the budgets into
// rate-limit entries, keyed by plan and window. OpenCode's own client labels
// the rolling window as the 5-hour window. Limits without a Go allowance and
// without a budget have no entry.
func openCodeRateLimitValues(limits *openCodeUsageLimits) map[string]any {
	values := map[string]any{}
	if limits == nil {
		return values
	}
	for _, budget := range limits.Budgets {
		values[openCodeBudgetKey+"/"+budget.ID] = openCodeBudgetWindow(budget)
	}
	if limits.Go == nil {
		return values
	}
	for _, window := range []struct {
		id, rateLimitType string
		meter             *openCodeUsageMeter
	}{
		{"rolling", contracts.RateLimitTypeFiveHour, limits.Go.Rolling},
		{"weekly", contracts.RateLimitTypeSevenDay, limits.Go.Weekly},
		{"monthly", contracts.RateLimitTypeOneMonth, limits.Go.Monthly},
	} {
		utilization := *window.meter.Percent / 100
		status := providerkit.RateLimitStatusForUtilization(utilization)
		if window.meter.Limited {
			status = contracts.RateLimitStatusExceeded
		}
		values[openCodeGoPlan+"/"+window.id] = map[string]any{
			contracts.RateLimitFieldRateLimitType: window.rateLimitType,
			contracts.RateLimitFieldUtilization:   utilization,
			contracts.RateLimitFieldStatus:        status,
			contracts.RateLimitFieldResetsAt:      int64(*window.meter.ResetsAt / 1000),
		}
	}
	return values
}

// openCodeBudgetWindow states one budget as a spend window: its amounts in
// dollars, its used share, and its reset time. A budget of nothing allows no
// spend, so it is exceeded and has no share.
func openCodeBudgetWindow(budget openCodeUsageBudget) map[string]any {
	limit, spent := *budget.Limit, *budget.Spent
	window := map[string]any{
		contracts.RateLimitFieldRateLimitType:  openCodeBudgetType,
		contracts.RateLimitFieldLabel:          openCodeBudgetLabel(budget),
		contracts.RateLimitFieldStatus:         contracts.RateLimitStatusExceeded,
		contracts.RateLimitFieldResetsAt:       int64(*budget.ResetsAt / 1000),
		contracts.RateLimitFieldAmountUsed:     spent,
		contracts.RateLimitFieldAmountLimit:    limit,
		contracts.RateLimitFieldAmountCurrency: openCodeBudgetCurrency,
	}
	if limit > 0 {
		utilization := spent / limit
		window[contracts.RateLimitFieldUtilization] = utilization
		window[contracts.RateLimitFieldStatus] = providerkit.RateLimitStatusForUtilization(utilization)
	}
	return window
}

// openCodeBudgetLabel states whose spend the budget counts and on what:
// "Shared" for the pooled spend of a combined budget, "per Model" for a limit
// of each model, and the vendors, the models or the price floor that a budget
// of chosen models covers.
func openCodeBudgetLabel(budget openCodeUsageBudget) string {
	label := "Monthly Budget"
	if budget.Scope == "combined" {
		label = "Shared " + label
	}
	if budget.Per == "model" {
		label += " per Model"
	}
	if budget.Coverage != "models" {
		return label
	}
	names := budget.Vendors
	if len(names) == 0 {
		for _, model := range budget.Models {
			names = append(names, model.Name)
		}
	}
	switch {
	case len(names) > openCodeBudgetListedNames:
		return fmt.Sprintf("%s (%s and %d more)", label, strings.Join(names[:openCodeBudgetListedNames], ", "), len(names)-openCodeBudgetListedNames)
	case len(names) > 0:
		return fmt.Sprintf("%s (%s)", label, strings.Join(names, ", "))
	case budget.InputPriceAtLeast != nil:
		return fmt.Sprintf("%s (models from $%s per 1M input tokens)", label, strconv.FormatFloat(*budget.InputPriceAtLeast, 'f', -1, 64))
	default:
		return label
	}
}

// startUsageRefresh starts the loop that reads the usage on request. The
// session's start and each turn end of the root session ask for a read. A
// request that arrives before the loop starts waits in the channel.
func (a *Agent) startUsageRefresh() {
	if a.usageRefresh == nil {
		a.usageRefresh = make(chan struct{}, 1)
	}
	go a.refreshUsageLoop(a.usageRefresh)
}

// requestUsageRefresh asks the loop for the usage. It never waits: a request
// while another one waits joins it. An agent without the loop does nothing.
func (a *Agent) requestUsageRefresh() {
	if a.usageRefresh == nil {
		return
	}
	select {
	case a.usageRefresh <- struct{}{}:
	default:
	}
}

func (a *Agent) refreshUsageLoop(requests <-chan struct{}) {
	for {
		select {
		case <-requests:
			a.refreshUsage()
		case <-a.ProcessDone():
			return
		case <-a.Context().Done():
			return
		}
	}
}

// refreshUsage reads the usage and publishes the Go windows and the budgets in
// place of the last ones. A failed or malformed read publishes nothing, so the
// last state stays. Limits without a Go allowance and without a budget clear
// the windows.
func (a *Agent) refreshUsage() {
	ctx, cancel := context.WithTimeout(a.Context(), openCodeUsageReadTimeout)
	defer cancel()
	var raw json.RawMessage
	if err := a.rpc.call(ctx, http.MethodGet, openCodeUsageLimitsRoute, nil, &raw); err != nil {
		slog.Debug("OpenCode could not read the usage limits", "agent_id", a.AgentID(), "error", err)
		return
	}
	limits, err := readOpenCodeUsageLimits(raw)
	if err != nil {
		slog.Warn("OpenCode reported unreadable usage limits", "agent_id", a.AgentID(), "error", err)
		return
	}
	a.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyRateLimits: map[string]any{
		contracts.RateLimitUpdateFieldMode:   contracts.RateLimitUpdateModeReplace,
		contracts.RateLimitUpdateFieldValues: openCodeRateLimitValues(limits),
	}})
}
