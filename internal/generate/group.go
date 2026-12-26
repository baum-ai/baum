package generate

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"

	"github.com/baum-ai/baum/agent/orchestrate"
	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/assemble"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/review"
	"github.com/baum-ai/baum/reviewv2"
)

// Group asks Run for the review of several pull requests, a review group's
// or a review unit's, instead of one pull request's: Request names the
// repository and the limits, and its Number is ignored. It is written as a
// baum.review/2 document in the levels of agent/orchestrate, as one pull
// request's, with the unit text (prompt.V2UnitPrompts). See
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
	// MemberSections is a baum.review/2 document of the members' saved
	// review sections (reviewgroups.MemberSections), whose text and tiles
	// the review reuses where it keeps a section's ID and hunks
	// (orchestrate.Group.MemberSections). Nil reuses none.
	MemberSections []byte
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
	// SavedIndex is the index of that saved review
	// (reviewgroups.SavedIndex): where its hunks stood when its sections,
	// offered in Group.MemberSections, cited them. Nil reads them where the
	// member's diff places them now.
	SavedIndex json.RawMessage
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

// groupRun is what a Group's assembly gives its run: the decorator that
// fills the document's stack and its sections' members, and the members
// of each hunk.
type groupRun struct {
	decorate    func([]byte) []byte
	hunkMembers map[string][]int
	// memberSections are the members' sections the review may reuse
	// (placedMemberSections).
	memberSections []byte
}

// orchestration is the group's part of the levels' run.
func (g *groupRun) orchestration(group *Group, diff []bundle.Hunk) *orchestrate.Group {
	out := &orchestrate.Group{OpenHunks: openHunks(group.Members, g.hunkMembers, diff), MemberSections: g.memberSections}
	for _, m := range group.Members {
		out.Members = append(out.Members, m.Number)
	}
	return out
}

// MaxGroupMembers bounds a group; internal/reviewgroups enforces it on
// definitions, and its scopers cut units to it.
const MaxGroupMembers = reviewgroups.MaxUnitPullRequests

