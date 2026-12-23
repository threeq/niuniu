package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

const (
	BotScheduleHourly   = "hourly"
	BotScheduleDaily    = "daily"
	BotScheduleWeekdays = "weekdays"
	BotScheduleWeekly   = "weekly"
	BotScheduleCron     = "cron"
	BotScheduleRRule    = "rrule"
)

var ErrBotAutomationInvalidSchedule = errors.New("invalid bot automation schedule spec")

// BotWeekdays accepts ISO weekdays as numbers (1=Mon..7=Sun) or names
// ("mon"/"monday"). "sun" and 0 normalize to 7 (ISO Sunday).
type BotWeekdays []int

func (w *BotWeekdays) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	out := make([]int, 0, len(raw))
	for _, item := range raw {
		var n int
		if err := json.Unmarshal(item, &n); err == nil {
			if n == 0 {
				n = 7
			}
			if n < 1 || n > 7 {
				return fmt.Errorf("weekday %d out of range", n)
			}
			out = append(out, n)
			continue
		}
		var s string
		if err := json.Unmarshal(item, &s); err != nil {
			return fmt.Errorf("invalid weekday %s", string(item))
		}
		iso, ok := parseWeekdayName(s)
		if !ok {
			return fmt.Errorf("invalid weekday %q", s)
		}
		out = append(out, iso)
	}
	*w = BotWeekdays(out)
	return nil
}

func parseWeekdayName(s string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "mon", "monday", "1":
		return 1, true
	case "tue", "tues", "tuesday", "2":
		return 2, true
	case "wed", "wednesday", "3":
		return 3, true
	case "thu", "thur", "thurs", "thursday", "4":
		return 4, true
	case "fri", "friday", "5":
		return 5, true
	case "sat", "saturday", "6":
		return 6, true
	case "sun", "sunday", "7":
		return 7, true
	}
	return 0, false
}

// BotScheduleSpec is the parsed schedule_spec JSON. An empty Type means the
// automation has no time-based schedule.
type BotScheduleSpec struct {
	Type      string      `json:"type"`
	Interval  int         `json:"interval,omitempty"`
	Minute    *int        `json:"minute,omitempty"`
	Time      string      `json:"time,omitempty"`
	Weekdays  BotWeekdays `json:"weekdays,omitempty"`
	Cron      string      `json:"cron,omitempty"`
	CronExpr  string      `json:"cron_expr,omitempty"`
	RRule     string      `json:"rrule,omitempty"`
	RRuleExpr string      `json:"rrule_expr,omitempty"`
	Timezone  string      `json:"timezone,omitempty"`

	hour   int
	minute int
	rrule  *botRRule
}

// ParseBotScheduleSpec validates and normalizes a schedule_spec JSON value.
// Empty input or "{}" returns a zero spec (no schedule).
func ParseBotScheduleSpec(raw string) (BotScheduleSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return BotScheduleSpec{}, nil
	}
	var spec BotScheduleSpec
	if err := json.Unmarshal([]byte(trimmed), &spec); err != nil {
		return BotScheduleSpec{}, fmt.Errorf("%w: %v", ErrBotAutomationInvalidSchedule, err)
	}
	spec.Type = strings.ToLower(strings.TrimSpace(spec.Type))
	if spec.Cron == "" {
		spec.Cron = spec.CronExpr
	}
	spec.CronExpr = ""
	if spec.RRule == "" {
		spec.RRule = spec.RRuleExpr
	}
	spec.RRuleExpr = ""
	if err := spec.normalize(); err != nil {
		return BotScheduleSpec{}, err
	}
	return spec, nil
}

