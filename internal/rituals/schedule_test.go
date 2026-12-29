package rituals

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

func TestParseScheduleValid(t *testing.T) {
	cases := []struct {
		in   string
		want Schedule
	}{
		{"every 30m", Schedule{kind: kindEvery, every: 30 * time.Minute}},
		{"EVERY 2H", Schedule{kind: kindEvery, every: 2 * time.Hour}},
		{"every 5m", Schedule{kind: kindEvery, every: 5 * time.Minute}},
		{"every 24h", Schedule{kind: kindEvery, every: 24 * time.Hour}},
		{"every 90m", Schedule{kind: kindEvery, every: 90 * time.Minute}},
		{"daily 07:30", Schedule{kind: kindDaily, hour: 7, minute: 30}},
		{"DAILY 23:59", Schedule{kind: kindDaily, hour: 23, minute: 59}},
		{"daily 00:00", Schedule{kind: kindDaily, hour: 0, minute: 0}},
		{"weekdays 07:30", Schedule{kind: kindWeekdays, hour: 7, minute: 30}},
		{"WEEKDAYS 08:05", Schedule{kind: kindWeekdays, hour: 8, minute: 5}},
		{"weekly mon 09:00", Schedule{kind: kindWeekly, hour: 9, minute: 0, weekday: 0}},
		{"weekly MONDAY 09:00", Schedule{kind: kindWeekly, hour: 9, minute: 0, weekday: 0}},
		{"weekly wed 12:15", Schedule{kind: kindWeekly, hour: 12, minute: 15, weekday: 2}},
		{"weekly friday 00:00", Schedule{kind: kindWeekly, hour: 0, minute: 0, weekday: 4}},
		{"weekly sat 23:59", Schedule{kind: kindWeekly, hour: 23, minute: 59, weekday: 5}},
		{"weekly sun 06:00", Schedule{kind: kindWeekly, hour: 6, minute: 0, weekday: 6}},
		{"monthly 1 09:00", Schedule{kind: kindMonthly, hour: 9, minute: 0, monthDay: 1}},
		{"monthly 28 23:59", Schedule{kind: kindMonthly, hour: 23, minute: 59, monthDay: 28}},
	}
	for _, c := range cases {
		got, err := ParseSchedule(c.in)
		if err != nil {
			t.Errorf("ParseSchedule(%q) error = %v, want none", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseSchedule(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestParseScheduleInvalid(t *testing.T) {
	bad := []string{
		"",
		"   ",
		"every",
		"every 4m",
		"every 25h",
		"every abc",
		"every 30m extra",
		"daily",
		"daily 7:30",
		"daily 24:00",
		"daily 07:60",
		"daily 0730",
		"daily 07:30:00",
		"daily 07:30 extra",
		"weekdays 07:30:00",
		"weekly",
		"weekly mon",
		"weekly monday",
		"weekly foo 09:00",
		"weekly mon 09:00 extra",
		"monthly",
		"monthly 1",
		"monthly 0 09:00",
		"monthly 29 09:00",
		"monthly x 09:00",
		"hourly 07:30",
	}
	for _, in := range bad {
		_, err := ParseSchedule(in)
		if err == nil {
			t.Errorf("ParseSchedule(%q) error = nil, want error", in)
			continue
		}
		for _, form := range []string{`"every 30m"`, `"daily 07:30"`, `"weekdays 07:30"`, `"weekly mon 09:00"`, `"monthly 1 09:00"`} {
			if !strings.Contains(err.Error(), form) {
				t.Errorf("ParseSchedule(%q) error %q does not show accepted form %s", in, err, form)
			}
		}
	}
}

func utc(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, time.UTC)
}

func TestNextEvery(t *testing.T) {
	s, err := ParseSchedule("every 30m")
	if err != nil {
		t.Fatal(err)
	}
	after := utc(2026, 1, 15, 10, 0)
	if got := s.Next(after); !got.Equal(utc(2026, 1, 15, 10, 30)) {
		t.Errorf("Next = %v, want %v", got, utc(2026, 1, 15, 10, 30))
	}
	// The interval counts from the given time, not from any alignment.
	after = utc(2026, 1, 15, 10, 1)
	if got := s.Next(after); !got.Equal(utc(2026, 1, 15, 10, 31)) {
		t.Errorf("Next = %v, want %v", got, utc(2026, 1, 15, 10, 31))
	}
}

func TestNextDaily(t *testing.T) {
	s, err := ParseSchedule("daily 07:30")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ after, want time.Time }{
		{utc(2026, 1, 15, 7, 29), utc(2026, 1, 15, 7, 30)},
		{utc(2026, 1, 15, 7, 30), utc(2026, 1, 16, 7, 30)}, // strictly after
		{utc(2026, 1, 15, 7, 31), utc(2026, 1, 16, 7, 30)},
		{utc(2026, 1, 31, 23, 59), utc(2026, 2, 1, 7, 30)},
	}
	for _, c := range cases {
		if got := s.Next(c.after); !got.Equal(c.want) {
			t.Errorf("Next(%v) = %v, want %v", c.after, got, c.want)
		}
	}
}

func TestNextWeekdays(t *testing.T) {
	s, err := ParseSchedule("weekdays 07:30")
	if err != nil {
		t.Fatal(err)
	}
	// January 2026: 16th Friday, 17th Saturday, 18th Sunday, 19th Monday.
	cases := []struct{ after, want time.Time }{
		{utc(2026, 1, 16, 7, 29), utc(2026, 1, 16, 7, 30)},
		{utc(2026, 1, 16, 7, 30), utc(2026, 1, 19, 7, 30)},  // Friday done -> Monday
		{utc(2026, 1, 17, 0, 0), utc(2026, 1, 19, 7, 30)},   // Saturday -> Monday
		{utc(2026, 1, 18, 23, 59), utc(2026, 1, 19, 7, 30)}, // Sunday -> Monday
		{utc(2026, 1, 19, 7, 31), utc(2026, 1, 20, 7, 30)},
	}
	for _, c := range cases {
		if got := s.Next(c.after); !got.Equal(c.want) {
			t.Errorf("Next(%v) = %v, want %v", c.after, got, c.want)
		}
	}
}

func TestNextWeekly(t *testing.T) {
	s, err := ParseSchedule("weekly wed 09:00")
	if err != nil {
		t.Fatal(err)
	}
	// January 2026: 14th Wednesday, 21st Wednesday.
	cases := []struct{ after, want time.Time }{
		{utc(2026, 1, 13, 9, 0), utc(2026, 1, 14, 9, 0)},
		{utc(2026, 1, 14, 9, 0), utc(2026, 1, 21, 9, 0)}, // strictly after
		{utc(2026, 1, 14, 9, 1), utc(2026, 1, 21, 9, 0)},
	}
	for _, c := range cases {
		if got := s.Next(c.after); !got.Equal(c.want) {
			t.Errorf("Next(%v) = %v, want %v", c.after, got, c.want)
		}
	}
}

func TestNextMonthly(t *testing.T) {
	s, err := ParseSchedule("monthly 15 08:00")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ after, want time.Time }{
		{utc(2026, 1, 15, 7, 59), utc(2026, 1, 15, 8, 0)},
		{utc(2026, 1, 15, 8, 0), utc(2026, 2, 15, 8, 0)}, // strictly after
		{utc(2026, 1, 31, 0, 0), utc(2026, 2, 15, 8, 0)},
	}
	for _, c := range cases {
		if got := s.Next(c.after); !got.Equal(c.want) {
			t.Errorf("Next(%v) = %v, want %v", c.after, got, c.want)
		}
	}
	// Day 28 exists in every month, including February 2026.
	s28, err := ParseSchedule("monthly 28 08:00")
	if err != nil {
		t.Fatal(err)
	}
	if got := s28.Next(utc(2026, 2, 28, 23, 59)); !got.Equal(utc(2026, 3, 28, 8, 0)) {
		t.Errorf("Next = %v, want %v", got, utc(2026, 3, 28, 8, 0))
	}
}

func detroit(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/Detroit")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// America/Detroit springs forward on 2026-03-08: 02:00 EST becomes 03:00 EDT.
func TestNextGapRunsAtFirstValidMoment(t *testing.T) {
	loc := detroit(t)
	at := func(m time.Month, d, hh, mm int) time.Time {
		return time.Date(2026, m, d, hh, mm, 0, 0, loc)
	}
	s, err := ParseSchedule("daily 02:30")
	if err != nil {
		t.Fatal(err)
	}
	// 02:30 does not exist on March 8; the ritual runs at 03:00 EDT.
	want := at(time.March, 8, 3, 0)
	if got := s.Next(at(time.March, 7, 12, 0)); !got.Equal(want) {
		t.Errorf("Next(Mar 7 noon) = %v, want %v", got, want)
	}
	if got := s.Next(at(time.March, 8, 1, 0)); !got.Equal(want) {
		t.Errorf("Next(Mar 8 01:00) = %v, want %v", got, want)
	}
	if off := got_offset(s.Next(at(time.March, 7, 12, 0))); off != -4*3600 {
		t.Errorf("offset = %d, want -14400 (EDT)", off)
	}
	// After the gap moment has passed, the next run is the following day.
	if got := s.Next(at(time.March, 8, 3, 30)); !got.Equal(at(time.March, 9, 2, 30)) {
		t.Errorf("Next(Mar 8 03:30) = %v, want %v", got, at(time.March, 9, 2, 30))
	}
	// A wall-clock time that exists on the transition day is unaffected.
	sd, err := ParseSchedule("daily 07:30")
	if err != nil {
		t.Fatal(err)
	}
	if got := sd.Next(at(time.March, 8, 0, 0)); !got.Equal(at(time.March, 8, 7, 30)) {
		t.Errorf("Next(Mar 8 midnight) = %v, want %v", got, at(time.March, 8, 7, 30))
	}
}

// America/Detroit falls back on 2026-11-01: 02:00 EDT becomes 01:00 EST, so
// 01:30 happens twice and must run once, at its first occurrence.
func TestNextFoldRunsOnceAtFirstOccurrence(t *testing.T) {
	loc := detroit(t)
	// First occurrence of 01:30 on Nov 1 is 05:30 UTC (EDT); the second is
	// 06:30 UTC (EST).
	first := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)
	s, err := ParseSchedule("daily 01:30")
	if err != nil {
		t.Fatal(err)
	}
	after := time.Date(2026, 10, 31, 12, 0, 0, 0, loc)
	got := s.Next(after)
	if !got.Equal(first) {
		t.Fatalf("Next(Oct 31 noon) = %v, want %v", got, first)
	}
	if off := got_offset(got); off != -4*3600 {
		t.Errorf("offset = %d, want -14400 (first occurrence, EDT)", off)
	}
	// Strictly after the first occurrence: the repeated hour does not fire
	// again; the next run is November 2.
	second := time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC)
	after = second.In(loc).Add(15 * time.Minute) // 01:45 EST
	want := time.Date(2026, 11, 2, 1, 30, 0, 0, loc)
	if got := s.Next(after); !got.Equal(want) {
		t.Errorf("Next(Nov 1 01:45 EST) = %v, want %v", got, want)
	}
	if off := got_offset(s.Next(after)); off != -5*3600 {
		t.Errorf("offset = %d, want -18000 (EST)", off)
	}
	// A weekly schedule landing on the fold day behaves the same way.
	sw, err := ParseSchedule("weekly sun 01:30")
	if err != nil {
		t.Fatal(err)
	}
	after = second.In(loc).Add(15 * time.Minute) // 01:45 EST, inside the repeated hour
	want = time.Date(2026, 11, 8, 1, 30, 0, 0, loc)
	if got := sw.Next(after); !got.Equal(want) {
		t.Errorf("Next(Nov 1 01:45 EST) = %v, want %v", got, want)
	}
}

// "every" schedules count elapsed time, so they straddle clock changes by
// the real duration.
func TestNextEveryAcrossGap(t *testing.T) {
	loc := detroit(t)
	s, err := ParseSchedule("every 2h")
	if err != nil {
		t.Fatal(err)
	}
	after := time.Date(2026, 3, 8, 1, 0, 0, 0, loc) // 01:00 EST
	want := after.Add(2 * time.Hour)                // 04:00 EDT
	if got := s.Next(after); !got.Equal(want) {
		t.Errorf("Next = %v, want %v", got, want)
	}
}

func got_offset(t time.Time) int {
	_, off := t.Zone()
	return off
}
