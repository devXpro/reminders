package schedule

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func warsaw(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Warsaw")
	require.NoError(t, err)
	return loc
}

func at(t *testing.T, zone, s string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	require.NoError(t, err)
	v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	require.NoError(t, err)
	return v
}

func fmtAll(ts []time.Time, loc *time.Location) []string {
	out := []string{}
	for _, t := range ts {
		out = append(out, t.In(loc).Format("2006-01-02 15:04 MST"))
	}
	return out
}

func TestAfter(t *testing.T) {
	w := warsaw(t)
	ms := func(s string) int64 { return at(t, "Europe/Warsaw", s).UnixMilli() }
	tests := []struct {
		name  string
		s     Schedule
		after string
		n     int
		want  []string
	}{
		{
			name:  "weekdays across the spring change keep 07:30 local",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR", Time: "07:30", Start: ms("2026-03-01 00:00")},
			after: "2026-03-27 08:00", n: 3,
			want: []string{"2026-03-30 07:30 CEST", "2026-03-31 07:30 CEST", "2026-04-01 07:30 CEST"},
		},
		{
			name:  "daily across the spring change: the day before is CET, the day of is CEST",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "07:30", Start: ms("2026-03-01 00:00")},
			after: "2026-03-28 00:00", n: 2,
			want: []string{"2026-03-28 07:30 CET", "2026-03-29 07:30 CEST"},
		},
		{
			name:  "02:30 does not exist on 29 Mar 2026: it is 03:30 with the offset before the gap",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "02:30", Start: ms("2026-03-01 00:00")},
			after: "2026-03-28 12:00", n: 2,
			want: []string{"2026-03-29 03:30 CEST", "2026-03-30 02:30 CEST"},
		},
		{
			name:  "02:30 happens twice on 25 Oct 2026: the first one (CEST)",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "02:30", Start: ms("2026-10-01 00:00")},
			after: "2026-10-24 12:00", n: 2,
			want: []string{"2026-10-25 02:30 CEST", "2026-10-26 02:30 CET"},
		},
		{
			name:  "daily across the autumn change keeps 07:30",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "07:30", Start: ms("2026-10-01 00:00")},
			after: "2026-10-24 08:00", n: 2,
			want: []string{"2026-10-25 07:30 CET", "2026-10-26 07:30 CET"},
		},
		{
			name:  "every 2 weeks on Monday, aligned to the start's week",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=WEEKLY;INTERVAL=2;BYDAY=MO", Time: "09:00", Start: ms("2026-11-30 00:00")},
			after: "2026-11-29 00:00", n: 3,
			want: []string{"2026-11-30 09:00 CET", "2026-12-14 09:00 CET", "2026-12-28 09:00 CET"},
		},
		{
			name:  "weekly without BYDAY runs on the start's weekday",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=WEEKLY", Time: "18:00", Start: ms("2026-12-02 00:00")},
			after: "2026-11-28 00:00", n: 2,
			want: []string{"2026-12-02 18:00 CET", "2026-12-09 18:00 CET"},
		},
		{
			name:  "monthly on the 31st skips the shorter months",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=MONTHLY;BYMONTHDAY=31", Time: "10:00", Start: ms("2026-01-01 00:00")},
			after: "2026-01-01 00:00", n: 3,
			want: []string{"2026-01-31 10:00 CET", "2026-03-31 10:00 CEST", "2026-05-31 10:00 CEST"},
		},
		{
			name:  "monthly on the last day",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=MONTHLY;BYMONTHDAY=-1", Time: "20:00", Start: ms("2027-01-01 00:00")},
			after: "2027-01-01 00:00", n: 3,
			want: []string{"2027-01-31 20:00 CET", "2027-02-28 20:00 CET", "2027-03-31 20:00 CEST"},
		},
		{
			name:  "monthly on the last Friday",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=MONTHLY;BYDAY=-1FR", Time: "16:00", Start: ms("2026-11-01 00:00")},
			after: "2026-11-01 00:00", n: 2,
			want: []string{"2026-11-27 16:00 CET", "2026-12-25 16:00 CET"},
		},
		{
			name:  "monthly on the 2nd Tuesday",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=MONTHLY;BYDAY=2TU", Time: "08:15", Start: ms("2026-12-01 00:00")},
			after: "2026-12-01 00:00", n: 2,
			want: []string{"2026-12-08 08:15 CET", "2027-01-12 08:15 CET"},
		},
		{
			name:  "monthly without BYDAY or BYMONTHDAY runs on the start's day",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=MONTHLY;INTERVAL=3", Time: "12:00", Start: ms("2026-12-15 00:00")},
			after: "2026-12-01 00:00", n: 2,
			want: []string{"2026-12-15 12:00 CET", "2027-03-15 12:00 CET"},
		},
		{
			name:  "yearly on 29 Feb runs in leap years only",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=YEARLY", Time: "09:00", Start: ms("2028-02-29 00:00")},
			after: "2026-01-01 00:00", n: 2,
			want: []string{"2028-02-29 09:00 CET", "2032-02-29 09:00 CET"},
		},
		{
			name:  "COUNT counts from the start, even the runs before 'after'",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY;COUNT=3", Time: "07:00", Start: ms("2026-12-01 00:00")},
			after: "2026-12-02 08:00", n: 5,
			want: []string{"2026-12-03 07:00 CET"},
		},
		{
			name:  "UNTIL as a local date is inclusive",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY;UNTIL=20261203", Time: "07:00", Start: ms("2026-12-01 00:00")},
			after: "2026-11-30 00:00", n: 5,
			want: []string{"2026-12-01 07:00 CET", "2026-12-02 07:00 CET", "2026-12-03 07:00 CET"},
		},
		{
			name:  "UNTIL as an instant is inclusive",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY;UNTIL=20261202T060000Z", Time: "07:00", Start: ms("2026-12-01 00:00")},
			after: "2026-11-30 00:00", n: 5,
			want: []string{"2026-12-01 07:00 CET", "2026-12-02 07:00 CET"},
		},
		{
			name:  "every 3 days from the start",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY;INTERVAL=3", Time: "21:00", Start: ms("2026-12-01 00:00")},
			after: "2026-12-05 00:00", n: 2,
			want: []string{"2026-12-07 21:00 CET", "2026-12-10 21:00 CET"},
		},
		{
			name:  "a run at the exact 'after' instant is not after it",
			s:     Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "07:30", Start: ms("2026-12-01 00:00")},
			after: "2026-12-02 07:30", n: 1,
			want: []string{"2026-12-03 07:30 CET"},
		},
		{
			name:  "a one-off in the future",
			s:     Schedule{Zone: "Europe/Warsaw", Once: ms("2026-12-24 18:00")},
			after: "2026-12-01 00:00", n: 3,
			want: []string{"2026-12-24 18:00 CET"},
		},
		{
			name:  "a one-off in the past has no run",
			s:     Schedule{Zone: "Europe/Warsaw", Once: ms("2026-11-24 18:00")},
			after: "2026-12-01 00:00", n: 3,
			want: []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := Parse(tt.s)
			require.NoError(t, err)
			got := p.After(at(t, "Europe/Warsaw", tt.after), tt.n)
			assert.Equal(t, tt.want, fmtAll(got, w))
		})
	}
}

