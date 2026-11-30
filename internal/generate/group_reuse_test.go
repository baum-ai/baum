package generate

import (
	"encoding/json"
	"testing"

	"github.com/baum-ai/baum/bundle"
)

// A member section's line anchors move with its hunk to where the merged
// diff has it, by that member's own hunk ranges, and the review's own
// previous version keeps its sections after the members'.
func TestMemberSectionAnchorsFollowTheirHunks(t *testing.T) {
	member := &bundle.PreviousVersion{
		HunkRanges: map[string][2]int{"h_0123456789ab": {10, 5}},
		Sections:   []bundle.PreviousSection{{ID: "sec_pr7_notes", HunkContentHashes: []string{"h_0123456789ab"}, Content: json.RawMessage(`{"summary":{"anchors":[{"type":"hunk","id":"h_0123456789ab","lines":[11,12]}]}}`)}},
	}
	own := &bundle.PreviousVersion{Version: 2, Sections: []bundle.PreviousSection{{ID: "sec_own"}}}
	diff := []bundle.Hunk{{ID: "h_0123456789ab", StartLine: 30, LineCount: 5}}
	reuse, err := withMemberSections(own, []*bundle.PreviousVersion{member}, diff, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(reuse.Sections) != 2 || reuse.Sections[0].ID != "sec_pr7_notes" || reuse.Sections[1].ID != "sec_own" || reuse.Version != 2 {
		t.Fatalf("reuse %+v", reuse)
	}
	var content struct {
		Summary struct {
			Anchors []struct {
				Lines []int `json:"lines"`
			} `json:"anchors"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(reuse.Sections[0].Content, &content); err != nil || content.Summary.Anchors[0].Lines[0] != 31 || content.Summary.Anchors[0].Lines[1] != 32 {
		t.Fatalf("anchor %s %v", reuse.Sections[0].Content, err)
	}
	if string(member.Sections[0].Content) == string(reuse.Sections[0].Content) {
		t.Fatal("the member's own version was changed")
	}
}

// Two members holding the same hunk at different lines each move their
// anchors by their own range to where the merged diff has it.
func TestMembersSharingAHunkMoveByTheirOwnRanges(t *testing.T) {
	member := func(id string, start, anchor int) *bundle.PreviousVersion {
		content, _ := json.Marshal(map[string]any{"summary": map[string]any{"anchors": []any{map[string]any{"type": "hunk", "id": "h_0123456789ab", "lines": []int{anchor, anchor}}}}})
		return &bundle.PreviousVersion{
			HunkRanges: map[string][2]int{"h_0123456789ab": {start, 5}},
			Sections:   []bundle.PreviousSection{{ID: id, HunkContentHashes: []string{"h_0123456789ab"}, Content: content}},
		}
	}
	diff := []bundle.Hunk{{ID: "h_0123456789ab", StartLine: 30, LineCount: 5}}
	reuse, err := withMemberSections(nil, []*bundle.PreviousVersion{member("sec_pr7_a", 10, 12), member("sec_pr8_b", 40, 42)}, diff, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range reuse.Sections {
		var content struct {
			Summary struct {
				Anchors []struct {
					Lines []int `json:"lines"`
				} `json:"anchors"`
			} `json:"summary"`
		}
		if err := json.Unmarshal(section.Content, &content); err != nil || content.Summary.Anchors[0].Lines[0] != 32 {
			t.Errorf("%s: %s %v", section.ID, section.Content, err)
		}
	}
}
