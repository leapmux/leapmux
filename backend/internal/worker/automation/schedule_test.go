package automation

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

type scheduleCorpus struct {
	Cases []struct {
		Name, Expression, Zone, Text string
		After                        time.Time
		Next                         []time.Time
	}
	Refused []struct {
		Name, Expression string
	}
	RefusedZones []string
}

// readScheduleCorpus reads the cases that frontend/src/lib/automationSchedule.test.ts reads also.
func readScheduleCorpus(t *testing.T) scheduleCorpus {
	t.Helper()
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "automation_schedule_conformance.json"))
	require.NoError(t, err)
	var corpus scheduleCorpus
	require.NoError(t, json.Unmarshal(raw, &corpus))
	require.NotEmpty(t, corpus.Cases)
	require.NotEmpty(t, corpus.Refused)
	require.NotEmpty(t, corpus.RefusedZones)
	return corpus
}

func TestScheduleConformance(t *testing.T) {
	t.Parallel()
	for _, c := range readScheduleCorpus(t).Cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			schedule, err := ParseSchedule(c.Expression, c.Zone)
			require.NoError(t, err)
			at := c.After
			for i, want := range c.Next {
				next, planned := schedule.Next(at)
				require.Truef(t, planned, "the time %d", i)
				require.Equalf(t, want, next, "the time %d after %s", i, at)
				at = next
			}
		})
	}
}

func TestParseSchedule_RefusesWhatIsNoSchedule(t *testing.T) {
	t.Parallel()
	corpus := readScheduleCorpus(t)
	for _, c := range corpus.Refused {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			schedule, err := ParseSchedule(c.Expression, "Asia/Seoul")
			require.Error(t, err)
			assert.Nil(t, schedule)
		})
	}
	for _, zone := range corpus.RefusedZones {
		t.Run("zone "+zone, func(t *testing.T) {
			t.Parallel()
			schedule, err := ParseSchedule("daily 09:00", zone)
			require.ErrorContains(t, err, "is not a time zone")
			assert.Nil(t, schedule)
		})
	}
}

// The person who writes a schedule reads these texts in the form and in the output of a command.
func TestParseSchedule_SaysWhatIsWrong(t *testing.T) {
	t.Parallel()
	for expression, want := range map[string]string{
		"hourly":           `a schedule has the days and a time, such as "weekdays 09:00", or the five fields of cron`,
		"mon,foo 09:00":    `"foo" is not a day: use daily, weekdays, or a list such as mon,thu`,
		"daily 9:00":       `"9:00" is not a time: use two digits for the hour and for the minute, such as 09:00`,
		"0 24 * * *":       `"24" is not a value for the hour: use 0 to 23`,
		"0 0 0 * *":        `"0" is not a value for the day of the month: use 1 to 31`,
		"0 0 jan * *":      `"jan" is not a value for the day of the month: use 1 to 31`,
		"30-10 * * * *":    `the range "30-10" in the field for the minute ends before it starts`,
		"5/15 * * * *":     `"5/15" in the field for the minute is not a step: use a form such as */5 or 10-30/5`,
		"10-30/40 * * * *": `"10-30/40" in the field for the minute has no usable step: use a number from 1 to 21`,
		"0 0 30 2 *":       `no month of this schedule has this day of the month`,
	} {
		_, err := ParseSchedule(expression, "Asia/Seoul")
		assert.EqualError(t, err, want)
	}
}

// Next looks at most 5 years ahead, so a leap day can be too far away. Between 2096 and 2104, there is
// none, because 2100 is no leap year.
func TestScheduleNext_EndsAfterFiveYears(t *testing.T) {
	t.Parallel()
	schedule, err := ParseSchedule("0 0 29 2 *", "UTC")
	require.NoError(t, err)

	_, planned := schedule.Next(time.Date(2096, 3, 1, 0, 0, 0, 0, time.UTC))
	assert.False(t, planned)
	// Here the search ends between two changes of the clock, a few weeks before the leap day.
	berlin, err := ParseSchedule("0 0 29 2 *", "Europe/Berlin")
	require.NoError(t, err)
	_, planned = berlin.Next(time.Date(2099, 2, 1, 0, 0, 0, 0, time.UTC))
	assert.False(t, planned)

	next, planned := schedule.Next(time.Date(2099, 3, 1, 0, 0, 0, 0, time.UTC))
	require.True(t, planned, "the leap day is less than 5 years away")
	assert.Equal(t, time.Date(2104, 2, 29, 0, 0, 0, 0, time.UTC), next)
}

