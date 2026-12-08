package reviewgroups

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	// SkipUnknown is a member the review covered that the review index does
	// not list open and that is not known to have merged or closed: its head
	// cannot be checked.
	SkipUnknown = "unknown"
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

// MemberVerdict is what the reader did about an open member at head, as
// UnitOutdated reads it: SkipApproved, SkipChangesRequested, SkipOwn when
// it is the reader's own (own, as Authored reads it) and not approved, or ""
// when it is left to review (also without reviews, or when its record
// cannot be read). The unit's page and a retry of its details both read it.
func MemberVerdict(reviews *uistate.Store, repository string, number int, head string, own bool) string {
	if head == "" {
		return ""
	}
	var value json.RawMessage
	if reviews != nil {
		if record, err := reviews.Read("review", reviewKey(repository, number)); err == nil {
			value = record.Value
		}
	}
	return memberVerdict(value, head, own)
}

// memberVerdict is MemberVerdict from a review record's value.
func memberVerdict(value json.RawMessage, head string, own bool) string {
	verdict := verdictSkip(value, head, false)
	if verdict != SkipApproved && own {
		return SkipOwn
	}
	return verdict
}

// unitApprovalClient is the client the daemon's writes to review records
// are made as, beside the app windows' own.
const unitApprovalClient = "daemon-unit-approval"

