package ptyhost

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// These vectors come from https://www.superlogical.com/rex/docs/build/program-resume.
const (
	resumeVectorToken = "dummy-token-replace-me"
	resumeVectorTime  = 1795543200
	resumeVectorClear = "pid=74877:time=1795543200:clear=1:mac=c30603369f98fef581a4098be889175b0c74f0641e49f8b25f4326cb38f97c93"
	resumeVectorSet   = "pid=74877:time=1795543200:argv=bnZpbQ==,LVM=,L2hvbWUvdXNlci8ubG9jYWwvc3RhdGUvbnZpbS9zZXNzaW9ucy84ZjJjMWQudmlt:mac=9dbb99bfb856749a87563839d7ce9062818d78cf25909db93f309e0cd3b1909b"
)

func signedResumeVector(fields string) string {
	return fmt.Sprintf("%s:mac=%x", fields, sha256.Sum256([]byte(fields+":"+resumeVectorToken)))
}

func TestResumePublishedReports(t *testing.T) {
	r, ok := parseResumeReport(resumeVectorSet, resumeVectorToken, resumeVectorTime)
	want := []string{"nvim", "-S", "/home/user/.local/state/nvim/sessions/8f2c1d.vim"}
	if !ok || r.pid != 74877 || r.stamp != resumeVectorTime || r.clear || r.cwd != "" || !slices.Equal(r.argv, want) {
		t.Fatalf("published set record = %+v, authenticated=%v", r, ok)
	}
	for _, skew := range []int64{-61, -60, 0, 60, 61} {
		r, ok = parseResumeReport(resumeVectorClear, resumeVectorToken, resumeVectorTime+skew)
		if want := skew >= -60 && skew <= 60; ok != want || ok && (!r.clear || r.argv != nil || r.pid != 74877) {
			t.Errorf("published clear at skew %d = %+v, authenticated=%v", skew, r, ok)
		}
	}
}

func TestResumeUnauthenticatedReports(t *testing.T) {
	const clock = "time=1795543200"
	prefix, digest, _ := strings.Cut(resumeVectorClear, ":mac=")
	for _, tc := range []struct{ name, body, token string }{
		{"query", "?", resumeVectorToken},
		{"no token", resumeVectorClear, ""},
		{"other token", resumeVectorClear, "other-token"},
		{"tampered", "pid=42" + resumeVectorClear[len("pid=74877"):], resumeVectorToken},
		{"truncated", resumeVectorClear[:len(resumeVectorClear)-1], resumeVectorToken},
		{"uppercase digest", prefix + ":mac=" + strings.ToUpper(digest), resumeVectorToken},
		{"nonfinal digest", resumeVectorClear + ":extra=1", resumeVectorToken},
		{"missing pid", signedResumeVector(clock + ":clear=1"), resumeVectorToken},
		{"missing time", signedResumeVector("pid=5:clear=1"), resumeVectorToken},
		{"ambiguous pid", signedResumeVector("pid=5:pid=6:" + clock + ":clear=1"), resumeVectorToken},
		{"ambiguous time", signedResumeVector("pid=5:time=1795543201:" + clock + ":clear=1"), resumeVectorToken},
		{"PID overflow", signedResumeVector("pid=2147483648:" + clock + ":clear=1"), resumeVectorToken},
		{"zero PID", signedResumeVector("pid=0:" + clock + ":clear=1"), resumeVectorToken},
		{"negative PID", signedResumeVector("pid=-5:" + clock + ":clear=1"), resumeVectorToken},
		{"signed PID", signedResumeVector("pid=+5:" + clock + ":clear=1"), resumeVectorToken},
		{"padded PID", signedResumeVector("pid=05:" + clock + ":clear=1"), resumeVectorToken},
		{"time overflow", signedResumeVector("pid=5:time=9223372036854775808:clear=1"), resumeVectorToken},
		{"far future", signedResumeVector("pid=5:time=9223372036854775807:clear=1"), resumeVectorToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if r, ok := parseResumeReport(tc.body, tc.token, resumeVectorTime); ok || r.pid != 0 {
				t.Errorf("untrusted frame identified an owner: %+v, authenticated=%v", r, ok)
			}
		})
	}
	if _, ok := parseResumeReport(resumeVectorClear, resumeVectorToken, -1<<63); ok {
		t.Fatal("overflowing clock delta authenticated")
	}
}

