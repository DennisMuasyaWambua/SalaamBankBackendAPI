package services

// The date arithmetic every later phase rests on, tested against a calendar
// built in the test rather than loaded: these are the rules, not the data.

import (
	"testing"
	"time"
)

// testCalendar is the Kenyan working week with a handful of real 2026
// holidays, enough to exercise a holiday next to a weekend and a run of
// consecutive non-working days.
func testCalendar() *Calendar {
	return &Calendar{
		Code:        "KE",
		Name:        "Kenya",
		WeekendMask: (1 << uint(time.Saturday)) | (1 << uint(time.Sunday)),
		holidays: map[string]string{
			"2026-01-01": "New Year's Day", // Thursday
			"2026-04-03": "Good Friday",    // Friday
			"2026-04-06": "Easter Monday",  // Monday
			"2026-05-01": "Labour Day",     // Friday
			"2026-06-01": "Madaraka Day",   // Monday
			"2026-10-20": "Mashujaa Day",   // Tuesday
			"2026-12-25": "Christmas Day",  // Friday
			"2026-12-26": "Boxing Day",     // Saturday
		},
	}
}

func TestIsBusinessDay(t *testing.T) {
	calendar := testCalendar()
	cases := []struct {
		date string
		want bool
		why  string
	}{
		{"2026-11-02", true, "an ordinary Monday"},
		{"2026-11-06", true, "an ordinary Friday"},
		{"2026-11-07", false, "Saturday"},
		{"2026-11-08", false, "Sunday"},
		{"2026-01-01", false, "New Year's Day, a Thursday"},
		{"2026-04-03", false, "Good Friday"},
		{"2026-12-25", false, "Christmas Day, a Friday"},
		{"2026-12-26", false, "Boxing Day, which is also a Saturday"},
	}
	for _, c := range cases {
		if got := calendar.IsBusinessDay(day(c.date)); got != c.want {
			t.Errorf("IsBusinessDay(%s) = %v, want %v — %s", c.date, got, c.want, c.why)
		}
	}
}

// CoB reg 14 gives the firm until the end of the next trading day to issue a
// contract note, so this is the function that deadline is read off.
func TestNextBusinessDaySkipsWeekendsAndHolidays(t *testing.T) {
	calendar := testCalendar()
	cases := []struct{ from, want, why string }{
		{"2026-11-02", "2026-11-03", "Monday to Tuesday"},
		{"2026-11-06", "2026-11-09", "Friday jumps the weekend"},
		{"2026-11-07", "2026-11-09", "Saturday to Monday"},
		{"2026-12-24", "2026-12-28", "Thursday, over Christmas, Boxing Day and the weekend"},
		{"2026-04-02", "2026-04-07", "Thursday, over Good Friday, the weekend and Easter Monday"},
		{"2026-04-30", "2026-05-04", "Thursday, over Labour Day and the weekend"},
		{"2026-10-19", "2026-10-21", "Monday, over Mashujaa Day"},
	}
	for _, c := range cases {
		got := calendar.NextBusinessDay(day(c.from)).Format(dateLayout)
		if got != c.want {
			t.Errorf("NextBusinessDay(%s) = %s, want %s — %s", c.from, got, c.want, c.why)
		}
	}
}

func TestPreviousBusinessDay(t *testing.T) {
	calendar := testCalendar()
	cases := []struct{ from, want, why string }{
		{"2026-11-03", "2026-11-02", "Tuesday back to Monday"},
		{"2026-11-09", "2026-11-06", "Monday back over the weekend"},
		{"2026-12-28", "2026-12-24", "the Monday after Christmas back to Christmas Eve"},
		{"2026-04-07", "2026-04-02", "the Tuesday after Easter back over four non-working days"},
	}
	for _, c := range cases {
		got := calendar.PreviousBusinessDay(day(c.from)).Format(dateLayout)
		if got != c.want {
			t.Errorf("PreviousBusinessDay(%s) = %s, want %s — %s", c.from, got, c.want, c.why)
		}
	}
}

// A settlement cycle counts working days, which is the whole reason this
// exists: T+3 from a Thursday is not the following Sunday.
func TestAddBusinessDaysIsASettlementCycle(t *testing.T) {
	calendar := testCalendar()
	cases := []struct {
		from string
		days int
		want string
		why  string
	}{
		{"2026-11-02", 0, "2026-11-02", "T+0 on a working day is the day itself"},
		{"2026-11-07", 0, "2026-11-09", "T+0 on a Saturday rolls to Monday: nothing settles on a Saturday"},
		{"2026-11-02", 1, "2026-11-03", "T+1 Monday to Tuesday"},
		{"2026-11-02", 3, "2026-11-05", "T+3 Monday to Thursday"},
		{"2026-11-05", 3, "2026-11-10", "T+3 Thursday, over the weekend"},
		{"2026-12-23", 3, "2026-12-29", "T+3 from Wednesday: Thu 24th, then over Christmas, Boxing Day and the weekend to Mon 28th, then Tue 29th"},
		{"2026-04-02", 1, "2026-04-07", "T+1 over Good Friday, the weekend and Easter Monday"},
		{"2026-11-05", -3, "2026-11-02", "counting back is the inverse"},
	}
	for _, c := range cases {
		got := calendar.AddBusinessDays(day(c.from), c.days).Format(dateLayout)
		if got != c.want {
			t.Errorf("AddBusinessDays(%s, %d) = %s, want %s — %s",
				c.from, c.days, got, c.want, c.why)
		}
	}
}

