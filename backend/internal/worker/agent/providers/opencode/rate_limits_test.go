package opencode

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// openCodeGoUsage is the answer of the usage route for a Console sign-in with an OpenCode Go plan, in the shape of
// UsageLimits.Info (packages/schema/src/usage-limits.ts of OpenCode 2.5.1). The reset times are milliseconds.
const openCodeGoUsage = `{"location":{"directory":"/work"},"data":{"workspace":{"id":"wrk_1","name":"Personal","usageURL":"https://opencode.ai/console/wrk_1/activity/overview"},"go":{"rolling":{"percent":42,"limited":false,"resetsAt":1797000000000},"weekly":{"percent":90,"limited":false,"resetsAt":1797300000000},"monthly":{"percent":100,"limited":true,"resetsAt":1798000000000}},"budgets":[]}}`

func TestOpenCodeRateLimitValuesReadTheGoWindows(t *testing.T) {
	t.Parallel()
	reply, err := readOpenCodeUsageLimits([]byte(openCodeGoUsage))
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"opencode-go/rolling": map[string]any{
			contracts.RateLimitFieldRateLimitType: contracts.RateLimitTypeFiveHour,
			contracts.RateLimitFieldUtilization:   0.42,
			contracts.RateLimitFieldStatus:        contracts.RateLimitStatusAllowed,
			contracts.RateLimitFieldResetsAt:      int64(1797000000),
		},
		"opencode-go/weekly": map[string]any{
			contracts.RateLimitFieldRateLimitType: contracts.RateLimitTypeSevenDay,
			contracts.RateLimitFieldUtilization:   0.9,
			contracts.RateLimitFieldStatus:        contracts.RateLimitStatusAllowedWarning,
			contracts.RateLimitFieldResetsAt:      int64(1797300000),
		},
		"opencode-go/monthly": map[string]any{
			contracts.RateLimitFieldRateLimitType: contracts.RateLimitTypeOneMonth,
			contracts.RateLimitFieldUtilization:   1.0,
			contracts.RateLimitFieldStatus:        contracts.RateLimitStatusExceeded,
			contracts.RateLimitFieldResetsAt:      int64(1798000000),
		},
	}, openCodeRateLimitValues(reply))
}

// openCodeBudgetUsage is the answer of the usage route for a Console sign-in whose workspace sets budgets and has no
// Go plan. The amounts are dollars, and the reset times are milliseconds.
const openCodeBudgetUsage = `{"data":{"workspace":{"id":"wrk_1","usageURL":"u"},"budgets":[` +
	`{"id":"rule_all","limit":50,"spent":12.4,"scope":"each","per":"set","coverage":"all","models":[],"vendors":[],"picked":false,"shared":false,"resetsAt":1798000000000},` +
	`{"id":"rule_vendors","limit":50,"spent":45,"scope":"combined","per":"model","coverage":"models","models":[],"vendors":["Anthropic","OpenAI"],"picked":false,"shared":true,"resetsAt":1798000000000},` +
	`{"id":"rule_models","limit":20,"spent":0,"scope":"each","per":"set","coverage":"models","models":[` +
	`{"providerID":"p","modelID":"a","name":"Model A"},{"providerID":"p","modelID":"b","name":"Model B"},{"providerID":"p","modelID":"c","name":"Model C"},` +
	`{"providerID":"p","modelID":"d","name":"Model D"},{"providerID":"p","modelID":"e","name":"Model E"}],"vendors":[],"picked":true,"shared":false,"resetsAt":1798000000000},` +
	`{"id":"rule_price","limit":10,"spent":3,"scope":"each","per":"set","coverage":"models","models":[],"vendors":[],"inputPriceAtLeast":15,"picked":false,"shared":false,"resetsAt":1798000000000},` +
	`{"id":"rule_zero","limit":0,"spent":0,"scope":"each","per":"set","coverage":"all","models":[],"vendors":[],"picked":false,"shared":false,"resetsAt":1798000000000}` +
	`]}}`

