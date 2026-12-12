package frigate

import (
	"testing"
	"time"
)

func calendarStamp(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func testCalendar(t *testing.T, r ScheduleRule) *scheduleCalendar {
	t.Helper()
	c, err := parseScheduleRule(r)
	if err != nil {
		t.Fatalf("%+v: %v", r, err)
	}
	return c
}

func TestScheduleCalendarBoundaries(t *testing.T) {
	r := ScheduleRule{Kind: "cron", Timezone: "Asia/Shanghai", Expression: "0 9,10,11 * * 1-5", StartDate: "2026-12-14", EndDate: "2026-12-18"}
	cal := testCalendar(t, r)
	early := calendarStamp(t, "1999-01-01T00:00:00Z")
	late := calendarStamp(t, "2040-07-09T00:00:00Z")
	first := calendarStamp(t, "2026-12-14T01:00:00Z")
	if !cal.previous(early).IsZero() || !cal.next(late).IsZero() {
		t.Fatal("searched beyond the date range")
	}
	cursor := early
	for i := 0; i < 15; i++ {
		due := first.AddDate(0, 0, i/3).Add(time.Duration(i%3) * time.Hour)
		slot := cal.next(cursor)
		if !slot.Equal(due) || slot.Location() != time.UTC || !cal.previous(slot).Equal(slot) {
			t.Fatalf("slot %d: got %s want %s", i, slot, due)
		}
		if i > 0 && !cal.previous(slot.Add(-time.Nanosecond)).Equal(cursor) {
			t.Fatalf("previous instant before %s is not %s", slot, cursor)
		}
		cursor = slot
	}
	if !cal.next(cursor).IsZero() || !cal.previous(late).Equal(cursor) {
		t.Fatal("end date should include its final scheduled time")
	}
}

func TestScheduleCalendarSlots(t *testing.T) {
	for _, tt := range []struct{ zone, expr, after, want string }{
		{"UTC", "15 8 31 * *", "2026-03-31T08:15:00Z", "2026-05-31T08:15:00Z"},
		{"UTC", "0 0 29 feb *", "2096-02-29T00:00:00Z", "2104-02-29T00:00:00Z"},
		{"Asia/Shanghai", "*/15 9-11/2 * DEC mon-FRI", "2026-12-14T01:45:00Z", "2026-12-14T03:00:00Z"},
		{"Asia/Kathmandu", "0 0 * * 7", "2026-12-12T00:00:00Z", "2026-12-12T18:15:00Z"},
		{"America/New_York", "30 2 * * *", "2026-03-07T07:30:00Z", "2026-03-09T06:30:00Z"},
		{"America/New_York", "0,55 1,3 * * *", "2027-03-14T06:55:00Z", "2027-03-14T07:55:00Z"},
		{"America/New_York", "30 1 * * *", "2026-11-01T00:00:00Z", "2026-11-01T05:30:00Z"},
		{"America/New_York", "30 1 * * *", "2026-11-01T05:30:00Z", "2026-11-02T06:30:00Z"},
		{"Europe/Berlin", "30 2 * * *", "2026-10-25T00:00:00Z", "2026-10-25T00:30:00Z"},
		{"Europe/Berlin", "30 2 * * *", "2026-10-25T00:30:00Z", "2026-10-26T01:30:00Z"},
		{"Australia/Lord_Howe", "45 1 * * *", "2026-04-04T12:00:00Z", "2026-04-04T14:45:00Z"},
		{"Pacific/Apia", "0 8 * * *", "2011-12-29T18:00:00Z", "2011-12-30T18:00:00Z"},
	} {
		t.Run(tt.zone+"/"+tt.after, func(t *testing.T) {
			c := testCalendar(t, ScheduleRule{Kind: "cron", Timezone: tt.zone, Expression: tt.expr})
			after := calendarStamp(t, tt.after)
			want := calendarStamp(t, tt.want)
			if got := c.next(after); !got.Equal(want) {
				t.Fatalf("next = %s, want %s", got, want)
			}
			if got := c.previous(want); !got.Equal(want) {
				t.Fatalf("previous = %s, want %s", got, want)
			}
			if got := c.previous(want.Add(-time.Nanosecond)); got.After(after) {
				t.Fatalf("extra slot %s between %s and %s", got, after, want)
			}
		})
	}
}

func TestScheduleCalendarSingle(t *testing.T) {
	for _, at := range []string{"2026-11-01T01:30:00-04:00", "2026-11-01T01:30:00-05:00"} {
		c := testCalendar(t, ScheduleRule{Kind: "once", Timezone: "America/New_York", At: at})
		stamp := calendarStamp(t, at)
		before := stamp.Add(-time.Nanosecond)
		if !c.next(before).Equal(stamp) || !c.next(stamp).IsZero() || !c.previous(before).IsZero() || !c.previous(stamp).Equal(stamp) {
			t.Errorf("single instant with explicit offset %s was not honored", at)
		}
	}
}

func TestScheduleCalendarFoldDoesNotRepeat(t *testing.T) {
	c := testCalendar(t, ScheduleRule{Kind: "cron", Timezone: "America/New_York", Expression: "*/15 * * * *"})
	duringSecondLap := calendarStamp(t, "2026-11-01T01:12:00-05:00")
	if got := c.previous(duringSecondLap); !got.Equal(calendarStamp(t, "2026-11-01T01:45:00-04:00")) {
		t.Fatalf("expected final slot of the first 1am hour, got %s", got)
	}
	if got := c.next(duringSecondLap); !got.Equal(calendarStamp(t, "2026-11-01T02:00:00-05:00")) {
		t.Fatalf("replayed the folded hour, got %s", got)
	}
}

// Build an independent reference by walking real instants, retaining only
// the first occurrence of each civil minute. This includes non-hour shifts,
// the midnight gap in Santiago and post-2038 time-zone rules.
func TestScheduleCalendarZoneTransitions(t *testing.T) {
	for _, tc := range []struct{ zone, start string }{
		{"America/Santiago", "2026-09-05"},
		{"America/New_York", "2026-03-07"},
		{"America/New_York", "2026-10-31"},
		{"Australia/Lord_Howe", "2026-04-04"},
		{"Australia/Lord_Howe", "2026-10-03"},
		{"Pacific/Chatham", "2026-04-04"},
		{"Europe/Berlin", "2052-10-26"},
		{"Pacific/Apia", "2011-12-29"},
	} {
		t.Run(tc.zone+"/"+tc.start, func(t *testing.T) {
			start := calendarStamp(t, tc.start+"T00:00:00Z")
			end := start.AddDate(0, 0, 2)
			c := testCalendar(t, ScheduleRule{Kind: "cron", Timezone: tc.zone, Expression: "*/15 * * * *", StartDate: tc.start, EndDate: end.Format(time.DateOnly)})
			var expected []time.Time
			seen := map[string]bool{}
			for stamp := start.Add(-24 * time.Hour); stamp.Before(end.Add(48 * time.Hour)); stamp = stamp.Add(15 * time.Minute) {
				local := stamp.In(c.location)
				date := local.Format(time.DateOnly)
				key := local.Format("2006-01-02 15:04")
				if date >= tc.start && date <= c.end.Format(time.DateOnly) && !seen[key] {
					expected = append(expected, stamp)
					seen[key] = true
				}
			}
			cursor := start.Add(-24 * time.Hour)
			for i, want := range expected {
				if got := c.next(cursor); !got.Equal(want) {
					t.Fatalf("next #%d got %s want %s", i, got, want)
				}
				if got := c.previous(want); !got.Equal(want) {
					t.Fatalf("previous #%d got %s want %s", i, got, want)
				}
				if i > 0 {
					if got := c.previous(want.Add(-time.Nanosecond)); !got.Equal(cursor) {
						t.Fatalf("unexpected slot %s before %s", got, want)
					}
				}
				cursor = want
			}
			if !c.next(cursor).IsZero() {
				t.Fatal("found extra occurrence after end of rule")
			}
		})
	}
}

func TestScheduleCalendarRejectsMalformedRules(t *testing.T) {
	for _, r := range []ScheduleRule{
		{}, {Kind: "cron", Timezone: "Local", Expression: "0 0 * * *"},
		{Kind: "cron", Timezone: "Not/A_Timezone", Expression: "0 0 * * *"},
		{Kind: "cron", Timezone: "UTC", At: "2026-12-14T09:00:00Z", Expression: "0 0 * * *"},
		{Kind: "cron", Timezone: "UTC", StartDate: "2026-02-29", Expression: "0 0 * * *"},
		{Kind: "cron", Timezone: "UTC", StartDate: "2026-12-15", EndDate: "2026-12-14", Expression: "0 0 * * *"},
		{Kind: "cron", Timezone: "UTC", StartDate: "2026-12-14", EndDate: "2026-12-14", Expression: "0 0 * * 0"},
		{Kind: "once", Timezone: "UTC", At: "2026-12-14T09:00:59Z"},
		{Kind: "once", Timezone: "UTC", At: "2026-12-14T09:00:00Z", EndDate: "2026-12-14"},
		{Kind: "once", Timezone: "Asia/Shanghai", At: "2026-12-14T09:00:00Z"},
		{Kind: "once", Timezone: "Asia/Shanghai", At: "2026-12-14T09:00:00+07:60"},
		{Kind: "once", Timezone: "America/New_York", At: "2026-03-08T02:30:00-05:00"},
	} {
		if _, err := parseScheduleRule(r); err == nil {
			t.Errorf("invalid rule accepted: %+v", r)
		}
	}
	for _, expr := range []string{
		"", "0 0 0 * * *", "TZ=UTC 0 9 * * *", "@daily", "0 9 * * X", "0 9 1 * 1", "0 9 30 2 *", "0 24 * * *", "0 9 * 13 *",
		"0, 9 * * *", "-1 * * * *", "0 9 * * 9", "0 9 * * 6-1", "0//1 9 * * *", "*/0 * * * *", "*/14 * * * *",
		"0,59 0,23 * * *", "0,59 1,3,5,7,9,11,12 * * *",
		"0/9223372036854775807 * * * *", "0-9223372036854775808 * * * *", "18446744073709551616 * * * *",
	} {
		if _, err := parseScheduleRule(ScheduleRule{Kind: "cron", Timezone: "UTC", Expression: expr}); err == nil {
			t.Errorf("invalid expression accepted: %q", expr)
		}
	}
	// These slots are close on a clock face but never on adjacent days.
	testCalendar(t, ScheduleRule{Kind: "cron", Timezone: "UTC", Expression: "0,59 0,23 * * mon"})
}