func (s *BotScheduleSpec) normalize() error {
	if s.Timezone != "" {
		if _, err := time.LoadLocation(s.Timezone); err != nil {
			return fmt.Errorf("%w: invalid timezone %q", ErrBotAutomationInvalidSchedule, s.Timezone)
		}
	}
	switch s.Type {
	case "":
		return nil
	case BotScheduleHourly:
		if s.Interval == 0 {
			s.Interval = 1
		}
		if s.Interval < 1 || s.Interval > 24 {
			return fmt.Errorf("%w: hourly interval must be between 1 and 24", ErrBotAutomationInvalidSchedule)
		}
		m := 0
		if s.Minute != nil {
			m = *s.Minute
		}
		if m < 0 || m > 59 {
			return fmt.Errorf("%w: minute must be between 0 and 59", ErrBotAutomationInvalidSchedule)
		}
		s.minute = m
	case BotScheduleDaily, BotScheduleWeekdays, BotScheduleWeekly:
		h, m, err := parseScheduleTime(s.Time)
		if err != nil {
			return err
		}
		s.hour, s.minute = h, m
		if s.Type == BotScheduleWeekdays {
			s.Weekdays = BotWeekdays{1, 2, 3, 4, 5}
		}
		if s.Type == BotScheduleWeekly {
			if len(s.Weekdays) == 0 {
				s.Weekdays = BotWeekdays{1}
			}
			seen := map[int]bool{}
			out := make([]int, 0, len(s.Weekdays))
			for _, d := range s.Weekdays {
				if d < 1 || d > 7 {
					return fmt.Errorf("%w: weekday %d out of range", ErrBotAutomationInvalidSchedule, d)
				}
				if !seen[d] {
					seen[d] = true
					out = append(out, d)
				}
			}
			sort.Ints(out)
			s.Weekdays = BotWeekdays(out)
		}
	case BotScheduleCron:
		expr := strings.TrimSpace(s.Cron)
		if expr == "" {
			return fmt.Errorf("%w: cron expression is required", ErrBotAutomationInvalidSchedule)
		}
		expr = withCronTimezone(s.Timezone, expr)
		if _, err := cron.ParseStandard(expr); err != nil {
			return fmt.Errorf("%w: %v", ErrBotAutomationInvalidSchedule, err)
		}
		s.Cron = expr
	case BotScheduleRRule:
		rule := strings.TrimSpace(s.RRule)
		if rule == "" {
			return fmt.Errorf("%w: rrule expression is required", ErrBotAutomationInvalidSchedule)
		}
		parsed, err := parseBotRRule(rule)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrBotAutomationInvalidSchedule, err)
		}
		s.rrule = parsed
		s.RRule = rule
	default:
		return fmt.Errorf("%w: unsupported schedule type %q", ErrBotAutomationInvalidSchedule, s.Type)
	}
	return nil
}

func parseScheduleTime(raw string) (int, int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, 0, nil
	}
	parts := strings.Split(raw, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, 0, fmt.Errorf("%w: time must be HH:MM", ErrBotAutomationInvalidSchedule)
	}
	h, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || h < 0 || h > 23 {
		return 0, 0, fmt.Errorf("%w: invalid hour", ErrBotAutomationInvalidSchedule)
	}
	m, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("%w: invalid minute", ErrBotAutomationInvalidSchedule)
	}
	return h, m, nil
}

func withCronTimezone(tz, expr string) string {
	if tz == "" {
		return expr
	}
	if strings.HasPrefix(expr, "CRON_TZ=") || strings.HasPrefix(expr, "TZ=") {
		return expr
	}
	return "CRON_TZ=" + tz + " " + expr
}

func (s BotScheduleSpec) IsRRule() bool {
	return s.Type == BotScheduleRRule
}

// CronExpression returns the 5-field cron expression for cron-compatible specs.
// RRULE specs return ok=false and are driven by one-shot timers instead.
func (s BotScheduleSpec) CronExpression() (string, bool) {
	switch s.Type {
	case BotScheduleHourly:
		expr := fmt.Sprintf("%d * * * *", s.minute)
		if s.Interval > 1 {
			expr = fmt.Sprintf("%d */%d * * *", s.minute, s.Interval)
		}
		return withCronTimezone(s.Timezone, expr), true
	case BotScheduleDaily:
		return withCronTimezone(s.Timezone, fmt.Sprintf("%d %d * * *", s.minute, s.hour)), true
	case BotScheduleWeekdays:
		return withCronTimezone(s.Timezone, fmt.Sprintf("%d %d * * 1-5", s.minute, s.hour)), true
	case BotScheduleWeekly:
		dows := make([]string, 0, len(s.Weekdays))
		for _, d := range s.Weekdays {
			// cron: 0=Sunday..6=Saturday; ISO: 1=Monday..7=Sunday.
			if d == 7 {
				dows = append(dows, "0")
			} else {
				dows = append(dows, strconv.Itoa(d))
			}
		}
		return withCronTimezone(s.Timezone, fmt.Sprintf("%d %d * * %s", s.minute, s.hour, strings.Join(dows, ","))), true
	case BotScheduleCron:
		return s.Cron, true
	default:
		return "", false
	}
}

