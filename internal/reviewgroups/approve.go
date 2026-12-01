package reviewgroups

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/reviewindex"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/internal/uistate"
)

// Reviewer posts a review to GitHub. *github.Client implements it.
type Reviewer interface {
	SubmitReview(ctx context.Context, repository github.Repository, number int, review github.ReviewSubmission) (github.ReviewResult, error)
}

// Why approving a unit left a pull request alone.
const (
	SkipChanged          = "changed"
	SkipNotReviewed      = "not_reviewed"
	SkipChangesRequested = "changes_requested"
	SkipOwn              = "own"
	SkipApproved         = "approved"
	SkipMerged           = "merged"
	SkipClosed           = "closed"
	SkipLeft             = "left"
)

// StatusApproved is an open member of a unit the reader approved at its
// head: done work, as a merged one (StateMerged) is, which the unit's review
// reads as context and does not review again (MemberReview.Status).
const StatusApproved = "approved"

// reviewKey is a pull request's review record key.
func reviewKey(repository string, number int) string {
	return strings.ToLower(repository) + "#" + strconv.Itoa(number)
}

// approvedAt reports whether a review record's standing verdict, sent from
// the app, approves head.
func approvedAt(value json.RawMessage, head string) bool {
	return head != "" && verdictSkip(value, head, false) == SkipApproved
}

// ApprovedAt reports whether the reader approved the pull request at head
// from the app, as their standing verdict: false without reviews or when
// its record cannot be read.
func ApprovedAt(reviews *uistate.Store, repository string, number int, head string) bool {
	if reviews == nil {
		return false
	}
	record, err := reviews.Read("review", reviewKey(repository, number))
	return err == nil && approvedAt(record.Value, head)
}

// unitApprovalClient is the client the daemon's writes to review records
// are made as, beside the app windows' own.
const unitApprovalClient = "daemon-unit-approval"

