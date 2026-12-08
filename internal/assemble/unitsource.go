package assemble

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/store"
)

// The parts of a pull request's evidence, as Evidence.Missing names them.
const (
	PartDiff        = "diff"
	PartDescription = "description"
	PartChecks      = "checks"
	PartComments    = "comments"
	PartSavedReview = "saved_review"
)

// Bounds on the parts of a pull request's evidence before its diff, so
// together they stay well under MaxEvidenceText and the diff's file list
// always fits.
const (
	maxEvidenceDescription = 6 << 10
	maxEvidenceComments    = 8 << 10
	maxEvidenceComment     = 1 << 10
	maxEvidenceChecks      = 40
	maxEvidenceReview      = 6 << 10
)

// SavedReviews reads a pull request's latest saved review; *store.Store is
// one.
type SavedReviews interface {
	Latest(ctx context.Context, k store.Key) (store.Version, error)
}

// PullRequestSource is the review unit source for pull requests, in the
// clone the Assembler reads. For each pull request member of a unit it
// assembles the pull request of the unit's repository as review facts are
// (no checkout, no images, no sessions: the session source reads those) and
// reads its saved review. It adds no members.
type PullRequestSource struct {
	Assembler *Assembler
	// Reviews reads saved reviews; nil reads none, so each is missing.
	Reviews SavedReviews
	// Limits bound the assembly; zero is DefaultLimits.
	Limits Limits
}

// Name is the source's name.
func (PullRequestSource) Name() string { return "pull_request" }

// Gather reads every pull request member of the unit. A pull request that
// cannot be assembled (not found, commits missing, GitHub unavailable) has
// its diff, description, checks and comments listed as missing, and one
// without a saved review its saved review; only cancellation fails.
func (s PullRequestSource) Gather(ctx context.Context, unit reviewgroups.Unit) (reviewgroups.Gathered, error) {
	limits := s.Limits
	if limits == (Limits{}) {
		limits = DefaultLimits()
	}
	assembler := *s.Assembler
	assembler.Sessions, assembler.Images = nil, nil
	repository, repositoryErr := github.ParseRepository(unit.Repository)
	if repositoryErr != nil {
		assembler.warn("pull requests of unit %s left out of its evidence: repository %q: %v", unit.ID, unit.Repository, repositoryErr)
	}
	got := reviewgroups.Gathered{}
	for _, m := range unit.Members {
		number, err := strconv.Atoi(m.ID)
		if m.Type != reviewgroups.MemberPullRequest || err != nil {
			continue
		}
		var assembled *bundle.Bundle
		if repositoryErr == nil {
			result, err := assembler.Assemble(ctx, Request{Repository: repository, Number: number, Limits: limits, Facts: true})
			switch {
			case ctx.Err() != nil:
				return reviewgroups.Gathered{}, ctx.Err()
			case err != nil:
				assembler.warn("pull request #%d left out of the unit's evidence: %v", number, err)
			default:
				assembled = &result.Bundle
			}
		}
		var review *store.Version
		if s.Reviews != nil {
			v, err := s.Reviews.Latest(ctx, store.Key{Repository: unit.Repository, Number: number})
			switch {
			case ctx.Err() != nil:
				return reviewgroups.Gathered{}, ctx.Err()
			case err == nil:
				review = &v
			case !errors.Is(err, store.ErrNotFound):
				assembler.warn("saved review of #%d left out of the unit's evidence: %v", number, err)
			}
		}
		got.Evidence = append(got.Evidence, PullRequestEvidence(number, assembled, review))
	}
	return got, nil
}

