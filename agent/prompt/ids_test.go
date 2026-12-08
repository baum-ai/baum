package prompt

import (
	"slices"
	"testing"
)

func TestUnitReviewIDs(t *testing.T) {
	want := []ID{IDReviewStagedShared, IDReviewStagedOutline, IDReviewStagedDetails, IDReviewStagedContext, IDReviewGroup}
	if got := UnitReviewIDs(); !slices.Equal(got, want) {
		t.Errorf("UnitReviewIDs() = %v, want %v", got, want)
	}
}
