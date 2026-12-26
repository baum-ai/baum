package generate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/baum-ai/baum/bundle"
)

// A details retry offers only the images the version it completes stores:
// an image added to the pull request since is in neither the bundle the
// orchestration reads nor the bundle.json its agents read.
func TestSavedImagesOnly(t *testing.T) {
	saved, added := "att_"+strings.Repeat("a", 32), "att_"+strings.Repeat("b", 32)
	b := bundle.Bundle{Repository: "o/r", Attachments: []bundle.Attachment{{ID: saved}, {ID: added}}}
	encoded, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	previous := []byte(`{"schema":"baum.review/2","index":{"attachments":[{"id":"` + saved + `"}]},"sections":[],"tiles":[]}`)
	got, out := savedImagesOnly(b, encoded, previous)
	if len(got.Attachments) != 1 || got.Attachments[0].ID != saved || len(b.Attachments) != 2 {
		t.Errorf("attachments %+v (given %+v)", got.Attachments, b.Attachments)
	}
	var read bundle.Bundle
	if err := json.Unmarshal(out, &read); err != nil || len(read.Attachments) != 1 || read.Attachments[0].ID != saved || read.Repository != "o/r" {
		t.Errorf("encoded %s: %v", out, err)
	}
	none := []byte(`{"schema":"baum.review/2","index":{},"sections":[],"tiles":[]}`)
	if got, out := savedImagesOnly(b, encoded, none); len(got.Attachments) != 0 || strings.Contains(string(out), "att_") {
		t.Errorf("a version without images offers %+v", got.Attachments)
	}
}
