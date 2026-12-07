package macosperm

import "testing"

func TestStatusMissingStepsAndAllGranted(t *testing.T) {
	if s := (Status{}); s.AllGranted() || s.MissingSteps() != StepAccessibility|StepScreenRecording {
		t.Fatalf("empty status: all=%v missing=%d", s.AllGranted(), s.MissingSteps())
	}
	if s := (Status{Accessibility: true}); s.AllGranted() || s.MissingSteps() != StepScreenRecording {
		t.Fatalf("accessibility-only status: all=%v missing=%d", s.AllGranted(), s.MissingSteps())
	}
	if s := (Status{ScreenRecording: true}); s.AllGranted() || s.MissingSteps() != StepAccessibility {
		t.Fatalf("screen-only status: all=%v missing=%d", s.AllGranted(), s.MissingSteps())
	}
	if s := (Status{Accessibility: true, ScreenRecording: true}); !s.AllGranted() || s.MissingSteps() != 0 {
		t.Fatalf("all-granted status: all=%v missing=%d", s.AllGranted(), s.MissingSteps())
	}
}
