package devin

import (
	"bytes"
	"encoding/base64"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// devinTestAccount is what the account state holds beside the quota. No part of it may leave the decoder.
const (
	devinTestAccountName  = "Test Person"
	devinTestAccountEmail = "person@example.com"
)

// devinPlanStatus encodes a plan status with the given numeric fields, in the order of their numbers.
func devinPlanStatus(fields map[protowire.Number]uint64) []byte {
	var plan []byte
	plan = protowire.AppendTag(plan, 1, protowire.BytesType)
	plan = protowire.AppendBytes(plan, []byte("a nested message"))
	for number := protowire.Number(2); number < 30; number++ {
		if value, stated := fields[number]; stated {
			plan = protowire.AppendTag(plan, number, protowire.VarintType)
			plan = protowire.AppendVarint(plan, value)
		}
	}
	plan = protowire.AppendTag(plan, 40, protowire.Fixed64Type)
	return protowire.AppendFixed64(plan, 7)
}

// devinUserStatus encodes an account state as the CLI stores it.
func devinUserStatus(t *testing.T, fetchedAt int64, plan []byte) []byte {
	t.Helper()
	var status []byte
	status = protowire.AppendTag(status, 3, protowire.BytesType)
	status = protowire.AppendBytes(status, []byte(devinTestAccountName))
	status = protowire.AppendTag(status, 7, protowire.BytesType)
	status = protowire.AppendBytes(status, []byte(devinTestAccountEmail))
	if plan != nil {
		status = protowire.AppendTag(status, devinUserStatusPlanStatus, protowire.BytesType)
		status = protowire.AppendBytes(status, plan)
	}
	return agenttest.MustJSON(t, map[string]any{
		"version": 1, "identity_digest": "digest", "fetched_at_secs": fetchedAt, "payload": base64.StdEncoding.EncodeToString(status),
	})
}

func fullPlan() []byte {
	return devinPlanStatus(map[protowire.Number]uint64{
		devinPlanDailyRemaining: 75, devinPlanWeeklyRemaining: 5, devinPlanDailyResetUnix: 1797500000, devinPlanWeeklyResetUnix: 1797900000, 20: 1,
	})
}

func TestDecodeDevinQuotaReadsTheQuotaFields(t *testing.T) {
	t.Parallel()
	quota, err := decodeDevinQuota(devinUserStatus(t, 1797454541, fullPlan()))
	require.NoError(t, err)
	assert.Equal(t, int64(1797454541), quota.fetchedAt.Unix())
	assert.Equal(t, map[string]any{
		"daily": map[string]any{
			contracts.RateLimitFieldRateLimitType: "daily", contracts.RateLimitFieldLabel: "Daily quota at 2026-12-16 20:55 UTC",
			contracts.RateLimitFieldUtilization: 0.25, contracts.RateLimitFieldStatus: "allowed", contracts.RateLimitFieldResetsAt: int64(1797500000),
		},
		contracts.RateLimitTypeSevenDay: map[string]any{
			contracts.RateLimitFieldRateLimitType: contracts.RateLimitTypeSevenDay, contracts.RateLimitFieldLabel: "Weekly quota at 2026-12-16 20:55 UTC",
			contracts.RateLimitFieldUtilization: 0.95, contracts.RateLimitFieldStatus: "allowed_warning", contracts.RateLimitFieldResetsAt: int64(1797900000),
		},
	}, quota.values())
}

func TestDevinQuotaWindows(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		quota devinQuota
		want  []string
	}{
		"an empty window has a reset time and no share": {devinQuota{dailyReset: 5}, []string{"daily"}},
		"a window without a reset time":                 {devinQuota{dailyRemaining: 50, weeklyRemaining: 50}, nil},
		"a share above the whole":                       {devinQuota{dailyRemaining: 101, dailyReset: 5}, nil},
		"a negative share":                              {devinQuota{weeklyRemaining: -1, weeklyReset: 5}, nil},
		"a negative reset time":                         {devinQuota{weeklyRemaining: 10, weeklyReset: -5}, nil},
	} {
		values := tc.quota.values()
		keys := make([]string, 0, len(values))
		for key := range values {
			keys = append(keys, key)
		}
		assert.ElementsMatch(t, tc.want, keys, name)
	}
	full := devinQuota{dailyReset: 5}.values()["daily"].(map[string]any)
	assert.InDelta(t, 1.0, full[contracts.RateLimitFieldUtilization], 0)
}