// Approved is a pull request a unit approval approved: URL is its review on
// GitHub when one was posted, Error why posting it failed, and Note what
// went wrong after GitHub took it.
type Approved struct {
	Number int    `json:"number"`
	Head   string `json:"head_sha"`
	URL    string `json:"url,omitempty"`
	Error  string `json:"error,omitempty"`
	Note   string `json:"note,omitempty"`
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

// Failed is a pull request (Number) or a commit without one (SHA) whose
// approval could not be recorded in baum, and why.
type Failed struct {
	Number int    `json:"number,omitempty"`
	SHA    string `json:"sha,omitempty"`
	Error  string `json:"error"`
}

// Approval is what approving a unit did, or, on a dry run, would do.
// Commits without a pull request are approved in baum only
// (ApprovedCommits), whatever github asks.
type Approval struct {
	Version         int             `json:"version"`
	DryRun          bool            `json:"dry_run,omitempty"`
	Approved        []Approved      `json:"approved"`
	Skipped         []Skipped       `json:"skipped"`
	ApprovedCommits []string        `json:"approved_commits"`
	SkippedCommits  []SkippedCommit `json:"skipped_commits"`
	Failed          []Failed        `json:"failed"`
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

// sentUnit is the unit an approval was given through; Kind names it as
// the app does: "stack", "group" or "unit".
type sentUnit struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Kind  string `json:"kind,omitempty"`
}

// approvalNoun is what the app calls u: a stack, a person's group or a
// unit.
func approvalNoun(u Unit) string {
	switch {
	case u.Scoper == ScoperStack:
		return "stack"
	case u.isGroup():
		return "group"
	}
	return "unit"
}

// approving lets one unit approval run at a time, so two at once neither
// post the same approval to GitHub twice nor write over each other's record.
var approving sync.Mutex

// approve serves POST /api/groups/{id}/approve: it approves each open pull
// request of a review unit, of any scoper (a group or a stack too), at the
// head the unit's latest review covered (a stack's: each member's latest
// saved review), recorded as a review sent from the app, and posted to
// GitHub only when asked. A dry run answers what it would do and writes
// nothing.
func (h *API) approve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version int    `json:"version"`
		Message string `json:"message"`
		GitHub  bool   `json:"github"`
		DryRun  bool   `json:"dry_run"`
	}
	if !decode(w, r, &req) {
		return
	}
	if h.Reviews == nil || (req.GitHub && h.Reviewer == nil) {
		failure(w, http.StatusServiceUnavailable, "unavailable", "Approving a unit is not available in this daemon.")
		return
	}
	if !req.DryRun {
		approving.Lock()
		defer approving.Unlock()
		// The reader may have left while another approval ran.
		if r.Context().Err() != nil {
			return
		}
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
	numbers := slices.Clone(g.Members)
	for _, m := range summary.Reviewed {
		numbers = append(numbers, m.Number)
	}
	slices.Sort(numbers)
	states := h.memberStates(r.Context(), g.Repository, slices.Compact(numbers))
	at := time.Now().UnixMilli()
	out := Approval{Version: req.Version, DryRun: req.DryRun, Approved: []Approved{}, Skipped: []Skipped{}, ApprovedCommits: []string{}, SkippedCommits: []SkippedCommit{}, Failed: []Failed{}}
	via := &sentUnit{ID: g.ID, Title: g.Name, Kind: approvalNoun(unit)}
	// Each member goes on its own: one that fails is named and the rest
	// still go.
	for _, p := range approvalPlan(g, summary.Reviewed, snapshot, states) {
		if p.skip != "" {
			out.Skipped = append(out.Skipped, Skipped{p.number, p.skip})
			continue
		}
		key := reviewKey(p.repository, p.number)
		record, err := h.Reviews.Read("review", key)
		if err != nil {
			out.Failed = append(out.Failed, Failed{Number: p.number, Error: "Its review record could not be read."})
			continue
		}
		if reason := verdictSkip(record.Value, p.head, req.GitHub); reason != "" {
			out.Skipped = append(out.Skipped, Skipped{p.number, reason})
			continue
		}
		approved := Approved{Number: p.number, Head: p.head}
		if req.DryRun {
			out.Approved = append(out.Approved, approved)
			continue
		}
		// baum's record comes first, so a post GitHub takes is never left
		// unrecorded; one approved in baum before is posted, not added again.
		if !approvedAt(record.Value, p.head) {
			sent := sentReview{Event: github.ReviewEventApprove, At: at, Head: p.head, Note: req.Message, Comments: []any{}, Unit: via}
			if err := h.editSent(key, func(list []json.RawMessage) ([]json.RawMessage, error) {
				raw, err := json.Marshal(sent)
				return append(list, raw), err
			}); err != nil {
				out.Failed = append(out.Failed, Failed{Number: p.number, Error: "Its approval could not be recorded."})
				continue
			}
		}
		if req.GitHub {
			result, err := h.Reviewer.SubmitReview(r.Context(), repo, p.number, github.ReviewSubmission{CommitID: p.head, Event: github.ReviewEventApprove, Body: req.Message})
			var refusal *github.ReviewError
			switch {
			case err == nil:
				approved.URL = result.URL
				link := func(list []json.RawMessage) ([]json.RawMessage, error) {
					return linkApproval(list, p.head, result.URL)
				}
				// On GitHub either way: a link not recorded would have
				// approving again post it again, so it says so.
				var err error
				for range 2 {
					if err = h.editSent(key, link); err == nil {
						break
					}
				}
				if err != nil {
					approved.Note = "Approved on GitHub, but baum could not record its link."
				}
			case errors.As(err, &refusal) && refusal.Code == github.ReviewFailed:
				// Its messages already say what happened (GitHub could not be
				// reached, is limiting requests, or "GitHub refused the
				// review: …"), so they are shown as they are.
				approved.Error = refusal.Message
			case errors.As(err, &refusal):
				approved.Error = "GitHub refused: " + refusal.Message
			default:
				approved.Error = "baum could not reach GitHub."
			}
		}
		out.Approved = append(out.Approved, approved)
	}
	out.ApprovedCommits, out.SkippedCommits, out.Failed = h.Store.approveCommits(r.Context(), unit, summary.ReviewedCommits, req.Message, at, req.DryRun, out.Failed)
	if !req.DryRun {
		h.changed()
	}
	respond(w, http.StatusOK, out)
}