func TestAfterOtherZone(t *testing.T) {
	// New York changes on other dates (8 Mar and 1 Nov 2026): the local time holds there too.
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	p, err := Parse(Schedule{Zone: "America/New_York", RRule: "FREQ=DAILY", Time: "07:30",
		Start: at(t, "America/New_York", "2026-03-01 00:00").UnixMilli()})
	require.NoError(t, err)
	got := p.After(at(t, "America/New_York", "2026-03-07 12:00"), 2)
	assert.Equal(t, []string{"2026-03-08 07:30 EDT", "2026-03-09 07:30 EDT"}, fmtAll(got, ny))
}

func TestLocalTimeGapAndOverlap(t *testing.T) {
	w := warsaw(t)
	d := time.Date(2026, 3, 29, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, "2026-03-29T01:30:00Z", LocalTime(w, d, 2, 30).UTC().Format(time.RFC3339))
	assert.Equal(t, "2026-03-29T00:59:00Z", LocalTime(w, d, 1, 59).UTC().Format(time.RFC3339))
	assert.Equal(t, "2026-03-29T01:00:00Z", LocalTime(w, d, 3, 0).UTC().Format(time.RFC3339))
	d = time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, "2026-10-25T00:30:00Z", LocalTime(w, d, 2, 30).UTC().Format(time.RFC3339), "the first 02:30")
	assert.Equal(t, "2026-10-25T02:00:00Z", LocalTime(w, d, 3, 0).UTC().Format(time.RFC3339))
}

