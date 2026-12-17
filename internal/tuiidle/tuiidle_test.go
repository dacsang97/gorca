package tuiidle

import "testing"

func TestStockTUIIdleHonorsOMPOverlayAndHook(t *testing.T) {
	in := Input{Agent: "omp", Lines: []string{"Setup"}, Title: "π - Session", OutputAgeMS: 5000, TitleAgeMS: 5000, Painted: true, AlternateScreen: true}
	v, err := Evaluate(in)
	if err != nil || v.Ready() {
		t.Fatalf("OMP overlay must refuse readiness: %+v, %v", v, err)
	}
	in.AlternateScreen = false
	in.Lines = nil
	in.Title = ""
	in.OutputAgeMS, in.TitleAgeMS = -1, -1
	in.Hook = &Hook{State: "done"}
	v, err = Evaluate(in)
	if err != nil || v.Kind != "ready-strong" {
		t.Fatalf("fresh authenticated OMP receipt should settle headless: %+v, %v", v, err)
	}
}

func TestStockTUIIdleRoutesShellRefusal(t *testing.T) {
	in := Input{Lines: []string{"zsh: command not found: omp"}, Commands: []string{"omp"}}
	got, err := MissingCommand(in)
	if err != nil || got != in.Lines[0] {
		t.Fatalf("refusal = %q, %v", got, err)
	}
	in.Commands = []string{"codex"}
	got, err = MissingCommand(in)
	if err != nil || got != "" {
		t.Fatalf("unrelated tool refusal = %q, %v", got, err)
	}
}
