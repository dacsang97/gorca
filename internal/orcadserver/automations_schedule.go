package orcadserver

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	AutomationCronExpressionMaxBytes = 2048
	automationCronScanDays           = 9 * 366
	automationMinutesPerDay          = 24 * 60
	automationCronScanMinutes        = automationCronScanDays * automationMinutesPerDay
	automationMinuteMS               = int64(60 * 1000)
	automationDayMS                  = int64(24 * 60 * 60 * 1000)
)

var (
	automationDayCodes = [...]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

	automationMonthNames = map[string]int{
		"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4, "MAY": 5, "JUN": 6,
		"JUL": 7, "AUG": 8, "SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
	}
	automationDayNames = map[string]int{
		"SU": 0, "MO": 1, "TU": 2, "WE": 3, "TH": 4, "FR": 5, "SA": 6,
		"SUN": 0, "MON": 1, "TUE": 2, "WED": 3, "THU": 4, "FRI": 5, "SAT": 6,
	}
)

type ParsedSchedule struct {
	Kind string // "rrule" | "cron"

	// RRULE fields
	Freq        string // "HOURLY" | "DAILY" | "WEEKLY"
	ByDay       []string
	ByHour      int
	ByMinute    int
	IgnoredPart string

	// Cron fields
	Minutes              [60]bool
	Hours                [24]bool
	DaysOfMonth          [32]bool
	Months               [13]bool
	DaysOfWeek           [7]bool
	MinuteValues         []int
	HourValues           []int
	DayOfMonthRestricted bool
	DayOfWeekRestricted  bool
	FixedTime            bool
}

// CanonicalAutomationSchedule normalizes whitespace and uppercases RRULE clauses.
func CanonicalAutomationSchedule(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.Contains(trimmed, "=") {
		parts := strings.Split(trimmed, ";")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			out = append(out, strings.ToUpper(p))
		}
		return strings.Join(out, ";")
	}
	fields := getAutomationCronFields(trimmed, 6)
	if len(fields) > 0 {
		return strings.Join(fields, " ")
	}
	return trimmed
}

// BuildAutomationRRule builds the canonical RRULE string for a schedule preset.
func BuildAutomationRRule(preset string, hour, minute, dayOfWeek int) (string, error) {
	hour = clampAutomationInt(hour, 0, 23)
	minute = clampAutomationInt(minute, 0, 59)
	dayOfWeek = clampAutomationInt(dayOfWeek, 0, 6)
	switch preset {
	case "hourly":
		return fmt.Sprintf("FREQ=HOURLY;BYMINUTE=%d", minute), nil
	case "daily":
		return fmt.Sprintf("FREQ=DAILY;BYHOUR=%d;BYMINUTE=%d", hour, minute), nil
	case "weekdays":
		return fmt.Sprintf("FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=%d;BYMINUTE=%d", hour, minute), nil
	case "weekly":
		return fmt.Sprintf("FREQ=WEEKLY;BYDAY=%s;BYHOUR=%d;BYMINUTE=%d", automationDayCodes[dayOfWeek], hour, minute), nil
	default:
		return "", fmt.Errorf("unknown automation preset %q", preset)
	}
}

// IsKnownTimeZone checks whether `tz` resolves against Go's embedded IANA tzdata.
func IsKnownTimeZone(tz string) bool {
	tz = strings.TrimSpace(tz)
	if tz == "" || tz == "Local" {
		return false
	}
	_, err := time.LoadLocation(tz)
	return err == nil
}

// ResolveScheduleLocation returns the *time.Location for an automation's timezone,
// falling back to time.Local when empty or unrecognized (matching Orca's legacy behavior).
func ResolveScheduleLocation(tz string) *time.Location {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return time.Local
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.Local
	}
	return loc
}

// LocalIANATimezone returns a best-effort IANA timezone name for the current host.
func LocalIANATimezone() string {
	name := time.Now().Location().String()
	if name != "" && name != "Local" && IsKnownTimeZone(name) {
		return name
	}
	return "UTC"
}

