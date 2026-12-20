package orcacli

import (
	"encoding/json"
	"testing"
)

func TestComputerWaitRequiresEveryMatchingControlEnabled(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{`{"snapshot":{"treeText":"0 window\n\t1 button Save\n\t2 button Save As","disabledElementIndexes":[2]}}`, false},
		{`{"snapshot":{"treeText":"0 window\n\t1 button (selected, disabled) Save"}}`, false},
		{`{"snapshot":{"treeText":"0 window\n\t1 button Save\n\t2 button Cancel","disabledElementIndexes":[2]}}`, true},
		{`{"snapshot":{"treeText":"Save\n0 window"}}`, false},
	} {
		var result map[string]any
		if err := json.Unmarshal([]byte(tc.raw), &result); err != nil {
			t.Fatal(err)
		}
		if computerWaitMatch(result, "enabled", "save") != tc.want {
			t.Errorf("unexpected match for %s", tc.raw)
		}
	}
}
