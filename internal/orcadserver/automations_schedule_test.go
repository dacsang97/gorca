package orcadserver

import (
	"testing"
	"time"
)

func TestAutomationSchedulePresetsAndRRULE(t *testing.T) {
	hourly, err := BuildAutomationRRule("hourly", 0, 15, 0)
	if err != nil || hourly != "FREQ=HOURLY;BYMINUTE=15" {
		t.Fatalf("hourly rrule = %q, err=%v", hourly, err)
	}
	daily, err := BuildAutomationRRule("daily", 8, 30, 0)
	if err != nil || daily != "FREQ=DAILY;BYHOUR=8;BYMINUTE=30" {
		t.Fatalf("daily rrule = %q, err=%v", daily, err)
	}
	weekdays, err := BuildAutomationRRule("weekdays", 9, 0, 0)
	if err != nil || weekdays != "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=9;BYMINUTE=0" {
		t.Fatalf("weekdays rrule = %q, err=%v", weekdays, err)
	}
	weekly, err := BuildAutomationRRule("weekly", 14, 45, 5)
	if err != nil || weekly != "FREQ=WEEKLY;BYDAY=FR;BYHOUR=14;BYMINUTE=45" {
		t.Fatalf("weekly rrule = %q, err=%v", weekly, err)
	}

	// Lowercase input + tolerated no-ops normalize cleanly on strict input.
	canon, err := ValidateAutomationScheduleInput("freq=daily;interval=1;bysecond=0;wkst=mo;byhour=9;byminute=30", 1700000000000)
	if err != nil {
		t.Fatalf("expected valid rrule with no-op clauses: %v", err)
	}
	if canon != "FREQ=DAILY;INTERVAL=1;BYSECOND=0;WKST=MO;BYHOUR=9;BYMINUTE=30" {
		t.Fatalf("unexpected canonical rrule: %q", canon)
	}

	// Strict input rejects COUNT / UNTIL / INTERVAL!=1.
	for _, bad := range []string{
		"FREQ=DAILY;COUNT=5;BYHOUR=9;BYMINUTE=0",
		"FREQ=DAILY;UNTIL=20270101T000000Z;BYHOUR=9;BYMINUTE=0",
		"FREQ=DAILY;INTERVAL=2;BYHOUR=9;BYMINUTE=0",
		"FREQ=MONTHLY;BYHOUR=9;BYMINUTE=0",
	} {
		if _, err := ValidateAutomationScheduleInput(bad, 1700000000000); err == nil {
			t.Fatalf("expected strict rejection for %q", bad)
		}
	}

	// Legacy stored RRULE with ignored part remains runnable at tick time.
	if !IsRunnableAutomationSchedule("FREQ=DAILY;COUNT=5;BYHOUR=9;BYMINUTE=0", 1700000000000) {
		t.Fatalf("expected stored legacy RRULE with ignored COUNT to remain runnable")
	}
}

func TestAutomationScheduleEmptyWeeklyDays(t *testing.T) {
	anchor := time.Date(2026, time.January, 12, 10, 0, 0, 0, time.UTC).UnixMilli()
	for _, days := range []string{"MO,,FR", ",MO,FR", "MO,FR,"} {
		rule := "FREQ=WEEKLY;BYDAY=" + days
		if _, err := ValidateAutomationScheduleInput(rule, anchor); err == nil {
			t.Errorf("accepted new rule %q", rule)
		}
		next, err := NextAutomationOccurrenceAfter(rule, anchor, anchor, "UTC")
		want := time.Date(2026, time.January, 16, 9, 0, 0, 0, time.UTC).UnixMilli()
		if err != nil || next != want {
			t.Errorf("stored rule %q: next = %d, err = %v; want %d", rule, next, err, want)
		}
	}
}