// ValidateAutomationScheduleInput strictly validates user-supplied schedule strings on create/update/CLI.
func ValidateAutomationScheduleInput(schedule string, anchorMS int64) (string, error) {
	trimmed := strings.TrimSpace(schedule)
	if trimmed == "" {
		return "", errors.New("Invalid automation trigger: schedule is required.")
	}
	if anchorMS <= 0 {
		anchorMS = time.Now().UnixMilli()
	}
	parsed, err := ParseAutomationSchedule(trimmed, true)
	if err != nil {
		return "", fmt.Errorf("Invalid automation trigger: %s", err.Error())
	}
	if parsed.Kind == "rrule" {
		if parsed.IgnoredPart != "" {
			return "", fmt.Errorf("Invalid automation trigger: %q is not supported in RRULE schedules.", parsed.IgnoredPart)
		}
		return CanonicalAutomationSchedule(trimmed), nil
	}
	if !CronHasPossibleOccurrence(parsed, anchorMS, time.Local) {
		return "", errors.New("Invalid automation trigger: cron schedule never occurs on the calendar.")
	}
	return CanonicalAutomationSchedule(trimmed), nil
}

// IsRunnableAutomationSchedule checks whether a stored schedule can be evaluated at runtime
// (tolerating legacy ignored RRULE parts and non-strict cron steps, while rejecting event-only `0 0 31 2 *`).
func IsRunnableAutomationSchedule(schedule string, anchorMS int64) bool {
	if anchorMS <= 0 {
		anchorMS = time.Now().UnixMilli()
	}
	parsed, err := ParseAutomationSchedule(schedule, false)
	if err != nil {
		return false
	}
	if parsed.Kind == "cron" {
		return CronHasPossibleOccurrence(parsed, anchorMS, time.Local)
	}
	return true
}

// ParseAutomationSchedule parses either an RRULE (`FREQ=...`) or a 5-field POSIX/Vixie Cron expression.
func ParseAutomationSchedule(schedule string, strictInput bool) (ParsedSchedule, error) {
	trimmed := strings.TrimSpace(schedule)
	if trimmed == "" {
		return ParsedSchedule{}, errors.New("empty schedule")
	}
	if strings.Contains(trimmed, "=") {
		return parseAutomationRRule(trimmed)
	}
	return parseAutomationCron(trimmed, strictInput)
}

func isNoOpRRulePart(part string) bool {
	if part == "INTERVAL=1" || part == "BYSECOND=0" {
		return true
	}
	for _, d := range automationDayCodes {
		if part == "WKST="+d {
			return true
		}
	}
	return false
}

