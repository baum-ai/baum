package main

import "testing"

// A review's size counts the model's prose in both document formats, not
// IDs, paths or what the host fills in.
func TestSizeOfCountsProse(t *testing.T) {
	v1 := []byte(`{"schema":"baum.review/1","summary":{"text":"Writes four features at once.","risk_score":{"reason":"host text not counted"}},
		"sections":[{"id":"sec_a","hunks":["h_1"],"summary":{"text":"Claims one feature per writer."},"derived":{"reason":"host text not counted"}}],
		"index":{"note":"host text not counted"},"review":{"note":"host text not counted"}}`)
	if got := sizeOf(v1); got != (reviewSize{Sections: 1, OverviewWords: 5, Words: 10}) {
		t.Fatalf("baum.review/1: %+v", got)
	}
	v2 := []byte(`{"schema":"baum.review/2","overview":{"text":"Adds a pool."},"sections":[],"tiles":[{"text":"One tile here."}]}`)
	if got := sizeOf(v2); got != (reviewSize{Sections: 0, OverviewWords: 3, Words: 6}) {
		t.Fatalf("baum.review/2: %+v", got)
	}
}
