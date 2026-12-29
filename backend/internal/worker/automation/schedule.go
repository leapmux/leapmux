// Package automation reads the schedules of the Automations and computes their times.
package automation

import (
	"errors"
	"fmt"
	"hash/crc32"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"time"

	// A machine without zone data, such as one with Windows, then has them also.
	_ "time/tzdata"
)

// searchYears is how far Next looks. A schedule for February 29 has a time in each span of this
// length, except around a year such as 2100.
const searchYears = 5

// Schedule is the plan of one time event, in the clock time of its zone.
type Schedule struct {
	minutes, hours, daysOfMonth, months, weekdays numberSet
	// eitherDay: the day of the month and the day of the week both have a value, so one of them is
	// enough.
	eitherDay bool
	// everyHour: the schedule has every hour. Then an hour that comes twice counts twice.
	everyHour bool
	zone      *time.Location
}

// numberSet has bit n for the number n.
type numberSet uint64

func (s numberSet) has(n int) bool { return s&(1<<n) != 0 }

// field is one field of cron. The number of a name is its place in names, counted from first.
type field struct {
	title       string
	first, last int
	names       []string
}

var (
	minuteField = field{title: "minute", first: 0, last: 59}
	hourField   = field{title: "hour", first: 0, last: 23}
	dayField    = field{title: "day of the month", first: 1, last: 31}
	monthField  = field{
		title: "month", first: 1, last: 12,
		names: []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"},
	}
	// Sunday is 0 and also 7, as in cron.
	weekdayField = field{
		title: "day of the week", first: 0, last: 7,
		names: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"},
	}
)

const (
	everyWeekday = numberSet(1<<7 - 1)
	mondayFriday = numberSet(1<<time.Monday | 1<<time.Tuesday | 1<<time.Wednesday | 1<<time.Thursday | 1<<time.Friday)
)

// ParseSchedule reads a schedule in one of two forms: the days and a time ("daily 02:30",
// "weekdays 09:00", "mon,thu 14:00"), or five fields of cron. The zone is a name such as
// "Asia/Seoul". It refuses a schedule whose date never comes, such as February 30.
func ParseSchedule(expression, zone string) (*Schedule, error) {
	location, err := LoadZone(zone)
	if err != nil {
		return nil, err
	}
	var schedule *Schedule
	switch words := strings.Fields(strings.ToLower(expression)); len(words) {
	case 2:
		schedule, err = parseDaysAndTime(words[0], words[1])
	case 5:
		schedule, err = parseCron(words)
	default:
		err = errors.New(`a schedule has the days and a time, such as "weekdays 09:00", or the five fields of cron`)
	}
	if err != nil {
		return nil, err
	}
	schedule.zone = location
	return schedule, nil
}

// LoadZone returns the zone with a name such as "Asia/Seoul". It refuses the two names that time.LoadLocation takes for UTC
// and for the zone of this machine. A schedule states its zone, so it means the same time on each machine.
func LoadZone(name string) (*time.Location, error) {
	if name != "" && name != "Local" {
		if location, err := time.LoadLocation(name); err == nil {
			return location, nil
		}
	}
	return nil, fmt.Errorf("%q is not a time zone: use a name such as Asia/Seoul", name)
}

func parseDaysAndTime(days, clock string) (*Schedule, error) {
	schedule := &Schedule{daysOfMonth: dayField.all(), months: monthField.all()}
	switch days {
	case "daily":
		schedule.weekdays = everyWeekday
	case "weekdays":
		schedule.weekdays = mondayFriday
	default:
		for name := range strings.SplitSeq(days, ",") {
			day := slices.Index(weekdayField.names, name)
			if day < 0 {
				return nil, fmt.Errorf("%q is not a day: use daily, weekdays, or a list such as mon,thu", name)
			}
			schedule.weekdays |= 1 << day
		}
	}
	at, err := time.Parse("15:04", clock)
	// time.Parse also takes an hour with one digit.
	if err != nil || len(clock) != len("15:04") {
		return nil, fmt.Errorf("%q is not a time: use two digits for the hour and for the minute, such as 09:00", clock)
	}
	schedule.hours, schedule.minutes = 1<<at.Hour(), 1<<at.Minute()
	return schedule, nil
}