// Latest gives the same time as a walk with Next, from each planned time and from the moments around it.
func TestScheduleLatest_IsTheLastTimeOfAWalk(t *testing.T) {
	t.Parallel()
	for _, c := range readScheduleCorpus(t).Cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			schedule, err := ParseSchedule(c.Expression, c.Zone)
			require.NoError(t, err)

			_, planned := schedule.Latest(c.After, c.Next[0].Add(-time.Nanosecond))
			assert.False(t, planned, "no time came yet")
			_, planned = schedule.Latest(c.After, c.After)
			assert.False(t, planned, "an empty span has no time")
			_, planned = schedule.Latest(c.After, c.After.Add(-time.Hour))
			assert.False(t, planned, "the clock went back")
			for i, want := range c.Next {
				latest, planned := schedule.Latest(c.After, want)
				require.Truef(t, planned, "the time %d", i)
				assert.Equalf(t, want, latest, "now is the time %d", i)
				if i > 0 {
					latest, planned = schedule.Latest(c.After, want.Add(-time.Nanosecond))
					require.True(t, planned)
					assert.Equalf(t, c.Next[i-1], latest, "now is directly before the time %d", i)
				}
			}
		})
	}
}

// A Worker can be away for years. The search must not walk through every minute since then.
func TestScheduleLatest_FindsTheTimeAfterManyYears(t *testing.T) {
	t.Parallel()
	schedule, err := ParseSchedule("* * * * *", "Europe/Berlin")
	require.NoError(t, err)
	now := time.Date(2026, 12, 27, 12, 0, 30, 0, time.UTC)
	started := time.Now()
	latest, planned := schedule.Latest(time.Unix(0, 0), now)
	require.True(t, planned)
	assert.Equal(t, now.Truncate(time.Minute), latest)
	assert.Less(t, time.Since(started), 5*time.Second, "a walk takes more than a minute")
}

// The given time can have any zone and any fraction of a second.
func TestScheduleNext_StartsAfterTheGivenMoment(t *testing.T) {
	t.Parallel()
	schedule, err := ParseSchedule("daily 09:00", "Asia/Seoul")
	require.NoError(t, err)
	planned := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)

	next, ok := schedule.Next(planned.Add(-time.Nanosecond).In(time.FixedZone("UTC-9", -9*60*60)))
	require.True(t, ok)
	assert.Equal(t, planned, next)

	next, ok = schedule.Next(planned)
	require.True(t, ok)
	assert.Equal(t, planned.AddDate(0, 0, 1), next)
}

// A zone can lose a whole day. Samoa went from December 29 to December 31 in 2011.
func TestScheduleNext_ADayThatNeverCame(t *testing.T) {
	t.Parallel()
	schedule, err := ParseSchedule("0 9 30 12 *", "Pacific/Apia")
	require.NoError(t, err)

	next, planned := schedule.Next(time.Date(2011, 12, 1, 0, 0, 0, 0, time.UTC))
	require.True(t, planned)
	assert.Equal(t, time.Date(2011, 12, 30, 10, 0, 0, 0, time.UTC), next, "the first moment of December 31 in Samoa")
}

func TestDrawStart(t *testing.T) {
	t.Parallel()
	planned := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	smallest := func(int64) int64 { return 0 }
	largest := func(n int64) int64 { return n - 1 }
	for name, tc := range map[string]struct {
		next, delay time.Duration
		random      func(int64) int64
		want        time.Duration
	}{
		"no delay":                      {next: 24 * time.Hour, random: largest},
		"the smallest number":           {next: 24 * time.Hour, delay: 15 * time.Minute, random: smallest},
		"the largest number":            {next: 24 * time.Hour, delay: 15 * time.Minute, random: largest, want: 15 * time.Minute},
		"up to the next planned time":   {next: 15 * time.Minute, delay: 15 * time.Minute, random: largest, want: 15*time.Minute - time.Second},
		"beyond the next planned time":  {next: 5 * time.Minute, delay: time.Hour, random: largest, want: 5*time.Minute - time.Second},
		"a schedule for each minute":    {next: time.Minute, delay: time.Hour, random: largest, want: 59 * time.Second},
		"a number between the two ends": {next: 24 * time.Hour, delay: time.Hour, random: func(int64) int64 { return 421 }, want: 421 * time.Second},
	} {
		assert.Equal(t, planned.Add(tc.want), DrawStart(planned, planned.Add(tc.next), tc.delay, tc.random), name)
	}
}

func TestOffset(t *testing.T) {
	t.Parallel()
	seconds := map[string]int{}
	for _, id := range []string{"disk", "disk-2", "ci"} {
		assert.InDelta(t, Offset(id), Offset(id), 0)
		seconds[id] = int(Offset(id) * 60)
	}
	assert.Equal(t, map[string]int{"disk": 2, "disk-2": 23, "ci": 13}, seconds, "another calculation would move each check of each user")
}
