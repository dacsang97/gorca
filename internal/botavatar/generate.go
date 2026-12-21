// Package botavatar runs an installed image agent locally, outside bot chats.
package botavatar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcad"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const maxImage = 16 << 20

type output struct{ buf bytes.Buffer }

func (o *output) Write(b []byte) (int, error) {
	n := len(b)
	if room := (2 << 20) - o.buf.Len(); room > 0 {
		o.buf.Write(b[:min(room, n)])
	}
	return n, nil
}

func Generate(parent context.Context, agent, description string) ([]byte, error) {
	description = strings.Join(strings.Fields(description), " ")
	if description == "" || utf8.RuneCountInString(description) > 500 {
		return nil, errors.New("Describe the picture in 1–500 characters.")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	prompt := fmt.Sprintf("Generate exactly one square avatar with your image tool. Draw a stylized character with bold shapes, centered on a simple background for a small circular crop. Subject: %q. No text, logos or frames. Do not run commands or edit files.", description)
	cwd, err := os.MkdirTemp("", "gorca-avatar-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(cwd)
	var dir string
	var args []string
	switch agent {
	case "codex":
		base := os.Getenv("CODEX_HOME")
		if base == "" {
			base = filepath.Join(home, ".codex")
		}
		dir = filepath.Join(base, "generated_images")
		args = []string{"exec", "--json", "--skip-git-repo-check", "--ephemeral", "-s", "read-only", "-c", `model_reasoning_effort="low"`, "-C", cwd, "-"}
	case "antigravity":
		dir = filepath.Join(home, ".gemini", "antigravity-cli", "brain")
		args = []string{"-p", "Use the image-generator subagent and wait for it. Do not copy or move its output. " + prompt, "--output-format", "stream-json", "--print-timeout", "230s"}
	default:
		return nil, errors.New("Unsupported image agent.")
	}
	bin := agenthooks.ResolveProviderBinary(agent, home)
	if !filepath.IsAbs(bin) {
		return nil, errors.New("Image agent unavailable. Check the installed CLI.")
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	existing := make(map[string]bool, len(entries))
	for _, e := range entries {
		existing[strings.ToLower(e.Name())] = true
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = cwd
	cmd.WaitDelay = time.Second
	orcad.HideConsoleWindow(cmd)
	configureCancel(cmd)
	cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	if agent == "codex" {
		cmd.Stdin = strings.NewReader(prompt + "\n")
	}
	var stdout, stderr output
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now().Add(-time.Second)
	err = cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, errors.New("Image generation timed out. Try again.")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil {
		for _, id := range runIDs(agent, stdout.buf.Bytes()) {
			if existing[strings.ToLower(id)] {
				continue
			}
			if data := readImage(dir, id, start); data != nil {
				return data, nil
			}
		}
	}
	failure := strings.ToLower(stderr.buf.String() + " " + stdout.buf.String())
	switch {
	case strings.Contains(failure, "not logged in"), strings.Contains(failure, "sign in"), strings.Contains(failure, "unauthorized"), strings.Contains(failure, "login required"):
		return nil, errors.New("Sign in to the selected CLI, then try again.")
	case strings.Contains(failure, "rate limit"), strings.Contains(failure, "usage limit"), strings.Contains(failure, "quota exceeded"):
		return nil, errors.New("Image limit reached. Try another agent or wait for the limit to reset.")
	}
	return nil, errors.New("No image returned. Check the agent’s sign-in and image access, then try again.")
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9-]{1,128}$`)

// Only provider event envelopes may identify output directories. Tool text
// and model replies are never interpreted as file paths.
func runIDs(agent string, stream []byte) []string {
	var ids []string
	add := func(id string) {
		if len(ids) < 32 && safeID.MatchString(id) {
			ids = append(ids, id)
		}
	}
	type conversation struct {
		ID string `json:"conversation_id"`
	}
	for line := range bytes.Lines(stream) {
		var event struct {
			Type, Event string
			Thread      string `json:"thread_id"`
			conversation
			Result conversation
			Step   struct {
				Info struct{ Subagents []conversation } `json:"subagent_info"`
			} `json:"step_update"`
		}
		if json.Unmarshal(line, &event) != nil {
			continue
		}
		if agent == "codex" && event.Type == "thread.started" {
			add(event.Thread)
			break
		}
		if agent == "antigravity" && event.Event != "" {
			add(event.ID)
			add(event.Result.ID)
			if event.Event == "step_update" {
				for _, sub := range event.Step.Info.Subagents {
					add(sub.ID)
				}
			}
		}
	}
	return ids
}

func readImage(dir, id string, start time.Time) []byte {
	if !safeID.MatchString(id) {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	info, err := root.Lstat(id)
	if err != nil || !info.IsDir() {
		return nil
	}
	run, err := root.OpenRoot(id)
	if err != nil {
		return nil
	}
	defer run.Close()
	files, err := run.Open(".")
	if err != nil {
		return nil
	}
	defer files.Close()
	entries, err := files.ReadDir(-1)
	if err != nil {
		return nil
	}
	var latest time.Time
	var result []byte
	for _, entry := range entries {
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".png", ".webp", ".jpeg", ".jpg":
		default:
			continue
		}
		st, err := run.Lstat(entry.Name())
		if err != nil || !st.Mode().IsRegular() || st.Size() > maxImage || st.ModTime().Before(start) || !st.ModTime().After(latest) {
			continue
		}
		f, err := run.Open(entry.Name())
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, maxImage+1))
		f.Close()
		if err != nil || len(data) > maxImage {
			continue
		}
		if pngData := thumbnail(data); pngData != nil {
			result = pngData
			latest = st.ModTime()
		}
	}
	return result
}

func thumbnail(data []byte) []byte {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > 4096 || cfg.Height > 4096 || min(cfg.Width, cfg.Height) < 1 {
		return nil
	}
	im, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := im.Bounds()
	size := min(b.Dx(), b.Dy())
	offset := b.Min.Add(image.Pt((b.Dx()-size)/2, (b.Dy()-size)/2))
	dst := image.NewNRGBA(image.Rect(0, 0, 512, 512))
	draw.CatmullRom.Scale(dst, dst.Bounds(), im, image.Rect(0, 0, size, size).Add(offset), draw.Src, nil)
	var out bytes.Buffer
	if png.Encode(&out, dst) != nil {
		return nil
	}
	return out.Bytes()
}