func parseCron(words []string) (*Schedule, error) {
	schedule := &Schedule{
		// Cron takes a field that starts with "*" for one without a value, also "*/2".
		eitherDay: !strings.HasPrefix(words[2], "*") && !strings.HasPrefix(words[4], "*"),
	}
	for i, part := range []struct {
		field field
		set   *numberSet
	}{
		{minuteField, &schedule.minutes},
		{hourField, &schedule.hours},
		{dayField, &schedule.daysOfMonth},
		{monthField, &schedule.months},
		{weekdayField, &schedule.weekdays},
	} {
		set, err := part.field.parse(words[i])
		if err != nil {
			return nil, err
		}
		*part.set = set
	}
	schedule.everyHour = schedule.hours == hourField.all()
	if schedule.weekdays.has(7) {
		schedule.weekdays |= 1 << time.Sunday
	}
	if !schedule.dateExists() {
		return nil, errors.New("no month of this schedule has this day of the month")
	}
	return schedule, nil
}

// all returns every number of the field.
func (f field) all() numberSet { return 1<<(f.last+1) - 1<<f.first }

// parse reads one field: a list of "*", numbers, names, ranges, and steps.
func (f field) parse(text string) (numberSet, error) {
	var set numberSet
	for item := range strings.SplitSeq(text, ",") {
		span, step, hasStep := strings.Cut(item, "/")
		first, last := f.first, f.last
		if span != "*" {
			from, to, isRange := strings.Cut(span, "-")
			var err error
			if first, err = f.number(from); err != nil {
				return 0, err
			}
			last = first
			if isRange {
				if last, err = f.number(to); err != nil {
					return 0, err
				}
				// "fri-sun" ends with the Sunday after the Friday.
				if to == "sun" && first > 0 {
					last = 7
				}
			} else if hasStep {
				return 0, fmt.Errorf("%q in the field for the %s is not a step: use a form such as */5 or 10-30/5", item, f.title)
			}
		}
		if last < first {
			return 0, fmt.Errorf("the range %q in the field for the %s ends before it starts", span, f.title)
		}
		every := 1
		if hasStep {
			number, err := strconv.ParseUint(step, 10, 8)
			if err != nil || number == 0 || int(number) > last-first+1 {
				return 0, fmt.Errorf("%q in the field for the %s has no usable step: use a number from 1 to %d", item, f.title, last-first+1)
			}
			every = int(number)
		}
		for n := first; n <= last; n += every {
			set |= 1 << n
		}
	}
	return set, nil
}

func (f field) number(text string) (int, error) {
	if place := slices.Index(f.names, text); place >= 0 {
		return f.first + place, nil
	}
	number, err := strconv.ParseUint(text, 10, 8)
	if err != nil || int(number) < f.first || int(number) > f.last {
		return 0, fmt.Errorf("%q is not a value for the %s: use %d to %d", text, f.title, f.first, f.last)
	}
	return int(number), nil
}

// dateExists reports whether one date can match. Without it, "0 0 30 2 *" would wait forever.
func (s *Schedule) dateExists() bool {
	// 2000 is a leap year, so it has each date.
	for day := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC); day.Year() == 2000; day = day.AddDate(0, 0, 1) {
		if s.months.has(int(day.Month())) && (s.eitherDay || s.daysOfMonth.has(day.Day())) {
			return true
		}
	}
	return false
}

