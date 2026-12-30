package automation

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// EventTitle returns the title of an event as a person reads it. A time without a title of its own has its schedule as the
// title, such as "Weekdays at 09:00".
func EventTitle(event *leapmuxv1.AutomationEvent) string {
	if webhook := event.GetWebhook(); webhook != nil {
		return cmp.Or(event.GetTitle(), "Webhook")
	}
	return cmp.Or(event.GetTitle(), ScheduleText(event.GetTime().GetExpression()))
}

func WebhookModeText(mode leapmuxv1.AutomationWebhookMode) string {
	switch mode {
	case leapmuxv1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_DOORBELL:
		return "doorbell"
	case leapmuxv1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_MAILBOX:
		return "mailbox"
	default:
		return ""
	}
}

// ScheduleText returns what a person reads for a schedule, such as "Weekdays at 09:00". An expression that has neither form
// stays as it is. The app has the same function in frontend/src/lib/automationSchedule.ts.
func ScheduleText(expression string) string {
	switch words := strings.Fields(strings.ToLower(expression)); len(words) {
	case 2:
		if schedule, err := parseDaysAndTime(words[0], words[1]); err == nil {
			return dayNames(schedule.weekdays) + " at " + words[1]
		}
	case 5:
		return "Cron: " + strings.Join(words, " ")
	}
	return strings.TrimSpace(expression)
}

// DurationText returns a duration as a person reads it, such as "2 hours 30 minutes". It has each part down to a
// millisecond, so two different values of an Automation never have the same text.
func DurationText(d time.Duration) string {
	var parts []string
	for _, unit := range []struct {
		size time.Duration
		name string
	}{{time.Hour, "hour"}, {time.Minute, "minute"}, {time.Second, "second"}, {time.Millisecond, "millisecond"}} {
		switch n := d / unit.size; n {
		case 0:
		case 1:
			parts = append(parts, "1 "+unit.name)
		default:
			parts = append(parts, fmt.Sprintf("%d %ss", n, unit.name))
		}
		d %= unit.size
	}
	return cmp.Or(strings.Join(parts, " "), "0 minutes")
}

// dayNames has the days in the order of a week that starts with Monday, with "and" before the last one.
func dayNames(days numberSet) string {
	switch days {
	case everyWeekday:
		return "Daily"
	case mondayFriday:
		return "Weekdays"
	}
	var names []string
	for n := range 7 {
		if day := time.Weekday((n + 1) % 7); days.has(int(day)) {
			names = append(names, day.String()+"s")
		}
	}
	last := len(names) - 1
	switch last {
	case 0:
		return names[0]
	case 1:
		return names[0] + " and " + names[1]
	}
	return strings.Join(names[:last], ", ") + ", and " + names[last]
}
