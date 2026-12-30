package features

// Status is derived from a feature's pull requests (README.md, "Status").
type Status string

const (
	StatusInProgress Status = "in_progress"
	StatusShipped    Status = "shipped"
	StatusAbandoned  Status = "abandoned"
)

// DeriveStatus is in progress while any pull request is open or there is
// none yet, shipped once one merged and none is open, and abandoned when all
// closed unmerged. A started Linear issue one of its pull requests is for
// (issueStarted) keeps one that would be shipped in progress.
func DeriveStatus(pullRequests, open, merged int, issueStarted bool) Status {
	switch {
	case pullRequests == 0 || open > 0 || merged > 0 && issueStarted:
		return StatusInProgress
	case merged > 0:
		return StatusShipped
	default:
		return StatusAbandoned
	}
}
