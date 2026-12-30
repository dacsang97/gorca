package orcadserver

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

// uploadImage puts a file in the chat attachment store as a client does.
func (e *mailEnv) uploadImage(t *testing.T, name, content string) string {
	t.Helper()
	return e.uploadForSession(t, "", name, content)
}

func (e *mailEnv) uploadForSession(t *testing.T, sid, name, content string) string {
	t.Helper()
	call := func(method string, params map[string]any) map[string]any {
		raw, _ := jsonMarshal(params)
		out, rpcErr, _ := e.m.dispatchAttachments(nil, localrpc.Request{Method: "agentSessionAttachment." + method, Params: raw})
		if rpcErr != nil {
			t.Fatalf("%s: %+v", method, rpcErr)
		}
		return out.(map[string]any)
	}
	id := call("uploadStart", map[string]any{"sessionId": sid, "name": name, "byteLength": len(content)})["uploadId"]
	call("uploadAppend", map[string]any{"uploadId": id, "offset": 0, "contentBase64": base64.StdEncoding.EncodeToString([]byte(content))})
	return call("uploadCommit", map[string]any{"uploadId": id})["path"].(string)
}

// recordPaths returns the attachments of the turns each chat's agent gets from now on.
func (e *mailEnv) recordPaths() func(sid string) [][]string {
	var mu sync.Mutex
	got := map[string][][]string{}
	relay := e.m.relaySendForTest
	e.m.relaySendForTest = func(ctx context.Context, sid, agent, bin, cwd, wt, model, effort, perm string, dirs []string, resume, msgID, text string, paths []string) error {
		mu.Lock()
		got[sid] = append(got[sid], paths)
		mu.Unlock()
		return relay(ctx, sid, agent, bin, cwd, wt, model, effort, perm, dirs, resume, msgID, text, paths)
	}
	return func(sid string) [][]string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got[sid])
	}
}

func (e *mailEnv) sendImages(t *testing.T, g map[string]any, thread, text string, images ...string) *rpcErrorT {
	t.Helper()
	_, err := e.call(t, "bots.groups.send", map[string]any{
		"groupId": g["id"], "threadId": thread, "revision": g["revision"], "messageId": newMsgID(), "text": text, "images": images,
	})
	return err
}

// Every member that serves a post gets its images: asked first, handed the post, or busy when it came.
func TestGroupPostImagesReachEveryTurnThatServesIt(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	paths := e.recordPaths()
	g := e.group(t, "Room", e.alpha, e.beta)
	alpha, beta := memberSession(g, e.alpha), memberSession(g, e.beta)
	shot, photo := e.uploadImage(t, "shot.png", "png-bytes"), e.uploadImage(t, "photo.JPG", "jpg-bytes")
	want := []string{shot, photo}

	// Beta works on something else, so its turn on the post waits in its chat's queue.
	e.send(t, t.Context(), beta, "the owner's own question")
	if err := e.sendImages(t, g, "", "@Alpha what is wrong here?", want...); err != nil {
		t.Fatal(err)
	}
	turn := e.answer(t, alpha, "what is wrong here?", "The margin. @Beta please check")
	if !strings.Contains(turn.text, `"name":"shot.png"`) {
		t.Errorf("the room's words do not name the image:\n%s", turn.text)
	}
	waitFor(t, "Beta's turn queued", func() bool { return len(e.session(beta).QueuedMessages) == 1 })
	e.claude(beta, claudeInit, claudeResult("unrelated", "u-x"))
	e.answer(t, beta, "The margin.", "Fixed.")
	for _, sid := range []string{alpha, beta} {
		got := paths(sid)
		last := got[len(got)-1]
		if !slices.Equal(last, want) {
			t.Fatalf("attachments of %s: %q, want %q", sid, last, want)
		}
		if images, files := e.m.turnAttachments(last); len(images) != 2 || len(files) != 0 {
			t.Fatalf("not read inline: %d images, files %q", len(images), files)
		}
	}
	// The record keeps its images through every change the turns made to it.
	waitFor(t, "the post served", func() bool { return e.groupMessages(t, g["id"].(string), "")[0].ServeState == "done" })
	m := e.groupMessages(t, g["id"].(string), "")[0]
	if !slices.Equal(m.Images, []botGroupImage{{shot, "shot.png", 9}, {photo, "photo.JPG", 9}}) {
		t.Fatalf("saved images: %+v", m.Images)
	}

	// A later post without images carries none, and still tells who missed the first what it showed.
	e.post(t, g, "@Alpha thanks")
	e.answer(t, alpha, "@Alpha thanks", "np")
	if got := paths(alpha); len(got[len(got)-1]) != 0 {
		t.Fatalf("a text post carried %q", got[len(got)-1])
	}
}

