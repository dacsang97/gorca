package automations

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo/ui"
)

func TestAutomationEditorEditTimezonePatch(t *testing.T) {
	const savedZone = "America/New_York"
	workspaceID := "repo-1::workspace-1"
	row := HostAutomationRow{
		MachineID: "upstream",
		Automation: orcarpc.AutomationItem{
			ID:          "auto-1",
			Name:        "Daily",
			Prompt:      "Check status",
			WorkspaceID: &workspaceID,
			RRule:       "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
			Timezone:    savedZone,
		},
	}
	s := NewState()
	s.OpenEditModal(row)
	mach := MachineInfo{ID: row.MachineID}
	payload := func() map[string]any {
		t.Helper()
		sub, msg := BuildEditorSubmission(&s.Editor, mach)
		if msg != "" {
			t.Fatal(msg)
		}
		return sub.Payload
	}
	assertNoTimezone := func(fields map[string]any) {
		t.Helper()
		for _, key := range []string{"timezone", "timezoneExplicit"} {
			if value, ok := fields[key]; ok {
				t.Errorf("unchanged timezone must omit %s, got %v", key, value)
			}
		}
	}

	s.Editor.Name.Set("Daily status")
	assertNoTimezone(payload())

	s.Editor.Preset.Set("weekly")
	s.Editor.Weekday.Set("FR")
	fields := payload()
	assertNoTimezone(fields)
	if fields["rrule"] != "FREQ=WEEKLY;BYDAY=FR;BYHOUR=9;BYMINUTE=0" {
		t.Fatalf("repeat change lost its weekly rule: %v", fields["rrule"])
	}

	s.Editor.Timezone.Set(" Europe/Paris ")
	fields = payload()
	if fields["timezone"] != "Europe/Paris" || fields["timezoneExplicit"] != true {
		t.Fatalf("changed zone must be sent as explicit, got timezone=%v timezoneExplicit=%v", fields["timezone"], fields["timezoneExplicit"])
	}

	s.Editor.Timezone.Set(savedZone)
	assertNoTimezone(payload())

	for _, tz := range []string{"", "Local", "Mars/Olympus"} {
		s.Editor.Timezone.Set(tz)
		if _, msg := BuildEditorSubmission(&s.Editor, mach); !strings.Contains(msg, "Unknown time zone") {
			t.Errorf("expected invalid zone %q to be rejected, got %q", tz, msg)
		}
	}

	row.Automation.Timezone = ""
	s.OpenEditModal(row)
	s.Editor.Name.Set("Legacy automation")
	assertNoTimezone(payload())
}

func TestAutomationEditorCreateTimezonePayload(t *testing.T) {
	s := NewState()
	s.OpenCreateModal("upstream", nil)
	s.Editor.Name.Set("Daily")
	s.Editor.PromptBuf.Set(ui.NewTextBuffer("Check status"))
	s.Editor.WorkspaceID.Set("repo-1::workspace-1")
	mach := MachineInfo{ID: "upstream"}
	defaultZone := s.Editor.Timezone.Peek()
	customZone := "Europe/Paris"
	if customZone == defaultZone {
		customZone = "America/New_York"
	}

	for _, tc := range []struct {
		name, input, wantZone string
		explicit              bool
	}{
		{name: "default", input: defaultZone, wantZone: defaultZone},
		{name: "blank falls back to default", wantZone: defaultZone},
		{name: "custom", input: customZone, wantZone: customZone, explicit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.Editor.Timezone.Set(tc.input)
			sub, msg := BuildEditorSubmission(&s.Editor, mach)
			if msg != "" {
				t.Fatal(msg)
			}
			if got := sub.Payload["timezone"]; got != tc.wantZone {
				t.Errorf("timezone = %v, want %q", got, tc.wantZone)
			}
			gotExplicit, hasExplicit := sub.Payload["timezoneExplicit"]
			if hasExplicit != tc.explicit || (hasExplicit && gotExplicit != true) {
				t.Errorf("timezoneExplicit = %v (present=%t), want true only on custom zone", gotExplicit, hasExplicit)
			}
		})
	}
}
