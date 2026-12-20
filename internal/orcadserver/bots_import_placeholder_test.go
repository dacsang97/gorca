package orcadserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/botsecret"
)

func TestImportKeepsFilesWithMadeUpKeys(t *testing.T) {
	for _, s := range []string{
		"export GITHUB_TOKEN=ghp_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
		"token: ghp_XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX",
		"use sk-ant-api03-xxxxxxxxxxxxxxxxxxxxxxxxxxxx for the call",
		"OPENAI_API_KEY=sk-your-api-key-here-xxxxxxxxxxxxxx",
		"key: sk_live_xxxxxxxxxxxxxxxxxxxx",
		"ghp_****************************************",
		"xoxb-0000000000-xxxxxxxxxxxx",
		"AKIAIOSFODNN7EXAMPLE",
		"password: <password>",
		"password=${DB_PASSWORD}",
		"api_key: your_api_key_here",
		"API_KEY=$API_KEY",
		"secret_key = REDACTED12",
		"password: changeme",
		"Authorization: Bearer ${TOKEN}",
		`    ApiKey = Environment.GetEnvironmentVariable("ANTHROPIC_API_KEY")`,
		"        host, port, user, password = p.hostname, p.port, p.username, p.password",
		`cheme:"",username:"",password:"",host:null,port:null`,
		"x.password=this.base.password,this.url.host=this.base.host",
		"Object.defineProperty(a,{set(e){this.password=e},enumerable:!0})",
		"password = os.environ[\"DB_PASSWORD\"]",
	} {
		if botImportHasSecret([]byte(s)) {
			t.Errorf("a made-up key dropped the file: %q", s)
		}
	}
}

func TestImportStillDropsNearMissesOfRealKeys(t *testing.T) {
	for _, s := range []string{
		"ghp_xxxxxxxxxxxxxxxxxxxxxxxxxxxxx1a2b3c4d5e6f", // a real tail after a filler run
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789",      // real-shaped
		"sk-ant-api03-Zx9Qw8Er7Ty6Ui5Op4As3Df2Gh1Jk0Lq", // real-shaped
		"sk_" + "live_abcdefghijklmnopqrstuvwx",         // Stripe-shaped
		"AKIAABCDEFGHIJKLMNOP",                          // real-shaped
		"password=hunter2222",                           // a real value
		"password: <password>\npassword=hunter2222",     // a made-up one does not excuse a real one
		"api_key: ${KEY} and token ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"xapp-1-A0123456789-abcdefghij",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"-----BEGIN RSA PRIVATE KEY-----",
		"-----BEGIN PRIVATE KEY-----\n...",
		"password = Hunter2.x9",
		"password: hunterhunter, then",
		"api_key = abc.def2.ghi3",
	} {
		if !botImportHasSecret([]byte(s)) {
			t.Errorf("a real-looking secret was kept: %q", s)
		}
	}
}

func TestFindSecretReportsTheLine(t *testing.T) {
	data := "# Title\n\nsetup with ghp_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n\nreal: ghp_abcdefghijklmnopqrstuvwxyz0123456789\nend\n"
	if got := botsecret.FindSecret([]byte(data)); got != 5 {
		t.Fatalf("line %d, want 5", got)
	}
	if got := botsecret.FindSecret([]byte("a\nb\npassword: <password>\n")); got != 0 {
		t.Fatalf("made-up key found at line %d", got)
	}
	// A shape at the start of a line is reported on that line, not the one before.
	if got := botsecret.FindSecret([]byte("a\nAKIAABCDEFGHIJKLMNOP\n")); got != 2 {
		t.Fatalf("line %d, want 2", got)
	}
}