// MarshalJSON returns a compact canonical representation of the normalized spec.
func (s BotScheduleSpec) MarshalJSON() ([]byte, error) {
	if s.Type == "" {
		return []byte("{}"), nil
	}
	type alias BotScheduleSpec
	return json.Marshal(alias(s))
}

func (s BotScheduleSpec) location(from time.Time) *time.Location {
	if s.Timezone != "" {
		if loc, err := time.LoadLocation(s.Timezone); err == nil {
			return loc
		}
	}
	if from.Location() != nil {
		return from.Location()
	}
	return time.UTC
}

// NextBotAutomationRun computes the first scheduled occurrence strictly after
// from. The returned time is in UTC. ok is false when the schedule has no
// future occurrence (e.g. RRULE UNTIL/COUNT exhausted).
func NextBotAutomationRun(spec BotScheduleSpec, from time.Time) (time.Time, bool, error) {
	if spec.Type == "" {
		return time.Time{}, false, nil
	}
	loc := spec.location(from)
	localFrom := from.In(loc)
	var next time.Time
	var ok bool
	var err error
	switch spec.Type {
	case BotScheduleHourly:
		next, ok = nextHourly(spec, localFrom, loc), true
	case BotScheduleDaily:
		next = nextDaily(spec, localFrom, loc, nil)
		ok = !next.IsZero()
	case BotScheduleWeekdays:
		next = nextDaily(spec, localFrom, loc, []int{1, 2, 3, 4, 5})
		ok = !next.IsZero()
	case BotScheduleWeekly:
		next = nextWeekly(spec, localFrom, loc)
		ok = !next.IsZero()
	case BotScheduleCron:
		expr := withCronTimezone(spec.Timezone, spec.Cron)
		sched, perr := cron.ParseStandard(expr)
		if perr != nil {
			return time.Time{}, false, fmt.Errorf("%w: %v", ErrBotAutomationInvalidSchedule, perr)
		}
		n := sched.Next(localFrom)
		if n.IsZero() {
			return time.Time{}, false, nil
		}
		next, ok = n, true
	case BotScheduleRRule:
		rule := spec.rrule
		if rule == nil {
			parsed, perr := parseBotRRule(spec.RRule)
			if perr != nil {
				return time.Time{}, false, fmt.Errorf("%w: %v", ErrBotAutomationInvalidSchedule, perr)
			}
			rule = parsed
		}
		next, ok, err = nextRRule(rule, localFrom, loc)
		if err != nil {
			return time.Time{}, false, err
		}
	default:
		return time.Time{}, false, ErrBotAutomationInvalidSchedule
	}
	if !ok || next.IsZero() {
		return time.Time{}, false, nil
	}
	return next.UTC(), true, nil
}

func nextHourly(spec BotScheduleSpec, from time.Time, loc *time.Location) time.Time {
	t := time.Date(from.Year(), from.Month(), from.Day(), from.Hour(), spec.minute, 0, 0, loc)
	if !t.After(from) {
		t = t.Add(time.Hour)
	}
	limit := 24*spec.Interval + 48
	for i := 0; i < limit; i++ {
		if t.Hour()%spec.Interval == 0 {
			return t
		}
		t = t.Add(time.Hour)
	}
	return t
}