// Approved is a pull request a unit approval approved: URL is its review on
// GitHub when one was posted, and Error why posting it failed.
type Approved struct {
	Number int    `json:"number"`
	Head   string `json:"head_sha"`
	URL    string `json:"url,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Skipped is a pull request a unit approval left alone, and why.
type Skipped struct {
	Number int    `json:"number"`
	Reason string `json:"reason"`
}

// SkippedCommit is a commit without a pull request a unit approval left
// alone, and why: not_reviewed, left or approved.
type SkippedCommit struct {
	SHA    string `json:"sha"`
	Reason string `json:"reason"`
}

// Approval is what approving a unit did. Commits without a pull request are
// approved in baum only (ApprovedCommits), whatever github asks.
type Approval struct {
	Version         int             `json:"version"`
	Approved        []Approved      `json:"approved"`
	Skipped         []Skipped       `json:"skipped"`
	ApprovedCommits []string        `json:"approved_commits"`
	SkippedCommits  []SkippedCommit `json:"skipped_commits"`
}

// sentReview is a review record's sent review as the app keeps it
// (pending-review-model.ts), with the unit it was approved through.
type sentReview struct {
	URL      string    `json:"url"`
	Event    string    `json:"event"`
	At       int64     `json:"at"`
	Head     string    `json:"head,omitempty"`
	Note     string    `json:"note"`
	Comments []any     `json:"comments"`
	Unit     *sentUnit `json:"unit,omitempty"`
}

type sentUnit struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// approve serves POST /api/groups/{id}/approve: it approves each open pull
// request of a review unit, of any scoper (a group or a stack too), at the
// head the unit's latest review covered (a stack's: each member's latest
// saved review), recorded as a review sent from the app, and posted to
// GitHub only when asked.
func (h *API) approve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version int    `json:"version"`
		Message string `json:"message"`
		GitHub  bool   `json:"github"`
	}
	if !decode(w, r, &req) {
		return
	}
	if h.Reviews == nil || (req.GitHub && h.Reviewer == nil) {
		failure(w, http.StatusServiceUnavailable, "unavailable", "Approving a unit is not available in this daemon.")
		return
	}
	unit, err := h.Store.Unit(r.Context(), r.PathValue("id"))
	if errors.Is(err, ErrUnitNotFound) {
		err = ErrNotFound
	}
	if err != nil {
		fail(w, err)
		return
	}
	g := unit.Group()
	var repo github.Repository
	if req.GitHub {
		if repo, err = github.ParseRepository(g.Repository); err != nil {
			failure(w, http.StatusBadRequest, CodeInvalid, "The unit's repository is not one GitHub can take a review on.")
			return
		}
	}
	// Without the index no head can be checked: refuse rather than skip all.
	if h.Index == nil {
		failure(w, http.StatusServiceUnavailable, "unavailable", "The pull requests' current state is not available.")
		return
	}
	snapshot, err := h.Index(r.Context())
	if err != nil {
		failure(w, http.StatusServiceUnavailable, "unavailable", "The pull requests' current state could not be read. Try again.")
		return
	}
	// A stack's review is its members' own reviews (version 0); any other
	// unit's is its latest combined review.
	summary := Summary{Latest: &store.Metadata{}, Reviewed: memberReviewHeads(g, snapshot)}
	if unit.Scoper != ScoperStack {
		if summary, err = h.Store.Summary(r.Context(), g.ID); err != nil {
			fail(w, err)
			return
		}
	}
	if summary.Latest == nil || summary.Latest.Version != req.Version {
		failure(w, http.StatusConflict, "not_latest", "The unit has a newer review. Read it before approving.")
		return
	}
	at := time.Now().UnixMilli()
	out := Approval{Version: req.Version, Approved: []Approved{}, Skipped: []Skipped{}, ApprovedCommits: []string{}, SkippedCommits: []SkippedCommit{}}
	for _, p := range approvalPlan(g, summary.Reviewed, snapshot) {
		if p.skip != "" {
			out.Skipped = append(out.Skipped, Skipped{p.number, p.skip})
			continue
		}
		key := reviewKey(p.repository, p.number)
		record, err := h.Reviews.Read("review", key)
		if err != nil {
			fail(w, err)
			return
		}
		if reason := verdictSkip(record.Value, p.head, req.GitHub); reason != "" {
			out.Skipped = append(out.Skipped, Skipped{p.number, reason})
			continue
		}
		approved := Approved{Number: p.number, Head: p.head}
		if req.GitHub {
			result, err := h.Reviewer.SubmitReview(r.Context(), repo, p.number, github.ReviewSubmission{CommitID: p.head, Event: github.ReviewEventApprove, Body: req.Message})
			var refusal *github.ReviewError
			switch {
			case err == nil:
				approved.URL = result.URL
			case errors.As(err, &refusal):
				approved.Error = refusal.Message
			default:
				approved.Error = "baum could not reach GitHub."
			}
		}
		sent := sentReview{URL: approved.URL, Event: github.ReviewEventApprove, At: at, Head: p.head, Note: req.Message, Comments: []any{},
			Unit: &sentUnit{ID: g.ID, Title: g.Name}}
		if err := h.appendSent(key, sent); err != nil {
			fail(w, err)
			return
		}
		out.Approved = append(out.Approved, approved)
	}
	if out.ApprovedCommits, out.SkippedCommits, err = h.Store.approveCommits(r.Context(), unit, summary.ReviewedCommits, req.Message, at); err != nil {
		fail(w, err)
		return
	}
	h.changed()
	respond(w, http.StatusOK, out)
}

// memberReviewHeads are the open members of g with a saved review, each at
// the head its latest review covers (a newer head it was kept at counts), as
// the review index lists them: what a stack's approval approves.
func memberReviewHeads(g Group, snapshot reviewindex.Snapshot) []ReviewedMember {
	out := []ReviewedMember{}
	for _, number := range g.Members {
		for _, e := range snapshot.Entries {
			if e.Historical || e.Latest == nil || e.PullRequest.Number != number || !strings.EqualFold(e.PullRequest.Repository, g.Repository) {
				continue
			}
			head := e.Latest.Head
			if e.Kept != nil && e.Kept.Head != "" {
				head = e.Kept.Head
			}
			out = append(out, ReviewedMember{Number: number, HeadSHA: head, ReviewVersion: e.Latest.Version})
			break
		}
	}
	return out
}

// planned is one pull request of a unit approval: the head to approve it
// at, or why it is skipped.
type planned struct {
	number     int
	repository string
	head       string
	skip       string
}

// approvalPlan is each pull request a unit's review covered, and each open
// one that joined since, in number order of the review then the joined: an
// open one whose head is the head the review covered is approved at it.
func approvalPlan(g Group, reviewed []ReviewedMember, snapshot reviewindex.Snapshot) []planned {
	entries := map[int]reviewindex.Entry{}
	for _, e := range snapshot.Entries {
		if !strings.EqualFold(e.PullRequest.Repository, g.Repository) {
			continue
		}
		// The current entry wins over saved history.
		if old, ok := entries[e.PullRequest.Number]; !ok || (old.Historical && !e.Historical) {
			entries[e.PullRequest.Number] = e
		}
	}
	plan := []planned{}
	covered := map[int]bool{}
	member := map[int]bool{}
	for _, n := range g.Members {
		member[n] = true
	}
	add := func(number int, head string) {
		p := planned{number: number, repository: g.Repository}
		e, known := entries[number]
		if known {
			p.repository = e.PullRequest.Repository
		}
		open := known && !e.Historical && strings.EqualFold(e.PullRequest.State, "open")
		switch {
		case known && strings.EqualFold(e.PullRequest.State, "merged"):
			p.skip = SkipMerged
		case known && strings.EqualFold(e.PullRequest.State, "closed"):
			p.skip = SkipClosed
		case !member[number]:
			p.skip = SkipLeft
		case !open || head == "":
			// Not in the review (it joined since), or neither listed open
			// nor known to have closed, so its head cannot be checked.
			p.skip = SkipNotReviewed
		case !strings.EqualFold(e.PullRequest.HeadSHA, head):
			p.skip = SkipChanged
		case e.PullRequest.AuthoredByMe:
			p.skip = SkipOwn
		default:
			p.head = e.PullRequest.HeadSHA
		}
		plan = append(plan, p)
	}
	for _, m := range reviewed {
		covered[m.Number] = true
		add(m.Number, m.HeadSHA)
	}
	for _, n := range g.Members {
		if e, ok := entries[n]; !covered[n] && ok && !e.Historical && strings.EqualFold(e.PullRequest.State, "open") {
			add(n, "")
		}
	}
	return plan
}

// verdictSkip is why a pull request whose review record is value takes no
// approval at head: the reader's standing verdict from the app requests
// changes, which stays, or already approves head (and, when posting, is on
// GitHub). Empty when it takes one.
func verdictSkip(value json.RawMessage, head string, posting bool) string {
	var record struct {
		Sent []sentReview `json:"sent"`
	}
	if json.Unmarshal(value, &record) != nil {
		return ""
	}
	for i := len(record.Sent) - 1; i >= 0; i-- {
		sent := record.Sent[i]
		switch sent.Event {
		case github.ReviewEventRequestChanges:
			return SkipChangesRequested
		case github.ReviewEventApprove:
			if strings.EqualFold(sent.Head, head) && (sent.URL != "" || !posting) {
				return SkipApproved
			}
			return ""
		}
	}
	return ""
}

// appendSent adds sent to a review record's sent reviews, keeping its draft
// and the latest uistate.KeepSent, written over a window's concurrent save
// by reading it again.
func (h *API) appendSent(key string, sent sentReview) error {
	for range 3 {
		record, err := h.Reviews.Read("review", key)
		if err != nil {
			return err
		}
		fields := map[string]json.RawMessage{}
		if len(record.Value) > 0 && string(record.Value) != "null" {
			if err := json.Unmarshal(record.Value, &fields); err != nil {
				return err
			}
		}
		var list []json.RawMessage
		if raw, ok := fields["sent"]; ok {
			if err := json.Unmarshal(raw, &list); err != nil {
				return err
			}
		}
		raw, err := json.Marshal(sent)
		if err != nil {
			return err
		}
		list = append(list, raw)
		list = list[max(0, len(list)-uistate.KeepSent):]
		if fields["sent"], err = json.Marshal(list); err != nil {
			return err
		}
		if _, ok := fields["comments"]; !ok {
			fields["comments"] = json.RawMessage(`[]`)
		}
		if _, ok := fields["note"]; !ok {
			fields["note"] = json.RawMessage(`""`)
		}
		value, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		mutation := unitApprovalClient + ":" + strconv.FormatUint(record.Clients[unitApprovalClient]+1, 10)
		_, err = h.Reviews.Replace("review", key, record.Revision, mutation, value)
		var stale *uistate.StaleError
		if !errors.As(err, &stale) {
			return err
		}
	}
	return ErrConflict
}

// approveCommits records the approval of each commit without a pull request
// the unit's review read and the unit still holds, in baum only; one the
// unit holds that the review did not read, one it no longer holds and one
// already approved are skipped.
func (s *Store) approveCommits(ctx context.Context, u Unit, reviewed []string, message string, at int64) ([]string, []SkippedCommit, error) {
	approved, skipped := []string{}, []SkippedCommit{}
	members := u.Commits()
	for _, sha := range reviewed {
		if !slices.Contains(members, sha) {
			skipped = append(skipped, SkippedCommit{sha, SkipLeft})
			continue
		}
		result, err := s.db.ExecContext(ctx, `INSERT INTO commit_approvals(repository, sha, unit_id, note, at) VALUES (?,?,?,?,?) ON CONFLICT DO NOTHING`,
			strings.ToLower(u.Repository), sha, u.ID, message, at)
		if err != nil {
			return nil, nil, err
		}
		if n, err := result.RowsAffected(); err != nil {
			return nil, nil, err
		} else if n == 0 {
			skipped = append(skipped, SkippedCommit{sha, SkipApproved})
			continue
		}
		approved = append(approved, sha)
	}
	for _, sha := range members {
		if !slices.Contains(reviewed, sha) {
			skipped = append(skipped, SkippedCommit{sha, SkipNotReviewed})
		}
	}
	return approved, skipped, nil
}

// approvedCommits are the commits of repository among shas approved in baum.
func (s *Store) approvedCommits(ctx context.Context, repository string, shas []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(shas) == 0 {
		return out, nil
	}
	args := []any{strings.ToLower(repository)}
	for _, sha := range shas {
		args = append(args, sha)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sha FROM commit_approvals WHERE repository=? AND sha IN (?`+strings.Repeat(",?", len(shas)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sha string
		if err := rows.Scan(&sha); err != nil {
			return nil, err
		}
		out[sha] = true
	}
	return out, rows.Err()
}