func parseAutomationRRule(rrule string) (ParsedSchedule, error) {
	entries := make(map[string]string)
	var entryOrder []string
	var ignoredPart string

	canon := CanonicalAutomationSchedule(rrule)
	for _, part := range strings.Split(canon, ";") {
		if part == "" {
			continue
		}
		eqParts := strings.Split(part, "=")
		var key, val string
		if len(eqParts) >= 1 {
			key = strings.ToUpper(eqParts[0])
		}
		if len(eqParts) >= 2 {
			val = eqParts[1]
		}
		if key == "" || val == "" || len(eqParts) > 2 {
			if ignoredPart == "" {
				ignoredPart = part
			}
		}
		if key != "" && val != "" {
			if earlier, exists := entries[key]; exists {
				if ignoredPart == "" {
					ignoredPart = key + "=" + earlier
				}
			} else {
				entryOrder = append(entryOrder, key)
			}
			entries[key] = val
		}
	}

	freq := entries["FREQ"]
	if freq != "HOURLY" && freq != "DAILY" && freq != "WEEKLY" {
		return ParsedSchedule{}, errors.New("Unsupported automation recurrence.")
	}

	var supported []string
	switch freq {
	case "HOURLY":
		supported = []string{"FREQ", "BYMINUTE"}
	case "DAILY":
		supported = []string{"FREQ", "BYHOUR", "BYMINUTE"}
	case "WEEKLY":
		supported = []string{"FREQ", "BYDAY", "BYHOUR", "BYMINUTE"}
	}
	if ignoredPart == "" {
		for _, k := range entryOrder {
			v := entries[k]
			kv := k + "=" + v
			if !slices.Contains(supported, k) && !isNoOpRRulePart(kv) {
				ignoredPart = kv
				break
			}
		}
	}

	hourStr, hasHour := entries["BYHOUR"]
	if !hasHour {
		hourStr = "9"
	}
	byHour, err := parseStrictDecimalInt(hourStr)
	if err != nil || byHour < 0 || byHour > 23 {
		return ParsedSchedule{}, errors.New("Invalid recurrence hour.")
	}

	minStr, hasMin := entries["BYMINUTE"]
	if !hasMin {
		minStr = "0"
	}
	byMinute, err := parseStrictDecimalInt(minStr)
	if err != nil || byMinute < 0 || byMinute > 59 {
		return ParsedSchedule{}, errors.New("Invalid recurrence minute.")
	}

	var byDay []string
	if rawDays := entries["BYDAY"]; rawDays != "" {
		for _, d := range strings.Split(rawDays, ",") {
			if d != "" {
				byDay = append(byDay, d)
			} else if freq == "WEEKLY" && ignoredPart == "" {
				ignoredPart = "BYDAY=" + rawDays
			}
		}
	}
	if freq == "WEEKLY" {
		if len(byDay) == 0 {
			return ParsedSchedule{}, errors.New("Invalid recurrence day.")
		}
		for _, d := range byDay {
			if !slices.Contains(automationDayCodes[:], d) {
				return ParsedSchedule{}, errors.New("Invalid recurrence day.")
			}
		}
	}

	return ParsedSchedule{
		Kind:        "rrule",
		Freq:        freq,
		ByDay:       byDay,
		ByHour:      byHour,
		ByMinute:    byMinute,
		IgnoredPart: ignoredPart,
	}, nil
}

func isAutomationCronWhitespace(r rune) bool {
	return r == ' ' || (r >= 9 && r <= 13) || r == 160 || r == 5760 ||
		(r >= 8192 && r <= 8202) || r == 8232 || r == 8233 || r == 8239 ||
		r == 8287 || r == 12288 || r == 65279
}

func getAutomationCronFields(expr string, maxFields int) []string {
	if len(expr) > AutomationCronExpressionMaxBytes {
		return nil
	}
	var fields []string
	start := -1
	for idx, r := range expr {
		if !isAutomationCronWhitespace(r) {
			if start == -1 {
				start = idx
			}
			continue
		}
		if start != -1 {
			fields = append(fields, expr[start:idx])
			start = -1
			if len(fields) >= maxFields {
				return fields
			}
		}
	}
	if start != -1 && len(fields) < maxFields {
		fields = append(fields, expr[start:])
	}
	return fields
}

func parseStrictDecimalInt(s string) (int, error) {
	if s == "" {
		return 0, errors.New("empty integer")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("non-decimal digit")
		}
	}
	return strconv.Atoi(s)
}

func parseCronInt(s string, strict bool) (int, error) {
	if strict {
		return parseStrictDecimalInt(s)
	}
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		v, err := strconv.ParseInt(s[2:], 16, 64)
		return int(v), err
	}
	return strconv.Atoi(s)
}

func parseCronNumber(s string, names map[string]int, field string, strict bool) (int, error) {
	norm := strings.ToUpper(s)
	if names != nil {
		if v, ok := names[norm]; ok {
			return v, nil
		}
	}
	v, err := parseCronInt(norm, strict)
	if err != nil {
		return 0, fmt.Errorf("Invalid cron %s.", field)
	}
	return v, nil
}

func isCronFieldRestricted(field string) bool {
	for _, term := range strings.Split(field, ",") {
		head, _, _ := strings.Cut(term, "/")
		if strings.TrimSpace(head) == "*" {
			return false
		}
	}
	return true
}

type cronFieldSpec struct {
	value              string
	min                int
	max                int
	field              string
	names              map[string]int
	normalize          func(int) int
	distinctValueCount int
	strictInput        bool
}

