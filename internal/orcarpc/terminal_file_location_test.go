package orcarpc

import "testing"

func TestSplitTerminalFileLocation(t *testing.T) {
	for _, tc := range []struct {
		raw, path    string
		line, column int
	}{
		{raw: `C:\my work\math.cpp(9)`, path: `C:\my work\math.cpp`, line: 9},
		{raw: `C:\work\math.cpp(9, 4)`, path: `C:\work\math.cpp`, line: 9, column: 4},
		{raw: `C:\work\math.cpp:9:4:`, path: `C:\work\math.cpp`, line: 9, column: 4},
		{raw: `src/math.cpp#L9C4-L11`, path: `src/math.cpp`, line: 9, column: 4},
		{raw: `./spec/calc_spec.rb[1:3]`, path: `./spec/calc_spec.rb`},
		{raw: `./spec/calc_spec.rb[1:1,1:4]`, path: `./spec/calc_spec.rb`},
		{raw: `./Photos(3)`, path: `./Photos(3)`},
		{raw: `Loc: [/tmp/my project/math.cpp(9)]`, path: `/tmp/my project/math.cpp`, line: 9},
		{raw: `[./math.cpp(9)]`, path: `./math.cpp`, line: 9},
		{raw: `[./Photos(3)]`, path: `[./Photos(3)]`},
		{raw: `./math.cpp(9)]`, path: `./math.cpp(9)]`},
		{raw: `./spec/calc_spec.rb[1:x]`, path: `./spec/calc_spec.rb[1:x]`},
	} {
		if path, line, column := SplitTerminalFileLocation(tc.raw); path != tc.path || line != tc.line || column != tc.column {
			t.Errorf("%q: got (%q, %d, %d), want (%q, %d, %d)", tc.raw, path, line, column, tc.path, tc.line, tc.column)
		}
	}
}
