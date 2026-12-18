package assemble

import (
	"context"
	"fmt"
	"strings"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// The parts of a commit's evidence, as Evidence.Missing names them.
const (
	PartMessage = "message"
	PartDiff    = "diff"
)

// CommitReader reads one commit's message, files and patches from the clone
// without fetching; *gitlocal.Repo is one.
type CommitReader interface {
	CommitChanges(ctx context.Context, oid string) (gitlocal.CommitChanges, error)
	CommitFilePatch(ctx context.Context, oid, parent string, maxBytes int64, paths ...string) ([]byte, error)
}

// CommitSource is the review unit source for commits without a pull request,
// in the clone Git reads: for each commit member, its message (quoted), its
// files with their line counts and as many of its patches as fit
// reviewgroups.MaxEvidenceText. It adds no members.
type CommitSource struct {
	Git CommitReader
	// Limit bounds each commit's evidence as reviewgroups.EvidenceText
	// writes it, heading included, so its share of a unit's evidence holds
	// it whole; zero is reviewgroups.MaxEvidenceText.
	Limit int
}

// Name is the source's name.
func (CommitSource) Name() string { return "commit" }

// Gather reads every commit member of the unit. A commit the clone does not
// hold lists its message and diff as missing; only cancellation fails.
func (s CommitSource) Gather(ctx context.Context, unit reviewgroups.Unit) (reviewgroups.Gathered, error) {
	got := reviewgroups.Gathered{}
	for _, sha := range unit.Commits() {
		e := reviewgroups.Evidence{Member: reviewgroups.Ref{Type: reviewgroups.MemberCommit, ID: sha}, Title: shortSHA(sha)}
		c, err := s.Git.CommitChanges(ctx, sha)
		if ctx.Err() != nil {
			return reviewgroups.Gathered{}, ctx.Err()
		}
		if err != nil {
			e.Missing = []string{PartMessage, PartDiff}
			got.Evidence = append(got.Evidence, e)
			continue
		}
		subject, _, _ := strings.Cut(c.Message, "\n")
		e.Title = subject
		// What EvidenceText writes around the text: its heading, quoted
		// title and blank lines.
		limit := reviewgroups.MaxEvidenceText
		if s.Limit > 0 {
			limit = min(limit, s.Limit-len(reviewgroups.EvidenceText([]reviewgroups.Evidence{{Member: e.Member, Title: e.Title}})))
		}
		var text strings.Builder
		fmt.Fprintf(&text, "Commit %s on the default branch, in no pull request.\n\n## Message\n\n%s", shortSHA(sha), reviewgroups.Quote(reviewgroups.Clip(c.Message, max(limit/4, 0))))
		if !commitDiff(ctx, &text, s.Git, c, limit) {
			e.Missing = append(e.Missing, PartDiff)
		}
		e.Text = reviewgroups.Clip(text.String(), max(limit, 0))
		got.Evidence = append(got.Evidence, e)
	}
	return got, nil
}

// commitDiff writes the commit's totals, its file list and as many file
// patches as fit limit. It reports false when the file list itself does not
// fit.
func commitDiff(ctx context.Context, text *strings.Builder, git CommitReader, c gitlocal.CommitChanges, limit int) bool {
	const room = 64
	var additions, deletions int64
	var files []string
	for _, f := range c.Files {
		line := fmt.Sprintf("- %s (%s", changedPath(f), f.Status)
		if f.Additions != nil && f.Deletions != nil {
			additions, deletions = additions+*f.Additions, deletions+*f.Deletions
			line += fmt.Sprintf(", +%d -%d", *f.Additions, *f.Deletions)
		}
		files = append(files, line+")\n")
	}
	fmt.Fprintf(text, "\n## Diff (+%d -%d, %d files)\n\n", additions, deletions, len(files))
	for i, file := range files {
		if text.Len()+len(file) > limit-room {
			fmt.Fprintf(text, "- and %d more files\n", len(files)-i)
			return false
		}
		text.WriteString(file)
	}
	for i, f := range c.Files {
		paths := []string{changedPath(f)}
		if f.OldPath != "" && f.NewPath != "" && f.OldPath != f.NewPath {
			paths = append(paths, f.OldPath)
		}
		left := int64(limit - room - text.Len())
		patch, err := git.CommitFilePatch(ctx, c.OID, c.Parent, max(left, 1), paths...)
		if err != nil || int64(len(patch))+1 > left {
			fmt.Fprintf(text, "\nPatches of %d of %d files left out.\n", len(c.Files)-i, len(c.Files))
			break
		}
		text.WriteString("\n" + string(patch))
	}
	return true
}

// changedPath is a file's path: its new one, or its old one when it was deleted.
func changedPath(f bundle.FileChange) string {
	if f.NewPath != "" {
		return f.NewPath
	}
	return f.OldPath
}