func parseCronFieldSet(spec cronFieldSpec) ([]int, error) {
	seen := make(map[int]bool)
	domainSize := spec.distinctValueCount
	if domainSize <= 0 {
		domainSize = spec.max - spec.min + 1
	}

	for _, rawPart := range strings.Split(spec.value, ",") {
		part := strings.TrimSpace(rawPart)
		if part == "" {
			return nil, fmt.Errorf("Invalid cron %s.", spec.field)
		}
		stepParts := strings.Split(part, "/")
		if len(stepParts) > 2 || stepParts[0] == "" {
			return nil, fmt.Errorf("Invalid cron %s.", spec.field)
		}
		rangePart := stepParts[0]
		hasStep := len(stepParts) == 2
		step := 1
		if hasStep {
			if stepParts[1] == "" {
				return nil, fmt.Errorf("Invalid cron %s.", spec.field)
			}
			var err error
			step, err = parseCronInt(stepParts[1], spec.strictInput)
			if err != nil || step < 1 {
				return nil, fmt.Errorf("Invalid cron %s.", spec.field)
			}
		}
		if spec.strictInput && step > domainSize {
			return nil, fmt.Errorf("Cron %s step must be between 1 and %d.", spec.field, domainSize)
		}

		var start, end int
		if rangePart == "*" {
			start, end = spec.min, spec.max
		} else if strings.Contains(rangePart, "-") {
			rp := strings.Split(rangePart, "-")
			if len(rp) != 2 || rp[0] == "" || rp[1] == "" {
				return nil, fmt.Errorf("Invalid cron %s.", spec.field)
			}
			var err error
			start, err = parseCronNumber(rp[0], spec.names, spec.field, spec.strictInput)
			if err != nil {
				return nil, err
			}
			end, err = parseCronNumber(rp[1], spec.names, spec.field, spec.strictInput)
			if err != nil {
				return nil, err
			}
			// A named SUN upper bound can use the Sunday alias at the end of the week.
			if named, ok := spec.names[strings.ToUpper(rp[1])]; ok &&
				start > end && spec.normalize != nil && named == spec.normalize(spec.max) {
				end = spec.max
			}
		} else {
			var err error
			start, err = parseCronNumber(rangePart, spec.names, spec.field, spec.strictInput)
			if err != nil {
				return nil, err
			}
			if hasStep {
				end = spec.max
			} else {
				end = start
			}
		}

		normStart, normEnd := start, end
		if spec.normalize != nil {
			normStart = spec.normalize(start)
			normEnd = spec.normalize(end)
		}
		if start < spec.min || start > spec.max || end < spec.min || end > spec.max ||
			normStart < spec.min || normStart > spec.max || normEnd < spec.min || normEnd > spec.max ||
			start > end {
			return nil, fmt.Errorf("Invalid cron %s.", spec.field)
		}
		for v := start; v <= end; v += step {
			nv := v
			if spec.normalize != nil {
				nv = spec.normalize(v)
			}
			seen[nv] = true
		}
	}
	if len(seen) == 0 {
		return nil, fmt.Errorf("Invalid cron %s.", spec.field)
	}
	out := make([]int, 0, len(seen))
	for v := range seen {
		out = append(out, v)
	}
	slices.Sort(out)
	return out, nil
}