func TestAutomationScheduleNamedSundayRange(t *testing.T) {
	for _, tc := range []struct {
		days string
		want [7]bool
	}{
		{"SAT-SUN", [7]bool{0: true, 6: true}},
		{"MON-SUN", [7]bool{true, true, true, true, true, true, true}},
		{"SUN-SUN", [7]bool{0: true}},
		{"fri-sun/2", [7]bool{0: true, 5: true}},
	} {
		parsed, err := ParseAutomationSchedule("0 9 * * "+tc.days, true)
		if err != nil || parsed.DaysOfWeek != tc.want {
			t.Errorf("%s: days = %v, err = %v; want %v", tc.days, parsed.DaysOfWeek, err, tc.want)
		}
	}
	for _, days := range []string{"6-0", "FRI-MON"} {
		if _, err := ParseAutomationSchedule("0 9 * * "+days, true); err == nil {
			t.Errorf("accepted descending range %s", days)
		}
	}
}

func TestAutomationScheduleCronValidationAndReachability(t *testing.T) {
	anchor := time.Date(2026, time.January, 15, 10, 0, 0, 0, time.UTC).UnixMilli()

	for _, valid := range []string{
		"*/15 * * * *",
		"0 9 * * MON-FRI",
		"30 14 1,15 JAN-DEC *",
		"0 0 29 2 *", // Leap day must be accepted via 9*366 day scan!
		"0 8 * * 7",  // Sunday = 7 -> 0
	} {
		if _, err := ValidateAutomationScheduleInput(valid, anchor); err != nil {
			t.Fatalf("expected %q to be valid: %v", valid, err)
		}
	}

	for _, invalid := range []string{
		"0 0 31 2 *",   // Impossible date (Feb 31 / EVENT_ONLY_SCHEDULE)
		"0 0 31 4 *",   // April 31
		"*/90 * * * *", // Oversized minute step > 60
		"0 9 * * */8",  // Oversized weekday step > 7
		"0x10 9 * * *", // Non-decimal hex rejected on strict input
		"* * * *",      // 4 fields
		"* * * * * *",  // 6 fields
	} {
		if _, err := ValidateAutomationScheduleInput(invalid, anchor); err == nil {
			t.Fatalf("expected %q to be rejected on strict input", invalid)
		}
	}
}

func TestAutomationScheduleSparseCronAcrossUTCDayBoundaries(t *testing.T) {
	start := time.Date(2096, time.March, 2, 0, 0, 0, 0, time.UTC).UnixMilli()
	end := time.Date(2108, time.February, 27, 0, 0, 0, 0, time.UTC).UnixMilli()
	for _, tt := range []struct {
		name, zone, cron string
		first, last      time.Time
	}{
		{
			name:  "local date ahead of UTC",
			zone:  "Asia/Tokyo",
			cron:  "*/30 0 29 2 *",
			first: time.Date(2104, time.February, 28, 15, 0, 0, 0, time.UTC),
			last:  time.Date(2104, time.February, 28, 15, 30, 0, 0, time.UTC),
		},
		{
			name:  "local date behind UTC",
			zone:  "America/Phoenix",
			cron:  "*/30 23 29 2 *",
			first: time.Date(2104, time.March, 1, 6, 0, 0, 0, time.UTC),
			last:  time.Date(2104, time.March, 1, 6, 30, 0, 0, time.UTC),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			next, err := NextAutomationOccurrenceAfter(tt.cron, start, start, tt.zone)
			if err != nil || next != tt.first.UnixMilli() {
				t.Fatalf("next = %v, %v; want %v", time.UnixMilli(next).UTC(), err, tt.first)
			}
			latest, ok := LatestAutomationOccurrenceAtOrBefore(tt.cron, start, end, tt.zone)
			if !ok || latest != tt.last.UnixMilli() {
				t.Fatalf("latest = %v, %v; want %v", time.UnixMilli(latest).UTC(), ok, tt.last)
			}
		})
	}
}