// nextDaily returns the next daily occurrence, optionally restricted to ISO
// weekdays (nil means every day).
func nextDaily(spec BotScheduleSpec, from time.Time, loc *time.Location, allowed []int) time.Time {
	startDay := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
	for day := 0; day < 370*8; day++ {
		d := startDay.AddDate(0, 0, day)
		if allowed != nil {
			iso := isoWeekday(d)
			found := false
			for _, a := range allowed {
				if a == iso {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		cand := time.Date(d.Year(), d.Month(), d.Day(), spec.hour, spec.minute, 0, 0, loc)
		if cand.After(from) {
			return cand
		}
	}
	return time.Time{}
}

func nextWeekly(spec BotScheduleSpec, from time.Time, loc *time.Location) time.Time {
	startDay := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
	for day := 0; day < 7*8; day++ {
		d := startDay.AddDate(0, 0, day)
		iso := isoWeekday(d)
		match := false
		for _, wd := range spec.Weekdays {
			if int(wd) == iso {
				match = true
				break
			}
		}
		if !match {
			continue
		}
		cand := time.Date(d.Year(), d.Month(), d.Day(), spec.hour, spec.minute, 0, 0, loc)
		if cand.After(from) {
			return cand
		}
	}
	return time.Time{}
}

func isoWeekday(t time.Time) int {
	wd := int(t.Weekday())
	if wd == 0 {
		return 7
	}
	return wd
}

// ---------------------------------------------------------------------------
// RRULE subset parser (RFC 5545): FREQ=HOURLY|DAILY|WEEKLY|MONTHLY with
// INTERVAL, BYHOUR, BYMINUTE, BYDAY, BYMONTHDAY, BYMONTH, WKST, COUNT, UNTIL
// and optional DTSTART.
// ---------------------------------------------------------------------------

type botRRuleDay struct {
	Ordinal int // 0 = every matching weekday; >0 nth from start; <0 nth from end
	ISO     int
}

type botRRule struct {
	Freq       string
	Interval   int
	ByHour     []int
	ByMinute   []int
	ByDay      []botRRuleDay
	ByMonthDay []int
	ByMonth    []int
	WeekStart  int
	Count      int
	Until      *time.Time
	DTStart    *time.Time
}

func parseBotRRule(raw string) (*botRRule, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil, errors.New("empty rrule")
	}
	rule := &botRRule{Interval: 1, WeekStart: 1}
	var body string
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		upper := strings.ToUpper(line)
		if strings.HasPrefix(upper, "DTSTART") {
			rest := line
			if idx := strings.IndexAny(rest, ":="); idx >= 0 {
				rest = rest[idx+1:]
			}
			t, err := parseRRuleTime(strings.TrimSpace(rest))
			if err != nil {
				return nil, fmt.Errorf("invalid DTSTART: %v", err)
			}
			rule.DTStart = &t
			continue
		}
		if strings.HasPrefix(upper, "RRULE:") {
			body = line[len("RRULE:"):]
			continue
		}
		if body == "" {
			body = line
		}
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, errors.New("missing RRULE body")
	}
	parts := strings.Split(body, ";")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("invalid rrule part %q", part)
		}
		key := strings.ToUpper(strings.TrimSpace(kv[0]))
		val := strings.TrimSpace(kv[1])
		switch key {
		case "FREQ":
			rule.Freq = strings.ToUpper(val)
		case "INTERVAL":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("invalid INTERVAL %q", val)
			}
			rule.Interval = n
		case "BYHOUR":
			nums, err := parseIntList(val, 0, 23)
			if err != nil {
				return nil, fmt.Errorf("invalid BYHOUR: %v", err)
			}
			rule.ByHour = nums
		case "BYMINUTE":
			nums, err := parseIntList(val, 0, 59)
			if err != nil {
				return nil, fmt.Errorf("invalid BYMINUTE: %v", err)
			}
			rule.ByMinute = nums
		case "BYMONTHDAY":
			nums, err := parseIntList(val, -31, 31)
			if err != nil {
				return nil, fmt.Errorf("invalid BYMONTHDAY: %v", err)
			}
			for _, n := range nums {
				if n == 0 {
					return nil, errors.New("BYMONTHDAY cannot be 0")
				}
			}
			rule.ByMonthDay = nums
		case "BYMONTH":
			nums, err := parseIntList(val, 1, 12)
			if err != nil {
				return nil, fmt.Errorf("invalid BYMONTH: %v", err)
			}
			rule.ByMonth = nums
		case "BYDAY":
			days, err := parseRRuleByDay(val)
			if err != nil {
				return nil, err
			}
			rule.ByDay = days
		case "WKST":
			iso, ok := parseRRuleWeekday(val)
			if !ok {
				return nil, fmt.Errorf("invalid WKST %q", val)
			}
			rule.WeekStart = iso
		case "COUNT":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("invalid COUNT %q", val)
			}
			rule.Count = n
		case "UNTIL":
			t, err := parseRRuleTime(val)
			if err != nil {
				return nil, fmt.Errorf("invalid UNTIL: %v", err)
			}
			rule.Until = &t
		default:
			return nil, fmt.Errorf("unsupported rrule property %q", key)
		}
	}
	switch rule.Freq {
	case "HOURLY", "DAILY", "WEEKLY", "MONTHLY":
	default:
		return nil, fmt.Errorf("unsupported FREQ %q", rule.Freq)
	}
	return rule, nil
}

func parseIntList(val string, min, max int) ([]int, error) {
	parts := strings.Split(val, ",")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return nil, err
		}
		if n < min || n > max {
			return nil, fmt.Errorf("%d out of range", n)
		}
		out = append(out, n)
	}
	return out, nil
}