func parseAutomationCron(expr string, strictInput bool) (ParsedSchedule, error) {
	parts := getAutomationCronFields(expr, 6)
	if len(parts) != 5 {
		return ParsedSchedule{}, errors.New("Cron schedule must have five fields.")
	}
	mins, err := parseCronFieldSet(cronFieldSpec{value: parts[0], min: 0, max: 59, field: "minute", strictInput: strictInput})
	if err != nil {
		return ParsedSchedule{}, err
	}
	hrs, err := parseCronFieldSet(cronFieldSpec{value: parts[1], min: 0, max: 23, field: "hour", strictInput: strictInput})
	if err != nil {
		return ParsedSchedule{}, err
	}
	doms, err := parseCronFieldSet(cronFieldSpec{value: parts[2], min: 1, max: 31, field: "day of month", strictInput: strictInput})
	if err != nil {
		return ParsedSchedule{}, err
	}
	months, err := parseCronFieldSet(cronFieldSpec{value: parts[3], min: 1, max: 12, field: "month", names: automationMonthNames, strictInput: strictInput})
	if err != nil {
		return ParsedSchedule{}, err
	}
	dows, err := parseCronFieldSet(cronFieldSpec{
		value: parts[4], min: 0, max: 7, field: "day of week", names: automationDayNames,
		normalize: func(v int) int {
			if v == 7 {
				return 0
			}
			return v
		},
		distinctValueCount: 7,
		strictInput:        strictInput,
	})
	if err != nil {
		return ParsedSchedule{}, err
	}

	out := ParsedSchedule{
		Kind:                 "cron",
		MinuteValues:         mins,
		HourValues:           hrs,
		DayOfMonthRestricted: isCronFieldRestricted(parts[2]),
		DayOfWeekRestricted:  isCronFieldRestricted(parts[4]),
		FixedTime: isCronFieldRestricted(parts[1]) &&
			(isCronFieldRestricted(parts[0]) || (len(mins) < 60 && !hasNeighboringCronHours(hrs))),
	}
	for _, v := range mins {
		out.Minutes[v] = true
	}
	for _, v := range hrs {
		out.Hours[v] = true
	}
	for _, v := range doms {
		out.DaysOfMonth[v] = true
	}
	for _, v := range months {
		out.Months[v] = true
	}
	for _, v := range dows {
		out.DaysOfWeek[v] = true
	}
	return out, nil
}

type scheduleWallFields struct {
	year    int
	month   int
	day     int
	weekday int
	hour    int
	minute  int
}

func wallFieldsAt(tsMS int64, loc *time.Location) scheduleWallFields {
	t := time.UnixMilli(tsMS).In(loc)
	return scheduleWallFields{
		year:    t.Year(),
		month:   int(t.Month()),
		day:     t.Day(),
		weekday: int(t.Weekday()),
		hour:    t.Hour(),
		minute:  t.Minute(),
	}
}

// resolveWallInstant resolves local wall-clock (year, month, day, hour, minute) in `loc`
// matching ECMAScript Date / Orca zonedCalendar semantics:
// - DST fall-back (ambiguous wall time): selects the earlier (first pass) instant.
// - DST spring-forward (skipped wall time): shifts forward by the DST gap (e.g. 02:30 -> 03:30 EDT).
func resolveWallInstant(year, month, day, hour, minute int, loc *time.Location) int64 {
	wallUTC := time.Date(year, time.Month(month), day, hour, minute, 0, 0, time.UTC).UnixMilli()
	offsetAt := func(instantMS int64) int64 {
		_, offSec := time.UnixMilli(instantMS).In(loc).Zone()
		return int64(offSec) * 1000
	}
	before := offsetAt(wallUTC - automationDayMS)
	after := offsetAt(wallUTC + automationDayMS)
	early := wallUTC - before
	late := wallUTC - after
	earlyFits := offsetAt(early) == before
	lateFits := offsetAt(late) == after
	if earlyFits && lateFits {
		if early < late {
			return early
		}
		return late
	}
	if lateFits && !earlyFits {
		return late
	}
	return early
}

func wallDateAt(tsMS int64, loc *time.Location) (int, int, int) {
	y, m, d := time.UnixMilli(tsMS).In(loc).Date()
	return y, int(m), d
}

func addCalendarDays(y, m, d, delta int) (int, int, int) {
	u := time.Date(y, time.Month(m), d+delta, 0, 0, 0, 0, time.UTC)
	return u.Year(), int(u.Month()), u.Day()
}

func floorToMinuteMS(tsMS int64) int64 {
	if tsMS >= 0 {
		return (tsMS / automationMinuteMS) * automationMinuteMS
	}
	return ((tsMS - automationMinuteMS + 1) / automationMinuteMS) * automationMinuteMS
}

// The start is inclusive, but the previous occurrence is exclusive.
func firstScheduleMinute(dtstartMS, afterMS int64) int64 {
	cand := floorToMinuteMS(max(dtstartMS, afterMS))
	if cand <= afterMS || cand < dtstartMS {
		cand += automationMinuteMS
	}
	return cand
}

