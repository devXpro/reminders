package schedule

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// DefaultZone is the zone of a person who never chose one.
const DefaultZone = "Europe/Warsaw"

// scanDays bounds how far ahead a rule is searched for its next run: a rule that does not run within 100 years
// of its start (or of now) has no next run.
const scanDays = 366 * 100

const day = 24 * time.Hour

// Schedule is when a reminder runs. Exactly one of Once and RRule is set.
type Schedule struct {
	Zone  string `json:"zone" bson:"zone"`                       // IANA, required
	Once  int64  `json:"once,omitempty" bson:"once,omitempty"`   // a one-off, Unix ms
	RRule string `json:"rrule,omitempty" bson:"rrule,omitempty"` // the subset of RFC 5545
	Time  string `json:"time,omitempty" bson:"time,omitempty"`   // HH:MM local, with RRule
	Start int64  `json:"start,omitempty" bson:"start,omitempty"` // Unix ms: the first local day the rule may run
}

// Parsed is a validated schedule, ready to compute runs.
type Parsed struct {
	S      Schedule
	Loc    *time.Location
	Rule   Rule // with RRule
	Hour   int
	Minute int
}

// Parse validates s and returns it ready for computing. Errors are in words for a person.
func Parse(s Schedule) (Parsed, error) {
	p := Parsed{S: s}
	if s.Zone == "" {
		return p, errors.New("the time zone is missing")
	}
	loc, err := LoadZone(s.Zone)
	if err != nil {
		return p, err
	}
	p.Loc = loc
	switch {
	case s.Once != 0 && s.RRule != "":
		return p, errors.New("a schedule is either once or a repeat rule, not both")
	case s.Once < 0 || s.Start < 0:
		return p, errors.New("a time cannot be negative")
	case s.Once > 0:
		return p, nil
	case s.RRule == "":
		return p, errors.New("the schedule has neither once nor a repeat rule")
	}
	if p.Rule, err = ParseRule(s.RRule); err != nil {
		return p, fmt.Errorf("the repeat rule: %w", err)
	}
	if p.Hour, p.Minute, err = ParseClock(s.Time); err != nil {
		return p, err
	}
	return p, nil
}

