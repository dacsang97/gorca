package orcadserver

import (
	"encoding/json"
	"testing"
)

func TestAutomationTerminalExitFrameMustProveCleanExit(t *testing.T) {
	svc := &AutomationService{}
	for _, tc := range []struct {
		name, payload string
		wantClean     bool
	}{
		{"clean", `{"exitCode":0,"signal":null}`, true},
		{"error", `{"exitCode":2,"signal":null}`, false},
		{"closed", `{"exitCode":0,"closed":true}`, false},
		{"signalled", `{"exitCode":0,"signal":15}`, false},
		{"missing", `{"signal":null}`, false},
	} {
		svc.RecordPTYExitFromFrame(tc.name, json.RawMessage(tc.payload))
		code, known := svc.lookupPTYExitCode(tc.name)
		if clean := known && code == 0; clean != tc.wantClean {
			t.Errorf("%s: clean = %v, want %v", tc.name, clean, tc.wantClean)
		}
	}
}