// linkApproval sets url on the latest approval of head in a review
// record's sent reviews.
func linkApproval(list []json.RawMessage, head, url string) ([]json.RawMessage, error) {
	for i := len(list) - 1; i >= 0; i-- {
		var sent sentReview
		if json.Unmarshal(list[i], &sent) != nil || sent.Event != github.ReviewEventApprove || !strings.EqualFold(sent.Head, head) {
			continue
		}
		fields := map[string]json.RawMessage{}
		if err := json.Unmarshal(list[i], &fields); err != nil {
			return nil, err
		}
		raw, err := json.Marshal(url)
		if err != nil {
			return nil, err
		}
		fields["url"] = raw
		if list[i], err = json.Marshal(fields); err != nil {
			return nil, err
		}
		return list, nil
	}
	return list, nil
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
// open one whose head is the head the review covered is approved at it. A
// member the index does not list currently takes its state from states
// (Facts), then from the index's saved history.
func approvalPlan(g Group, reviewed []ReviewedMember, snapshot reviewindex.Snapshot, states map[int]string) []planned {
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
		current := known && !e.Historical
		state := ""
		if current {
			state = strings.ToLower(e.PullRequest.State)
		}
		if state == "" {
			state = strings.ToLower(states[number])
		}
		if state == "" && known {
			state = strings.ToLower(e.PullRequest.State)
		}
		switch {
		case state == StateMerged:
			p.skip = SkipMerged
		case state == StateClosed:
			p.skip = SkipClosed
		case !member[number]:
			p.skip = SkipLeft
		case head == "":
			// Not in the review: it joined since.
			p.skip = SkipNotReviewed
		case !current || state != "open":
			// Neither listed open nor known to have closed, so its head
			// cannot be checked.
			p.skip = SkipUnknown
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

// editSent changes a review record's sent reviews with edit, keeping its
// draft and the latest uistate.KeepSent, written over a window's concurrent
// save by reading it again. Each write takes the next sequence of the
// daemon's client after the one the record holds; one the store answers
// with another write's value (that sequence was taken) is read and written
// again rather than taken for done.
func (h *API) editSent(key string, edit func([]json.RawMessage) ([]json.RawMessage, error)) error {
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
		if list, err = edit(list); err != nil {
			return err
		}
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
		written, err := h.Reviews.Replace("review", key, record.Revision, mutation, value)
		var stale *uistate.StaleError
		switch {
		case errors.As(err, &stale):
			continue
		case err != nil:
			return err
		case bytes.Equal(written.Value, value):
			return nil
		}
	}
	return ErrConflict
}

// approveCommits records the approval of each commit without a pull request
// the unit's review read and the unit still holds, in baum only; one the
// unit holds that the review did not read, one it no longer holds and one
// already approved are skipped. A dry run records none, and a commit whose
// approval cannot be recorded is added to failed.
func (s *Store) approveCommits(ctx context.Context, u Unit, reviewed []string, message string, at int64, dry bool, failed []Failed) ([]string, []SkippedCommit, []Failed) {
	approved, skipped := []string{}, []SkippedCommit{}
	members := u.Commits()
	var before map[string]bool
	if dry {
		var err error
		if before, err = s.approvedCommits(ctx, u.Repository, reviewed); err != nil {
			before = map[string]bool{}
		}
	}
	for _, sha := range reviewed {
		if !slices.Contains(members, sha) {
			skipped = append(skipped, SkippedCommit{sha, SkipLeft})
			continue
		}
		if dry {
			if before[sha] {
				skipped = append(skipped, SkippedCommit{sha, SkipApproved})
			} else {
				approved = append(approved, sha)
			}
			continue
		}
		result, err := s.db.ExecContext(ctx, `INSERT INTO commit_approvals(repository, sha, unit_id, note, at) VALUES (?,?,?,?,?) ON CONFLICT DO NOTHING`,
			strings.ToLower(u.Repository), sha, u.ID, message, at)
		var n int64
		if err == nil {
			n, err = result.RowsAffected()
		}
		switch {
		case err != nil:
			failed = append(failed, Failed{SHA: sha, Error: "Its approval could not be recorded."})
		case n == 0:
			skipped = append(skipped, SkippedCommit{sha, SkipApproved})
		default:
			approved = append(approved, sha)
		}
	}
	for _, sha := range members {
		if !slices.Contains(reviewed, sha) {
			skipped = append(skipped, SkippedCommit{sha, SkipNotReviewed})
		}
	}
	return approved, skipped, failed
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