func TestAutomationScheduleCronRetainsRepeatedHour(t *testing.T) {
	const cron, zone = "*/30 0-1 1 11 *", "America/New_York"
	first := time.Date(2026, time.November, 1, 5, 30, 0, 0, time.UTC).UnixMilli()
	second := time.Date(2026, time.November, 1, 6, 0, 0, 0, time.UTC).UnixMilli()
	next, err := NextAutomationOccurrenceAfter(cron, first, first, zone)
	if err != nil || next != second {
		t.Fatalf("next = %v, %v; want second pass at %v", time.UnixMilli(next).UTC(), err, time.UnixMilli(second).UTC())
	}
	latest, ok := LatestAutomationOccurrenceAtOrBefore(cron, first, second, zone)
	if !ok || latest != second {
		t.Fatalf("latest = %v, %v; want second pass at %v", time.UnixMilli(latest).UTC(), ok, time.UnixMilli(second).UTC())
	}
}

func TestAutomationScheduleFixedCronDST(t *testing.T) {
	parse := func(s string) int64 {
		ts, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return ts.UnixMilli()
	}
	const ny = "America/New_York"
	const nuuk = "America/Nuuk"
	for _, tt := range []struct {
		zone, rule, after, want string
	}{
		{ny, "*/30 2 * * *", "2026-03-08T06:59:00Z", "2026-03-08T07:00:00Z"},
		{ny, "*/30 1 * * *", "2026-11-01T05:30:00Z", "2026-11-02T06:00:00Z"},
		{ny, "*/15 0-6 * * *", "2026-11-01T05:45:00Z", "2026-11-01T06:00:00Z"},
		{ny, "*/1 1 * * *", "2026-11-01T05:59:00Z", "2026-11-01T06:00:00Z"},
		{nuuk, "*/30 23 * * *", "2026-03-29T01:00:00Z", "2026-03-29T01:30:00Z"},
		{nuuk, "FREQ=WEEKLY;BYDAY=SA;BYHOUR=23;BYMINUTE=30", "2026-03-29T01:00:00Z", "2026-03-29T01:30:00Z"},
		{nuuk, "FREQ=WEEKLY;BYDAY=SU;BYHOUR=23;BYMINUTE=30", "2026-03-29T01:00:00Z", "2026-03-30T00:30:00Z"},
	} {
		t.Run(tt.zone+"/"+tt.rule, func(t *testing.T) {
			start, after, want := parse("2026-01-01T00:00:00Z"), parse(tt.after), parse(tt.want)
			if got, err := NextAutomationOccurrenceAfter(tt.rule, start, after, tt.zone); err != nil || got != want {
				t.Fatalf("next = %s (%v), want %s", time.UnixMilli(got).UTC(), err, tt.want)
			}
			if got, ok := LatestAutomationOccurrenceAtOrBefore(tt.rule, start, want, tt.zone); !ok || got != want {
				t.Fatalf("latest = %s (%v), want %s", time.UnixMilli(got).UTC(), ok, tt.want)
			}
		})
	}
}