func TestParseRuleErrors(t *testing.T) {
	for _, s := range []string{
		"", "FREQ=HOURLY", "FREQ=DAILY;BYHOUR=7", "FREQ=DAILY;INTERVAL=0", "FREQ=DAILY;COUNT=2;UNTIL=20261201",
		"FREQ=WEEKLY;BYDAY=1MO", "FREQ=YEARLY;BYMONTHDAY=1", "FREQ=MONTHLY;BYMONTHDAY=32", "FREQ=MONTHLY;BYDAY=6MO",
		"FREQ=DAILY;FREQ=DAILY", "INTERVAL=2", "FREQ=DAILY;BYDAY=XX", "FREQ=DAILY;UNTIL=tomorrow", "FREQ=DAILY;WKST=SU",
		"FREQ", "FREQ=WEEKLY;BYDAY=MO,MO",
	} {
		_, err := ParseRule(s)
		assert.Error(t, err, s)
	}
}

func TestParseRuleCanonical(t *testing.T) {
	r, err := ParseRule("rrule:freq=monthly;byday=-1fr,2tu;interval=2;count=5")
	require.NoError(t, err)
	assert.Equal(t, "FREQ=MONTHLY;INTERVAL=2;BYDAY=-1FR,2TU;COUNT=5", r.String())
}

func TestParseSchedule(t *testing.T) {
	for _, s := range []Schedule{
		{Zone: "", Once: 1},
		{Zone: "Mars/Olympus", Once: 1},
		{Zone: "Local", Once: 1},
		{Zone: "Europe/Warsaw"},
		{Zone: "Europe/Warsaw", Once: 1, RRule: "FREQ=DAILY", Time: "07:00"},
		{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY"},
		{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "7:00"},
		{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "24:00"},
		{Zone: "Europe/Warsaw", Once: -5},
	} {
		_, err := Parse(s)
		assert.Error(t, err, "%+v", s)
	}
	p, err := Parse(Schedule{Zone: "Europe/Warsaw", Once: 1764950400000, Time: "07:00", Start: 5})
	require.NoError(t, err)
	assert.Equal(t, Schedule{Zone: "Europe/Warsaw", Once: 1764950400000}, p.Normal())
}

func TestPhrase(t *testing.T) {
	start := at(t, "Europe/Warsaw", "2026-12-01 00:00").UnixMilli() // a Tuesday
	tests := map[string]string{
		"FREQ=DAILY":                          "Every day",
		"FREQ=DAILY;INTERVAL=3":               "Every 3 days",
		"FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR":    "Every weekday",
		"FREQ=WEEKLY;BYDAY=SU,SA":             "Every weekend",
		"FREQ=WEEKLY;BYDAY=FR,MO,WE":          "Every Mon, Wed and Fri",
		"FREQ=WEEKLY;INTERVAL=2;BYDAY=MO":     "Every 2 weeks on Mon",
		"FREQ=WEEKLY":                         "Every week on Tue",
		"FREQ=MONTHLY;BYMONTHDAY=15":          "Every month on the 15th",
		"FREQ=MONTHLY;BYMONTHDAY=-1":          "Every month on the last day",
		"FREQ=MONTHLY;BYDAY=-1FR":             "Every month on the last Fri",
		"FREQ=MONTHLY;INTERVAL=2;BYDAY=2TU":   "Every 2 months on the 2nd Tue",
		"FREQ=MONTHLY":                        "Every month on the 1st",
		"FREQ=YEARLY":                         "Every year on 1 Dec",
		"FREQ=DAILY;COUNT=10":                 "Every day, 10 times",
		"FREQ=WEEKLY;BYDAY=SA;UNTIL=20261231": "Every Sat, until 31 Dec 2026",
	}
	for rule, want := range tests {
		p, err := Parse(Schedule{Zone: "Europe/Warsaw", RRule: rule, Time: "07:30", Start: start})
		require.NoError(t, err, rule)
		assert.Equal(t, want, p.Phrase(), rule)
	}
	p, err := Parse(Schedule{Zone: "Europe/Warsaw", Once: start})
	require.NoError(t, err)
	assert.Equal(t, "Once", p.Phrase())
}

func TestWords(t *testing.T) {
	w := warsaw(t)
	now := at(t, "Europe/Warsaw", "2026-11-28 10:00")
	assert.Equal(t, "Tue 1 Dec 07:30 Europe/Warsaw", Words(at(t, "Europe/Warsaw", "2026-12-01 07:30"), w, now))
	assert.Equal(t, "Fri 1 Jan 2027 07:30 Europe/Warsaw", Words(at(t, "Europe/Warsaw", "2027-01-01 07:30"), w, now))
}
