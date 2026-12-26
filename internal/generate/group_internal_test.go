package generate

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/assemble"
	"github.com/baum-ai/baum/reviewv2"
)

// The hunks to review of a unit with done members are those an open member
// makes, a hunk it shares with a done member included; none is named when no
// member is done.
func TestOpenHunks(t *testing.T) {
	diff := []bundle.Hunk{{ID: "h_done"}, {ID: "h_shared"}, {ID: "h_open"}}
	members := map[string][]int{"h_done": {7}, "h_shared": {7, 9}, "h_open": {9}}
	if got := openHunks([]GroupMember{{Number: 7, Done: "merged"}, {Number: 9}, {Number: 10}}, members, diff); !slices.Equal(got, []string{"h_shared", "h_open"}) {
		t.Fatalf("%v", got)
	}
	if got := openHunks([]GroupMember{{Number: 7}, {Number: 9}}, members, diff); got != nil {
		t.Fatalf("%v", got)
	}
}

// A member's section is offered for reuse citing its hunks where the merged
// diff places them: the same change at other lines in a later member keeps
// the first's place, and the lines that member's section and its tiles cite
// move there. They move from where the member's saved review placed them:
// #8 was rebased since its review, which had the hunk at line 25. A hunk
// the merged diff gives another line count can't be moved, so a citation of
// it cites the whole hunk; a member without a saved index (#7, #9, #10) is
// read at its diff's lines.
func TestPlacedMemberSections(t *testing.T) {
	member := func(number int, hunks ...bundle.Hunk) assemble.GroupMember {
		return assemble.GroupMember{Number: number, Result: assemble.Result{Bundle: bundle.Bundle{Diff: hunks}}}
	}
	shared := func(start, count int) bundle.Hunk {
		return bundle.Hunk{ID: "h_aaaaaaaaaaaa", Path: "a.go", StartLine: start, LineCount: count}
	}
	own := bundle.Hunk{ID: "h_bbbbbbbbbbbb", Path: "b.go", StartLine: 1, LineCount: 2}
	members := []assemble.GroupMember{member(7, shared(10, 4)), member(8, shared(30, 4), own), member(9, shared(50, 6)), member(10, shared(70, 4))}
	merged := []bundle.Hunk{shared(10, 4), own}
	cite := `{"type":"hunk","id":"h_aaaaaaaaaaaa","lines":[26,27]}`
	group := []GroupMember{{Number: 7}, {Number: 8, SavedIndex: json.RawMessage(`{"hunks":[{"id":"h_aaaaaaaaaaaa","path":"a.go","new_range":[25,4]},{"id":"h_bbbbbbbbbbbb","path":"b.go","new_range":[1,2]}]}`)}, {Number: 9}}
	doc := []byte(`{"schema":"baum.review/2","sections":[` +
		`{"id":"sec_pr7_retry","hunks":["h_aaaaaaaaaaaa"]},` +
		`{"id":"sec_pr8_retry","hunks":["h_aaaaaaaaaaaa"],"risks":[{"id":"rsk_a","cites":[` + cite + `]}]},` +
		`{"id":"sec_pr8_own","hunks":["h_bbbbbbbbbbbb"]},` +
		`{"id":"sec_pr10_retry","hunks":["h_aaaaaaaaaaaa"],"risks":[{"id":"rsk_c","cites":[{"type":"hunk","id":"h_aaaaaaaaaaaa","lines":[71,72]}]}]},` +
		`{"id":"sec_pr9_retry","hunks":["h_aaaaaaaaaaaa"],"risks":[{"id":"rsk_b","cites":[{"type":"hunk","id":"h_aaaaaaaaaaaa","lines":[51,52]}]}]}],` +
		`"tiles":[{"id":"tl_pr8_code","type":"code","owner":"sec_pr8_retry","state":"ready","data":{"hunk":"h_aaaaaaaaaaaa","lines":[26,27],"focus":[27]}},` +
		`{"id":"tl_pr10_code","type":"code","owner":"sec_pr10_retry","state":"ready","data":{"hunk":"h_aaaaaaaaaaaa","lines":[71,72],"focus":[72]}}]}`)
	got, err := reviewv2.Read(placedMemberSections(doc, group, members, merged))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range got.Sections {
		ids = append(ids, s.ID)
	}
	if !slices.Equal(ids, []string{"sec_pr7_retry", "sec_pr8_retry", "sec_pr8_own", "sec_pr10_retry", "sec_pr9_retry"}) {
		t.Errorf("kept %v", ids)
	}
	if c := string(got.Sections[1].Risks[0].Cites[0]); c != `{"id":"h_aaaaaaaaaaaa","lines":[11,12],"type":"hunk"}` {
		t.Errorf("risk cite %s", c)
	}
	if c := string(got.Sections[4].Risks[0].Cites[0]); c != `{"id":"h_aaaaaaaaaaaa","type":"hunk"}` {
		t.Errorf("misplaced risk cite %s", c)
	}
	var code reviewv2.CodeData
	if err := json.Unmarshal(got.Tiles[0].Data, &code); err != nil || !slices.Equal(code.Lines, []int{11, 12}) || !slices.Equal(code.Focus, []int{12}) {
		t.Errorf("code tile %s", got.Tiles[0].Data)
	}
	// #10 has no saved index: its section is read at its diff's lines, 70
	// on, and moves to the merged diff's.
	if c := string(got.Sections[3].Risks[0].Cites[0]); c != `{"id":"h_aaaaaaaaaaaa","lines":[11,12],"type":"hunk"}` {
		t.Errorf("#10 risk cite %s", c)
	}
	if err := json.Unmarshal(got.Tiles[1].Data, &code); err != nil || !slices.Equal(code.Lines, []int{11, 12}) || !slices.Equal(code.Focus, []int{12}) {
		t.Errorf("#10 code tile %s", got.Tiles[1].Data)
	}
	if placedMemberSections(nil, group, members, merged) != nil {
		t.Error("no document gives sections")
	}
}
