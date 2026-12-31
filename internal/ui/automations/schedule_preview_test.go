package automations

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestSchedulePreviewAcrossDST(t *testing.T) {
	const zone = "America/New_York"
	spring := draftSchedule{rule: "FREQ=DAILY;BYHOUR=2;BYMINUTE=30", zone: zone}
	result := spring.forecast(time.Date(2026, 3, 7, 0, 0, 0, 0, time.UTC), scheduleForecast{})
	for i, want := range []string{"Mar 7 02:30 -05:00", "Mar 8 03:30 -04:00", "Mar 9 02:30 -04:00"} {
		if got := result.runs[i].Format("Jan 2 15:04 -07:00"); got != want {
			t.Fatalf("spring occurrence %d = %q, want %q (%s)", i, got, want, result.problem)
		}
	}

	fall := draftSchedule{rule: "*/30 * * * *", zone: zone, custom: true}
	result = fall.forecast(time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC), scheduleForecast{})
	if got := result.runs[0].Format("15:04 -07:00"); got != "01:30 -04:00" {
		t.Fatalf("missing the first 01:30: %s (%s)", got, result.problem)
	}
	// At the first run the window rolls over to the second pass of 1am.
	result = fall.forecast(result.runs[0], result)
	for i, want := range []string{"01:00 -05:00", "01:30 -05:00", "02:00 -05:00", "02:30 -05:00", "03:00 -05:00"} {
		if got := result.runs[i].Format("15:04 -07:00"); got != want {
			t.Fatalf("fall occurrence %d = %q, want %q (%s)", i, got, want, result.problem)
		}
	}
}

func TestSchedulePreviewPreservesUneditedLegacyRule(t *testing.T) {
	const saved = "FREQ=WEEKLY;BYDAY=MO,WE;BYHOUR=8;INTERVAL=2"
	s := NewState()
	s.OpenEditModal(HostAutomationRow{Automation: orcarpc.AutomationItem{RRule: saved, Timezone: "UTC"}})
	d := &s.Editor
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	preview := d.schedule().forecast(now, scheduleForecast{})
	if got := preview.runs[0].Format("Mon 15:04"); got != "Mon 08:00" {
		t.Fatalf("saved schedule is still runnable: %s (%s)", got, preview.problem)
	}
	payload := make(map[string]any)
	if problem := d.writeSchedule(payload); problem != "" || payload["rrule"] != nil || d.CustomSchedule.Peek() != saved {
		t.Fatalf("editing unrelated fields changed the legacy rule: %v (%s)", payload, problem)
	}
	d.CustomSchedule.Set("FREQ=WEEKLY;BYDAY=MO,WE;BYHOUR=9;INTERVAL=2")
	if result := d.schedule().forecast(now, scheduleForecast{}); !result.ruleError || !result.runs[0].IsZero() || d.writeSchedule(payload) == "" {
		t.Fatal("an edited unsupported clause must be rejected by both preview and save")
	}
}
