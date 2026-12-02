package generate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/assemble"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/review"
)

// Group asks Run for the review of several pull requests, a review group's
// or a review unit's, instead of one pull request's: Request names the
// repository and the limits, and its Number is ignored. It is written in
// stages with the unit prompts (prompt.UnitPrompts). See
// internal/reviewgroups.
type Group struct {
	// Name is the group's or the unit's name, the document's stack title.
	Name string
	// About and Evidence are a unit's text in the bundle (assemble.GroupText):
	// its kind and intent, and what its sources read about its other
	// members. Empty for a group.
	About, Evidence string
	// Commits counts a unit's commits without a pull request, read as
	// evidence.
	Commits int
	// Members are the group's pull requests in group order.
	Members []GroupMember
	// MemberReviews is written to the run directory as members.json, the
	// members' own reviews in brief for the model to read.
	MemberReviews []byte
	// MemberSections are the members' saved review sections, one version a
	// member, whose details the review reuses where it keeps a section's ID
	// and hunks (reviewgroups.MemberSections); their hunk anchors are moved
	// to where the hunks are in the merged diff first. Nil reuses none.
	MemberSections []*bundle.PreviousVersion
}

// GroupMember is one pull request of a group.
type GroupMember struct {
	Number int
	// Head, when not empty, is the head the run was confirmed for: a member
	// whose head moved fails the run before any model call.
	Head string
	// ReviewVersion is the member's saved review version the run reads,
	// recorded in the document's stack; at least 1.
	ReviewVersion int
	// Done, for a unit's member that is done work, says why: merged, or
	// approved by the reader (assemble.GroupMember.Done).
	Done string
}

// openHunks are the hunks of diff a group's members to review make, those of
// a member that is not done work (GroupMember.Done), in diff order: nil when
// no member is done, so every hunk follows the outline's own rules.
func openHunks(members []GroupMember, hunkMembers map[string][]int, diff []bundle.Hunk) []string {
	open := map[int]bool{}
	for _, m := range members {
		if m.Done == "" {
			open[m.Number] = true
		}
	}
	if len(open) == len(members) {
		return nil
	}
	out := []string{}
	for _, hunk := range diff {
		if slices.ContainsFunc(hunkMembers[hunk.ID], func(n int) bool { return open[n] }) {
			out = append(out, hunk.ID)
		}
	}
	return out
}

// MaxGroupMembers bounds a group; internal/reviewgroups enforces it on
// definitions, and its scopers cut units to it.
const MaxGroupMembers = reviewgroups.MaxUnitPullRequests

// assembleGroup assembles every member on its own, each into its own
// checkout archive, merges their bundles, unpacks each member's checkout at
// members/<number>/ in the run directory, writes members.json there, and
// returns the merged assembly with the decorator that fills the document's
// stack and its sections' members, and the members of each hunk.
func assembleGroup(ctx context.Context, o Options, archives, runDir string, fail func(Category, error) error, interrupted func(error) error) (assemble.Result, func([]byte) []byte, map[string][]int, error) {
	group := o.Group
	if len(group.Members) == 0 || len(group.Members) > MaxGroupMembers {
		return assemble.Result{}, nil, nil, fail(CategoryInput, fmt.Errorf("a review group has 1 to %d pull requests, not %d", MaxGroupMembers, len(group.Members)))
	}
	request := o.Request
	limits := request.Limits
	// The members share the checkout budget, so a group's checkouts take no
	// more room than one pull request's.
	share := limits
	share.Checkout.MaxTotalBytes /= int64(len(group.Members))
	share.Checkout.MaxTotalFiles /= len(group.Members)
	members := make([]assemble.GroupMember, 0, len(group.Members))
	paths := make([]string, 0, len(group.Members))
	for _, member := range group.Members {
		if member.Number <= 0 || member.ReviewVersion <= 0 {
			return assemble.Result{}, nil, nil, fail(CategoryInput, fmt.Errorf("pull request #%d of the group has no saved review", member.Number))
		}
		path := filepath.Join(archives, "member-"+strconv.Itoa(member.Number)+".tar.gz")
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return assemble.Result{}, nil, nil, err
		}
		assembled, err := o.Assembler.Assemble(ctx, assemble.Request{Repository: request.Repository, Number: member.Number, Limits: share, Checkout: file})
		closeErr := file.Close()
		if err != nil {
			err = interrupted(err)
			if CategoryOf(err) != "" {
				return assemble.Result{}, nil, nil, err
			}
			if errors.Is(err, github.ErrNotFound) {
				err = fmt.Errorf("pull request %s#%d was not found: it does not exist, or your token cannot see it: %w", request.Repository, member.Number, err)
			}
			return assemble.Result{}, nil, nil, fail(CategoryInput, fmt.Errorf("pull request #%d: %w", member.Number, err))
		}
		if closeErr != nil {
			return assemble.Result{}, nil, nil, closeErr
		}
		if member.Head != "" && assembled.Head != member.Head {
			return assemble.Result{}, nil, nil, fail(CategoryInput, fmt.Errorf("pull request #%d: %w; start it again", member.Number, ErrHeadChanged))
		}
		members = append(members, assemble.GroupMember{Number: member.Number, Result: assembled, Done: member.Done})
		paths = append(paths, path)
	}
	merged, err := assemble.MergeGroup(ctx, assemble.GroupText{Name: group.Name, About: group.About, Evidence: group.Evidence, Commits: group.Commits}, members, request.Previous, limits.Caps, o.Redactor)
	if err != nil {
		if err = interrupted(err); CategoryOf(err) != "" {
			return assemble.Result{}, nil, nil, err
		}
		return assemble.Result{}, nil, nil, fail(CategoryInput, err)
	}
	if err := review.FitPreviousHunkAnchors(&merged.Bundle); err != nil {
		return assemble.Result{}, nil, nil, fail(CategoryInput, fmt.Errorf("previous group review: %w", err))
	}
	for i, member := range group.Members {
		dir := filepath.Join(runDir, "members", strconv.Itoa(member.Number))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return assemble.Result{}, nil, nil, err
		}
		if err := bundle.UnpackCheckout(ctx, paths[i], dir, share.Checkout); err != nil {
			if err = interrupted(err); CategoryOf(err) != "" {
				return assemble.Result{}, nil, nil, err
			}
			return assemble.Result{}, nil, nil, fail(CategoryInput, fmt.Errorf("unpacking the checkout of #%d: %w", member.Number, err))
		}
	}
	reviews := group.MemberReviews
	if len(reviews) == 0 {
		reviews = []byte("[]\n")
	}
	if err := os.WriteFile(filepath.Join(runDir, "members.json"), reviews, 0o400); err != nil {
		return assemble.Result{}, nil, nil, err
	}
	stack := documentStack{Title: stackTitle(merged.Bundle.PullRequest.Title)}
	for i, member := range group.Members {
		stack.Members = append(stack.Members, stackMember{Number: member.Number, HeadSHA: members[i].Result.Head, ReviewVersion: member.ReviewVersion})
	}
	return merged.Result, groupDecorator(stack, merged.HunkMembers), merged.HunkMembers, nil
}

