package automation

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestScheduleText_TheSharedCases(t *testing.T) {
	t.Parallel()
	for _, c := range readScheduleCorpus(t).Cases {
		require.NotEmpty(t, c.Text, c.Name)
		assert.Equal(t, c.Text, ScheduleText(c.Expression), c.Name)
	}
}

func TestScheduleText_KeepsWhatIsNoSchedule(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "every 5 Minutes", ScheduleText(" every 5 Minutes "))
	assert.Equal(t, "Mon 9:00", ScheduleText("Mon 9:00"))
	assert.Empty(t, ScheduleText(""))
}

func TestEventTitle(t *testing.T) {
	t.Parallel()
	weekdays := &leapmuxv1.AutomationEvent_Time{Time: &leapmuxv1.AutomationSchedule{Expression: "mon,tue,wed,thu,fri 09:00"}}
	disk := &leapmuxv1.AutomationEvent_Check{Check: &leapmuxv1.AutomationCheck{Command: "df"}}
	assert.Equal(t, "Weekdays at 09:00", EventTitle(&leapmuxv1.AutomationEvent{Kind: weekdays}))
	assert.Equal(t, "Dependencies", EventTitle(&leapmuxv1.AutomationEvent{Kind: weekdays, Title: "Dependencies"}))
	assert.Equal(t, "Disk", EventTitle(&leapmuxv1.AutomationEvent{Kind: disk, Title: "Disk"}))
	assert.Empty(t, EventTitle(&leapmuxv1.AutomationEvent{Kind: disk}), "only the person who writes a check knows what it finds")
	assert.Empty(t, EventTitle(nil))
}

func TestDurationText(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{
		0: "0 minutes", time.Minute: "1 minute", 5 * time.Minute: "5 minutes", time.Hour: "1 hour", 2 * time.Hour: "2 hours",
		61 * time.Minute: "1 hour 1 minute", 150 * time.Minute: "2 hours 30 minutes", 24 * time.Hour: "24 hours",
		90 * time.Second: "1 minute 30 seconds", 7_200_001 * time.Millisecond: "2 hours 1 millisecond",
	} {
		assert.Equal(t, want, DurationText(d))
	}
}
