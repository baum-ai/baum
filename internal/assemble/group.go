package assemble

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/baum-ai/baum/bundle"
)

// GroupMember is one member of a review group, assembled on its own.
type GroupMember struct {
	Number int
	Result Result
	// Done, for a unit's member that is done work, read as context and not
	// reviewed again, says why: "merged", or "approved" by the reader at
	// its head. Empty for a member to review.
	Done string
}

// GroupResult is the merged bundle of a review group.
type GroupResult struct {
	Result
	// HunkMembers names, for each hunk of the merged diff, the members whose
	// own diff holds it, in member order: a change two members both make is
	// one hunk of both.
	HunkMembers map[string][]int
}

// GroupText is the text of a merged bundle besides its members': the name
// that titles it and, for a review unit, what opens and ends its body.
type GroupText struct {
	Name string
	// About, when set, opens the body: a review unit's kind and intent, its
	// untrusted parts quoted.
	About string
	// Evidence, when set, ends the body: what the unit's sources read about
	// its other members, quoted.
	Evidence string
	// Commits counts a unit's commits without a pull request, whose
	// evidence is in Evidence.
	Commits int
	// MaxImages bounds the members' images the merged bundle keeps, first
	// members first, as Limits.MaxImages bounds one pull request's; zero
	// keeps none. Video clips are bounded by bundle.MaxVideos.
	MaxImages int
}

// doneText is what the body says of a member that is done work, by
// GroupMember.Done.
var doneText = map[string]string{
	"merged":   "Done: merged. Context for the work to review, not work to review.",
	"approved": "Done: approved by the reader at this head. Context for the work to review, not work to review.",
}

// maxGroupMemberBody bounds each member's description in the group's body,
// so one long description cannot crowd out the others.
const maxGroupMemberBody = 4096

