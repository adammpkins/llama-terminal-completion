package rituals

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed recurrence rule. It is immutable; obtain one with
// ParseSchedule.
type Schedule struct {
	kind     string
	every    time.Duration
	hour     int
	minute   int
	weekday  int // 0 = Monday .. 6 = Sunday, weekly only
	monthDay int // 1-28, monthly only
}

const (
	kindEvery    = "every"
	kindDaily    = "daily"
	kindWeekdays = "weekdays"
	kindWeekly   = "weekly"
	kindMonthly  = "monthly"
)

var clockRe = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):[0-5][0-9]$`)

var weekdayNames = map[string]int{
	"mon": 0, "monday": 0,
	"tue": 1, "tuesday": 1,
	"wed": 2, "wednesday": 2,
	"thu": 3, "thursday": 3,
	"fri": 4, "friday": 4,
	"sat": 5, "saturday": 5,
	"sun": 6, "sunday": 6,
}

// ParseSchedule parses a schedule string, case-insensitively. Accepted forms:
// "every 30m" or "every 2h" (any duration from 5m to 24h), "daily 07:30",
// "weekdays 07:30", "weekly mon 09:00" (three-letter or full day name), and
// "monthly 1 09:00" (day 1-28). Wall-clock times use zero-padded HH:MM. Any
// other input returns an error listing the accepted forms.
func ParseSchedule(s string) (Schedule, error) {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return Schedule{}, invalidScheduleError(s)
	}
	switch strings.ToLower(fields[0]) {
	case kindEvery:
		if len(fields) != 2 {
			return Schedule{}, invalidScheduleError(s)
		}
		d, err := time.ParseDuration(strings.ToLower(fields[1]))
		if err != nil || d < 5*time.Minute || d > 24*time.Hour {
			return Schedule{}, invalidScheduleError(s)
		}
		return Schedule{kind: kindEvery, every: d}, nil
	case kindDaily:
		if len(fields) != 2 {
			return Schedule{}, invalidScheduleError(s)
		}
		hour, minute, ok := parseClock(fields[1])
		if !ok {
			return Schedule{}, invalidScheduleError(s)
		}
		return Schedule{kind: kindDaily, hour: hour, minute: minute}, nil
	case kindWeekdays:
		if len(fields) != 2 {
			return Schedule{}, invalidScheduleError(s)
		}
		hour, minute, ok := parseClock(fields[1])
		if !ok {
			return Schedule{}, invalidScheduleError(s)
		}
		return Schedule{kind: kindWeekdays, hour: hour, minute: minute}, nil
	case kindWeekly:
		if len(fields) != 3 {
			return Schedule{}, invalidScheduleError(s)
		}
		wd, ok := weekdayNames[strings.ToLower(fields[1])]
		if !ok {
			return Schedule{}, invalidScheduleError(s)
		}
		hour, minute, ok := parseClock(fields[2])
		if !ok {
			return Schedule{}, invalidScheduleError(s)
		}
		return Schedule{kind: kindWeekly, hour: hour, minute: minute, weekday: wd}, nil
	case kindMonthly:
		if len(fields) != 3 {
			return Schedule{}, invalidScheduleError(s)
		}
		day, err := strconv.Atoi(fields[1])
		if err != nil || day < 1 || day > 28 {
			return Schedule{}, invalidScheduleError(s)
		}
		hour, minute, ok := parseClock(fields[2])
		if !ok {
			return Schedule{}, invalidScheduleError(s)
		}
		return Schedule{kind: kindMonthly, hour: hour, minute: minute, monthDay: day}, nil
	default:
		return Schedule{}, invalidScheduleError(s)
	}
}

// parseClock reports whether t is a zero-padded HH:MM time and returns its
// components.
func parseClock(t string) (hour, minute int, ok bool) {
	if !clockRe.MatchString(t) {
		return 0, 0, false
	}
	hour, _ = strconv.Atoi(t[:2])
	minute, _ = strconv.Atoi(t[3:])
	return hour, minute, true
}

// invalidScheduleError builds the rejection message for an unparseable
// schedule, showing the accepted forms.
func invalidScheduleError(s string) error {
	return fmt.Errorf("invalid schedule %q: accepted forms are \"every 30m\" (5m to 24h), \"daily 07:30\", \"weekdays 07:30\", \"weekly mon 09:00\", \"monthly 1 09:00\"", s)
}

// Next returns the first scheduled moment strictly after the given time, in
// the given time's location. For "every" schedules the interval counts from
// the given time itself. Wall-clock schedules follow the local zone across
// clock changes: a wall-clock time that does not exist on a day runs at the
// first valid moment after the gap, and a time that occurs twice runs once,
// at its first occurrence.
func (s Schedule) Next(after time.Time) time.Time {
	if s.kind == kindEvery {
		return after.Add(s.every)
	}
	loc := after.Location()
	// Noon: in some zones midnight does not exist on every day.
	start := time.Date(after.Year(), after.Month(), after.Day(), 12, 0, 0, 0, loc)
	for i := 0; i < 366; i++ {
		day := start.AddDate(0, 0, i)
		if !s.matchesDay(day) {
			continue
		}
		t := wallClock(day, s.hour, s.minute, loc)
		if t.After(after) {
			return t
		}
	}
	return after.AddDate(1, 0, 0) // unreachable: every schedule matches within 31 days
}

// matchesDay reports whether the wall-clock schedule fires on the day of t.
func (s Schedule) matchesDay(t time.Time) bool {
	switch s.kind {
	case kindDaily:
		return true
	case kindWeekdays:
		return t.Weekday() != time.Saturday && t.Weekday() != time.Sunday
	case kindWeekly:
		return (int(t.Weekday())+6)%7 == s.weekday
	case kindMonthly:
		return t.Day() == s.monthDay
	}
	return false
}

// wallClock returns the instant at which the local clock shows hh:mm on the
// day of day. If that wall-clock time occurs twice because of a clock change
// (the fall-back hour), it returns the first occurrence. If it does not exist
// because the clock jumped over it, it returns the first valid instant after
// the gap.
func wallClock(day time.Time, hh, mm int, loc *time.Location) time.Time {
	cand := time.Date(day.Year(), day.Month(), day.Day(), hh, mm, 0, 0, loc)
	if cand.Hour() == hh && cand.Minute() == mm {
		return cand
	}
	// The requested wall-clock time fell in a gap. Go normalized cand to a
	// nearby valid instant, on one side of the transition or the other. Find
	// the transition itself: the first valid moment after the missing time.
	steps := []time.Duration{
		time.Minute, 5 * time.Minute, 15 * time.Minute,
		time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour,
	}
	offCand := offsetOf(cand)
	var a, b time.Time // endpoints with different offsets, a before b
	found := false
	for _, s := range steps {
		for _, t := range []time.Time{cand.Add(s), cand.Add(-s)} {
			if offsetOf(t) != offCand {
				a, b = cand, t
				if a.After(b) {
					a, b = b, a
				}
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	if !found {
		return cand // unreachable: every real gap is shorter than a day
	}
	offB := offsetOf(b)
	for b.Sub(a) > time.Nanosecond {
		mid := a.Add(b.Sub(a) / 2)
		if offsetOf(mid) == offB {
			b = mid
		} else {
			a = mid
		}
	}
	return b
}

// offsetOf returns the UTC offset in seconds, in whole seconds, that t's
// own location assigns to t.
func offsetOf(t time.Time) int {
	_, off := t.Zone()
	return off
}
