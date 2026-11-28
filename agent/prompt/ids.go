package prompt

// ReviewIDs are the prompts a review composes, by mode: a staged review of
// one pull request the four review-staged prompts, one of several pull
// requests (group) those and review-group; a one-pass review none, as it is
// not replaceable. An override of any other prompt does not touch the review.
func ReviewIDs(group, staged bool) []ID {
	ids := []ID{IDReviewStagedShared, IDReviewStagedOutline, IDReviewStagedDetails, IDReviewStagedContext}
	switch {
	case group:
		return append(ids, IDReviewGroup)
	case staged:
		return ids
	}
	return nil
}