// MergeGroup merges the members' bundles, each assembled, redacted and fitted
// on its own, into the bundle of the group's combined review:
//
//   - the pull request header is the first member's (its number, branches and
//     SHAs), titled with the group's name, with a body listing every member
//     and its description, after a unit's About and before its Evidence,
//     and every member's commits;
//   - the diff holds every member's hunks in member order, a hunk ID the
//     earlier member already holds listed once;
//   - checks, conversation, threads, sessions and references are the union,
//     each identifier once;
//   - attachments, the members' description and session images, are the
//     union in member order, each ID once, within text.MaxImages images
//     and bundle.MaxVideos clips; each member's archive holds its own;
//   - FileComparisons holds one comparison per member, from its merge base,
//     with its file changes before deduplication;
//   - previous is the group's latest version, without its sections' pull
//     requests, which the host names again from their hunks.
//
// The merged bundle is fitted to caps again and digested: the members and a
// unit's text share one budget. The text is redacted like any other; the
// members' text already is.
func MergeGroup(ctx context.Context, text GroupText, members []GroupMember, previous *bundle.PreviousVersion, caps bundle.Caps, redactor *bundle.Redactor) (GroupResult, error) {
	if len(members) == 0 {
		return GroupResult{}, errors.New("a review group needs a member")
	}
	if redactor == nil {
		var err error
		if redactor, err = bundle.NewRedactor(); err != nil {
			return GroupResult{}, err
		}
	}
	title, masked, err := redactor.RedactString(ctx, strings.TrimSpace(text.Name))
	if err != nil {
		return GroupResult{}, err
	}
	about, aboutMasked, err := redactor.RedactString(ctx, strings.TrimSpace(text.About))
	if err != nil {
		return GroupResult{}, err
	}
	evidence, evidenceMasked, err := redactor.RedactString(ctx, strings.TrimSpace(text.Evidence))
	if err != nil {
		return GroupResult{}, err
	}
	masked += aboutMasked + evidenceMasked
	first := members[0].Result
	b := bundle.Bundle{
		Repository: first.Bundle.Repository, PullRequest: first.Bundle.PullRequest,
		Diff: []bundle.Hunk{}, Checks: []bundle.Check{}, Conversation: []bundle.ConversationItem{},
		Threads: []bundle.Thread{}, Sessions: []bundle.Session{}, References: []bundle.Reference{},
		Sources: bundle.Sources{}, MaskedSpanCount: masked,
	}
	b.PullRequest.Title = title
	b.PullRequest.State = "open"
	b.PullRequest.Commits = []bundle.Commit{}
	b.PullRequest.RequestedReviewers = []string{}
	if config := first.Bundle.ReviewConfig; config != nil {
		copied := *config
		b.ReviewConfig = &copied
	}
	var body strings.Builder
	if about == "" {
		fmt.Fprintf(&body, "A review group of %d pull requests of %s, reviewed together:\n", len(members), b.Repository)
	} else {
		commits := ""
		if text.Commits > 0 {
			commits = fmt.Sprintf(" and %d commits without a pull request (in the evidence below)", text.Commits)
		}
		done := ""
		if n := len(slices.DeleteFunc(slices.Clone(members), func(m GroupMember) bool { return doneText[m.Done] == "" })); n > 0 {
			done = fmt.Sprintf(" %d of the pull requests are done work, read as context: what is left to review is the rest.", n)
		}
		fmt.Fprintf(&body, "A review unit of %d pull requests%s of %s, reviewed together.%s\n\n%s\n\n# Members\n", len(members), commits, b.Repository, done, about)
	}
	hunkMembers := map[string][]int{}
	seen := map[string]bool{}
	// kept is where each kept attachment is in b.Attachments; dropped are
	// the images and clips left out for the limits, each ID once.
	images, clips, droppedClips := 0, 0, 0
	kept, dropped := map[string]int{}, map[string]bool{}
	for _, member := range members {
		mb := member.Result.Bundle
		pr := mb.PullRequest
		fmt.Fprintf(&body, "\n## #%d: %s\n\nBranch `%s` into `%s`, head %s.\n", member.Number, pr.Title, pr.HeadRef, pr.BaseRef, shortSHA(member.Result.Head))
		if said := doneText[member.Done]; said != "" {
			body.WriteString(said + "\n")
		}
		if description := strings.TrimSpace(pr.Body); description != "" {
			if len(description) > maxGroupMemberBody {
				description = strings.ToValidUTF8(description[:maxGroupMemberBody], "") + "…"
			}
			body.WriteString("\n" + description + "\n")
		}
		for _, commit := range pr.Commits {
			if !seen["commit:"+commit.SHA] {
				seen["commit:"+commit.SHA] = true
				b.PullRequest.Commits = append(b.PullRequest.Commits, commit)
			}
		}
		for _, login := range pr.RequestedReviewers {
			if !slices.Contains(b.PullRequest.RequestedReviewers, login) {
				b.PullRequest.RequestedReviewers = append(b.PullRequest.RequestedReviewers, login)
			}
		}
		comparison := bundle.FileComparison{BaseRevision: member.Result.MergeBase, Changes: []bundle.ComparedFile{}}
		if comparison.BaseRevision == "" {
			comparison.BaseRevision = member.Result.Base
		}
		files := map[bundle.ComparedFile]bool{}
		for _, hunk := range mb.Diff {
			file := bundle.ComparedFile{Path: hunk.Path, OldPath: hunk.OldPath, Change: hunk.Change}
			if !files[file] {
				files[file] = true
				comparison.Changes = append(comparison.Changes, file)
			}
			if !slices.Contains(hunkMembers[hunk.ID], member.Number) {
				hunkMembers[hunk.ID] = append(hunkMembers[hunk.ID], member.Number)
			}
			if !seen["hunk:"+hunk.ID] {
				seen["hunk:"+hunk.ID] = true
				b.Diff = append(b.Diff, hunk)
			}
		}
		b.FileComparisons = append(b.FileComparisons, comparison)
		for _, check := range mb.Checks {
			if !seen["check:"+check.ID] {
				seen["check:"+check.ID] = true
				b.Checks = append(b.Checks, check)
			}
		}
		for _, item := range mb.Conversation {
			if !seen["conversation:"+item.ID] {
				seen["conversation:"+item.ID] = true
				b.Conversation = append(b.Conversation, item)
			}
		}
		for _, thread := range mb.Threads {
			if !seen["thread:"+thread.ID] {
				seen["thread:"+thread.ID] = true
				b.Threads = append(b.Threads, thread)
			}
		}
		for _, session := range mb.Sessions {
			if !seen["session:"+session.RootSessionID] {
				seen["session:"+session.RootSessionID] = true
				b.Sessions = append(b.Sessions, session)
			}
		}
		for _, reference := range mb.References {
			key := "reference:" + reference.Kind + "\x00" + reference.Value + "\x00" + reference.Source
			if !seen[key] {
				seen[key] = true
				b.References = append(b.References, reference)
			}
		}
		for _, item := range mb.Context {
			if key := "context:" + item.Source + "\x00" + item.Key; !seen[key] {
				seen[key] = true
				b.Context = append(b.Context, item)
			}
		}
		for _, attachment := range mb.Attachments {
			// An image two members carry is kept once, with the sessions
			// it came from in either, so pruning a left-out session keeps
			// it while another stays.
			if at, ok := kept[attachment.ID]; ok {
				k := &b.Attachments[at]
				for _, origin := range attachment.Origins {
					if !slices.Contains(k.Origins, origin) {
						k.Origins = append(k.Origins, origin)
					}
				}
				if k.SourceURL == "" {
					k.SourceURL = attachment.SourceURL
				}
				continue
			}
			count, limit := &images, text.MaxImages
			if bundle.IsVideo(attachment.ContentType) {
				count, limit = &clips, bundle.MaxVideos
			}
			if *count >= limit {
				if !dropped[attachment.ID] && bundle.IsVideo(attachment.ContentType) {
					droppedClips++
				}
				dropped[attachment.ID] = true
				continue
			}
			*count++
			kept[attachment.ID] = len(b.Attachments)
			b.Attachments = append(b.Attachments, attachment)
		}
		for _, note := range mb.Truncated {
			if !slices.Contains(b.Truncated, note) {
				b.Truncated = append(b.Truncated, note)
			}
		}
		for source, present := range mb.Sources {
			b.Sources[source] = b.Sources[source] || present
		}
		if mb.ReviewConfig != nil && mb.ReviewConfig.ChangedInPullRequest && b.ReviewConfig != nil {
			b.ReviewConfig.ChangedInPullRequest = true
		}
		b.MaskedSpanCount += mb.MaskedSpanCount
	}
	if evidence != "" {
		body.WriteString("\n# Evidence about the unit's other members\n\n" + evidence + "\n")
	}
	b.PullRequest.Body = body.String()
	bundle.SortConversation(b.Conversation)
	if len(dropped) > 0 {
		if n := len(dropped) - droppedClips; n > 0 {
			b.Truncated = append(b.Truncated, fmt.Sprintf("%d image(s) of the members left out for the image limit", n))
		}
		if droppedClips > 0 {
			b.Truncated = append(b.Truncated, fmt.Sprintf("%d clip(s) of the members left out for the clip limit", droppedClips))
		}
	}
	b.Sources["diff"] = len(b.Diff) > 0
	numbers := make([]int, len(members))
	for i, member := range members {
		numbers[i] = member.Number
	}
	// A previous section matches a hunk by its ID before Fit, or by the
	// collapsed ID Fit may give a file's hunks, as the previous version's own
	// bundle may have. Sections of gone hunks are left out before Fit, so
	// they never take room from this version's evidence.
	current, byPath := map[string]bool{}, map[string][]bundle.Hunk{}
	for _, hunk := range b.Diff {
		current[hunk.ID] = true
		byPath[hunk.Path] = append(byPath[hunk.Path], hunk)
	}
	for path, hunks := range byPath {
		current[bundle.CollapsedHunkID(path, hunks)] = true
	}
	if b.Previous, err = groupPrevious(previous, current); err != nil {
		return GroupResult{}, fmt.Errorf("previous group review: %w", err)
	}
	b.Sources["previous_version"] = b.Previous != nil
	// Fit may collapse a file's hunks to one entry: it belongs to every
	// member that held one of the file's hunks.
	pathMembers, pathIDs := map[string][]int{}, map[string][]string{}
	for _, hunk := range b.Diff {
		pathIDs[hunk.Path] = append(pathIDs[hunk.Path], hunk.ID)
		for _, number := range hunkMembers[hunk.ID] {
			if !slices.Contains(pathMembers[hunk.Path], number) {
				pathMembers[hunk.Path] = append(pathMembers[hunk.Path], number)
			}
		}
	}
	if err := bundle.Fit(&b, caps); err != nil {
		return GroupResult{}, err
	}
	// A session image whose session Fit left out goes with it.
	pruneImageOrigins(&b)
	fittedIDs := map[string][]string{}
	for _, hunk := range b.Diff {
		fittedIDs[hunk.Path] = append(fittedIDs[hunk.Path], hunk.ID)
		current[hunk.ID] = true
	}
	if b.Previous != nil {
		b.Previous.Sections = slices.DeleteFunc(b.Previous.Sections, func(section bundle.PreviousSection) bool {
			return !slices.ContainsFunc(section.HunkContentHashes, func(id string) bool { return current[id] })
		})
	}
	for _, hunk := range b.Diff {
		if !slices.Equal(fittedIDs[hunk.Path], pathIDs[hunk.Path]) {
			hunkMembers[hunk.ID] = slices.SortedFunc(slices.Values(pathMembers[hunk.Path]), func(a, b int) int {
				return slices.Index(numbers, a) - slices.Index(numbers, b)
			})
		}
	}
	if err := bundle.SetDigest(&b); err != nil {
		return GroupResult{}, err
	}
	encoded, err := json.Marshal(b)
	if err != nil {
		return GroupResult{}, fmt.Errorf("encoding bundle: %w", err)
	}
	return GroupResult{
		Result:      Result{Bundle: b, JSON: append(encoded, '\n'), Head: first.Head, Base: first.Base, MergeBase: first.MergeBase},
		HunkMembers: hunkMembers,
	}, nil
}

// groupPrevious carries the group's latest version into the next one without
// its sections' pull requests: the stages validate sections without the
// document's stack, and the host names a section's members again from its
// hunks. A section none of whose hunks is current any more is left out: a
// unit's members come and go, so it would stay as an obsolete section, its
// details and risks copied, in every later version.
func groupPrevious(previous *bundle.PreviousVersion, current map[string]bool) (*bundle.PreviousVersion, error) {
	if previous == nil {
		return nil, nil
	}
	carried := *previous
	carried.Sections = slices.DeleteFunc(slices.Clone(previous.Sections), func(section bundle.PreviousSection) bool {
		return !slices.ContainsFunc(section.HunkContentHashes, func(id string) bool { return current[id] })
	})
	for index, section := range carried.Sections {
		if len(section.Content) == 0 {
			continue
		}
		var content map[string]json.RawMessage
		if err := json.Unmarshal(section.Content, &content); err != nil {
			return nil, err
		}
		if _, ok := content["pull_requests"]; !ok {
			continue
		}
		delete(content, "pull_requests")
		encoded, err := json.Marshal(content)
		if err != nil {
			return nil, err
		}
		carried.Sections[index].Content = encoded
	}
	return &carried, nil
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
