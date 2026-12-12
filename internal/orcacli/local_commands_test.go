package orcacli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillsGetServesBundledGuide(t *testing.T) {
	var out, errOut bytes.Buffer
	code := Run(context.Background(), []string{"skills", "get", "orchestration", "--json"}, t.TempDir(), nil, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	var guide struct {
		Name     string `json:"name"`
		Markdown string `json:"markdown"`
	}
	if err := json.Unmarshal(out.Bytes(), &guide); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if guide.Name != "orchestration" || !strings.Contains(guide.Markdown, "worker-start") {
		t.Fatalf("unexpected guide: %+v", guide)
	}

	out.Reset()
	if code := Run(context.Background(), []string{"skills", "get", "orchestration", "--reference", "references/messaging-and-gates.md"}, t.TempDir(), nil, &out, &errOut); code != 0 || out.Len() == 0 {
		t.Fatalf("reference lookup failed (%d): %s", code, errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := Run(context.Background(), []string{"skills", "get", "no-such-topic"}, t.TempDir(), nil, &out, &errOut); code == 0 {
		t.Fatal("unknown topic must fail")
	}
}

func TestSkillsInstallAndUpdateRejectBlankSkillEntries(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	for _, command := range []string{"install", "update"} {
		t.Run(command, func(t *testing.T) {
			for _, flags := range [][]string{
				{"--skill", ""},
				{"--skill", "orchestration", "--skill", " \t", "--skill", "orca-cli"},
			} {
				var out, errOut bytes.Buffer
				argv := append([]string{"skills", command, "--dry-run"}, flags...)
				code := Run(context.Background(), argv, dir, nil, &out, &errOut)
				if code != 1 || !strings.Contains(errOut.String(), "--skill must not be empty") {
					t.Fatalf("%q: expected blank --skill error, got exit %d: %s%s", argv, code, out.String(), errOut.String())
				}
			}
		})
	}
}

func TestInlineFileFlagsRejectBlankFileWithoutRejectingInlineClear(t *testing.T) {
	dir := t.TempDir()
	body := filepath.Join(dir, "body.md")
	for _, text := range []string{"", " \r\n\t", "\ufeff", "\ufeff \n"} {
		if err := os.WriteFile(body, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		err := inlineFileFlags(map[string]any{"bodyFile": "body.md"}, dir)
		if err == nil || err.Code != "invalid_argument" || !strings.Contains(err.Message, "--body-file") {
			t.Fatalf("file with %q: got %v", text, err)
		}
	}
	params := map[string]any{"body": ""}
	if err := inlineFileFlags(params, dir); err != nil || params["body"] != "" {
		t.Fatalf("inline clear: got %v, %v", params, err)
	}
}

func TestInlineFileFlagsReadsRelativeToCWD(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "spec.md"), []byte("Do the thing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"specFile": "spec.md"}
	if err := inlineFileFlags(params, dir); err != nil {
		t.Fatal(err)
	}
	if params["spec"] != "Do the thing\n" || params["specFile"] != nil {
		t.Fatalf("spec not inlined: %v", params)
	}
	both := map[string]any{"specFile": "spec.md", "spec": "inline"}
	if err := inlineFileFlags(both, dir); err == nil {
		t.Fatal("--spec and --spec-file together must fail")
	}
}