func cronWallDateMatches(rule *ParsedSchedule, w scheduleWallFields) bool {
	if w.month < 1 || w.month > 12 || !rule.Months[w.month] {
		return false
	}
	domMatch := w.day >= 1 && w.day <= 31 && rule.DaysOfMonth[w.day]
	dowMatch := w.weekday >= 0 && w.weekday <= 6 && rule.DaysOfWeek[w.weekday]
	if rule.DayOfMonthRestricted && rule.DayOfWeekRestricted {
		return domMatch || dowMatch
	}
	return domMatch && dowMatch
}

// A UTC day can touch either neighboring local date, even across a clock change.
func cronCouldMatchUTCDay(rule *ParsedSchedule, candidateMS int64) bool {
	for _, delta := range [...]int64{0, -automationDayMS, automationDayMS} {
		day := time.UnixMilli(candidateMS + delta).UTC()
		_, month, date := day.Date()
		if cronWallDateMatches(rule, scheduleWallFields{
			month: int(month), day: date, weekday: int(day.Weekday()),
		}) {
			return true
		}
	}
	return false
}

func scanCronMinutes(rule *ParsedSchedule, candidateMS, dtstartMS int64, direction int64, loc *time.Location) (int64, bool) {
	step := direction * automationMinuteMS
	var boundaryOffset int64
	if direction < 0 {
		boundaryOffset = automationMinuteMS // Start at the last minute of the UTC day.
	}
	for remaining := automationCronScanMinutes; remaining > 0 && candidateMS >= dtstartMS; {
		if (candidateMS+boundaryOffset)%automationDayMS == 0 && !cronCouldMatchUTCDay(rule, candidateMS) {
			candidateMS += direction * automationDayMS
			remaining -= automationMinutesPerDay
			continue
		}
		// Keep absolute-minute scans on possible dates so neither pass of
		// a repeated local hour is lost.
		w := wallFieldsAt(candidateMS, loc)
		if rule.Minutes[w.minute] && rule.Hours[w.hour] && cronWallDateMatches(rule, w) {
			return candidateMS, true
		}
		candidateMS += step
		remaining--
	}
	return 0, false
}

// CronHasPossibleOccurrence scans `9 * 366` calendar days to reject impossible dates (such as `0 0 31 2 *`)
// while allowing leap-day schedules across non-leap century boundaries.
func CronHasPossibleOccurrence(rule ParsedSchedule, anchorMS int64, loc *time.Location) bool {
	if loc == nil {
		loc = time.Local
	}
	y, m, d := wallDateAt(anchorMS, loc)
	for i := 0; i < automationCronScanDays; i++ {
		dayStart := resolveWallInstant(y, m, d, 0, 0, loc)
		if cronWallDateMatches(&rule, wallFieldsAt(dayStart, loc)) {
			return true
		}
		y, m, d = addCalendarDays(y, m, d, 1)
	}
	return false
}

func hasNeighboringCronHours(hours []int) bool {
	for i := 1; i < len(hours); i++ {
		if hours[i] == hours[i-1]+1 {
			return true
		}
	}
	return hours[0] == 0 && hours[len(hours)-1] == 23
}

func candidateTimesOnDay(rule ParsedSchedule, y, m, d int, loc *time.Location) []int64 {
	if rule.Kind == "rrule" {
		if rule.Freq != "DAILY" {
			// BYDAY refers to the scheduled date, even if a gap pushes the run past midnight.
			weekday := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC).Weekday()
			if !slices.Contains(rule.ByDay, automationDayCodes[weekday]) {
				return nil
			}
		}
		return []int64{resolveWallInstant(y, m, d, rule.ByHour, rule.ByMinute, loc)}
	}
	dayStart := resolveWallInstant(y, m, d, 0, 0, loc)
	if !cronWallDateMatches(&rule, wallFieldsAt(dayStart, loc)) {
		return nil
	}
	out := make([]int64, 0, len(rule.HourValues)*len(rule.MinuteValues))
	for _, h := range rule.HourValues {
		for _, min := range rule.MinuteValues {
			out = append(out, resolveWallInstant(y, m, d, h, min, loc))
		}
	}
	return out
}