func parseRRuleWeekday(val string) (int, bool) {
	switch strings.ToUpper(strings.TrimSpace(val)) {
	case "MO":
		return 1, true
	case "TU":
		return 2, true
	case "WE":
		return 3, true
	case "TH":
		return 4, true
	case "FR":
		return 5, true
	case "SA":
		return 6, true
	case "SU":
		return 7, true
	}
	return 0, false
}

func parseRRuleByDay(val string) ([]botRRuleDay, error) {
	parts := strings.Split(val, ",")
	out := make([]botRRuleDay, 0, len(parts))
	for _, p := range parts {
		p = strings.ToUpper(strings.TrimSpace(p))
		if len(p) < 2 {
			return nil, fmt.Errorf("invalid BYDAY %q", p)
		}
		code := p[len(p)-2:]
		iso, ok := parseRRuleWeekday(code)
		if !ok {
			return nil, fmt.Errorf("invalid BYDAY %q", p)
		}
		prefix := p[:len(p)-2]
		ord := 0
		if prefix != "" {
			n, err := strconv.Atoi(prefix)
			if err != nil || n == 0 || n < -53 || n > 53 {
				return nil, fmt.Errorf("invalid BYDAY ordinal %q", p)
			}
			ord = n
		}
		out = append(out, botRRuleDay{Ordinal: ord, ISO: iso})
	}
	return out, nil
}

