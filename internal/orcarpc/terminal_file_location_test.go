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
		{raw: `C:\jobs\deploy.vbs(3, 1) Microsoft VBScript runtime error: Type mismatch`, path: `C:\jobs\deploy.vbs`, line: 3, column: 1},
		{raw: `C:\my jobs\a.VBS(13, 5) Deploy tool: No config`, path: `C:\my jobs\a.VBS`, line: 13, column: 5},
		{raw: `C:\jobs\run.vbs(3, 1) (null): File not found`, path: `C:\jobs\run.vbs`, line: 3, column: 1},
		{raw: `C:\jobs\job.wsf(3, 2) Microsoft VBScript runtime error: x`, path: `C:\jobs\job.wsf`, line: 3, column: 2},
		{raw: `report.pdf(3, 1) notes`, path: `report.pdf(3, 1) notes`},
		{raw: `./src/app.nim(12)   main`, path: `./src/app.nim`, line: 12},
		{raw: `C:\my work\build.NIMS(8) at run`, path: `C:\my work\build.NIMS`, line: 8},
		{raw: `pkg.nimble(5, 3) template/generic instantiation from here`, path: `pkg.nimble`, line: 5, column: 3},
		{raw: `app.nim(12, 4) Error: tools/check.vbs(3, 1) Type mismatch`, path: `app.nim`, line: 12, column: 4},
		{raw: `tools/check.vbs(3, 1) Error: app.nim(12, 4) failed`, path: `tools/check.vbs`, line: 3, column: 1},
		{raw: `app.nim(12, 4) Error: spec/calc_spec.rb[1:3]`, path: `app.nim`, line: 12, column: 4},
		{raw: `main.cpp(12)   main`, path: `main.cpp(12)   main`},
	} {
		if path, line, column := SplitTerminalFileLocation(tc.raw); path != tc.path || line != tc.line || column != tc.column {
			t.Errorf("%q: got (%q, %d, %d), want (%q, %d, %d)", tc.raw, path, line, column, tc.path, tc.line, tc.column)
		}
	}
}
