package generate_test

import (
	"slices"
	"testing"

	"github.com/baum-ai/baum/internal/generate"
)

// A stale section carried from an earlier version is not a gap: nothing
// writes its details again.
func TestGapsSkipStaleSections(t *testing.T) {
	failed, noContext := generate.Gaps([]byte(`{"summary":{"context":{"area":{"text":"A.","refs":[]}}},"sections":[{"id":"sec_a","details":"failed","derived":{"state":"new"}},{"id":"sec_old","details":"failed","derived":{"state":"stale"}},{"id":"sec_b","derived":{"state":"unchanged"}}]}`))
	if !slices.Equal(failed, []string{"sec_a"}) || noContext {
		t.Fatalf("failed %v, no context %v", failed, noContext)
	}
}