func TestResumeAuthenticatedMalformedReports(t *testing.T) {
	d := base64.StdEncoding.EncodeToString
	for _, fields := range []string{
		"", "clear=0", "clear=1:argv=Yg", "clear=1:pid=5", "clear=1:time=1795543200",
		"clear=1:pid", "clear=1:time",
		"clear=1:bad", "clear=1:bad=!:extra=0", "clear=1:bad=1:bad=2", "clear=1:Bad=0", "clear=1:bad1=0",
		"clear=1::other=value", "clear=1:mac=0", "clear=1:need=unknown:unknown=1", "clear=1:need=", "clear=1:need=pid,",
		"argv=Yg:argv=Yg", "argv=", "argv=,Yg", "argv=Yg=", "argv=Yg===", "argv=Yh==", "argv=Yh", "argv=Yg==Yg==",
		"argv=Yg,8J-YgA==", "argv=Yg,/w==", "argv=Yg,AA==", "argv=Yg,f4A=", "argv=Yg,woA=", "argv=Yg," + d([]byte("a\nb")),
		"argv=" + d([]byte("./cmd")), "argv=" + d([]byte("dir/cmd")), "argv=" + d([]byte(`dir\cmd`)), "argv=" + d([]byte("C:cmd")),
		"argv=" + d([]byte("-cmd")), "argv=Lg", "argv=Li4", "argv=Yg:cwd=", "argv=Yg:cwd=cmVs", "argv=Yg:cwd=" + d([]byte("/a\x00")),
		"argv=Yg" + strings.Repeat(",YQ", 64),
	} {
		r, ok := parseResumeReport(signedResumeVector("pid=5:time=1795543200:"+fields), resumeVectorToken, resumeVectorTime)
		if !ok || r.pid != 5 || r.stamp != resumeVectorTime || r.argv != nil || r.cwd != "" || r.clear {
			t.Errorf("signed malformed fields %q = %+v, authenticated=%v", fields, r, ok)
		}
	}
}

func TestResumeCanonicalArguments(t *testing.T) {
	body := signedResumeVector("cwd=L3Byb2plY3Q:argv=L2Jpbi9jbWQ,4pyT,,LA==:need=argv,cwd,mac:unknown=_.,+/=-:time=1795543200:pid=5")
	r, ok := parseResumeReport(body, resumeVectorToken, resumeVectorTime)
	if !ok || r.clear || r.cwd != "/project" || !slices.Equal(r.argv, []string{"/bin/cmd", "✓", "", ","}) {
		t.Fatalf("canonical report = %+v, authenticated=%v", r, ok)
	}
	body = signedResumeVector("pid=5:time=1795543200:argv=Yg" + strings.Repeat(",YQ", 63))
	r, ok = parseResumeReport(body, resumeVectorToken, resumeVectorTime)
	if !ok || len(r.argv) != 64 || r.argv[0] != "b" || r.argv[63] != "a" {
		t.Fatalf("64-argument report = %+v, authenticated=%v", r, ok)
	}
}