func TestDecodeDevinQuotaRefusesAMalformedState(t *testing.T) {
	t.Parallel()
	payload := func(raw []byte) []byte {
		return agenttest.MustJSON(t, map[string]any{"fetched_at_secs": 1, "payload": base64.StdEncoding.EncodeToString(raw)})
	}
	truncatedPlan := protowire.AppendBytes(protowire.AppendTag(nil, devinUserStatusPlanStatus, protowire.BytesType), protowire.AppendTag(nil, devinPlanDailyRemaining, protowire.VarintType))
	for name, raw := range map[string][]byte{
		"no JSON":             []byte(devinTestAccountEmail),
		"no base64":           []byte(`{"payload":"***"}`),
		"a cut tag":           payload([]byte{0xff}),
		"a cut field":         payload(protowire.AppendTag(nil, 3, protowire.BytesType)),
		"a cut plan":          payload(append(protowire.AppendTag(nil, devinUserStatusPlanStatus, protowire.BytesType), 9)),
		"a cut quota field":   payload(truncatedPlan),
		"a cut nested field":  payload(protowire.AppendBytes(protowire.AppendTag(nil, devinUserStatusPlanStatus, protowire.BytesType), protowire.AppendTag(nil, 1, protowire.BytesType))),
		"a cut tag of a plan": payload(protowire.AppendBytes(protowire.AppendTag(nil, devinUserStatusPlanStatus, protowire.BytesType), []byte{0xff})),
	} {
		_, err := decodeDevinQuota(raw)
		require.Error(t, err, name)
		assert.NotContains(t, err.Error(), devinTestAccountEmail, name)
	}
	quota, err := decodeDevinQuota(devinUserStatus(t, 1, nil))
	require.NoError(t, err)
	assert.Empty(t, quota.values(), "a state without a plan has no quota")
	quota, err = decodeDevinQuota([]byte(`{}`))
	require.NoError(t, err)
	assert.Empty(t, quota.values())
}

func TestReadDevinQuotaTakesTheNewestReadableState(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name string, content []byte) {
		agenttest.WriteFixtureFile(t, filepath.Join(dir, name), string(content))
	}
	write("user_status.aaa.bin", devinUserStatus(t, 100, fullPlan()))
	write("user_status.bbb.bin", devinUserStatus(t, 300, devinPlanStatus(map[protowire.Number]uint64{devinPlanDailyRemaining: 1, devinPlanDailyResetUnix: 9})))
	write("user_status.ccc.bin", devinUserStatus(t, 200, fullPlan()))
	write("user_status.ddd.bin", []byte("broken"))
	write("team_settings.eee.bin", devinUserStatus(t, 900, fullPlan()))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "user_status.dir.bin"), 0o755))

	quota, found := readDevinQuota(dir)
	require.True(t, found)
	assert.Equal(t, int64(300), quota.fetchedAt.Unix())
	assert.Equal(t, int64(1), quota.dailyRemaining)

	for _, none := range []string{"", filepath.Join(dir, "absent")} {
		_, found = readDevinQuota(none)
		assert.False(t, found)
	}
}

func TestReadDevinQuotaFileLimitsItsSize(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "user_status.a.bin")
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat(" ", devinUserStatusReadLimit+1)), 0o600))
	_, err := readDevinQuotaFile(path)
	assert.ErrorContains(t, err, "plausible size")
}

func TestDevinCacheDirectory(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cache := filepath.Join(home, "cache")
	query := func(home string, env map[string]string) agent.StoredSessionQuery {
		return agent.StoredSessionQuery{HomeDir: home, Getenv: agenttest.FixtureEnv(env)}
	}
	assert.Equal(t, filepath.Join(home, ".cache", "devin", "cli"), devinCacheDir(query(home, nil)))
	assert.Equal(t, filepath.Join(cache, "devin", "cli"), devinCacheDir(query(home, map[string]string{"XDG_CACHE_HOME": cache})))
	assert.Equal(t, filepath.Join(home, ".cache", "devin", "cli"), devinCacheDir(query(home, map[string]string{"XDG_CACHE_HOME": "relative"})))
}

// The report holds the four quota fields and the time of the value. The name and the address of the account reach neither the
// report nor the log.
func TestDevinReportsTheQuotaAndNothingElseOfTheAccount(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)
	t.Setenv("XDG_CACHE_HOME", "")
	home := t.TempDir()
	agenttest.WriteFixtureFile(t, filepath.Join(home, ".cache", "devin", "cli", "user_status.a.bin"), string(devinUserStatus(t, 1797454541, fullPlan())))
	agenttest.WriteFixtureFile(t, filepath.Join(home, ".cache", "devin", "cli", "user_status."+devinTestAccountEmail+".bin"), "broken "+devinTestAccountEmail)
	p := newDevinPeerWithHome(t, home, nil)

	p.agent.reportQuota()

	value, found := p.sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
	require.True(t, found)
	update, ok := value.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, contracts.RateLimitUpdateModeReplace, update[contracts.RateLimitUpdateFieldMode])
	windows, ok := update[contracts.RateLimitUpdateFieldValues].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, windows, devinQuotaDaily)
	assert.Contains(t, windows, contracts.RateLimitTypeSevenDay)
	encoded := string(agenttest.MustJSON(t, value))
	for _, text := range []string{encoded, log.String()} {
		assert.NotContains(t, text, devinTestAccountName)
		assert.NotContains(t, text, devinTestAccountEmail)
	}
}

func TestDevinWithoutAQuotaReportsNothing(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "")
	home := t.TempDir()
	p := newDevinPeerWithHome(t, home, nil)
	p.agent.reportQuota()
	agenttest.WriteFixtureFile(t, filepath.Join(home, ".cache", "devin", "cli", "user_status.a.bin"), string(devinUserStatus(t, 1, nil)))
	p.agent.reportQuota()
	_, found := p.sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
	assert.False(t, found)
}
