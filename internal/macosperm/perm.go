package macosperm

// Step identifies a macOS TCC permission step.
type Step uint8

const (
	StepAccessibility   Step = 1
	StepScreenRecording Step = 2
)

// Status describes the current macOS TCC permission state for the target runtime binary.
type Status struct {
	Supported       bool
	Accessibility   bool
	ScreenRecording bool
	TargetPath      string
}

// AllGranted reports whether both Accessibility and Screen Recording are granted.
func (s Status) AllGranted() bool {
	return s.Accessibility && s.ScreenRecording
}

// MissingSteps returns the bitmask of ungranted permission steps.
func (s Status) MissingSteps() Step {
	var steps Step
	if !s.Accessibility {
		steps |= StepAccessibility
	}
	if !s.ScreenRecording {
		steps |= StepScreenRecording
	}
	return steps
}