func TestResumeOSCFramesAtEverySplit(t *testing.T) {
	for _, term := range []string{"\a", "\x1b\\"} {
		frame := "before" + resumeOSCOpen + resumeVectorSet + term + "after"
		for i := 0; i <= len(frame); i++ {
			v := newVTState(80, 24, "")
			var got []string
			var public []byte
			for _, chunk := range []string{frame[:i], frame[i:]} {
				_, _, _, _, _, _, output, _ := v.feedWithResumeOutput([]byte(chunk), func(body string) { got = append(got, body) })
				public = append(public, output...)
			}
			if !slices.Equal(got, []string{resumeVectorSet}) || string(public) != "beforeafter" {
				t.Fatalf("terminator=%q split=%d: reports=%d, public=%q", term, i, len(got), public)
			}
			snap := v.snapshot(0, true)
			if snap.ScrollbackANSI != "beforeafter" || snap.PendingEscapeTailANSI != "" || snap.VisibleProjection.Lines[0] != "beforeafter" {
				t.Fatalf("terminator=%q split=%d: private frame affected snapshot", term, i)
			}
		}
	}
}

func TestResumeOSCRejectsEmbeddedCancelledAndOverlongFrames(t *testing.T) {
	frame := resumeOSCOpen + resumeVectorClear + "\a"
	for _, tc := range []struct{ name, before, after string }{
		{"embedded in OSC", "\x1b]2;unfinished", ""},
		{"embedded in overlong OSC", "\x1b]2;" + strings.Repeat("x", 20000), ""},
		{"embedded in DCS", "\x1bPpayload\a", "\x1b\\"},
		{"embedded in overlong DCS", "\x1bP" + strings.Repeat("x", 20000), "\x1b\\"},
		{"embedded in SOS", "\x1bXpayload", "\x1b\\"},
		{"embedded after doubled ESC in DCS", "\x1bPtmux;\x1b\x1b\\", "\x1b\\"},
		{"embedded in C1 DCS", "\x90payload", "\x9c"},
		{"embedded in CSI", "\x1b[1;", ""},
		{"interrupted escape", "\x1b", ""},
		{"interrupted private frame", resumeOSCOpen + "incomplete", ""},
		{"overlong private frame", resumeOSCOpen + strings.Repeat("x", resumeOSCLimit), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newVTState(80, 24, "")
			var got []string
			report := func(body string) { got = append(got, body) }
			for _, chunk := range []string{tc.before, frame[:5], frame[5:], tc.after} {
				_, _, _, _, _, _, public, _ := v.feedWithResumeOutput([]byte(chunk), report)
				if bytes.Contains(public, []byte("pid=74877")) {
					t.Fatal("embedded report leaked into public output")
				}
			}
			if len(got) != 0 {
				t.Fatalf("embedded report reached authenticator: %d", len(got))
			}
			v.feedWithResume([]byte(frame), report)
			if !slices.Equal(got, []string{resumeVectorClear}) {
				t.Fatalf("fresh frame after recovery: %d reports", len(got))
			}
		})
	}
	for _, term := range []string{"\x18", "\x1a", "\x1b\a", "\x1b\x1b\\\a", "\x9c"} {
		v := newVTState(80, 24, "")
		_, _, _, _, _, _, out, _ := v.feedWithResumeOutput([]byte(resumeOSCOpen+resumeVectorSet+term), func(string) {
			t.Fatalf("malformed terminator %q reached authenticator", term)
		})
		if len(out) != 0 {
			t.Fatalf("malformed terminator %q left %d public bytes", term, len(out))
		}
	}
}

func TestResumeOSCStripsPrivateFramesBetweenPublicSegments(t *testing.T) {
	v := newVTState(80, 24, "")
	input := "a\x9d7577;" + resumeVectorSet + "\x9cb" + resumeOSCOpen + "incomplete\x18c" + resumeOSCOpen + resumeVectorClear + "\ad"
	var got []string
	_, _, _, _, _, _, out, _ := v.feedWithResumeOutput([]byte(input), func(body string) { got = append(got, body) })
	if !slices.Equal(got, []string{resumeVectorClear}) || string(out) != "abcd" {
		t.Fatalf("reports=%d, public=%q, want one live report and abcd", len(got), out)
	}
}

