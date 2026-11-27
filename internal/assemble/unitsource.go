package assemble

import (
	"context"
	"errors"
	"fmt"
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

// Bounds on the parts of a pull request's evidence, so the diff, which comes
// last, keeps most of MaxEvidenceText.
const (
	maxEvidenceDescription = 8 << 10
	maxEvidenceComment     = 1 << 10
	maxEvidenceComments    = 20
	maxEvidenceChecks      = 40
	maxEvidenceReview      = 8 << 10
)

// SavedReviews reads a pull request's latest saved review; *store.Store is
// one.
type SavedReviews interface {
	Latest(ctx context.Context, k store.Key) (store.Version, error)
}

// PullRequestSource is the review unit source for pull requests, in the
// clone the Assembler reads, of Repository. For each pull request member it
// assembles the pull request as review facts are (no checkout, no images, no
// sessions: the session source reads those) and reads its saved review.
// It adds no members.
type PullRequestSource struct {
	Assembler  *Assembler
	Repository github.Repository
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
	got := reviewgroups.Gathered{}
	for _, m := range unit.Members {
		number, err := strconv.Atoi(m.ID)
		if m.Type != reviewgroups.MemberPullRequest || err != nil {
			continue
		}
		var assembled *bundle.Bundle
		result, err := assembler.Assemble(ctx, Request{Repository: s.Repository, Number: number, Limits: limits, Facts: true})
		switch {
		case ctx.Err() != nil:
			return reviewgroups.Gathered{}, ctx.Err()
		case err != nil:
			assembler.warn("pull request #%d left out of the unit's evidence: %v", number, err)
		default:
			assembled = &result.Bundle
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
// checks, comments, saved review in brief and diff, in that order, so a cut
// to MaxEvidenceText takes the diff's patches first.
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
		fmt.Fprintf(&text, "\n## Description\n\n%s\n", reviewgroups.Clip(strings.TrimSpace(pr.Body), maxEvidenceDescription))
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
				fmt.Fprintf(&text, "- %s: %s%s\n", check.Name, result, required)
			}
		} else {
			out.Missing = append(out.Missing, PartChecks)
		}
		if b.Sources[github.SourceComments] && b.Sources[github.SourceReviews] {
			text.WriteString("\n## Comments\n\n")
			// The latest comments, oldest of them first.
			items := b.Conversation[max(len(b.Conversation)-maxEvidenceComments, 0):]
			for _, item := range items {
				kind := item.Kind
				if item.State != "" {
					kind += " " + item.State
				}
				if item.Path != "" {
					kind += " on " + item.Path
				}
				fmt.Fprintf(&text, "- %s (%s): %s\n", item.AuthorLogin, kind, reviewgroups.Clip(strings.TrimSpace(item.Body), maxEvidenceComment))
			}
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
	if b != nil {
		additions, deletions := 0, 0
		for _, hunk := range b.Diff {
			additions, deletions = additions+hunk.Additions, deletions+hunk.Deletions
		}
		fmt.Fprintf(&text, "\n## Diff (+%d -%d)\n\n", additions, deletions)
		file := ""
		for _, hunk := range b.Diff {
			if hunk.Path != file {
				file = hunk.Path
				fmt.Fprintf(&text, "- %s (%s, %s)\n", hunk.Path, hunk.Change, hunk.Role)
			}
		}
		for _, hunk := range b.Diff {
			if text.Len() > reviewgroups.MaxEvidenceText {
				break
			}
			if hunk.Patch != "" {
				fmt.Fprintf(&text, "\n%s\n%s\n", hunk.Path, hunk.Patch)
			}
		}
	}
	out.Text = reviewgroups.Clip(text.String(), reviewgroups.MaxEvidenceText)
	return out
}
