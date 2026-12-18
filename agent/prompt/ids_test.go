package prompt

import (
	"slices"
	"testing"
)

func TestUnitReviewIDs(t *testing.T) {
	want := append(V2ReviewIDs(), IDReviewGroup)
	if got := UnitReviewIDs(); !slices.Equal(got, want) {
		t.Errorf("UnitReviewIDs() = %v, want %v", got, want)
	}
}
