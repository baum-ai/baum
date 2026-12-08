package review

import (
	"encoding/json"
	"testing"

	bundlepkg "github.com/baum-ai/baum/bundle"
)

// A section that places a binary file reuses its previous details only when
// the file is the same: a new version with a different blob at the same
// path goes back to the details stage.
func TestBinaryFileReusesDetailsOnlyWhenUnchanged(t *testing.T) {
	binary := func(newOID string) string {
		t.Helper()
		comparison := bundlepkg.Comparison{Files: []bundlepkg.FileChange{{
			OldPath: "logo.png", NewPath: "logo.png", Status: "modified",
			OldOID: "a1", NewOID: newOID, OldMode: "100644", NewMode: "100644",
		}}}
		hunks, err := bundlepkg.BuildDiffIndex(comparison, func(...string) ([]byte, error) {
			return []byte("diff --git a/logo.png b/logo.png\nBinary files a/logo.png and b/logo.png differ\n"), nil
		}, bundlepkg.RoleForPath)
		if err != nil || len(hunks) != 1 || !hunks[0].Textless {
			t.Fatalf("want one textless entry for logo.png: %+v, %v", hunks, err)
		}
		return hunks[0].ID
	}
	before := binary("b1")
	previous := &bundlepkg.PreviousVersion{Version: 1, Sections: []bundlepkg.PreviousSection{{
		ID: "sec_logo", HunkContentHashes: []string{before},
		Content: json.RawMessage(`{"id":"sec_logo","title":"Logo","summary":"Reviewed the first logo.","risks":[]}`),
	}}}
	outline := func(id string) []byte {
		return []byte(`{"sections":[{"id":"sec_logo","hunks":["` + id + `"]}]}`)
	}
	if same := binary("b1"); same != before || len(ReusableSectionDetails(previous, outline(same), nil)) != 1 {
		t.Fatalf("an unchanged binary must keep its ID (%s, %s) and its details", before, same)
	}
	after := binary("b2")
	if after == before {
		t.Fatalf("a binary kept its ID %s although its blob changed", before)
	}
	if reusable := ReusableSectionDetails(previous, outline(after), nil); len(reusable) != 0 {
		t.Fatalf("details reused for a changed binary: %s", reusable)
	}
}
