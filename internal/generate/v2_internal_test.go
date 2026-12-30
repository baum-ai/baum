package generate

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baum-ai/baum/bundle"
)

// A details retry offers only the images the version it completes stores:
// an image added to the pull request since is in neither the bundle the
// orchestration reads nor the bundle.json its agents read, and its file is
// gone from the run directory.
func TestSavedImagesOnly(t *testing.T) {
	saved, added := "att_"+strings.Repeat("a", 32), "att_"+strings.Repeat("b", 32)
	b := bundle.Bundle{Repository: "o/r", Attachments: []bundle.Attachment{{ID: saved, Path: "attachments/" + saved + ".png"}, {ID: added, Path: "attachments/" + added + ".png"}}}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "attachments"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, a := range b.Attachments {
		if err := os.WriteFile(filepath.Join(dir, a.Path), []byte("png"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	encoded, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	previous := []byte(`{"schema":"baum.review/2","index":{"attachments":[{"id":"` + saved + `"}]},"sections":[],"tiles":[]}`)
	got, out, err := savedImagesOnly(b, encoded, previous, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, b.Attachments[0].Path)); err != nil {
		t.Errorf("the saved image's file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, b.Attachments[1].Path)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the added image's file is still there: %v", err)
	}
	if len(got.Attachments) != 1 || got.Attachments[0].ID != saved || len(b.Attachments) != 2 {
		t.Errorf("attachments %+v (given %+v)", got.Attachments, b.Attachments)
	}
	var read bundle.Bundle
	if err := json.Unmarshal(out, &read); err != nil || len(read.Attachments) != 1 || read.Attachments[0].ID != saved || read.Repository != "o/r" {
		t.Errorf("encoded %s: %v", out, err)
	}
	none := []byte(`{"schema":"baum.review/2","index":{},"sections":[],"tiles":[]}`)
	if got, out, err := savedImagesOnly(b, encoded, none, dir); err != nil || len(got.Attachments) != 0 || strings.Contains(string(out), "att_") {
		t.Errorf("a version without images offers %+v", got.Attachments)
	}
}