func TestImportReadsPlaceholderFilesAndReportsRealSecretsByLine(t *testing.T) {
	home := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("SOUL.md", "soul")
	write("skills/gitops/SKILL.md", "# GitOps\n\nSet `GITHUB_TOKEN=ghp_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx` first.\n")
	write("skills/leaky/SKILL.md", "# Leaky\n\nok\nuse ghp_abcdefghijklmnopqrstuvwxyz0123456789 here\n")
	res, err := readOrcaBotHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.Files["skills/gitops/SKILL.md"]; !ok {
		t.Fatalf("a file with a made-up key was dropped: %v", res.Skipped)
	}
	if _, ok := res.Files["skills/leaky/SKILL.md"]; ok {
		t.Fatal("a file with a real-looking key was kept")
	}
	if got := strings.Join(res.Skipped, "|"); !strings.Contains(got, "skills/leaky/SKILL.md: line 4 looks like a secret") {
		t.Fatalf("skipped: %s", got)
	}
}

// Each of these held a real secret the relaxed filter once let through.
func TestImportFilterFailsClosedOnSecretsNextToStandIns(t *testing.T) {
	// Two AKIA keys in a row: a made-up one, then a real one.
	for _, sep := range []string{"\n", " ", "\r\n", ", "} {
		in := "AKIAIOSFODNN7EXAMPLE" + sep + "AKIA" + "ABCDEFGHIJKLMNOP"
		want := 1
		if strings.Contains(sep, "\n") {
			want = 2
		}
		if got := botsecret.FindSecret([]byte(in)); got != want {
			t.Errorf("two AKIA keys %q: line %d, want %d", in, got, want)
		}
	}
	ghp := "ghp_" + "abcdefghijklmnopqrstuvwxyz0123456789"
	akia := "AKIA" + "ABCDEFGHIJKLMNOP"
	for _, s := range []string{
		// 1. a real AWS key touching a made-up one
		"AKIAIOSFODNN7EXAMPLE\n" + akia,
		"AKIAXXXXXXXXXXXXXXXX\n" + akia,
		"AKIAIOSFODNN7EXAMPLE " + akia,
		",AKIAXXXXXXXXXXXXXXXX," + akia,
		// 2. a value running into a real secret
		"password=${VAR}," + ghp,
		"password=<x>" + ghp,
		"api_key: changeme," + ghp,
		// 3. a wrapper character does not make a password a stand-in
		"password: $ecretP4ss!",
		"password: (Secret1)x",
		"password: %Passw0rd1",
		"password: [Pw12345]",
		"password: {Pw12345}",
		"password: <hunter2real>",
		"password: {{hunter2real}}",
		"password: $Hunter2real",
		// 4. key-name words are not a marker
		"password: MySecretPassword",
		"api_key: tokenvaluesecretkey1",
		"password: passwordpassword",
		"password: your_Hunter2real",
		// 5. code-looking values that are passwords
		"password: correct.horse.battery",
		"password: env.hunter2x",
		"password: abc,def1234",
		"password: Secret1(x",
		"password: environment.hunter2",
		"password: correct.horse.battery.staple",
		"password: abc.def",
		// near misses of a wrapper or a variable
		"password: $uperS3cretPass!",
		"password: (Tr0ub4dor&3)",
		"password: %s3cr3tV4lue9",
		"password: [Tr0ub4dor&3x]",
		"password=$6$rounds$abcdefghijklmnopqrstuvwxyz0123456789",
		// a real default after an env reader
		`password = os.getenv("PW", "hunter2real9")`,
		`api_key = os.environ.get("K") or "AbCdEf123456real"`,
	} {
		if !botImportHasSecret([]byte(s)) {
			t.Errorf("a secret was kept: %q", s)
		}
	}
	for _, s := range []string{
		"password: your_password_here",
		"password: <password>",
		"api_key: <your-api-key>",
		"password: {{ password }}",
		"password: ${DB_PASSWORD},",
		"password: $DB_PASSWORD",
		"AKIAIOSFODNN7EXAMPLE\nAKIAXXXXXXXXXXXXXXXX\n",
		`ApiKey = Environment.GetEnvironmentVariable("ANTHROPIC_API_KEY")`,
		"host, port, user, password = p.hostname, p.port, p.username, p.password",
		"password = config.password",
		"password: [REDACTED]",
		"password: %DB_PASSWORD%",
		`password = os.getenv("DB_PASSWORD", "changeme")`,
	} {
		if botImportHasSecret([]byte(s)) {
			t.Errorf("a stand-in dropped the file: %q", s)
		}
	}
}