// Each budget is a spend window with its amounts in dollars. Its label states whose spend it counts and on what.
func TestOpenCodeRateLimitValuesReadTheBudgets(t *testing.T) {
	t.Parallel()
	reply, err := readOpenCodeUsageLimits([]byte(openCodeBudgetUsage))
	require.NoError(t, err)
	budget := func(label string, used, limit float64, status string, utilization *float64) map[string]any {
		entry := map[string]any{
			contracts.RateLimitFieldRateLimitType:  openCodeBudgetType,
			contracts.RateLimitFieldLabel:          label,
			contracts.RateLimitFieldStatus:         status,
			contracts.RateLimitFieldResetsAt:       int64(1798000000),
			contracts.RateLimitFieldAmountUsed:     used,
			contracts.RateLimitFieldAmountLimit:    limit,
			contracts.RateLimitFieldAmountCurrency: "USD",
		}
		if utilization != nil {
			entry[contracts.RateLimitFieldUtilization] = *utilization
		}
		return entry
	}
	share := func(value float64) *float64 { return &value }
	assert.Equal(t, map[string]any{
		"opencode-budget/rule_all":     budget("Monthly Budget", 12.4, 50, contracts.RateLimitStatusAllowed, share(0.248)),
		"opencode-budget/rule_vendors": budget("Shared Monthly Budget per Model (Anthropic, OpenAI)", 45, 50, contracts.RateLimitStatusAllowedWarning, share(0.9)),
		"opencode-budget/rule_models":  budget("Monthly Budget (Model A, Model B, Model C and 2 more)", 0, 20, contracts.RateLimitStatusAllowed, share(0)),
		"opencode-budget/rule_price":   budget("Monthly Budget (models from $15 per 1M input tokens)", 3, 10, contracts.RateLimitStatusAllowed, share(0.3)),
		// A budget of nothing allows no spend.
		"opencode-budget/rule_zero": budget("Monthly Budget", 0, 0, contracts.RateLimitStatusExceeded, nil),
	}, openCodeRateLimitValues(reply))
}

func TestOpenCodeRateLimitValuesShowTheGoWindowsBesideTheBudgets(t *testing.T) {
	t.Parallel()
	reply, err := readOpenCodeUsageLimits([]byte(`{"data":{"workspace":{"id":"wrk_1","usageURL":"u"},"go":{"rolling":{"percent":1,"limited":false,"resetsAt":1},"weekly":{"percent":1,"limited":false,"resetsAt":1},"monthly":{"percent":1,"limited":false,"resetsAt":1}},"budgets":[{"id":"rule_all","limit":50,"spent":1,"scope":"each","per":"set","coverage":"all","models":[],"vendors":[],"picked":false,"shared":false,"resetsAt":1}]}}`))
	require.NoError(t, err)
	values := openCodeRateLimitValues(reply)
	assert.Len(t, values, 4)
	assert.Contains(t, values, "opencode-go/rolling")
	assert.Contains(t, values, "opencode-budget/rule_all")
}

// A meter that OpenCode marks limited is exceeded below the full share too, because Go refuses requests until it resets.
func TestOpenCodeRateLimitValuesTrustTheLimitedFlag(t *testing.T) {
	t.Parallel()
	reply, err := readOpenCodeUsageLimits([]byte(`{"data":{"workspace":{"id":"wrk_1","usageURL":"u"},"go":{"rolling":{"percent":12,"limited":true,"resetsAt":1797000000000},"weekly":{"percent":0,"limited":false,"resetsAt":1797300000000},"monthly":{"percent":0,"limited":false,"resetsAt":1798000000000}},"budgets":[]}}`))
	require.NoError(t, err)
	values := openCodeRateLimitValues(reply)
	assert.Equal(t, contracts.RateLimitStatusExceeded, values["opencode-go/rolling"].(map[string]any)[contracts.RateLimitFieldStatus])
	assert.Equal(t, 0.0, values["opencode-go/weekly"].(map[string]any)[contracts.RateLimitFieldUtilization], "zero use stays a value")
}