// stackTitle is a name as a stack title: on one line and cut to a title's
// length, or "Review unit" when nothing is left.
func stackTitle(name string) string {
	title := strings.Join(strings.FieldsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if runes := []rune(title); len(runes) > maxStackTitle {
		title = strings.TrimSpace(string(runes[:maxStackTitle]))
	}
	if title == "" {
		return "Review unit"
	}
	return title
}

// maxStackTitle is the schema's bound on a stack title.
const maxStackTitle = 80

type documentStack struct {
	Title   string        `json:"title"`
	Members []stackMember `json:"members"`
}

type stackMember struct {
	Number        int    `json:"number"`
	HeadSHA       string `json:"head_sha"`
	ReviewVersion int    `json:"review_version"`
}

// groupDecorator returns the decorator of a review of several pull
// requests, applied to every draft and to the document: it sets the
// document's stack and gives each section the members whose hunks it lists,
// in member order, replacing whatever the model wrote there; a section
// listing no member's hunk names none.
func groupDecorator(stack documentStack, hunkMembers map[string][]int) func([]byte) []byte {
	return func(document []byte) []byte {
		decoder := json.NewDecoder(bytes.NewReader(document))
		decoder.UseNumber()
		var doc map[string]any
		if decoder.Decode(&doc) != nil || doc == nil {
			return document
		}
		doc["stack"] = stack
		sections, _ := doc["sections"].([]any)
		for _, raw := range sections {
			section, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			covered := map[int]bool{}
			hunks, _ := section["hunks"].([]any)
			for _, hunk := range hunks {
				if id, ok := hunk.(string); ok {
					for _, number := range hunkMembers[id] {
						covered[number] = true
					}
				}
			}
			var numbers []int
			for _, member := range stack.Members {
				if covered[member.Number] {
					numbers = append(numbers, member.Number)
				}
			}
			if len(numbers) > 0 {
				section["pull_requests"] = numbers
			} else {
				delete(section, "pull_requests")
			}
		}
		encoded, err := json.Marshal(doc)
		if err != nil {
			return document
		}
		return encoded
	}
}

// withMemberSections is the version whose section details a review of several
// pull requests reuses: the members' sections (matched by the paths and the
// members of diff's hunks, hunkMembers), their line anchors moved to
// where their hunks are in diff (review.FitPreviousHunkAnchors, with each
// member's own hunk ranges), and, when it has one, the review's own previous
// version, whose sections win an ID both hold.
func withMemberSections(previous *bundle.PreviousVersion, members []*bundle.PreviousVersion, diff []bundle.Hunk, hunkMembers map[string][]int) (*bundle.PreviousVersion, error) {
	reuse := &bundle.PreviousVersion{}
	if previous != nil {
		copied := *previous
		reuse = &copied
	}
	var sections []bundle.PreviousSection
	for _, member := range members {
		fitted := *member
		fitted.Sections = slices.Clone(member.Sections)
		if err := review.FitPreviousHunkAnchors(&bundle.Bundle{Diff: diff, Previous: &fitted}); err != nil {
			return nil, err
		}
		sections = append(sections, fitted.Sections...)
		reuse.Attachments = append(slices.Clone(reuse.Attachments), member.Attachments...)
	}
	reuse.Sections = append(sections, reuse.Sections...)
	reuse.HunkPaths, reuse.HunkMembers = map[string]string{}, hunkMembers
	for _, hunk := range diff {
		reuse.HunkPaths[hunk.ID] = hunk.Path
	}
	return reuse, nil
}
