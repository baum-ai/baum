package agent

import (
	"strings"
	"testing"
)

// A unit's overview longer than UnitOverviewWords is sent back, and its
// context keeps only the area.
func TestUnitOverviewAndContext(t *testing.T) {
	short := []byte(`{"summary":{"text":"Writes features at once; the two pull requests merge in any order."}}`)
	if f := unitOverviewFinding(short); f != "" {
		t.Fatalf("short overview: %q", f)
	}
	long := []byte(`{"summary":{"text":"` + strings.Repeat("word ", UnitOverviewWords+1) + `"}}`)
	if f := unitOverviewFinding(long); !strings.Contains(f, "at most 90") {
		t.Fatalf("long overview: %q", f)
	}
	got := string(areaOnly([]byte(`{"area":{"text":"The feature log.","refs":[]},"reached_by":{"text":"The worker.","refs":[]}}`)))
	if got != `{"area":{"text":"The feature log.","refs":[]}}` {
		t.Fatalf("context %s", got)
	}
}