// assembleGroup assembles every member on its own, each into its own
// checkout and image archives, merges their bundles, unpacks each member's
// checkout at members/<number>/ in the run directory and the merged
// bundle's images at attachments/, writes members.json there, and returns
// the merged assembly with its images to store, the decorator that fills
// the document's stack and its sections' members, and the members of each
// hunk.
func assembleGroup(ctx context.Context, o Options, archives, runDir string, fail func(Category, error) error, interrupted func(error) error) (assemble.Result, []store.Attachment, *groupRun, error) {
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
	images := make([]string, 0, len(group.Members))
	for _, member := range group.Members {
		if member.Number <= 0 || member.ReviewVersion <= 0 {
			return assemble.Result{}, nil, nil, fail(CategoryInput, fmt.Errorf("pull request #%d of the group has no saved review", member.Number))
		}
		path := filepath.Join(archives, "member-"+strconv.Itoa(member.Number)+".tar.gz")
		imagePath := filepath.Join(archives, "member-"+strconv.Itoa(member.Number)+"-attachments.tar")
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return assemble.Result{}, nil, nil, err
		}
		imageFile, err := os.OpenFile(imagePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			_ = file.Close()
			return assemble.Result{}, nil, nil, err
		}
		assembled, err := o.Assembler.Assemble(ctx, assemble.Request{Repository: request.Repository, Number: member.Number, Limits: share, Checkout: file, Attachments: imageFile})
		closeErr := errors.Join(file.Close(), imageFile.Close())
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
		images = append(images, imagePath)
	}
	merged, err := assemble.MergeGroup(ctx, assemble.GroupText{Name: group.Name, About: group.About, Evidence: group.Evidence, Commits: group.Commits, MaxImages: limits.MaxImages}, members, request.Previous, limits.Caps, o.Redactor)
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
	// The merged bundle's images, each from the first member's archive
	// that holds it, unpacked and stored as one pull request's are.
	var captured []store.Attachment
	if attachments := merged.Bundle.Attachments; len(attachments) > 0 {
		combined := filepath.Join(archives, "attachments.tar")
		if err := combineAttachments(images, attachments, combined); err != nil {
			return assemble.Result{}, nil, nil, fail(CategoryInput, fmt.Errorf("the members' images: %w", err))
		}
		if err := bundle.UnpackAttachments(ctx, combined, runDir, attachments, limits.MaxImageBytes); err != nil {
			if err = interrupted(err); CategoryOf(err) != "" {
				return assemble.Result{}, nil, nil, err
			}
			return assemble.Result{}, nil, nil, fail(CategoryInput, fmt.Errorf("unpacking the members' images: %w", err))
		}
		if captured, err = capturedAttachments(combined, attachments); err != nil {
			return assemble.Result{}, nil, nil, fail(CategoryInput, err)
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
	return merged.Result, captured, &groupRun{
		decorate:       groupDecorator(stack, merged.HunkMembers, merged.Bundle.FileComparisons),
		hunkMembers:    merged.HunkMembers,
		memberSections: placedMemberSections(group.MemberSections, group.Members, members, merged.Bundle.Diff),
	}, nil
}

// memberSectionNumber reads the member's number from a MemberSectionID.
var memberSectionNumber = regexp.MustCompile(`^sec_pr([0-9]+)_`)

// placedMemberSections is the members' sections the review may reuse, each
// citing its hunks where the merged diff places them. A section cites them
// where its member's saved review placed them (GroupMember.SavedIndex; the
// member's diff now, assembled, when it has none): the member may have
// moved on since (a rebase), and two members may make the same change at
// different lines, of which the merged diff keeps the first's. The lines a
// section cites, in its text and its tiles, move to the merged diff's
// (reviewv2.Shifts); a citation of a hunk it cannot place so cites the
// whole hunk. Nil when none is left.
func placedMemberSections(document []byte, group []GroupMember, assembled []assemble.GroupMember, merged []bundle.Hunk) []byte {
	if len(document) == 0 {
		return nil
	}
	doc, err := reviewv2.Read(document)
	if err != nil {
		return nil
	}
	placed := reviewv2.RefsOf(&bundle.Bundle{Diff: merged})
	saved := map[int]json.RawMessage{}
	for _, m := range group {
		saved[m.Number] = m.SavedIndex
	}
	shifts := map[int]reviewv2.Shifts{}
	for _, m := range assembled {
		cited := reviewv2.RefsOf(&bundle.Bundle{Diff: m.Result.Bundle.Diff})
		if index := saved[m.Number]; len(index) > 0 {
			cited = reviewv2.RefsOfIndex(index)
		}
		shifts[m.Number] = reviewv2.ShiftsOf(cited, placed)
	}
	var kept []reviewv2.Section
	for _, section := range doc.Sections {
		match := memberSectionNumber.FindStringSubmatch(section.ID)
		if match == nil {
			continue
		}
		number, _ := strconv.Atoi(match[1])
		shift, ok := shifts[number]
		if !ok {
			continue
		}
		var owned []int
		var tiles []reviewv2.Tile
		for i, t := range doc.Tiles {
			if t.Owner == section.ID {
				owned, tiles = append(owned, i), append(tiles, t)
			}
		}
		shift.Section(&section, tiles)
		for i, at := range owned {
			doc.Tiles[at] = tiles[i]
		}
		kept = append(kept, section)
	}
	if len(kept) == 0 {
		return nil
	}
	doc.Sections = kept
	encoded, err := json.Marshal(doc)
	if err != nil {
		return nil
	}
	return encoded
}

// combineAttachments writes to out the archive of the images listed, each
// copied from the first of the members' archives that holds it.
func combineAttachments(archives []string, listed []bundle.Attachment, out string) (err error) {
	wanted := map[string]bool{}
	for _, a := range listed {
		wanted[a.Path] = true
	}
	file, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	writer := tar.NewWriter(file)
	for _, archive := range archives {
		if err := copyEntries(archive, wanted, writer); err != nil {
			return err
		}
	}
	if len(wanted) > 0 {
		return errors.New("an image is in no member's archive")
	}
	return writer.Close()
}

// copyEntries copies the regular entries of archive that wanted names to
// writer, and takes them out of wanted.
func copyEntries(archive string, wanted map[string]bool, writer *tar.Writer) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	reader := tar.NewReader(file)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if header.Typeflag != tar.TypeReg || !wanted[header.Name] {
			continue
		}
		delete(wanted, header.Name)
		if err := writer.WriteHeader(&tar.Header{Name: header.Name, Typeflag: tar.TypeReg, Mode: 0o400, Size: header.Size}); err != nil {
			return err
		}
		if _, err := io.CopyN(writer, reader, header.Size); err != nil {
			return err
		}
	}
}

// stackTitle is a name as a stack title: on one line and cut at a word to a
// title's length, or "Review unit" when nothing is left.
func stackTitle(name string) string {
	if title := reviewgroups.ShortTitle(name); title != "" {
		return title
	}
	return "Review unit"
}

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
// document's stack and its index's file comparisons, one a member, which
// the bundle keeps from the model, and gives each section the members whose
// hunks it lists, in member order, replacing whatever the model wrote there;
// a section listing no member's hunk names none.
func groupDecorator(stack documentStack, hunkMembers map[string][]int, comparisons []bundle.FileComparison) func([]byte) []byte {
	return func(document []byte) []byte {
		decoder := json.NewDecoder(bytes.NewReader(document))
		decoder.UseNumber()
		var doc map[string]any
		if decoder.Decode(&doc) != nil || doc == nil {
			return document
		}
		doc["stack"] = stack
		if index, ok := doc["index"].(map[string]any); ok && len(comparisons) > 0 {
			index["file_comparisons"] = comparisons
		}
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
