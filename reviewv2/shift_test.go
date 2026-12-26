package reviewv2

import (
	"encoding/json"
	"slices"
	"testing"
)

// A rebase moves a section's hunk ten lines down: the section is still
// reused, and every line its text and tiles cite moves with it (a point's
// and a risk's cites, a code tile's lines and focus, a native tile's source
// and a library tile's citation deep in its data). A cite of a hunk that did
// not move stays. A section whose hunk now has another line count is not
// reused: its lines cannot be moved.
func TestReuseMovesLinesWithTheirHunks(t *testing.T) {
	d := Document{Schema: Name,
		Sections: []Section{
			{ID: "sec_moved", Kind: KindLogical, Hunks: []string{"h_1"},
				Body: []Block{{Type: BlockPoints, Items: []Point{{Text: "Waits.", Cites: []Anchor{
					json.RawMessage(`{"type":"hunk","id":"h_1","lines":[11,12]}`),
					json.RawMessage(`{"type":"hunk","id":"h_2","lines":[3,4]}`),
					json.RawMessage(`{"type":"hunk","id":"h_1"}`)}}}}},
				Risks: []Risk{{ID: "rsk_wait", Tier: "medium", Text: "Waits forever.", Cites: []Anchor{json.RawMessage(`{"type":"hunk","id":"h_1","lines":[10,13]}`)}}}},
			{ID: "sec_regrown", Kind: KindLogical, Hunks: []string{"h_3"}, Body: []Block{{Type: BlockProse, Text: "Grown."}}},
		},
		Tiles: []Tile{
			{ID: "tl_code", Type: TypeCode, Owner: "sec_moved", State: TileReady, Cites: []Anchor{json.RawMessage(`{"type":"hunk","id":"h_1","lines":[11,12]}`)},
				Data: json.RawMessage(`{"hunk":"h_1","lines":[11,12],"focus":[12],"text":"a\nb"}`)},
			{ID: "tl_flow", Type: "flow", Owner: "sec_moved", State: TileReady, Data: json.RawMessage(`{"source":[{"type":"hunk","id":"h_1","lines":[10,11]}],"lanes":[]}`)},
			{ID: "tl_lib", Type: "schema_change", Owner: "sec_moved", State: TileReady, Data: json.RawMessage(`{"tables":[{"name":"t","cite":{"type":"hunk","id":"h_1","lines":[12,13]}}]}`)},
		},
		Index: json.RawMessage(`{"hunks":[{"id":"h_1","path":"a.go","new_range":[10,4]},{"id":"h_2","path":"b.go","new_range":[1,5]},{"id":"h_3","path":"c.go","new_range":[1,5]}]}`)}
	now := placed(map[string]HunkRef{"h_1": {Path: "a.go", Start: 20, Count: 4}, "h_2": {Path: "b.go", Start: 1, Count: 5}, "h_3": {Path: "c.go", Start: 1, Count: 6}})
	reused := ReusableSections(encode(t, d), []Section{logical("sec_moved", "h_1"), logical("sec_regrown", "h_3")}, now)
	if _, ok := reused["sec_regrown"]; ok {
		t.Error("a section whose hunk changed its line count was reused")
	}
	r, ok := reused["sec_moved"]
	if !ok {
		t.Fatalf("the moved section was not reused: %v", reused)
	}
	var got []string
	for _, c := range r.Section.Body[0].Items[0].Cites {
		got = append(got, string(c))
	}
	want := []string{`{"id":"h_1","lines":[21,22],"type":"hunk"}`, `{"type":"hunk","id":"h_2","lines":[3,4]}`, `{"type":"hunk","id":"h_1"}`}
	if !slices.Equal(got, want) {
		t.Errorf("point cites %v", got)
	}
	if c := string(r.Section.Risks[0].Cites[0]); c != `{"id":"h_1","lines":[20,23],"type":"hunk"}` {
		t.Errorf("risk cite %s", c)
	}
	byID := map[string]Tile{}
	for _, tile := range r.Tiles {
		byID[tile.ID] = tile
	}
	var code CodeData
	if err := json.Unmarshal(byID["tl_code"].Data, &code); err != nil || !slices.Equal(code.Lines, []int{21, 22}) || !slices.Equal(code.Focus, []int{22}) {
		t.Errorf("code tile %s", byID["tl_code"].Data)
	}
	if c := string(byID["tl_code"].Cites[0]); c != `{"id":"h_1","lines":[21,22],"type":"hunk"}` {
		t.Errorf("code tile cite %s", c)
	}
	if data := string(byID["tl_flow"].Data); data != `{"lanes":[],"source":[{"id":"h_1","lines":[20,21],"type":"hunk"}]}` {
		t.Errorf("flow tile %s", data)
	}
	if data := string(byID["tl_lib"].Data); data != `{"tables":[{"cite":{"id":"h_1","lines":[22,23],"type":"hunk"},"name":"t"}]}` {
		t.Errorf("library tile %s", data)
	}
	if prior, _ := Read(encode(t, d)); string(prior.Sections[0].Body[0].Items[0].Cites[0]) != `{"type":"hunk","id":"h_1","lines":[11,12]}` {
		t.Error("the previous document changed")
	}
}

// A revised section's previous text and tiles cite the lines where its
// hunks stand now, so text kept as it was and tiles kept unchanged do too.
func TestRevisionMovesLinesWithTheirHunks(t *testing.T) {
	d := Document{Schema: Name,
		Sections: []Section{{ID: "sec_x", Kind: KindLogical, Hunks: []string{"h_1"},
			Body:  []Block{{Type: BlockProse, Text: "X."}},
			Risks: []Risk{{ID: "rsk_x", Tier: "low", Text: "X.", Cites: []Anchor{json.RawMessage(`{"type":"hunk","id":"h_1","lines":[5,6]}`)}}}}},
		Tiles: []Tile{{ID: "tl_flow", Type: "flow", Owner: "sec_x", State: TileReady, Data: json.RawMessage(`{"source":[{"type":"hunk","id":"h_1","lines":[5,5]}]}`)}},
		Index: json.RawMessage(`{"hunks":[{"id":"h_1","path":"a.go","new_range":[5,3]}]}`)}
	now := placed(map[string]HunkRef{"h_1": {Path: "a.go", Start: 2, Count: 3}, "h_9": {Path: "z.go", Start: 1, Count: 1}})
	r, ok := RevisableSections(encode(t, d), []Section{logical("sec_x", "h_1", "h_9")}, now)["sec_x"]
	if !ok {
		t.Fatal("not revised")
	}
	if c := string(r.Previous.Risks[0].Cites[0]); c != `{"id":"h_1","lines":[2,3],"type":"hunk"}` {
		t.Errorf("risk cite %s", c)
	}
	if data := string(r.Tiles[0].Data); data != `{"source":[{"id":"h_1","lines":[2,2],"type":"hunk"}]}` {
		t.Errorf("tile %s", data)
	}
}