func TestGroupPostOfImagesAloneHasWords(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	g := e.group(t, "Room", e.alpha)
	th := e.mustCall(t, "bots.groups.newThread", map[string]any{"groupId": g["id"]})
	tg, thread := th["group"].(map[string]any), th["threadId"].(string)
	if err := e.sendImages(t, tg, thread, "", e.uploadImage(t, "mockup.webp", "x")); err != nil {
		t.Fatal(err)
	}
	read := e.mustCall(t, "bots.groups.read", map[string]any{"groupId": g["id"], "threadId": thread})
	if title := read["group"].(map[string]any)["threads"].([]any)[0].(map[string]any)["title"]; title != "mockup.webp" {
		t.Errorf("thread title %q", title)
	}
	var sid string
	waitFor(t, "a turn that says there are only images", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, s := range e.sends {
			if strings.Contains(s.text, "(Attached images only.)") {
				sid = s.sid
			}
		}
		return sid != ""
	})
	e.claude(sid, claudeInit, claudeResult("Nice.", "u-1"))

	one := []botGroupImage{{Name: "a.png"}}
	for _, tc := range []struct {
		text   string
		images []botGroupImage
		want   string
	}{
		{"see this", one, "see this"},
		{"", one, "a.png"},
		{"[Image #1]", one, "a.png"},
		{"[Image #1] look", one, "look"},
		{"", append(one, one...), "2 images"},
		{"[Image #1]", nil, "[Image #1]"},
	} {
		if got := groupPostWords(tc.text, tc.images); got != tc.want {
			t.Errorf("groupPostWords(%q, %d images) = %q, want %q", tc.text, len(tc.images), got, tc.want)
		}
	}
}

// Only finished uploads of this host are taken, within Orca's limits; a refused post is not saved.
func TestGroupPostRefusesOtherImages(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	g := e.group(t, "Room", e.alpha)
	good := e.uploadImage(t, "good.png", "x")
	outside := filepath.Join(t.TempDir(), "secret.png")
	loose := filepath.Join(e.m.attachmentDir, "loose.png")
	for _, path := range []string{outside, loose} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sparse := func(name string, size int64) string {
		path := e.uploadImage(t, name, "x")
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
		return path
	}
	half := []string{sparse("a.png", 33<<20), sparse("b.png", 33<<20)}
	many := slices.Repeat([]string{good}, groupImagesMax+1)
	cases := map[string][]string{
		"outside the store":      {outside},
		"beside good":            {good, outside},
		"climbs out":             {filepath.Dir(good) + "/../../" + filepath.Base(outside)},
		"not in an upload":       {loose},
		"relative":               {"good.png"},
		"missing":                {filepath.Join(filepath.Dir(good), "gone.png")},
		"not an image":           {e.uploadImage(t, "notes.txt", "x")},
		"a folder":               {filepath.Dir(good)},
		"too large":              {sparse("big.png", groupImageMaxBytes+1)},
		"too large together":     half,
		"too many":               many,
		"no words and no images": nil,
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(filepath.Dir(good), "link.png")
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		cases["a link out"] = []string{link}
	}
	for name, images := range cases {
		if err := e.sendImages(t, g, "", "", images...); err == nil || err.Code != "invalid_argument" {
			t.Errorf("%s: %+v", name, err)
		}
	}
	if n := len(e.groupMessages(t, g["id"].(string), "")); n != 0 {
		t.Fatalf("%d refused posts were saved", n)
	}
	if _, err := e.srv.admitGroupImages(many[1:]); err != nil {
		t.Fatalf("%d images: %v", groupImagesMax, err)
	}
}