// Price staleness is measured in business days: a Friday price is one
// business day old on Monday, not three, and a rule of "three business days"
// applied over calendar days would declare half the book stale every weekend.
func TestBusinessDaysBetweenMeasuresStaleness(t *testing.T) {
	calendar := testCalendar()
	cases := []struct {
		from, to string
		want     int
		why      string
	}{
		{"2026-11-02", "2026-11-02", 0, "the same day"},
		{"2026-11-06", "2026-11-09", 1, "Friday to Monday is one business day"},
		{"2026-11-02", "2026-11-06", 4, "Monday to Friday"},
		{"2026-11-02", "2026-11-09", 5, "a week apart, one weekend between"},
		{"2026-12-24", "2026-12-28", 1, "over Christmas, Boxing Day and the weekend"},
		{"2026-11-09", "2026-11-06", -1, "backwards is the negative"},
	}
	for _, c := range cases {
		got := calendar.BusinessDaysBetween(day(c.from), day(c.to))
		if got != c.want {
			t.Errorf("BusinessDaysBetween(%s, %s) = %d, want %d — %s",
				c.from, c.to, got, c.want, c.why)
		}
	}
}

// A Gulf counterparty keeps a Friday-Saturday week. The mask is data, so that
// is a row to change rather than a branch to write.
func TestWeekendMaskIsData(t *testing.T) {
	gulf := &Calendar{
		Code:        "AE",
		WeekendMask: (1 << uint(time.Friday)) | (1 << uint(time.Saturday)),
		holidays:    map[string]string{},
	}
	if gulf.IsBusinessDay(day("2026-11-06")) {
		t.Error("Friday should not be a working day on a Friday-Saturday week")
	}
	if !gulf.IsBusinessDay(day("2026-11-08")) {
		t.Error("Sunday should be a working day on a Friday-Saturday week")
	}
	if got := gulf.NextBusinessDay(day("2026-11-05")).Format(dateLayout); got != "2026-11-08" {
		t.Errorf("NextBusinessDay from Thursday = %s, want 2026-11-08", got)
	}
}

// The time of day a caller happens to pass must not change the answer: every
// date in this schema is a date, not an instant.
func TestArithmeticIgnoresTimeOfDay(t *testing.T) {
	calendar := testCalendar()
	morning := time.Date(2026, 11, 6, 7, 30, 0, 0, time.UTC)
	evening := time.Date(2026, 11, 6, 23, 59, 59, 0, time.UTC)

	if a, b := calendar.NextBusinessDay(morning), calendar.NextBusinessDay(evening); !a.Equal(b) {
		t.Errorf("NextBusinessDay varies with the clock: %s vs %s", a, b)
	}
	if got := calendar.AddBusinessDays(evening, 1).Format(dateLayout); got != "2026-11-09" {
		t.Errorf("AddBusinessDays(Friday evening, 1) = %s, want 2026-11-09", got)
	}
}

// Good Friday and Easter Monday are public holidays known decades ahead, so
// the computus is checked against dates that can be looked up rather than
// trusted.
func TestEasterSunday(t *testing.T) {
	cases := map[int]string{
		2024: "2024-03-31",
		2025: "2025-04-20",
		2026: "2026-04-05",
		2027: "2027-03-28",
		2028: "2028-04-16",
		2029: "2029-04-01",
		2030: "2030-04-21",
	}
	for year, want := range cases {
		if got := easterSunday(year).Format(dateLayout); got != want {
			t.Errorf("easterSunday(%d) = %s, want %s", year, got, want)
		}
	}

	// And the two holidays that hang off it, for the year the tests above use.
	easter := easterSunday(2026)
	if got := easter.AddDate(0, 0, -2).Format(dateLayout); got != "2026-04-03" {
		t.Errorf("Good Friday 2026 = %s, want 2026-04-03", got)
	}
	if got := easter.AddDate(0, 0, 1).Format(dateLayout); got != "2026-04-06" {
		t.Errorf("Easter Monday 2026 = %s, want 2026-04-06", got)
	}
}

// The seeded weekend mask has to agree with the working week the rest of
// these tests assume.
func TestSeededWeekendMaskIsSaturdayAndSunday(t *testing.T) {
	mask := (1 << uint(time.Saturday)) | (1 << uint(time.Sunday))
	if mask != 65 {
		t.Fatalf("Saturday+Sunday mask = %d, want 65", mask)
	}
	calendar := &Calendar{WeekendMask: mask, holidays: map[string]string{}}
	for _, weekday := range []time.Weekday{
		time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday,
	} {
		if calendar.WeekendMask&(1<<uint(weekday)) != 0 {
			t.Errorf("%s should be a working day", weekday)
		}
	}
}
