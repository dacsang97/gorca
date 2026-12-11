package paired

import (
	"strings"
	"testing"
)

func TestSanitizeDeviceLabel(t *testing.T) {
	prefix := strings.Repeat("a", 62)
	for _, tc := range []struct{ label, want string }{
		{prefix + "😀extra", prefix + "😀"},
		{prefix + "a😀extra", prefix + "a"},
		{"  My   iPhone\u202e  ", "My iPhone"},
		{"\x00\xff", ""},
	} {
		if got := sanitizeDeviceLabel(tc.label); got != tc.want {
			t.Errorf("sanitizeDeviceLabel(%q) = %q, want %q", tc.label, got, tc.want)
		}
	}
}
