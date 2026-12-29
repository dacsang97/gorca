package orcacli

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestCLITextStdin(t *testing.T) {
	for _, command := range []struct{ key, field string }{
		{"fill", "value"},
		{"computer type-text", "text"},
	} {
		t.Run(command.key, func(t *testing.T) {
			flag := command.field + "-stdin"
			argv := append(strings.Fields(command.key), "--"+flag)
			parsed := ParseArgs(argv, effectiveCommandSpecs())
			const input = "tiếng Việt\n"
			for _, tc := range []struct {
				name      string
				stdin     io.Reader
				wantError string
			}{
				{"valid Unicode", strings.NewReader(input), ""},
				{"invalid UTF-8", strings.NewReader("ok\xff"), "valid UTF-8"},
				{"read failure", iotest.ErrReader(io.ErrUnexpectedEOF), io.ErrUnexpectedEOF.Error()},
				{"missing stdin", nil, "requires stdin"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					method, params, _, err := mapCLICommandToRPC(command.key, parsed, t.TempDir(), tc.stdin)
					if tc.wantError != "" {
						if err == nil || !strings.Contains(err.Error(), tc.wantError) || method != "" || params != nil {
							t.Fatalf("got method=%q params=%v err=%v; want refusal containing %q", method, params, err, tc.wantError)
						}
						return
					}
					p, ok := params.(map[string]any)
					if err != nil || method == "" || !ok || p[command.field] != input {
						t.Fatalf("got method=%q params=%v err=%v; want input preserved", method, params, err)
					}
				})
			}
		})
	}
}
