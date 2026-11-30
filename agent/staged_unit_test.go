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
	if f := unitOutlineFindings(short); f != "" {
		t.Fatalf("short outline: %q", f)
	}
	long := []byte(`{"summary":{"text":"` + strings.Repeat("word ", UnitOverviewWords+1) + `"}}`)
	if f := unitOutlineFindings(long); !strings.Contains(f, "at most 90") || strings.Contains(f, "sections:") {
		t.Fatalf("long overview: %q", f)
	}
	many := []byte(`{"summary":{"text":"Short."},"sections":[{},{},{},{},{},{},{}]}`)
	if f := unitOutlineFindings(many); !strings.Contains(f, "sections: 7 sections") || !strings.Contains(f, "at most 6") {
		t.Fatalf("seven sections: %q", f)
	}
	got := string(areaOnly([]byte(`{"area":{"text":"The feature log.","refs":[]},"reached_by":{"text":"The worker.","refs":[]}}`)))
	if got != `{"area":{"text":"The feature log.","refs":[]}}` {
		t.Fatalf("context %s", got)
	}
}
