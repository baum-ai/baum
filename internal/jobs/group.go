package jobs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/baum-ai/baum/internal/assemble"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/store"
)

// MembersNeedReviewsError refuses a group job whose members have no saved
// review: a group review reads each member's own review. Over HTTP it is a
// 409 with {"members_need_reviews": Numbers}.
type MembersNeedReviewsError struct{ Numbers []int }

func (e *MembersNeedReviewsError) Error() string {
	numbers := make([]string, len(e.Numbers))
	for i, n := range e.Numbers {
		numbers[i] = "#" + strconv.Itoa(n)
	}
	return "a group review needs a saved review of every member; generate one for " + strings.Join(numbers, ", ") + " first"
}

// ReasonMembersNeedReviews is a group job's failure when a member it waited
// for still has no saved review: that member's own review failed or was
// cancelled.
const ReasonMembersNeedReviews = "members_need_reviews"

// ReasonMembersChanged fails a group job whose members kept moving, or
// changed, while it waited, so it could not wait for them again.
const ReasonMembersChanged = "members_changed"

// ReasonMembersMoved cancels an automatic group job (a review unit's) whose
// member moved before it ran: the scheduler submits the new heads once the
// member's review is done, so the unit never reads a member's older review.
const ReasonMembersMoved = "members_moved"

// ReasonGroupRemoved cancels a group job whose group was deleted or whose
// stack dissolved before it ran.
const ReasonGroupRemoved = "group_removed"

// ErrGroupsUnavailable is a group job on a runner without a group store.
var ErrGroupsUnavailable = errors.New("review groups are not available")

// groupInputs is what preparation reads of a group: its name, its members
// with their heads, and, as one pull, the first member's head and whether
// any member needs the isolation confirmation.
type groupInputs struct {
	pull
	name, members, commits string
	// unit: the group is a review unit.
	unit bool
	// done is Prepared.Done.
	done string
	// awaiting, with Item.AwaitMembers, are the members without a saved
	// review of their current head.
	awaiting []int
}

// prepareGroup reads every member of the group from GitHub, as a pull
// request job reads its pull request, and checks that each has a saved
// review in the clone's store, unless await accepts members without one.
//
// id may name a review unit instead (reviewgroups.Store.Reviewable): its
// open pull requests, and its merged ones with a saved review, are its
// members, and one with fewer than two is no unit
// (reviewgroups.ErrOnePullRequest).
func (l *Local) prepareGroup(ctx context.Context, c repos.Clone, reader *github.RESTReader, repository github.Repository, id string, await bool) (groupInputs, error) {
	if l.Groups == nil {
		return groupInputs{}, ErrGroupsUnavailable
	}
	group, unit, err := l.Groups.Reviewable(ctx, id)
	if err != nil {
		return groupInputs{}, err
	}
	if group.Stack {
		return groupInputs{}, reviewgroups.ErrStackOverview
	}
	if !strings.EqualFold(group.Repository, c.Repository) {
		return groupInputs{}, errors.New("the clone is not of the group's repository")
	}
	versions, err := store.Open(c.CommonDir, "", false)
	if err != nil {
		return groupInputs{}, err
	}
	out := groupInputs{name: group.Name, unit: unit != nil}
	parts := make([]string, 0, len(group.Members))
	var done []string
	var missing []int
	for _, number := range group.Members {
		pr, err := readPull(ctx, reader, repository, number)
		if err != nil {
			return groupInputs{}, fmt.Errorf("pull request #%d: %w", number, err)
		}
		// A group's combined review is of open pull requests only. A unit's
		// keeps those that merged, with their latest saved review, and
		// leaves out those that closed unmerged.
		merged := pr.Closed && pr.Merged && unit != nil
		if pr.Closed && !merged && unit != nil {
			continue
		}
		if pr.Closed && !merged {
			return groupInputs{}, fmt.Errorf("pull request #%d: open pull request evidence required", number)
		}
		latest, err := versions.Latest(ctx, store.Key{Repository: c.Repository, Number: number})
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return groupInputs{}, err
		}
		if merged {
			// Nothing reviews it any more: without a saved review it has
			// nothing to add, and with one it is never waited for.
			if err != nil {
				continue
			}
			done = append(done, strconv.Itoa(number)+":"+reviewgroups.StateMerged)
		} else {
			if unit != nil && reviewgroups.ApprovedAt(l.Reviews, c.Repository, number, pr.Head) {
				done = append(done, strconv.Itoa(number)+":"+reviewgroups.StatusApproved)
			}
			switch {
			case err != nil:
				missing = append(missing, number)
				out.awaiting = append(out.awaiting, number)
			case latest.Metadata.Head != pr.Head:
				out.awaiting = append(out.awaiting, number)
			}
		}
		if len(parts) == 0 {
			out.Head = pr.Head
		}
		out.Untrusted = out.Untrusted || pr.Untrusted
		out.Draft = out.Draft || pr.Draft
		parts = append(parts, strconv.Itoa(number)+"@"+pr.Head)
	}
	if unit != nil && len(parts) < reviewgroups.MinMembers {
		return groupInputs{}, reviewgroups.ErrOnePullRequest
	}
	if len(parts) > generate.MaxGroupMembers {
		return groupInputs{}, fmt.Errorf("%w: at most %d, not %d", reviewgroups.ErrTooManyPullRequests, generate.MaxGroupMembers, len(parts))
	}
	if len(missing) > 0 && !await {
		return groupInputs{}, &MembersNeedReviewsError{Numbers: missing}
	}
	if !await {
		out.awaiting = nil
	}
	out.members, out.done = strings.Join(parts, ","), strings.Join(done, ",")
	if unit != nil {
		out.commits = strings.Join(unit.Commits(), ",")
	}
	return out, nil
}