// Next returns the first planned time after the given one, in UTC. It returns false when none comes
// within 5 years.
//
// A clock time that does not exist, because the clock goes forward, becomes the first moment after
// the gap. A clock time that comes twice counts the first time only, except in a schedule for every
// hour.
//
// The search goes from one change of the clock to the next one. Between two changes, the clock time is
// the time in UTC plus a fixed offset, so no step asks the zone for the time that belongs to a clock
// time. time.Date answers that question for a gap and for an hour that comes twice, but it does not say
// which side it returns.
func (s *Schedule) Next(after time.Time) (time.Time, bool) {
	limit := after.AddDate(searchYears, 0, 0)
	// The first moment that can count, because the given one does not.
	from := after.Add(1).In(s.zone)
	for from.Before(limit) {
		start, end := from.ZoneBounds()
		until := limit
		if !end.IsZero() && end.Before(limit) {
			until = end
		}
		offset := offsetAt(from)
		first := clockAt(from, offset)
		if !start.IsZero() {
			// What the clock would show at the start of this period without the change.
			unchanged := clockAt(start, offsetAt(start.Add(-1)))
			if from.Equal(start) {
				// The clock times that the change skipped. There are none when the clock went back.
				if _, planned := s.nextClock(unchanged, first); planned {
					return start.UTC(), true
				}
			}
			// The clock times before this one came already. All of them are gone when the clock went forward.
			if !s.everyHour && first.Before(unchanged) {
				first = unchanged
			}
		}
		if clock, planned := s.nextClock(first, clockAt(until, offset)); planned {
			return clock.Add(-offset), true
		}
		from = until.In(s.zone)
	}
	return time.Time{}, false
}

// Latest returns the last planned time after the given one and not after now, in UTC. It returns false
// when there is none.
//
// A Worker can be away for years, and "* * * * *" has 500,000 times in a year. So Latest halves the span
// in each step and does not walk through all of them.
func (s *Schedule) Latest(after, now time.Time) (time.Time, bool) {
	latest, planned := s.Next(after)
	if !planned || latest.After(now) {
		return time.Time{}, false
	}
	// No planned time lies after last and not after now.
	for last := now; last.After(latest); {
		middle := latest.Add(last.Sub(latest) / 2)
		if next, planned := s.Next(middle); planned && !next.After(now) {
			latest = next
		} else {
			last = middle
		}
	}
	return latest, true
}

// DrawStart returns when the run of a planned time starts: a random number of seconds later, at most delay, and always
// before next, which is the planned time after it. random returns a number from 0 up to n, without n, such as rand.Int64N.
func DrawStart(planned, next time.Time, delay time.Duration, random func(n int64) int64) time.Time {
	choices := min(delay/time.Second+1, next.Sub(planned)/time.Second)
	return planned.Add(time.Duration(random(int64(choices))) * time.Second)
}

// Offset returns the part of its interval, from 0 up to 1, at which a check runs. It depends only on the ID, so two checks
// with one interval stay apart.
func Offset(eventID string) float64 {
	return float64(crc32.ChecksumIEEE([]byte(eventID))) / (1 << 32)
}

func offsetAt(at time.Time) time.Duration {
	_, seconds := at.Zone()
	return time.Duration(seconds) * time.Second
}

// clockAt returns the clock time at a moment as a time in UTC, so that the arithmetic with it knows no
// zone.
func clockAt(at time.Time, offset time.Duration) time.Time { return at.UTC().Add(offset) }

// nextClock returns the first planned clock time from first on and before until.
func (s *Schedule) nextClock(first, until time.Time) (time.Time, bool) {
	for day := first.Truncate(24 * time.Hour); day.Before(until); day = day.AddDate(0, 0, 1) {
		if !s.plansDay(day) {
			continue
		}
		for hours := s.hours; hours != 0; hours &= hours - 1 {
			for minutes := s.minutes; minutes != 0; minutes &= minutes - 1 {
				clock := day.Add(time.Duration(bits.TrailingZeros64(uint64(hours)))*time.Hour +
					time.Duration(bits.TrailingZeros64(uint64(minutes)))*time.Minute)
				if !clock.Before(until) {
					return time.Time{}, false
				}
				if !clock.Before(first) {
					return clock, true
				}
			}
		}
	}
	return time.Time{}, false
}

func (s *Schedule) plansDay(day time.Time) bool {
	if !s.months.has(int(day.Month())) {
		return false
	}
	ofMonth, ofWeek := s.daysOfMonth.has(day.Day()), s.weekdays.has(int(day.Weekday()))
	if s.eitherDay {
		return ofMonth || ofWeek
	}
	return ofMonth && ofWeek
}