func TestResumeOSCFrameSize(t *testing.T) {
	for _, term := range []string{"\a", "\x1b\\"} {
		for _, excess := range []int{0, 1} {
			const fields = "pid=5:time=1795543200:argv=Yg:other="
			n := resumeOSCLimit - len(resumeOSCOpen) - len(term) - len(fields) - len(":mac=") - sha256.Size*2
			body := signedResumeVector(fields + strings.Repeat("x", n+excess))
			v := newVTState(80, 24, "")
			var authenticated bool
			v.feedWithResume([]byte(resumeOSCOpen+body), func(string) { t.Fatal("reported before terminator") })
			v.feedWithResume([]byte(term), func(body string) {
				_, authenticated = parseResumeReport(body, resumeVectorToken, resumeVectorTime)
			})
			if authenticated != (excess == 0) {
				t.Errorf("terminator=%q excess=%d: authenticated=%v", term, excess, authenticated)
			}
		}
	}
}

func TestResumeOSCNeverConsumesReplay(t *testing.T) {
	frame := resumeOSCOpen + resumeVectorSet + "\a"
	for split := 1; split < len(frame); split++ {
		v := newVTState(80, 24, "")
		v.Feed([]byte("history" + frame + frame[:split]))
		snap := v.snapshot(0, true)
		if snap.ScrollbackANSI != "history" || snap.PendingEscapeTailANSI != "" {
			t.Fatalf("seed frame or prefix leaked at split %d", split)
		}
		v.feedWithResume([]byte(frame[split:]), func(string) {
			t.Fatalf("frame started in replay authenticated at split %d", split)
		})
	}
	v := newVTState(80, 24, "")
	v.feedWithResume([]byte(resumeOSCOpen), func(string) { t.Fatal("reported before body") })
	v.Feed([]byte(resumeVectorSet))
	v.feedWithResume([]byte("\a"), func(string) { t.Fatal("frame with replay body authenticated") })
}

func TestResumePreservesMetadataAndPublicOutput(t *testing.T) {
	v := newVTState(80, 24, "")
	type meta struct {
		seq                 uint64
		titleChanged, dirty bool
		title, status       string
		query               bool
	}
	chunks := []string{
		"plain\x1b", "]0;title\a", "\x1b]7501;state=working:app=antigravity\a", "\x1b]7501;?\x1b", "\\", "", "\x1b[2C日本語",
	}
	want := []meta{
		{1, false, false, "", "", false},
		{2, true, false, "title", "", false},
		{3, false, true, "title", `{"state":"working"}`, false},
		{4, false, false, "title", `{"state":"working"}`, false},
		{5, false, false, "title", `{"state":"working"}`, true},
		{5, false, false, "title", `{"state":"working"}`, false},
		{6, false, false, "title", `{"state":"working"}`, false},
	}
	var output []byte
	for i, chunk := range chunks {
		seq, titleChanged, statusChanged, title, status, query, data, _ := v.feedWithResumeOutput([]byte(chunk), func(string) {
			t.Fatal("unrelated escape reached resume parser")
		})
		if got := (meta{seq, titleChanged, statusChanged, title, status, query}); got != want[i] {
			t.Errorf("chunk %d: meta=%+v, want %+v", i, got, want[i])
		}
		output = append(output, data...)
	}
	if string(output) != strings.Join(chunks, "") {
		t.Fatal("unrelated bytes changed in the public stream")
	}
	// This UTF-8 sequence contains 0x9d as a continuation byte, not a C1 OSC.
	v.feedWithResume([]byte("\xc2"), func(string) { t.Fatal("reported a UTF-8 lead byte") })
	v.feedWithResume([]byte("\x9d7577;text"), func(string) { t.Fatal("reported Unicode text") })
	frame := resumeOSCOpen + resumeVectorClear + "\a"
	var got []string
	v.feedWithResume([]byte(frame), func(body string) { got = append(got, body) })
	if !slices.Equal(got, []string{resumeVectorClear}) {
		t.Fatalf("real frame after Unicode text not reported: %d", len(got))
	}
}