func TestAutomationScheduleVixieDaySemanticsAndDST(t *testing.T) {
	// Vixie OR semantics when BOTH day-of-month and day-of-week are restricted (neither starts with `*`):
	// `0 9 15 * MON` fires on the 15th OR any Monday.
	// 2026-01-12 is a Monday; 2026-01-15 is a Thursday.
	start := time.Date(2026, time.January, 11, 12, 0, 0, 0, time.UTC).UnixMilli()
	next1, err := NextAutomationOccurrenceAfter("0 9 15 * MON", start, start, "UTC")
	if err != nil {
		t.Fatalf("vixie OR next1: %v", err)
	}
	wantMon := time.Date(2026, time.January, 12, 9, 0, 0, 0, time.UTC).UnixMilli()
	if next1 != wantMon {
		t.Fatalf("got %v, want Monday %v", time.UnixMilli(next1).UTC(), time.UnixMilli(wantMon).UTC())
	}
	next2, err := NextAutomationOccurrenceAfter("0 9 15 * MON", start, next1, "UTC")
	if err != nil {
		t.Fatalf("vixie OR next2: %v", err)
	}
	want15th := time.Date(2026, time.January, 15, 9, 0, 0, 0, time.UTC).UnixMilli()
	if next2 != want15th {
		t.Fatalf("got %v, want 15th %v", time.UnixMilli(next2).UTC(), time.UnixMilli(want15th).UTC())
	}

	// Vixie AND semantics when day-of-month uses `*/2` (unrestricted star term!):
	// `0 9 */2 * MON` fires ONLY on odd days of month that are ALSO Monday!
	// Jan 12 is Monday (even -> skip), Jan 19 is Monday (odd -> match!).
	andNext, err := NextAutomationOccurrenceAfter("0 9 */2 * MON", start, start, "UTC")
	if err != nil {
		t.Fatalf("vixie AND: %v", err)
	}
	wantOddMon := time.Date(2026, time.January, 19, 9, 0, 0, 0, time.UTC).UnixMilli()
	if andNext != wantOddMon {
		t.Fatalf("got %v, want odd Monday %v", time.UnixMilli(andNext).UTC(), time.UnixMilli(wantOddMon).UTC())
	}

	// DST Spring-Forward in America/New_York: 2026-03-08 jumps 02:00 EST -> 03:00 EDT.
	// A 02:30 schedule shifts forward across the skipped hour to 03:30 EDT (07:30 UTC).
	nyLoc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation America/New_York (tzdata): %v", err)
	}
	springAnchor := time.Date(2026, time.March, 8, 1, 0, 0, 0, nyLoc).UnixMilli()
	springNext, err := NextAutomationOccurrenceAfter("FREQ=DAILY;BYHOUR=2;BYMINUTE=30", springAnchor, springAnchor, "America/New_York")
	if err != nil {
		t.Fatalf("spring-forward: %v", err)
	}
	gotSpringNY := time.UnixMilli(springNext).In(nyLoc)
	if gotSpringNY.Day() != 8 || gotSpringNY.Hour() != 3 || gotSpringNY.Minute() != 30 {
		t.Fatalf("spring-forward got %v, want 2026-03-08 03:30 EDT", gotSpringNY)
	}

	// DST Fall-Back in America/New_York: 2026-11-01 repeats 01:00-01:59 (EDT -04:00 then EST -05:00).
	// A 01:30 daily schedule fires ONCE on the earlier EDT pass (05:30 UTC), then next on Nov 2!
	fallAnchor := time.Date(2026, time.November, 1, 0, 15, 0, 0, nyLoc).UnixMilli()
	fallFirst, err := NextAutomationOccurrenceAfter("FREQ=DAILY;BYHOUR=1;BYMINUTE=30", fallAnchor, fallAnchor, "America/New_York")
	if err != nil {
		t.Fatalf("fall-back first: %v", err)
	}
	wantFirstUTC := time.Date(2026, time.November, 1, 5, 30, 0, 0, time.UTC).UnixMilli()
	if fallFirst != wantFirstUTC {
		t.Fatalf("fall-back first pass = %v, want %v (first EDT pass)", time.UnixMilli(fallFirst).UTC(), time.UnixMilli(wantFirstUTC).UTC())
	}
	fallSecond, err := NextAutomationOccurrenceAfter("FREQ=DAILY;BYHOUR=1;BYMINUTE=30", fallAnchor, fallFirst, "America/New_York")
	if err != nil {
		t.Fatalf("fall-back second: %v", err)
	}
	gotSecondNY := time.UnixMilli(fallSecond).In(nyLoc)
	if gotSecondNY.Day() != 2 || gotSecondNY.Hour() != 1 || gotSecondNY.Minute() != 30 {
		t.Fatalf("fall-back second run fired at %v instead of advancing to Nov 2 01:30 EST", gotSecondNY)
	}

	// LatestAutomationOccurrenceAtOrBefore checks
	latest, ok := LatestAutomationOccurrenceAtOrBefore("FREQ=DAILY;BYHOUR=1;BYMINUTE=30", fallAnchor, fallFirst+10*60*1000, "America/New_York")
	if !ok || latest != fallFirst {
		t.Fatalf("LatestAutomationOccurrenceAtOrBefore = (%d, %v), want (%d, true)", latest, ok, fallFirst)
	}
}
