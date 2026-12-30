package orcadserver

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Orca's limits on the pictures of one message.
const (
	groupImagesMax      = 20
	groupImageMaxBytes  = 50 << 20
	groupImagesMaxBytes = 64 << 20
)

// botGroupImage is a picture of a group post, kept in the chat attachment store.
type botGroupImage struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

func imagePaths(images []botGroupImage) []string {
	var paths []string
	for _, img := range images {
		paths = append(paths, img.Path)
	}
	return paths
}

// admitGroupImages checks the pictures a post names, in order. Each is a finished upload of this
// host (<store>/<upload>/<name>) of a type agents read inline: any other path, which a paired
// client may have made up, is refused rather than read for it.
func (s *runtimeServer) admitGroupImages(paths []string) ([]botGroupImage, error) {
	return s.admitBotAttachments(paths, true)
}

func (s *runtimeServer) admitBotAttachments(paths []string, imagesOnly bool) ([]botGroupImage, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if len(paths) > groupImagesMax {
		return nil, botErr("invalid_argument", fmt.Sprintf("A message takes at most %d attachments", groupImagesMax))
	}
	if s.agentSessions == nil {
		return nil, botErr("runtime_error", "Images can't be attached right now")
	}
	dir := s.agentSessions.attachmentDir
	store, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, botErr("invalid_argument", "Upload the image before posting it")
	}
	images := make([]botGroupImage, 0, len(paths))
	var total int64
	for _, path := range paths {
		name := filepath.Base(path)
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return nil, botErr("invalid_argument", "Invalid attachment path")
		}
		if imagesOnly && inlineImageMime(name) == "" {
			return nil, botErr("invalid_argument", "Group posts take PNG, JPEG, GIF and WebP images: "+name)
		}
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() {
			return nil, botErr("invalid_argument", "The image is no longer available: "+name)
		}
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, botErr("invalid_argument", "The image is no longer available: "+name)
		}
		rel, err := filepath.Rel(store, target)
		if err != nil || !filepath.IsLocal(rel) || strings.Count(rel, string(filepath.Separator)) != 1 {
			return nil, botErr("invalid_argument", "Upload the image before posting it: "+name)
		}
		if st.Size() > groupImageMaxBytes {
			return nil, botErr("invalid_argument", name+" is larger than 50 MB")
		}
		if total += st.Size(); total > groupImagesMaxBytes {
			return nil, botErr("invalid_argument", "Attachments are at most 64 MB together")
		}
		images = append(images, botGroupImage{Path: filepath.Join(dir, rel), Name: name, Bytes: st.Size()})
	}
	return images, nil
}

// imageMarker stands in an Orca client's text for a picture placed there.
var imageMarker = regexp.MustCompile(`\[Image #\d+\]`)

// groupPostWords is what a post is called in the sidebar and as a thread's title: its words, else
// its pictures.
func groupPostWords(text string, images []botGroupImage) string {
	if len(images) == 0 {
		return text
	}
	if words := strings.TrimSpace(imageMarker.ReplaceAllString(text, "")); words != "" {
		return words
	}
	if len(images) == 1 {
		return images[0].Name
	}
	return fmt.Sprintf("%d images", len(images))
}
