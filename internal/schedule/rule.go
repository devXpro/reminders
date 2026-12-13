// Package schedule computes when a reminder runs: a one-off instant, or a recurrence rule from a subset of
// RFC 5545 (FREQ DAILY|WEEKLY|MONTHLY|YEARLY, INTERVAL, BYDAY, BYMONTHDAY, COUNT, UNTIL) at a local time of day in
// an IANA time zone. Every computation is made on the local calendar of that zone, so a reminder at 07:30 stays at
// 07:30 across daylight saving changes. docs/SECURITY.md and docs/API.md say why this is our own code and not a
// library.
package schedule

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Freq is the FREQ of a rule.
type Freq string

// The frequencies of the subset.
const (
	Daily   Freq = "DAILY"
	Weekly  Freq = "WEEKLY"
	Monthly Freq = "MONTHLY"
	Yearly  Freq = "YEARLY"
)

// Limits of a rule.
const (
	maxInterval = 1000
	maxCount    = 10000
	maxRuleLen  = 512
)

// DayNum is one BYDAY entry: a weekday, with an ordinal within the month for MONTHLY rules (1 = first, -1 = last,
// 0 = every such weekday).
type DayNum struct {
	Day time.Weekday
	N   int
}

// Rule is a parsed recurrence rule.
type Rule struct {
	Freq       Freq
	Interval   int
	ByDay      []DayNum
	ByMonthDay []int
	Count      int
	Until      *Until
}

// Until is the UNTIL of a rule: a local date (inclusive), or an instant (inclusive) when Instant is set.
type Until struct {
	Date    time.Time // the local date at UTC midnight, when Instant is zero
	Instant time.Time // UTC, for the form YYYYMMDDTHHMMSSZ
}

var dayCodes = map[string]time.Weekday{
	"MO": time.Monday, "TU": time.Tuesday, "WE": time.Wednesday, "TH": time.Thursday,
	"FR": time.Friday, "SA": time.Saturday, "SU": time.Sunday,
}

// ParseRule parses an RRULE value of the subset ("FREQ=WEEKLY;BYDAY=MO,TU"), with or without an "RRULE:" prefix.
// Anything outside the subset is an error, never silently ignored.
func ParseRule(s string) (Rule, error) {
	r := Rule{Interval: 1}
	if len(s) > maxRuleLen {
		return r, errors.New("the rule is too long")
	}
	s = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "RRULE:")
	if s == "" {
		return r, errors.New("the rule is empty")
	}
	seen := map[string]bool{}
	for part := range strings.SplitSeq(s, ";") {
		if part == "" {
			continue
		}
		name, value, ok := strings.Cut(part, "=")
		if !ok || value == "" {
			return r, fmt.Errorf("%q is not NAME=VALUE", part)
		}
		if seen[name] {
			return r, fmt.Errorf("%s is given twice", name)
		}
		seen[name] = true
		var err error
		switch name {
		case "FREQ":
			r.Freq = Freq(value)
			if !slices.Contains([]Freq{Daily, Weekly, Monthly, Yearly}, r.Freq) {
				err = fmt.Errorf("FREQ %s is not one of DAILY, WEEKLY, MONTHLY, YEARLY", value)
			}
		case "INTERVAL":
			r.Interval, err = boundedInt(value, 1, maxInterval)
		case "COUNT":
			r.Count, err = boundedInt(value, 1, maxCount)
		case "UNTIL":
			r.Until, err = parseUntil(value)
		case "BYDAY":
			r.ByDay, err = parseByDay(value)
		case "BYMONTHDAY":
			r.ByMonthDay, err = parseByMonthDay(value)
		case "WKST":
			if value != "MO" {
				err = errors.New("only WKST=MO is supported")
			}
		default:
			err = fmt.Errorf("%s is not supported (FREQ, INTERVAL, BYDAY, BYMONTHDAY, COUNT, UNTIL)", name)
		}
		if err != nil {
			return r, err
		}
	}
	return r, r.check()
}

