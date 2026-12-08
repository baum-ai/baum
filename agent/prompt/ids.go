package prompt

// UnitReviewIDs are the prompts a review of several pull requests (a review
// unit or a review group) composes: the four staged review prompts and
// review-group. A single pull request's review composes V2ReviewIDs.
func UnitReviewIDs() []ID {
	return []ID{IDReviewStagedShared, IDReviewStagedOutline, IDReviewStagedDetails, IDReviewStagedContext, IDReviewGroup}
}
