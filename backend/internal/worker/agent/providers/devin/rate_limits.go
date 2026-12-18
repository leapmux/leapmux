package devin

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Devin sends no quota to an ACP client. Its CLI stores the state of the account when a
// process starts, in `<cache>/devin/cli/user_status.<hash>.bin`, and it never updates the
// file while the process runs. LeapMux reads the file once after the session opens and
// shows the time of the value.
//
// The file also holds the name and the email address of the account. This code decodes the
// time and the four quota fields, and it keeps, logs and sends nothing else. An error about
// the file therefore states no content of it.

// devinUserStatusPattern matches the account state of each account.
const devinUserStatusPattern = "user_status.*.bin"

// devinUserStatusReadLimit is the longest account state that LeapMux reads.
const devinUserStatusReadLimit = 1 << 20

// The fields of `exa.codeium_common_pb.UserStatus` and `PlanStatus` that hold the quota,
// from the message types that Devin Desktop 3.17.20 ships.
const (
	devinUserStatusPlanStatus protowire.Number = 13
	devinPlanDailyRemaining   protowire.Number = 14
	devinPlanWeeklyRemaining  protowire.Number = 15
	devinPlanDailyResetUnix   protowire.Number = 17
	devinPlanWeeklyResetUnix  protowire.Number = 18
)

// devinQuotaDaily is the type of the daily window. The browser knows no standard word for
// it, and it shows the label.
const devinQuotaDaily = "daily"

// devinQuotaTimeLayout is the time of the value in the label of a window.
const devinQuotaTimeLayout = "2006-01-02 15:04 UTC"

// devinQuota is the quota of one account.
type devinQuota struct {
	fetchedAt                       time.Time
	dailyRemaining, weeklyRemaining int64
	dailyReset, weeklyReset         int64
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
	raw, err := os.ReadFile(path)
	if err != nil {
		return devinQuota{}, err
	}
	return decodeDevinQuota(raw)
}

// decodeDevinQuota decodes the quota fields of one account state, and no other field.
func decodeDevinQuota(raw []byte) (devinQuota, error) {
	var file struct {
		FetchedAtSecs int64  `json:"fetched_at_secs"`
		Payload       string `json:"payload"`
	}
	if json.Unmarshal(raw, &file) != nil {
		return devinQuota{}, errors.New("the account state is no JSON object")
	}
	payload, err := base64.StdEncoding.DecodeString(file.Payload)
	if err != nil {
		return devinQuota{}, errors.New("the account state holds no base64 payload")
	}
	plan, err := protoField(payload, devinUserStatusPlanStatus)
	if err != nil {
		return devinQuota{}, err
	}
	quota := devinQuota{fetchedAt: time.Unix(file.FetchedAtSecs, 0).UTC()}
	fields := map[protowire.Number]*int64{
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
		if wireType != protowire.VarintType {
			if size = protowire.ConsumeFieldValue(number, wireType, plan); size < 0 {
				return devinQuota{}, errors.New("the plan status is malformed")
			}
			plan = plan[size:]
			continue
		}
		value, size := protowire.ConsumeVarint(plan)
		if size < 0 {
			return devinQuota{}, errors.New("the plan status is malformed")
		}
		plan = plan[size:]
		if field := fields[number]; field != nil {
			*field = int64(value)
		}
	}
	return quota, nil
}

// protoField returns the bytes of one message field, or nil for a message without it.
func protoField(message []byte, wanted protowire.Number) ([]byte, error) {
	for len(message) > 0 {
		number, wireType, size := protowire.ConsumeTag(message)
		if size < 0 {
			return nil, errors.New("the account state is malformed")
		}
		message = message[size:]
		if number == wanted && wireType == protowire.BytesType {
			value, size := protowire.ConsumeBytes(message)
			if size < 0 {
				return nil, errors.New("the account state is malformed")
			}
			return value, nil
		}
		if size = protowire.ConsumeFieldValue(number, wireType, message); size < 0 {
			return nil, errors.New("the account state is malformed")
		}
		message = message[size:]
	}
	return nil, nil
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

// reportQuota publishes the quota that the CLI stored when this process started.
func (a *Agent) reportQuota() {
	quota, found := readDevinQuota(devinCacheDir(agent.StoredSessionQuery{HomeDir: a.homeDir}))
	if !found {
		return
	}
	values := quota.values()
	if len(values) == 0 {
		return
	}
	a.Sink().BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyRateLimits: map[string]any{
		contracts.RateLimitUpdateFieldMode:   contracts.RateLimitUpdateModeReplace,
		contracts.RateLimitUpdateFieldValues: values,
	}})
}