// PullRequestEvidence is the evidence of pull request number from its
// assembled, redacted bundle (nil when it could not be assembled) and its
// latest saved review (nil when it has none): its header, description,
// checks, comments, saved review in brief and diff, in that order. The
// description and comments are quoted (reviewgroups.Quote). The diff's file
// list is kept whole when it fits, and only as many patches as fit follow
// it; a file list that does not fit lists the diff as missing.
func PullRequestEvidence(number int, b *bundle.Bundle, review *store.Version) reviewgroups.Evidence {
	out := reviewgroups.Evidence{Member: reviewgroups.PullRequestRef(number), Title: "#" + strconv.Itoa(number)}
	var text strings.Builder
	if b == nil {
		out.Missing = []string{PartDiff, PartDescription, PartChecks, PartComments}
	} else {
		pr := b.PullRequest
		out.Title = pr.Title
		state := pr.State
		if pr.Draft {
			state += ", draft"
		}
		fmt.Fprintf(&text, "State: %s\nBranch `%s` into `%s`, head %s\nAuthor: %s\n", state, pr.HeadRef, pr.BaseRef, shortSHA(pr.HeadSHA), pr.AuthorLogin)
		fmt.Fprintf(&text, "\n## Description\n\n%s", reviewgroups.Quote(reviewgroups.Clip(strings.TrimSpace(pr.Body), maxEvidenceDescription)))
		if b.Sources[github.SourceChecks] {
			text.WriteString("\n## Checks\n\n")
			for i, check := range b.Checks {
				if i == maxEvidenceChecks {
					fmt.Fprintf(&text, "- and %d more\n", len(b.Checks)-i)
					break
				}
				result := check.Conclusion
				if result == "" {
					result = check.Status
				}
				required := ""
				if check.Required != nil && *check.Required {
					required = " (required)"
				}
				fmt.Fprintf(&text, "- %s%s:\n%s", result, required, reviewgroups.Quote(check.Name))
			}
		} else {
			out.Missing = append(out.Missing, PartChecks)
		}
		if b.Sources[github.SourceComments] && b.Sources[github.SourceReviews] {
			text.WriteString("\n## Comments\n\n" + comments(b.Conversation))
		} else {
			out.Missing = append(out.Missing, PartComments)
		}
	}
	if review == nil {
		out.Missing = append(out.Missing, PartSavedReview)
	} else {
		head := ""
		if b != nil {
			head = b.PullRequest.HeadSHA
		}
		brief, err := reviewgroups.MembersFile([]reviewgroups.MemberReview{{Number: number, Head: head, Version: review.Metadata.Version, Document: review.Document}})
		if err != nil {
			out.Missing = append(out.Missing, PartSavedReview)
		} else {
			fmt.Fprintf(&text, "\n## Saved review\n\n%s", reviewgroups.Clip(string(brief), maxEvidenceReview))
		}
	}
	if b != nil && !diff(&text, b.Diff) {
		out.Missing = append(out.Missing, PartDiff)
	}
	out.Text = reviewgroups.Clip(text.String(), reviewgroups.MaxEvidenceText)
	return out
}

// comments lists the conversation within maxEvidenceComments, each body
// quoted: people's comments before bots', the latest of each kept when not
// all fit, each kind in time order.
func comments(items []bundle.ConversationItem) string {
	people := slices.DeleteFunc(slices.Clone(items), func(item bundle.ConversationItem) bool { return item.Bot })
	bots := slices.DeleteFunc(slices.Clone(items), func(item bundle.ConversationItem) bool { return !item.Bot })
	var kept []string
	size, left := 0, 0
	for _, group := range [][]bundle.ConversationItem{people, bots} {
		var entries []string
		for i := len(group) - 1; i >= 0; i-- {
			item := group[i]
			kind := item.Kind
			if item.State != "" {
				kind += " " + item.State
			}
			if item.Bot {
				kind += ", bot"
			}
			body := reviewgroups.Clip(strings.TrimSpace(item.Body), maxEvidenceComment)
			if item.Path != "" {
				body = "On " + item.Path + ":\n" + body
			}
			entry := fmt.Sprintf("- %s (%s):\n%s", item.AuthorLogin, kind, reviewgroups.Quote(body))
			if size+len(entry) > maxEvidenceComments {
				left += i + 1
				break
			}
			size += len(entry)
			entries = append(entries, entry)
		}
		slices.Reverse(entries)
		kept = append(kept, entries...)
	}
	if left > 0 {
		kept = append(kept, fmt.Sprintf("- %d more comments left out for size\n", left))
	}
	return strings.Join(kept, "")
}

// diff writes the diff's totals, its file list and as many patches as fit
// MaxEvidenceText. It reports false when the file list itself does not fit.
func diff(text *strings.Builder, hunks []bundle.Hunk) bool {
	additions, deletions := 0, 0
	var files, paths []string
	size := 0
	for i, hunk := range hunks {
		additions, deletions = additions+hunk.Additions, deletions+hunk.Deletions
		if i == 0 || hunk.Path != hunks[i-1].Path {
			files = append(files, fmt.Sprintf("- %s (%s, %s)\n", hunk.Path, hunk.Change, hunk.Role))
			paths = append(paths, "- "+hunk.Path+"\n")
			size += len(files[len(files)-1])
		}
	}
	fmt.Fprintf(text, "\n## Diff (+%d -%d, %d files)\n\n", additions, deletions, len(files))
	// A line naming what was left out needs room of its own.
	const room = 64
	// Too long with each file's change and role: the paths alone may fit.
	if text.Len()+size > reviewgroups.MaxEvidenceText-room {
		files = paths
	}
	for i, file := range files {
		if text.Len()+len(file) > reviewgroups.MaxEvidenceText-room {
			fmt.Fprintf(text, "- and %d more files\n", len(files)-i)
			return false
		}
		text.WriteString(file)
	}
	for i, hunk := range hunks {
		if hunk.Patch == "" {
			continue
		}
		patch := fmt.Sprintf("\n%s\n%s\n", hunk.Path, hunk.Patch)
		if text.Len()+len(patch) > reviewgroups.MaxEvidenceText-room {
			fmt.Fprintf(text, "\nPatches of %d of %d hunks left out for size.\n", len(hunks)-i, len(hunks))
			break
		}
		text.WriteString(patch)
	}
	return true
}
