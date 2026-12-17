// Package tuiidle evaluates Orca's bundled terminal-readiness rules in a pure-Go JS runtime.
package tuiidle

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/grafana/sobek"
)

//go:embed upstream.js
var upstream string

// Input is one observation, not a collection of independently timed verdicts.
// Negative ages mean the native PTY has no corresponding clock.
type Input struct {
	Agent           string   `json:"agent,omitempty"`
	Lines           []string `json:"lines"`
	Title           string   `json:"title,omitempty"`
	Text            string   `json:"text,omitempty"`
	OutputAgeMS     int64    `json:"outputAgeMS"`
	TitleAgeMS      int64    `json:"titleAgeMS"`
	Painted         bool     `json:"painted"`
	ShellForeground bool     `json:"shellForeground"`
	AlternateScreen bool     `json:"alternateScreen,omitempty"`
	LaunchReadiness bool     `json:"launchReadiness,omitempty"`
	StatusRetired   bool     `json:"statusRetired,omitempty"`
	Hook            *Hook    `json:"hook,omitempty"`
	Osc             *OSC     `json:"osc,omitempty"`
	Commands        []string `json:"commands,omitempty"`
	Cursor          *Cursor  `json:"cursor,omitempty"`
}

type Hook struct {
	State             string `json:"state"`
	BlockedReason     string `json:"blockedReason,omitempty"`
	BackgroundHold    bool   `json:"backgroundHold,omitempty"`
	TaskWakeupPending bool   `json:"taskWakeupPending,omitempty"`
	FinalFrameDelayMS int64  `json:"finalFrameDelayMS,omitempty"`
}

type OSC struct {
	State         string `json:"state"`
	AgeMS         int64  `json:"ageMS"`
	Boundary      bool   `json:"boundary,omitempty"`
	ProgramAtRest bool   `json:"programAtRest,omitempty"`
	SignInAgeMS   *int64 `json:"signInAgeMS,omitempty"`
}

type Cursor = orcarpc.TerminalCursorContext

type Verdict struct {
	Kind            string `json:"kind"`
	Reason          string `json:"reason,omitempty"`
	QuietForeground string `json:"quietForeground,omitempty"`
	RecheckAt       int64  `json:"recheckAt,omitempty"`
}

func (v Verdict) Ready() bool { return v.Kind == "ready-strong" || v.Kind == "ready-weak" }

type Rule struct {
	ID            string `json:"ruleId"`
	State         string `json:"state"`
	Strength      string `json:"strength,omitempty"`
	RequiresQuiet bool   `json:"requiresQuiet,omitempty"`
	WithoutClock  string `json:"withoutClock,omitempty"`
}

type Inspection struct {
	Rule         *Rule  `json:"rule"`
	Blocker      string `json:"blocker"`
	ExplicitIdle bool   `json:"explicitIdle"`
	Ready        bool   `json:"ready"`
	QuietReady   bool   `json:"quietReady"`
}

// The sandbox only receives JSON values; it has no host APIs, modules or filesystem.
// Each borrowed VM has one owner and keeps Orca's compiled regex and title caches.
type engine struct {
	vm    *sobek.Runtime
	api   *sobek.Object
	parse sobek.Callable
}

var program = sync.OnceValues(func() (*sobek.Program, error) {
	return sobek.Compile("orca-tui-idle.js", upstream, false)
})
var engines sync.Pool

func newEngine() (*engine, error) {
	compiled, err := program()
	if err != nil {
		return nil, err
	}
	vm := sobek.New()
	if _, err := vm.RunProgram(compiled); err != nil {
		return nil, err
	}
	api, ok := vm.Get("OrcaTUI").(*sobek.Object)
	if !ok {
		return nil, fmt.Errorf("Orca rule bundle did not expose OrcaTUI")
	}
	parse, ok := sobek.AssertFunction(vm.Get("JSON").ToObject(vm).Get("parse"))
	if !ok {
		return nil, fmt.Errorf("ECMAScript JSON.parse is unavailable")
	}
	// Orca compiles the bundled regular expressions lazily across the catalog.
	// Warm those caches with trusted, empty input before timing live frames.
	seed := vm.NewObject()
	for _, name := range []string{"inspect", "evaluate"} {
		fn, ok := sobek.AssertFunction(api.Get(name))
		if !ok {
			return nil, fmt.Errorf("Orca rule bundle has no %s function", name)
		}
		if _, err := fn(api, seed); err != nil {
			return nil, fmt.Errorf("initialize Orca tui-idle %s: %w", name, err)
		}
	}
	return &engine{vm: vm, api: api, parse: parse}, nil
}

func call[T any](name string, in Input) (T, error) {
	var out T
	payload, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	e, _ := engines.Get().(*engine)
	if e == nil {
		e, err = newEngine()
		if err != nil {
			return out, err
		}
	}
	fn, ok := sobek.AssertFunction(e.api.Get(name))
	if !ok {
		return out, fmt.Errorf("Orca rule bundle has no %s function", name)
	}
	arg, err := e.parse(sobek.Undefined(), e.vm.ToValue(string(payload)))
	if err != nil {
		return out, err
	}
	// Rule evaluation must not leave a PTY watcher stuck on one malformed frame.
	timedOut := make(chan struct{})
	timer := time.AfterFunc(250*time.Millisecond, func() {
		e.vm.Interrupt("tui-idle rule evaluation exceeded 250ms")
		close(timedOut)
	})
	res, err := fn(e.api, arg)
	if !timer.Stop() {
		<-timedOut
		e.vm.ClearInterrupt()
	}
	if err != nil {
		return out, fmt.Errorf("Orca tui-idle %s: %w", name, err)
	}
	encoded, err := json.Marshal(res.Export())
	if err == nil {
		err = json.Unmarshal(encoded, &out)
	}
	engines.Put(e)
	return out, err
}

func Evaluate(in Input) (Verdict, error) {
	return call[Verdict]("evaluate", in)
}

func Inspect(in Input) (Inspection, error) {
	return call[Inspection]("inspect", in)
}

func MissingCommand(in Input) (string, error) {
	return call[string]("missing", in)
}
