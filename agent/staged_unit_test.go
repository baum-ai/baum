package agent

import (
	"strings"
	"testing"
)

// A unit's outline longer than one review (an overview over
// UnitOverviewWords, more than UnitMaxSections sections) is sent back, and
// its context keeps only the area.
func TestUnitOutlineAndContext(t *testing.T) {
	short := []byte(`{"summary":{"text":"Writes features at once; the two pull requests merge in any order."},"sections":[{},{},{},{},{},{}]}`)
	if f := unitOutlineFindings(short, nil); f != "" {
		t.Fatalf("short outline: %q", f)
	}
	long := []byte(`{"summary":{"text":"` + strings.Repeat("word ", UnitOverviewWords+1) + `"}}`)
	if f := unitOutlineFindings(long, nil); !strings.Contains(f, "at most 90") || strings.Contains(f, "sections:") {
		t.Fatalf("long overview: %q", f)
	}
	many := []byte(`{"summary":{"text":"Short."},"sections":[{},{},{},{},{},{},{}]}`)
	if f := unitOutlineFindings(many, nil); !strings.Contains(f, "sections: 7 sections") || !strings.Contains(f, "at most 6") {
		t.Fatalf("seven sections: %q", f)
	}
	// With done members, a hunk to review in no section is sent back, and
	// only sections holding work to review count toward the bound.
	done := []byte(`{"summary":{"text":"Short."},"sections":[{"hunks":["h_a"]},{"hunks":["h_b"]},{"hunks":["h_c"]},{"hunks":["h_d"]},{"hunks":["h_e"]},{"hunks":["h_f"]},{"hunks":["h_done"]}]}`)
	if f := unitOutlineFindings(done, []string{"h_a", "h_b", "h_c", "h_d", "h_e", "h_f"}); f != "" {
		t.Fatalf("a done section counted: %q", f)
	}
	if f := unitOutlineFindings(done, []string{"h_a", "h_x", "h_y"}); !strings.Contains(f, "2 hunks of pull requests to review are in no section (h_x, h_y)") {
		t.Fatalf("open hunks left out: %q", f)
	}
	got := string(areaOnly([]byte(`{"area":{"text":"The feature log.","refs":[]},"reached_by":{"text":"The worker.","refs":[]}}`)))
	if got != `{"area":{"text":"The feature log.","refs":[]}}` {
		t.Fatalf("context %s", got)
	}
}
