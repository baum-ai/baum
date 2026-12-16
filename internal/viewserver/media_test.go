package viewserver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baum-ai/baum/internal/locallink"
	"github.com/baum-ai/baum/internal/locallink/linktest"
)

// The whole path, with the real reader: a pull request that changes an
// image, renames another, adds a video and an SVG, and removes an image.
func TestMediaEndToEndFromAClone(t *testing.T) {
	const png = "\x89PNG\r\n\x1a\n"
	clip, err := os.ReadFile("../../bundle/testdata/video/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	f := linktest.NewWithFiles(t, "pkg/util.go")
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(f.Repo, path), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func() string {
		t.Helper()
		linktest.Git(t, f.Repo, "add", "-A")
		linktest.Git(t, f.Repo, "commit", "-q", "-m", "Change pictures")
		return linktest.Git(t, f.Repo, "rev-parse", "HEAD")
	}
	linktest.Git(t, f.Repo, "checkout", "-q", "feature")
	write("shot.png", png+"old")
	write("old.png", png+"moved")
	write("gone.gif", "GIF89a-gone")
	mergeBase := commit()
	write("shot.png", png+"new")
	linktest.Git(t, f.Repo, "mv", "old.png", "new.png")
	linktest.Git(t, f.Repo, "rm", "-q", "gone.gif")
	write("clip.mp4", string(clip))
	write("icon.svg", `<svg xmlns="http://www.w3.org/2000/svg"/>`)
	write("page.png", "<html><script>alert(1)</script></html>")
	write("lfs.png", "version https://git-lfs.github.com/spec/v1\noid sha256:00\nsize 1\n")
	write("secret.png", png+"secret")
	head := commit()
	linktest.Git(t, f.Repo, "checkout", "-q", "main")

	var hunks []string
	for _, path := range []string{"shot.png", "gone.gif", "clip.mp4", "icon.svg", "page.png", "lfs.png"} {
		hunks = append(hunks, fmt.Sprintf(`{"id":%q,"path":%q}`, path, path))
	}
	hunks = append(hunks, `{"id":"moved","path":"new.png","old_path":"old.png"}`)
	document := fmt.Sprintf(`{"schema":"baum.review/1","review":{"repository":%q,"pull_request":7,"head":%q,"base":%q,"merge_base":%q},"index":{"hunks":[%s]}}`,
		linktest.Repository, head, f.Base, mergeBase, strings.Join(hunks, ","))
	media := func(ctx context.Context, review Review, commit, path string) (locallink.MediaResult, error) {
		return locallink.ReadMedia(ctx, locallink.FileRequest{Dir: f.Repo, Repository: review.Repository, Head: commit, Path: path})
	}
	_, base := start(t, Options{Document: []byte(document), Media: media})
	at := func(path, side string) string {
		return base + "/api/media?path=" + url.QueryEscape(path) + "&side=" + side
	}

	for _, tt := range []struct{ path, side, contentType, body string }{
		{"shot.png", "before", "image/png", png + "old"},
		{"shot.png", "after", "image/png", png + "new"},
		{"shot.png", "", "image/png", png + "new"},
		{"old.png", "before", "image/png", png + "moved"},
		{"new.png", "after", "image/png", png + "moved"},
		{"gone.gif", "before", "image/gif", "GIF89a-gone"},
		{"clip.mp4", "after", "video/mp4", string(clip)},
		{"icon.svg", "after", "image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg"/>`},
	} {
		resp, body := get(t, at(tt.path, tt.side))
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != tt.contentType || body != tt.body {
			t.Errorf("%s %s: status %d, type %q, %d bytes", tt.path, tt.side, resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
		}
		if policy := resp.Header.Get("Content-Security-Policy"); !strings.Contains(policy, "sandbox") || !strings.Contains(policy, "default-src 'none'") {
			t.Errorf("%s: policy %q", tt.path, policy)
		}
	}
	// A side the file is not on, a page or an LFS pointer named as an image,
	// an image the document does not cite and an unknown side have nothing.
	for _, tt := range [][2]string{{"clip.mp4", "before"}, {"gone.gif", "after"}, {"page.png", "after"}, {"lfs.png", "after"}, {"secret.png", "after"}, {"shot.png", "base"}} {
		if resp, _ := get(t, at(tt[0], tt[1])); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s: status %d, want 404", tt[0], tt[1], resp.StatusCode)
		}
	}
	// Playback asks for ranges.
	request, _ := http.NewRequest(http.MethodGet, at("clip.mp4", "after"), nil)
	request.Header.Set("Range", "bytes=4-7")
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || resp.ContentLength != 4 {
		t.Errorf("range: status %d, %d bytes", resp.StatusCode, resp.ContentLength)
	}

	_, sample := start(t, Options{Document: []byte(document), Sample: true, Media: media})
	if resp, _ := get(t, sample+"/api/media?path=shot.png"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("the sample answered %d", resp.StatusCode)
	}
}