func parseRRuleTime(val string) (time.Time, error) {
	val = strings.TrimSpace(val)
	layouts := []string{
		time.RFC3339,
		"20060102T150405Z",
		"20060102T150405",
		"20060102T1504",
		"20060102",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, val); err == nil {
			if strings.HasSuffix(layout, "Z") || layout == "20060102T150405Z" {
				return t.UTC(), nil
			}
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized time %q", val)
}

func uniqueSortedInts(vals []int) []int {
	seen := map[int]bool{}
	out := make([]int, 0, len(vals))
	for _, v := range vals {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Ints(out)
	return out
}

func intInSlice(v int, list []int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func nextRRule(rule *botRRule, from time.Time, loc *time.Location) (time.Time, bool, error) {
	if rule.Until != nil && from.After(*rule.Until) {
		return time.Time{}, false, nil
	}
	anchor := from
	if rule.DTStart != nil {
		anchor = rule.DTStart.In(loc)
	}
	hours := uniqueSortedInts(rule.ByHour)
	if len(hours) == 0 {
		hours = []int{anchor.Hour()}
	}
	minutes := uniqueSortedInts(rule.ByMinute)
	if len(minutes) == 0 {
		minutes = []int{anchor.Minute()}
	}
	occurrences := 0
	consider := func(cand time.Time) (time.Time, bool, bool) {
		if rule.DTStart != nil && cand.Before(*rule.DTStart) {
			return time.Time{}, false, false
		}
		if rule.Until != nil && cand.After(*rule.Until) {
			return time.Time{}, false, true
		}
		occurrences++
		if rule.Count > 0 && occurrences > rule.Count {
			return time.Time{}, false, true
		}
		if cand.After(from) {
			return cand, true, false
		}
		return time.Time{}, false, false
	}
	monthMatches := func(t time.Time) bool {
		return len(rule.ByMonth) == 0 || intInSlice(int(t.Month()), rule.ByMonth)
	}

	const maxIter = 200000
	switch rule.Freq {
	case "HOURLY":
		base := time.Date(anchor.Year(), anchor.Month(), anchor.Day(), anchor.Hour(), 0, 0, 0, loc)
		for k := 0; k < maxIter; k++ {
			b := base.Add(time.Duration(k*rule.Interval) * time.Hour)
			if rule.Until != nil && b.After(*rule.Until) {
				return time.Time{}, false, nil
			}
			for _, m := range minutes {
				cand := time.Date(b.Year(), b.Month(), b.Day(), b.Hour(), m, 0, 0, loc)
				if !monthMatches(cand) {
					continue
				}
				if found, ok, stop := consider(cand); stop {
					return time.Time{}, false, nil
				} else if ok {
					return found, true, nil
				}
			}
		}
	case "DAILY":
		startDay := time.Date(anchor.Year(), anchor.Month(), anchor.Day(), 0, 0, 0, 0, loc)
		for k := 0; k < maxIter; k++ {
			d := startDay.AddDate(0, 0, k*rule.Interval)
			if rule.Until != nil && d.After(*rule.Until) {
				return time.Time{}, false, nil
			}
			if len(rule.ByDay) > 0 {
				match := false
				iso := isoWeekday(d)
				for _, bd := range rule.ByDay {
					if bd.ISO == iso {
						match = true
						break
					}
				}
				if !match {
					continue
				}
			}
			if len(rule.ByMonthDay) > 0 && !intInSlice(d.Day(), rule.ByMonthDay) {
				continue
			}
			if !monthMatches(d) {
				continue
			}
			for _, h := range hours {
				for _, m := range minutes {
					cand := time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, loc)
					if found, ok, stop := consider(cand); stop {
						return time.Time{}, false, nil
					} else if ok {
						return found, true, nil
					}
				}
			}
		}
	case "WEEKLY":
		wkst := rule.WeekStart
		if wkst < 1 || wkst > 7 {
			wkst = 1
		}
		offset := (isoWeekday(anchor) - wkst + 7) % 7
		weekStart := time.Date(anchor.Year(), anchor.Month(), anchor.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -offset)
		byDay := rule.ByDay
		if len(byDay) == 0 {
			byDay = []botRRuleDay{{ISO: isoWeekday(anchor)}}
		}
		for k := 0; k < maxIter; k++ {
			ws := weekStart.AddDate(0, 0, k*rule.Interval*7)
			if rule.Until != nil && ws.After(*rule.Until) {
				return time.Time{}, false, nil
			}
			for _, bd := range byDay {
				dayOffset := (bd.ISO - wkst + 7) % 7
				d := ws.AddDate(0, 0, dayOffset)
				if !monthMatches(d) {
					continue
				}
				if len(rule.ByMonthDay) > 0 && !intInSlice(d.Day(), rule.ByMonthDay) {
					continue
				}
				for _, h := range hours {
					for _, m := range minutes {
						cand := time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, loc)
						if found, ok, stop := consider(cand); stop {
							return time.Time{}, false, nil
						} else if ok {
							return found, true, nil
						}
					}
				}
			}
		}
	case "MONTHLY":
		monthStart := time.Date(anchor.Year(), anchor.Month(), 1, 0, 0, 0, 0, loc)
		for k := 0; k < maxIter; k++ {
			ms := monthStart.AddDate(0, k*rule.Interval, 0)
			if rule.Until != nil && ms.After(*rule.Until) {
				return time.Time{}, false, nil
			}
			if !monthMatches(ms) {
				continue
			}
			days := rruleMonthDays(ms, rule, anchor.Day())
			for _, day := range days {
				for _, h := range hours {
					for _, m := range minutes {
						cand := time.Date(ms.Year(), ms.Month(), day, h, m, 0, 0, loc)
						if found, ok, stop := consider(cand); stop {
							return time.Time{}, false, nil
						} else if ok {
							return found, true, nil
						}
					}
				}
			}
		}
	}
	return time.Time{}, false, fmt.Errorf("no occurrence found within search limit")
}

func rruleMonthDays(monthStart time.Time, rule *botRRule, anchorDay int) []int {
	daysInMonth := time.Date(monthStart.Year(), monthStart.Month()+1, 0, 0, 0, 0, 0, monthStart.Location()).Day()
	if len(rule.ByMonthDay) > 0 {
		var out []int
		for _, md := range rule.ByMonthDay {
			d := md
			if d < 0 {
				d = daysInMonth + 1 + d
			}
			if d >= 1 && d <= daysInMonth {
				out = append(out, d)
			}
		}
		sort.Ints(out)
		return out
	}
	if len(rule.ByDay) > 0 {
		set := map[int]bool{}
		for _, bd := range rule.ByDay {
			matches := make([]int, 0, 5)
			for d := 1; d <= daysInMonth; d++ {
				if isoWeekday(time.Date(monthStart.Year(), monthStart.Month(), d, 0, 0, 0, 0, monthStart.Location())) == bd.ISO {
					matches = append(matches, d)
				}
			}
			if bd.Ordinal == 0 {
				for _, d := range matches {
					set[d] = true
				}
				continue
			}
			idx := bd.Ordinal - 1
			if bd.Ordinal < 0 {
				idx = len(matches) + bd.Ordinal
			}
			if idx >= 0 && idx < len(matches) {
				set[matches[idx]] = true
			}
		}
		out := make([]int, 0, len(set))
		for d := range set {
			out = append(out, d)
		}
		sort.Ints(out)
		return out
	}
	if anchorDay >= 1 && anchorDay <= daysInMonth {
		return []int{anchorDay}
	}
	return nil
}