// LoadZone loads an IANA zone by name. "Local" and the empty name are refused: a reminder's zone is explicit.
func LoadZone(name string) (*time.Location, error) {
	if name == "" || name == "Local" || len(name) > 64 {
		return nil, fmt.Errorf("%q is not an IANA time zone like Europe/Warsaw", name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("%q is not an IANA time zone like Europe/Warsaw", name)
	}
	return loc, nil
}

// ParseClock parses "HH:MM" (24 h).
func ParseClock(s string) (hour, minute int, err error) {
	t, err := time.Parse("15:04", s)
	if err != nil || len(s) != 5 {
		return 0, 0, fmt.Errorf("the time %q is not HH:MM (24 h)", s)
	}
	return t.Hour(), t.Minute(), nil
}

// Normal returns the schedule as it is stored: the Time and Start of a one-off are dropped, and the rule is
// written in its canonical form.
func (p Parsed) Normal() Schedule {
	s := p.S
	if s.Once > 0 {
		s.Time, s.Start = "", 0
		return s
	}
	s.RRule = p.Rule.String()
	return s
}

// IsOnce reports whether the schedule is a one-off.
func (p Parsed) IsOnce() bool { return p.S.Once > 0 }

// After returns up to n runs strictly after t, in order.
func (p Parsed) After(t time.Time, n int) []time.Time {
	if n <= 0 {
		return nil
	}
	if p.IsOnce() {
		if at := time.UnixMilli(p.S.Once); at.After(t) {
			return []time.Time{at}
		}
		return nil
	}
	anchor := civil(t.In(p.Loc))
	if p.S.Start > 0 {
		anchor = civil(time.UnixMilli(p.S.Start).In(p.Loc))
	}
	from := anchor
	if p.Rule.Count == 0 { // without COUNT only the dates near t matter; matching is arithmetic from the anchor
		if near := civil(t.In(p.Loc)).Add(-day); near.After(from) {
			from = near
		}
	}
	var out []time.Time
	count := 0
	for d, i := from, 0; i < scanDays; d, i = d.Add(day), i+1 {
		if !p.Rule.matches(d, anchor) {
			continue
		}
		at := LocalTime(p.Loc, d, p.Hour, p.Minute)
		count++
		if p.Rule.Count > 0 && count > p.Rule.Count {
			break
		}
		if u := p.Rule.Until; u != nil && (u.Instant.IsZero() && d.After(u.Date) || !u.Instant.IsZero() && at.After(u.Instant)) {
			break
		}
		if at.After(t) {
			if out = append(out, at); len(out) == n {
				break
			}
		}
	}
	return out
}

// civil is the local calendar date of t as midnight UTC, so that day arithmetic is exact.
func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// Civil returns the local calendar date of t in loc as midnight UTC.
func Civil(t time.Time, loc *time.Location) time.Time { return civil(t.In(loc)) }

// LocalTime is the instant of the wall clock hour:minute on the civil date d in loc, by the rules of RFC 5545
// §3.3.5: a time that falls in a gap (spring forward) is taken with the offset before the gap (02:30 becomes
// 03:30), and a time that occurs twice (fall back) is its first occurrence.
func LocalTime(loc *time.Location, d time.Time, hour, minute int) time.Time {
	wall := time.Date(d.Year(), d.Month(), d.Day(), hour, minute, 0, 0, time.UTC)
	for _, probe := range []time.Time{wall.Add(-12 * time.Hour), wall.Add(12 * time.Hour)} {
		_, off := probe.In(loc).Zone()
		at := wall.Add(-time.Duration(off) * time.Second)
		l := at.In(loc)
		if l.Year() == d.Year() && l.Month() == d.Month() && l.Day() == d.Day() && l.Hour() == hour && l.Minute() == minute {
			return at
		}
	}
	_, off := wall.Add(-12 * time.Hour).In(loc).Zone()
	return wall.Add(-time.Duration(off) * time.Second)
}

// matches reports whether the rule runs on civil date d, for a rule anchored at the civil date anchor (d is
// never before anchor).
func (r Rule) matches(d, anchor time.Time) bool {
	if d.Before(anchor) {
		return false
	}
	switch r.Freq {
	case Daily:
		if int(d.Sub(anchor)/day)%r.Interval != 0 {
			return false
		}
	case Weekly:
		weeks := int(weekStart(d).Sub(weekStart(anchor)) / day / 7)
		if weeks%r.Interval != 0 {
			return false
		}
		if len(r.ByDay) == 0 && d.Weekday() != anchor.Weekday() {
			return false
		}
	case Monthly:
		months := (d.Year()-anchor.Year())*12 + int(d.Month()-anchor.Month())
		if months%r.Interval != 0 {
			return false
		}
		if len(r.ByDay) == 0 && len(r.ByMonthDay) == 0 && d.Day() != anchor.Day() {
			return false
		}
	case Yearly:
		if (d.Year()-anchor.Year())%r.Interval != 0 || d.Month() != anchor.Month() || d.Day() != anchor.Day() {
			return false
		}
	}
	return r.matchesByDay(d) && r.matchesByMonthDay(d)
}

func (r Rule) matchesByDay(d time.Time) bool {
	if len(r.ByDay) == 0 {
		return true
	}
	last := daysIn(d)
	for _, b := range r.ByDay {
		if b.Day != d.Weekday() {
			continue
		}
		switch {
		case b.N == 0:
			return true
		case b.N > 0 && (d.Day()-1)/7+1 == b.N:
			return true
		case b.N < 0 && (last-d.Day())/7+1 == -b.N:
			return true
		}
	}
	return false
}

func (r Rule) matchesByMonthDay(d time.Time) bool {
	if len(r.ByMonthDay) == 0 {
		return true
	}
	last := daysIn(d)
	for _, n := range r.ByMonthDay {
		if n > 0 && d.Day() == n || n < 0 && d.Day() == last+n+1 {
			return true
		}
	}
	return false
}

func weekStart(d time.Time) time.Time {
	return d.Add(-time.Duration((int(d.Weekday())+6)%7) * day) // weeks start on Monday (WKST=MO)
}

func daysIn(d time.Time) int {
	return time.Date(d.Year(), d.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// Words is a time as a person reads it, language-neutral: "Mon 1 Dec 07:30 Europe/Warsaw", with the year when it
// is not the year of now.
func Words(t time.Time, loc *time.Location, now time.Time) string {
	l := t.In(loc)
	layout := "Mon 2 Jan 15:04"
	if l.Year() != now.In(loc).Year() {
		layout = "Mon 2 Jan 2006 15:04"
	}
	return l.Format(layout) + " " + loc.String()
}

// Phrase is a short English phrase for the repeat ("Every weekday"), or "Once" for a one-off.
func (p Parsed) Phrase() string {
	if p.IsOnce() {
		return "Once"
	}
	r := p.Rule
	var b strings.Builder
	switch r.Freq {
	case Daily:
		b.WriteString(every(r.Interval, "day", "days"))
		if len(r.ByDay) > 0 {
			b.WriteString(" on " + dayList(r.ByDay))
		}
	case Weekly:
		switch {
		case r.Interval == 1 && sameDays(r.ByDay, weekdays):
			b.WriteString("Every weekday")
		case r.Interval == 1 && sameDays(r.ByDay, weekend):
			b.WriteString("Every weekend")
		case r.Interval == 1 && len(r.ByDay) == 7:
			b.WriteString("Every day")
		case r.Interval == 1 && len(r.ByDay) > 0:
			b.WriteString("Every " + dayList(r.ByDay))
		case len(r.ByDay) > 0:
			b.WriteString(every(r.Interval, "week", "weeks") + " on " + dayList(r.ByDay))
		case p.S.Start > 0:
			b.WriteString(every(r.Interval, "week", "weeks") + " on " + time.UnixMilli(p.S.Start).In(p.Loc).Format("Mon"))
		default:
			b.WriteString(every(r.Interval, "week", "weeks"))
		}
	case Monthly:
		b.WriteString(every(r.Interval, "month", "months"))
		switch {
		case len(r.ByMonthDay) > 0:
			var days []string
			for _, n := range r.ByMonthDay {
				days = append(days, monthDay(n))
			}
			b.WriteString(" on the " + join(days))
		case len(r.ByDay) > 0:
			var days []string
			for _, d := range r.ByDay {
				days = append(days, ordinalDay(d))
			}
			b.WriteString(" on the " + join(days))
		case p.S.Start > 0:
			b.WriteString(" on the " + ordinal(time.UnixMilli(p.S.Start).In(p.Loc).Day()))
		}
	case Yearly:
		b.WriteString(every(r.Interval, "year", "years"))
		if p.S.Start > 0 {
			b.WriteString(" on " + time.UnixMilli(p.S.Start).In(p.Loc).Format("2 Jan"))
		}
	}
	if r.Count > 0 {
		fmt.Fprintf(&b, ", %d times", r.Count)
	}
	if r.Until != nil {
		if r.Until.Instant.IsZero() {
			b.WriteString(", until " + r.Until.Date.Format("2 Jan 2006"))
		} else {
			b.WriteString(", until " + r.Until.Instant.In(p.Loc).Format("2 Jan 2006"))
		}
	}
	return b.String()
}

var (
	weekdays = []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}
	weekend  = []time.Weekday{time.Saturday, time.Sunday}
)

func sameDays(by []DayNum, want []time.Weekday) bool {
	if len(by) != len(want) {
		return false
	}
	for _, w := range want {
		found := false
		for _, b := range by {
			found = found || b.Day == w && b.N == 0
		}
		if !found {
			return false
		}
	}
	return true
}

func every(n int, one, many string) string {
	if n == 1 {
		return "Every " + one
	}
	return fmt.Sprintf("Every %d %s", n, many)
}

func dayList(by []DayNum) string {
	var names []string
	for _, d := range sortedDays(by) {
		names = append(names, d.Day.String()[:3])
	}
	return join(names)
}

func sortedDays(by []DayNum) []DayNum {
	out := slices.Clone(by)
	key := func(d DayNum) int { return (int(d.Day)+6)%7*20 + d.N + 10 } // Monday first
	slices.SortStableFunc(out, func(a, b DayNum) int { return key(a) - key(b) })
	return out
}

func ordinalDay(d DayNum) string {
	name := d.Day.String()[:3]
	switch {
	case d.N == 0:
		return "every " + name
	case d.N == -1:
		return "last " + name
	case d.N < 0:
		return ordinal(-d.N) + " last " + name
	}
	return ordinal(d.N) + " " + name
}

func monthDay(n int) string {
	switch {
	case n == -1:
		return "last day"
	case n < 0:
		return ordinal(-n) + " last day"
	}
	return ordinal(n)
}

func ordinal(n int) string {
	suffix := "th"
	switch {
	case n%100 >= 11 && n%100 <= 13:
	case n%10 == 1:
		suffix = "st"
	case n%10 == 2:
		suffix = "nd"
	case n%10 == 3:
		suffix = "rd"
	}
	return fmt.Sprintf("%d%s", n, suffix)
}

func join(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}