// groupMembers parses Prepared.Members.
func groupMembers(encoded string) ([]generate.GroupMember, error) {
	var members []generate.GroupMember
	for part := range strings.SplitSeq(encoded, ",") {
		number, head, ok := strings.Cut(part, "@")
		n, err := strconv.Atoi(number)
		if !ok || err != nil || n <= 0 || head == "" {
			return nil, errors.New("invalid group members")
		}
		members = append(members, generate.GroupMember{Number: n, Head: head})
	}
	return members, nil
}

// groupRequest completes a group job's generation options: the members with
// their saved review versions, members.json and the sections to reuse from
// those reviews, and for a unit its kind, intent and what its sources read,
// with the commits without a pull request it was prepared with read from
// clone. It returns the commits whose evidence the prompt holds, which the
// version records as reviewed.
func (l *Local) groupRequest(ctx context.Context, p Prepared, versions *store.Store, clone assemble.CommitReader) (*generate.Group, []string, error) {
	if l.Groups == nil {
		return nil, nil, ErrGroupsUnavailable
	}
	group, unit, err := l.Groups.Reviewable(ctx, p.Group)
	if err != nil {
		return nil, nil, err
	}
	members, err := groupMembers(p.Members)
	if err != nil {
		return nil, nil, err
	}
	// The members that are done work, and why (Prepared.Done).
	done := map[int]string{}
	if p.Done != "" {
		for part := range strings.SplitSeq(p.Done, ",") {
			number, status, _ := strings.Cut(part, ":")
			if n, err := strconv.Atoi(number); err == nil {
				done[n] = status
			}
		}
	}
	reviews := make([]reviewgroups.MemberReview, 0, len(members))
	var missing []int
	for i, member := range members {
		members[i].Done = done[member.Number]
		latest, err := versions.Latest(ctx, store.Key{Repository: p.Repository, Number: member.Number})
		if errors.Is(err, store.ErrNotFound) {
			missing = append(missing, member.Number)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		members[i].ReviewVersion, members[i].SavedIndex = latest.Metadata.Version, reviewgroups.SavedIndex(latest.Document)
		reviews = append(reviews, reviewgroups.MemberReview{Number: member.Number, Head: member.Head, Version: latest.Metadata.Version, Document: latest.Document, Status: done[member.Number]})
	}
	if len(missing) > 0 {
		return nil, nil, &MembersNeedReviewsError{Numbers: missing}
	}
	file, err := reviewgroups.MembersFile(reviews)
	if err != nil {
		return nil, nil, err
	}
	sections, err := reviewgroups.MemberSections(reviews)
	if err != nil {
		return nil, nil, err
	}
	out := &generate.Group{Name: group.Name, Members: members, MemberReviews: file, MemberSections: sections}
	var commits []string
	if p.Commits != "" {
		commits = strings.Split(p.Commits, ",")
	}
	if unit != nil {
		out.About = unit.About()
		if out.Evidence, commits, err = l.unitEvidence(ctx, *unit, commits, clone); err != nil {
			return nil, nil, err
		}
		out.Commits = len(commits)
	}
	return out, commits, nil
}

// unitEvidence is what the unit sources read about a unit's members, apart
// from its pull requests, which the review assembles itself, then what the
// commits without a pull request (only those the job was prepared with) read
// from clone, each within its share of what is left, and the commits it
// holds: none when the other sources left no room. A source that fails is
// left out; only cancellation fails.
func (l *Local) unitEvidence(ctx context.Context, unit reviewgroups.Unit, commits []string, clone assemble.CommitReader) (string, []string, error) {
	var evidence []reviewgroups.Evidence
	gather := func(source reviewgroups.Source, unit reviewgroups.Unit) error {
		gathered, err := source.Gather(ctx, unit)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if l.Log != nil {
				l.Log.Warn("a unit source failed; its evidence is left out", "source", source.Name(), "unit", unit.ID, "error", err)
			}
			return nil
		}
		for _, e := range gathered.Evidence {
			if e.Member.Type != reviewgroups.MemberPullRequest {
				evidence = append(evidence, e)
			}
		}
		return nil
	}
	for _, source := range l.UnitSources {
		if err := gather(source, unit); err != nil {
			return "", nil, err
		}
	}
	text := reviewgroups.EvidenceText(evidence)
	var read []string
	share := 0
	if len(commits) > 0 {
		share = (reviewgroups.MaxUnitEvidence - len(text)) / len(commits)
	}
	// Each commit within its share of what the other sources left; none
	// when they left nothing.
	if share > 0 {
		only := unit
		only.Members = nil
		for _, sha := range commits {
			only.Members = append(only.Members, reviewgroups.Member{Ref: reviewgroups.Ref{Type: reviewgroups.MemberCommit, ID: sha}})
		}
		others := len(evidence)
		if err := gather(assemble.CommitSource{Git: clone, Limit: share}, only); err != nil {
			return "", nil, err
		}
		text += reviewgroups.EvidenceText(evidence[others:])
		for _, e := range evidence[others:] {
			if e.Member.Type == reviewgroups.MemberCommit && slices.Contains(commits, e.Member.ID) && !slices.Contains(read, e.Member.ID) {
				read = append(read, e.Member.ID)
			}
		}
	}
	return text, read, nil
}
