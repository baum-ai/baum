package generate

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/assemble"
)

// The hunks to review of a unit with done members are those an open member
// makes, a hunk it shares with a done member included; none is named when no
// member is done.
func TestOpenHunks(t *testing.T) {
	diff := []bundle.Hunk{{ID: "h_done"}, {ID: "h_shared"}, {ID: "h_open"}}
	members := map[string][]int{"h_done": {7}, "h_shared": {7, 9}, "h_open": {9}}
	if got := openHunks([]GroupMember{{Number: 7, Done: "merged"}, {Number: 9}}, members, diff); !slices.Equal(got, []string{"h_shared", "h_open"}) {
		t.Fatalf("%v", got)
	}
	if got := openHunks([]GroupMember{{Number: 7}, {Number: 9}}, members, diff); got != nil {
		t.Fatalf("%v", got)
	}
}

// A member's section is offered for reuse only when the merged diff places
// its hunks where the member's own diff did: the same change at other lines
// in a later member keeps the first's place, and that member's section,
// whose cites name its own lines, is written again.
func TestPlacedMemberSections(t *testing.T) {
	member := func(number int, hunks ...bundle.Hunk) assemble.GroupMember {
		return assemble.GroupMember{Number: number, Result: assemble.Result{Bundle: bundle.Bundle{Diff: hunks}}}
	}
	shared := func(start int) bundle.Hunk { return bundle.Hunk{ID: "h_aaaaaaaaaaaa", StartLine: start, LineCount: 4} }
	own := bundle.Hunk{ID: "h_bbbbbbbbbbbb", StartLine: 1, LineCount: 2}
	members := []assemble.GroupMember{member(7, shared(10)), member(8, shared(30), own)}
	merged := []bundle.Hunk{shared(10), own}
	doc := []byte(`{"schema":"baum.review/2","sections":[` +
		`{"id":"sec_pr7_retry","hunks":["h_aaaaaaaaaaaa"]},` +
		`{"id":"sec_pr8_retry","hunks":["h_aaaaaaaaaaaa"]},` +
		`{"id":"sec_pr8_own","hunks":["h_bbbbbbbbbbbb"]}]}`)
	var got struct {
		Sections []struct {
			ID string `json:"id"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(placedMemberSections(doc, members, merged), &got); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range got.Sections {
		ids = append(ids, s.ID)
	}
	if !slices.Equal(ids, []string{"sec_pr7_retry", "sec_pr8_own"}) {
		t.Errorf("kept %v", ids)
	}
	if placedMemberSections(nil, members, merged) != nil {
		t.Error("no document gives sections")
	}
}