func scanScheduleDays(rule ParsedSchedule, anchorMS int64, direction int, maxDays int, loc *time.Location) (int64, bool) {
	y, m, d := wallDateAt(anchorMS, loc)
	for i := 0; i < maxDays; i++ {
		var nearest int64
		hasNearest := false
		consider := func(cand int64) {
			inRange := (direction == 1 && cand > anchorMS) || (direction == -1 && cand <= anchorMS)
			if !inRange {
				return
			}
			if !hasNearest || (direction == 1 && cand < nearest) || (direction == -1 && cand > nearest) {
				nearest = cand
				hasNearest = true
			}
		}
		if i == 0 {
			// A gap can shift the previous day's late runs into the anchor date.
			py, pm, pd := addCalendarDays(y, m, d, -1)
			for _, cand := range candidateTimesOnDay(rule, py, pm, pd, loc) {
				consider(cand)
			}
		}
		for _, cand := range candidateTimesOnDay(rule, y, m, d, loc) {
			consider(cand)
		}
		if hasNearest {
			return nearest, true
		}
		y, m, d = addCalendarDays(y, m, d, direction)
	}
	return 0, false
}

// NextAutomationOccurrenceAfter computes the earliest scheduled occurrence strictly after `afterMS`
// (and `>= dtstartMS`) in the automation's timezone.
func NextAutomationOccurrenceAfter(rrule string, dtstartMS, afterMS int64, timezone string) (int64, error) {
	rule, err := ParseAutomationSchedule(rrule, false)
	if err != nil {
		return 0, err
	}
	loc := ResolveScheduleLocation(timezone)

	if rule.Kind == "cron" && !rule.FixedTime {
		cand := firstScheduleMinute(dtstartMS, afterMS)
		if next, ok := scanCronMinutes(&rule, cand, dtstartMS, 1, loc); ok {
			return next, nil
		}
		return 0, errors.New("Unable to compute next automation run.")
	}
	if rule.Kind == "rrule" && rule.Freq == "HOURLY" {
		cand := firstScheduleMinute(dtstartMS, afterMS)
		for i := 0; i < automationCronScanMinutes; i++ {
			if wallFieldsAt(cand, loc).minute == rule.ByMinute {
				return cand, nil
			}
			cand += automationMinuteMS
		}
		return 0, errors.New("Unable to compute next automation run.")
	}

	anchor := max(afterMS, dtstartMS-1)
	cand, ok := scanScheduleDays(rule, anchor, 1, automationCronScanDays, loc)
	if !ok {
		return 0, errors.New("Unable to compute next automation run.")
	}
	return cand, nil
}

// LatestAutomationOccurrenceAtOrBefore returns the most recent scheduled occurrence `<= nowMS` and `>= dtstartMS`.
func LatestAutomationOccurrenceAtOrBefore(rrule string, dtstartMS, nowMS int64, timezone string) (int64, bool) {
	if nowMS < dtstartMS {
		return 0, false
	}
	rule, err := ParseAutomationSchedule(rrule, false)
	if err != nil {
		return 0, false
	}
	loc := ResolveScheduleLocation(timezone)

	if rule.Kind == "cron" && !rule.FixedTime {
		return scanCronMinutes(&rule, floorToMinuteMS(nowMS), dtstartMS, -1, loc)
	}
	if rule.Kind == "rrule" && rule.Freq == "HOURLY" {
		cand := floorToMinuteMS(nowMS)
		for i := 0; i < automationCronScanMinutes && cand >= dtstartMS; i++ {
			if wallFieldsAt(cand, loc).minute == rule.ByMinute {
				return cand, true
			}
			cand -= automationMinuteMS
		}
		return 0, false
	}

	days := int(math.Ceil(float64(nowMS-dtstartMS)/float64(automationDayMS))) + 2
	if days > automationCronScanDays {
		days = automationCronScanDays
	}
	if days < 2 {
		days = 2
	}
	cand, ok := scanScheduleDays(rule, nowMS, -1, days, loc)
	if !ok || cand < dtstartMS {
		return 0, false
	}
	return cand, true
}
