package prompt

// UnitReviewIDs are the prompts a review of several pull requests (a review
// unit or a review group) composes: those of a single pull request's review
// (V2ReviewIDs) and review-group.
func UnitReviewIDs() []ID {
	return append(V2ReviewIDs(), IDReviewGroup)
}
