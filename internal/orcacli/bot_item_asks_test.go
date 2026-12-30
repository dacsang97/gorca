package orcacli

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func mapBotItemAskTest(t *testing.T, args ...string) (map[string]any, *CLIError) {
	t.Helper()
	specs := effectiveCommandSpecs()
	parsed := NormalizeCommandPositionals(specs, ParseArgs(append([]string{"bot", "item", "set", "42"}, args...), specs))
	method, raw, _, err := mapCLICommandToRPC(strings.Join(parsed.CommandPath, " "), parsed, ".", strings.NewReader(""))
	if err != nil {
		return nil, err
	}
	if method != "bots.items.set" {
		t.Fatalf("unexpected method %q", method)
	}
	return raw.(map[string]any), nil
}

func TestBotItemAskOrderedDecisions(t *testing.T) {
	params, err := mapBotItemAskTest(t, "--ask=First?", "--option", "A| detail | more", "--multi", "--comment", "context", "--option=B", "--recommended=2", "--ask", "Free?", "--ask", "Last?", "--option=C", "--recommended", "1", "--multi")
	if err != nil {
		t.Fatal(err)
	}
	if params["id"] != "42" || params["comment"] != "context" {
		t.Fatalf("lost context: %#v", params)
	}
	for _, key := range []string{"ask", "option", "recommended", "multi"} {
		if _, ok := params[key]; ok {
			t.Fatalf("unexpected legacy field %s", key)
		}
	}
	got, marshalErr := json.Marshal(params["decisions"])
	const want = `[{"text":"First?","options":["A | detail | more","B"],"recommended":2,"multi":true},{"text":"Free?","options":[],"multi":false},{"text":"Last?","options":["C"],"recommended":1,"multi":true}]`
	if marshalErr != nil || string(got) != want {
		t.Fatalf("decisions = %s (%v), want %s", got, marshalErr, want)
	}
}

func TestBotItemAskLegacyFields(t *testing.T) {
	p, err := mapBotItemAskTest(t, "--ask", "One?", "--option=A", "--recommended=1", "--option=B", "--recommended=2", "--multi")
	if err != nil || p["decisions"] != nil || p["ask"] != "One?" || !reflect.DeepEqual(p["option"], []string{"A", "B"}) || p["recommended"] != "2" || p["multi"] != true {
		t.Fatalf("single: %#v %v", p, err)
	}
	p, err = mapBotItemAskTest(t, "--ask=One?", "--ask", "Two?")
	if err != nil || p["decisions"] != nil || !reflect.DeepEqual(p["ask"], []string{"One?", "Two?"}) {
		t.Fatalf("plain: %#v %v", p, err)
	}
}

func TestBotItemAskInvalidGrouping(t *testing.T) {
	for _, args := range [][]string{
		{"--option=A", "--ask=Later"}, {"--multi"}, {"--recommended=1"}, {"--ask=Q", "--ask", " "}, {"--ask"}, {"--ask=Q", "--option"}, {"--ask=Q", "--option= | hint"}, {"--ask=Q", "--multi=false", "--multi"}, {"--ask=Q", "--recommended=1", "--option=A"}, {"--ask=Q", "--option=A", "--ask=Next", "--recommended=1"}, {"--ask=Q", "--option=A", "--recommended=0"}, {"--ask=Q", "--option=A", "--recommended=1.5"},
	} {
		if _, err := mapBotItemAskTest(t, args...); err == nil || err.Code != "invalid_argument" {
			t.Errorf("%q: expected invalid_argument, got %v", args, err)
		}
	}
}