// A sign-in without a Go plan and a location without a sign-in report no window.
func TestOpenCodeRateLimitValuesOfASignInWithoutAPlan(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{"data":{"workspace":{"id":"wrk_1","usageURL":"u"},"budgets":[]}}`,
		`{"data":null}`,
	} {
		reply, err := readOpenCodeUsageLimits([]byte(raw))
		require.NoError(t, err, raw)
		assert.Empty(t, openCodeRateLimitValues(reply), raw)
	}
}

func TestOpenCodeUsageLimitsRefuseAMalformedReply(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`not json`,
		`{}`,
		`{"data":{"workspace":{"id":"wrk_1","usageURL":"u"},"go":{"rolling":{"percent":"42","limited":false,"resetsAt":1}},"budgets":[]}}`,
		`{"data":{"workspace":{"id":"wrk_1","usageURL":"u"},"go":{"rolling":{"limited":false,"resetsAt":1},"weekly":{"percent":1,"limited":false,"resetsAt":1},"monthly":{"percent":1,"limited":false,"resetsAt":1}},"budgets":[]}}`,
		`{"data":{"workspace":{"id":"wrk_1","usageURL":"u"},"budgets":[{"id":"rule_1","spent":1,"resetsAt":1}]}}`,
		`{"data":{"workspace":{"id":"wrk_1","usageURL":"u"},"budgets":[{"id":"","limit":5,"spent":1,"resetsAt":1}]}}`,
		`{"data":{"workspace":{"id":"wrk_1","usageURL":"u"},"budgets":[{"id":"rule_1","limit":-5,"spent":1,"resetsAt":1}]}}`,
		`{"data":{"workspace":{"id":"wrk_1","usageURL":"u"},"budgets":"none"}}`,
	} {
		_, err := readOpenCodeUsageLimits([]byte(raw))
		require.Error(t, err, raw)
	}
}

func TestOpenCodeUsageRefreshPublishesTheWindowsInPlaceOfTheLastOnes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		status  int
		reply   string
		windows int
	}{
		{"a Go plan", http.StatusOK, openCodeGoUsage, 3},
		{"no sign-in", http.StatusOK, `{"data":null}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink := usageTestAgent(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, openCodeUsageLimitsRoute, r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.reply))
			})
			a.refreshUsage()
			infos := sink.SessionInfos()
			require.Len(t, infos, 1)
			update := infos[0][contracts.SessionInfoKeyRateLimits].(map[string]any)
			assert.Equal(t, contracts.RateLimitUpdateModeReplace, update[contracts.RateLimitUpdateFieldMode])
			assert.Len(t, update[contracts.RateLimitUpdateFieldValues], tc.windows)
		})
	}
}

// A failed or malformed read keeps the last windows: it publishes nothing.
func TestOpenCodeUsageRefreshFailureStaysQuiet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		reply  string
	}{
		{"an unavailable Console", http.StatusServiceUnavailable, `{"_tag":"ServiceUnavailableError","service":"opencode"}`},
		{"a malformed reply", http.StatusOK, `{"data":{"go":7}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink := usageTestAgent(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.reply))
			})
			a.refreshUsage()
			assert.Empty(t, sink.SessionInfos())
		})
	}
}

// A turn end of the root session asks for the usage, and the loop reads it without delaying the turn.
func TestOpenCodeRootTurnEndRefreshesTheUsage(t *testing.T) {
	t.Parallel()
	reads := make(chan struct{}, 4)
	a, _ := usageTestAgent(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == openCodeUsageLimitsRoute {
			reads <- struct{}{}
			_, _ = w.Write([]byte(`{"data":null}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	a.startUsageRefresh()
	require.NoError(t, a.acceptNativeEvent(t.Context(), assemblyEvent(t, "session.execution.succeeded", map[string]any{"sessionID": "ses_1"})))
	select {
	case <-reads:
	case <-testutil.WallClockContext(t).Done():
		t.Fatal("the turn end did not read the usage")
	}
}

func usageTestAgent(t *testing.T, handle http.HandlerFunc) (*Agent, *agenttest.ControlSink) {
	t.Helper()
	return assemblyAgent(t, openCodeTestRPC(t, handle))
}