func (r Rule) check() error {
	switch {
	case r.Freq == "":
		return errors.New("the rule has no FREQ")
	case r.Count > 0 && r.Until != nil:
		return errors.New("COUNT and UNTIL cannot both be set")
	case r.Freq == Yearly && (len(r.ByDay) > 0 || len(r.ByMonthDay) > 0):
		return errors.New("a YEARLY rule runs on the start's month and day: no BYDAY or BYMONTHDAY")
	}
	for _, d := range r.ByDay {
		if d.N != 0 && r.Freq != Monthly {
			return errors.New("a numbered BYDAY (like 1MO or -1FR) is for MONTHLY rules only")
		}
	}
	return nil
}

func boundedInt(s string, lo, hi int) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%q is not a number from %d to %d", s, lo, hi)
	}
	return n, nil
}

func parseUntil(s string) (*Until, error) {
	if t, err := time.Parse("20060102T150405Z", s); err == nil {
		return &Until{Instant: t.UTC()}, nil
	}
	if t, err := time.Parse("20060102", s); err == nil {
		return &Until{Date: t}, nil
	}
	return nil, fmt.Errorf("UNTIL %q is not YYYYMMDD or YYYYMMDDTHHMMSSZ", s)
}

func parseByDay(s string) ([]DayNum, error) {
	var out []DayNum
	for item := range strings.SplitSeq(s, ",") {
		if len(item) < 2 {
			return nil, fmt.Errorf("BYDAY %q is not a day", item)
		}
		code, num := item[len(item)-2:], item[:len(item)-2]
		day, ok := dayCodes[code]
		if !ok {
			return nil, fmt.Errorf("BYDAY %q is not MO..SU", item)
		}
		n := 0
		if num != "" {
			var err error
			if n, err = strconv.Atoi(num); err != nil || n == 0 || n < -5 || n > 5 {
				return nil, fmt.Errorf("BYDAY %q: the number is 1..5 or -1..-5", item)
			}
		}
		d := DayNum{Day: day, N: n}
		if slices.Contains(out, d) {
			return nil, fmt.Errorf("BYDAY %q is given twice", item)
		}
		out = append(out, d)
	}
	return out, nil
}

func parseByMonthDay(s string) ([]int, error) {
	var out []int
	for item := range strings.SplitSeq(s, ",") {
		n, err := strconv.Atoi(item)
		if err != nil || n == 0 || n < -31 || n > 31 {
			return nil, fmt.Errorf("BYMONTHDAY %q is not 1..31 or -1..-31", item)
		}
		if slices.Contains(out, n) {
			return nil, fmt.Errorf("BYMONTHDAY %q is given twice", item)
		}
		out = append(out, n)
	}
	return out, nil
}

// String renders the rule back in a canonical form.
func (r Rule) String() string {
	parts := []string{"FREQ=" + string(r.Freq)}
	if r.Interval > 1 {
		parts = append(parts, "INTERVAL="+strconv.Itoa(r.Interval))
	}
	if len(r.ByDay) > 0 {
		var days []string
		for _, d := range r.ByDay {
			n := ""
			if d.N != 0 {
				n = strconv.Itoa(d.N)
			}
			days = append(days, n+weekdayCode(d.Day))
		}
		parts = append(parts, "BYDAY="+strings.Join(days, ","))
	}
	if len(r.ByMonthDay) > 0 {
		var days []string
		for _, d := range r.ByMonthDay {
			days = append(days, strconv.Itoa(d))
		}
		parts = append(parts, "BYMONTHDAY="+strings.Join(days, ","))
	}
	if r.Count > 0 {
		parts = append(parts, "COUNT="+strconv.Itoa(r.Count))
	}
	if r.Until != nil {
		if !r.Until.Instant.IsZero() {
			parts = append(parts, "UNTIL="+r.Until.Instant.Format("20060102T150405Z"))
		} else {
			parts = append(parts, "UNTIL="+r.Until.Date.Format("20060102"))
		}
	}
	return strings.Join(parts, ";")
}

func weekdayCode(d time.Weekday) string {
	for code, w := range dayCodes {
		if w == d {
			return code
		}
	}
	return ""
}
