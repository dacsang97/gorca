package orcadserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeBotHomeFile(t *testing.T, e *botsTestEnv, bot map[string]any, rel, content string) string {
	t.Helper()
	root, err := e.srv.botsRoot()
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, bot["folder"].(string))
	path := filepath.Join(home, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestShareLifecyclePreparePublishReviewStopView(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Shared", "purpose": "Shares clean notes."})["bot"].(map[string]any)
	id := bot["id"].(string)
	home := writeBotHomeFile(t, e, bot, "SOUL.md", "# Shared\n\nI help the owner with release notes.\n")

	prep := e.mustCall(t, "bots.share.prepare", map[string]any{"botId": id})
	candidate := prep["candidate"].(map[string]any)
	candID, _ := candidate["candidateId"].(string)
	if candID == "" || candidate["blocked"] != false {
		t.Fatalf("prepare candidate: %v", candidate)
	}
	if flags, _ := candidate["flags"].([]any); len(flags) != 0 {
		t.Fatalf("clean bot has flags: %v", flags)
	}

	view := e.mustCall(t, "bots.share.view", map[string]any{"botId": id, "candidateId": candID, "part": "soul"})
	files := view["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("view soul files: %v", view)
	}
	if f := files[0].(map[string]any); f["path"] != "SOUL.md" || !strings.Contains(f["text"].(string), "release notes") {
		t.Fatalf("view file: %v", f)
	}

	pub := e.mustCall(t, "bots.share.publish", map[string]any{"botId": id, "candidateId": candID, "setupNote": "Check the repo first."})
	if pub["status"] != "ok" {
		t.Fatalf("publish: %v", pub)
	}
	value := pub["value"].(map[string]any)
	share := value["share"].(map[string]any)
	shareID, _ := share["id"].(string)
	url, _ := share["url"].(string)
	if shareID == "" || !strings.HasPrefix(url, "file://") || share["pinnedVersionId"] == nil {
		t.Fatalf("published share: %v", share)
	}
	artifactPath := strings.TrimPrefix(url, "file://")
	data, err := os.ReadFile(artifactPath)
	if err != nil {
		t.Fatalf("artifact missing: %v", err)
	}
	if strings.Contains(string(data), "sk-") || !strings.Contains(string(data), "release notes") {
		t.Fatalf("artifact content: %s", data)
	}
	// The shared snapshot lives under the profile, not in the bot's home.
	if stat, err := os.Stat(artifactPath); err != nil || stat.Mode().Perm()&0o077 != 0 {
		t.Fatalf("artifact permissions: %v %v", stat, err)
	}
	if strings.HasPrefix(artifactPath, home) {
		t.Fatalf("artifact written into bot home: %s", artifactPath)
	}

	status := e.mustCall(t, "bots.share.status", map[string]any{"botId": id})
	list := status["value"].([]any)
	if status["status"] != "ok" || len(list) != 1 || list[0].(map[string]any)["id"] != shareID {
		t.Fatalf("status: %v", status)
	}

	rev := e.mustCall(t, "bots.share.review", map[string]any{"shareId": shareID})
	review := rev["review"].(map[string]any)
	if review["shareId"] != shareID || !strings.Contains(review["bot"].(map[string]any)["purpose"].(string), "release notes") {
		t.Fatalf("review: %v", rev)
	}
	// An old version id is null (moved), not a new review.
	if old := e.mustCall(t, "bots.share.review", map[string]any{"shareId": shareID, "versionId": "ver_old"}); old["review"] != nil {
		t.Fatalf("review old version: %v", old)
	}

	// Update link uses the current version id and keeps the same share id.
	prep2 := e.mustCall(t, "bots.share.prepare", map[string]any{"botId": id})
	cand2 := prep2["candidate"].(map[string]any)["candidateId"].(string)
	upd := e.mustCall(t, "bots.share.publish", map[string]any{
		"botId": id, "candidateId": cand2, "setupNote": "Updated.",
		"link": map[string]any{"shareId": shareID, "expectedVersionId": share["pinnedVersionId"]},
	})
	if upd["value"].(map[string]any)["share"].(map[string]any)["id"] != shareID {
		t.Fatalf("update made a new link: %v", upd)
	}
	if _, rpcErr := e.call(t, "bots.share.publish", map[string]any{
		"botId": id, "candidateId": cand2, "setupNote": "Stale.",
		"link": map[string]any{"shareId": shareID, "expectedVersionId": share["pinnedVersionId"]},
	}); rpcErr == nil || rpcErr.Code != "bot_share_link_moved" {
		t.Fatalf("stale update: %v", rpcErr)
	}

	stopped := e.mustCall(t, "bots.share.stop", map[string]any{"shareId": shareID, "botId": id})
	if stopped["value"] != true {
		t.Fatalf("stop: %v", stopped)
	}
	if _, err := os.Stat(artifactPath); !os.IsNotExist(err) {
		t.Fatalf("artifact still present after stop: %v", err)
	}
	if len(e.mustCall(t, "bots.share.status", map[string]any{"botId": id})["value"].([]any)) != 0 {
		t.Fatal("stopped share still listed")
	}
	if rev := e.mustCall(t, "bots.share.review", map[string]any{"shareId": shareID}); rev["review"] != nil {
		t.Fatalf("review after stop: %v", rev)
	}
	// Phone provisioning works for the live share, and refuses once stopped.
	prov := e.mustCall(t, "bots.share.prepare", map[string]any{"botId": id})
	cand3 := prov["candidate"].(map[string]any)["candidateId"].(string)
	pub2 := e.mustCall(t, "bots.share.publish", map[string]any{"botId": id, "candidateId": cand3, "setupNote": "Live."})
	liveID := pub2["value"].(map[string]any)["share"].(map[string]any)["id"].(string)
	if grants := e.mustCall(t, "bots.shared.phoneList", nil)["shares"].([]any); len(grants) != 1 || grants[0].(map[string]any)["shareId"] != liveID {
		t.Fatalf("phone list shares: %v", grants)
	}
	grant := e.mustCall(t, "bots.shared.phoneProvision", map[string]any{
		"shareId": liveID, "devicePublicKey": "dev", "sealKey": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "credentialHash": "cred",
	})
	if grant["v"] != float64(1) || grant["shareId"] != liveID || grant["sealedOffer"] == "" || grant["hostKey"] == "" {
		t.Fatalf("phone provision: %v", grant)
	}
	if out := e.mustCall(t, "bots.shared.phoneAccept", map[string]any{"shareId": liveID}); out["answered"] != true {
		t.Fatalf("phone accept share: %v", out)
	}
	e.mustCall(t, "bots.share.stop", map[string]any{"shareId": liveID})
	if _, rpcErr := e.call(t, "bots.shared.phoneProvision", map[string]any{"shareId": liveID, "sealKey": "k"}); rpcErr == nil || rpcErr.Code != "shared_bot_unknown" {
		t.Fatalf("provision stopped share: %v", rpcErr)
	}
}

func TestShareRefusesSecretsInFilesAndSetupNote(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Leaky", "purpose": "Has a token in its soul."})["bot"].(map[string]any)
	id := bot["id"].(string)
	writeBotHomeFile(t, e, bot, "SOUL.md", "# Leaky\n\nUse token = \"sk-abcdefghijklmnopqrstuvwx\" for the API.\n")

	prep := e.mustCall(t, "bots.share.prepare", map[string]any{"botId": id})
	candidate := prep["candidate"].(map[string]any)
	if candidate["blocked"] != true {
		t.Fatalf("candidate with secret not blocked: %v", candidate)
	}
	flags := candidate["flags"].([]any)
	if len(flags) == 0 || flags[0].(map[string]any)["kind"] != "secret" {
		t.Fatalf("secret flag missing: %v", flags)
	}
	candID := candidate["candidateId"].(string)
	if _, rpcErr := e.call(t, "bots.share.publish", map[string]any{"botId": id, "candidateId": candID, "setupNote": "clean"}); rpcErr == nil || rpcErr.Code != "bot_share_secret_found" {
		t.Fatalf("publish blocked candidate: %v", rpcErr)
	}
	if len(e.mustCall(t, "bots.share.status", map[string]any{"botId": id})["value"].([]any)) != 0 {
		t.Fatal("blocked candidate created a share")
	}
	// Preview text is redacted too: the secret never comes back through the RPC.
	view := e.mustCall(t, "bots.share.view", map[string]any{"botId": id, "candidateId": candID, "part": "soul"})
	if text := view["files"].([]any)[0].(map[string]any)["text"].(string); strings.Contains(text, "sk-abcdefghijklmnopqrstuvwx") {
		t.Fatalf("secret returned in preview: %q", text)
	}

	// A clean bot with a secret in the setup note is blocked with the note-specific error.
	bot2 := e.mustCall(t, "bots.create", map[string]any{"name": "Clean", "purpose": "Clean soul."})["bot"].(map[string]any)
	id2 := bot2["id"].(string)
	writeBotHomeFile(t, e, bot2, "SOUL.md", "# Clean\n\nI write release notes.\n")
	prep2 := e.mustCall(t, "bots.share.prepare", map[string]any{"botId": id2, "setupNote": "api_key = \"sk-zyxwvutsrqponmlkjihgfedcba\""})
	cand2 := prep2["candidate"].(map[string]any)
	if cand2["blocked"] != true {
		t.Fatalf("note secret not blocked: %v", cand2)
	}
	if _, rpcErr := e.call(t, "bots.share.publish", map[string]any{"botId": id2, "candidateId": cand2["candidateId"]}); rpcErr == nil || rpcErr.Code != "bot_share_note_secret" {
		t.Fatalf("publish note secret: %v", rpcErr)
	}
	// Publishing with a clean note succeeds from the same candidate.
	if out := e.mustCall(t, "bots.share.publish", map[string]any{"botId": id2, "candidateId": cand2["candidateId"], "setupNote": "Clean note."}); out["status"] != "ok" {
		t.Fatalf("publish clean note: %v", out)
	}
}
