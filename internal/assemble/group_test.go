package assemble_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/assemble"
)

// A file the merged group's index collapses keeps the members of every hunk
// it stands for, so a section placing it still names their pull requests.
func TestMergeGroupKeepsTheMembersOfACollapsedFile(t *testing.T) {
	member := func(number int, from, to int) assemble.GroupMember {
		var diff []bundle.Hunk
		for i := from; i < to; i++ {
			diff = append(diff, bundle.Hunk{
				ID: fmt.Sprintf("h_%012x", i), Path: "yarn.lock", Change: "modified", Role: bundle.RoleGenerated,
				StartLine: 10 * (i + 1), LineCount: 2, Additions: 1, Deletions: 1, DiffURL: bundle.HunkDiffURL("yarn.lock", 10*(i+1)),
			})
		}
		diff = append(diff, bundle.Hunk{ID: fmt.Sprintf("h_%012x", 1000+number), Path: fmt.Sprintf("pr%d.go", number), Change: "modified", Role: bundle.RoleCode, StartLine: 1, LineCount: 1, Additions: 1})
		b := bundle.Bundle{Repository: "acme/widgets", PullRequest: bundle.PullRequest{Number: number, Title: fmt.Sprint(number)}, Diff: diff, Sources: bundle.Sources{}}
		return assemble.GroupMember{Number: number, Result: assemble.Result{Bundle: b, Head: "head", Base: "base", MergeBase: "base"}}
	}
	members := []assemble.GroupMember{member(7, 0, 20), member(9, 20, 40)}
	merged, err := assemble.MergeGroup(context.Background(), assemble.GroupText{Name: "Group"}, members, nil, bundle.Caps{MaxBytes: 1 << 20, MaxDiffIndexBytes: 2048}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var lock *bundle.Hunk
	for i, hunk := range merged.Bundle.Diff {
		if hunk.Path == "yarn.lock" {
			if lock != nil {
				t.Fatalf("yarn.lock not collapsed: %+v", merged.Bundle.Diff)
			}
			lock = &merged.Bundle.Diff[i]
		}
	}
	if lock == nil || lock.TextlessReason != bundle.CollapsedReason {
		t.Fatalf("diff %+v", merged.Bundle.Diff)
	}
	if got := merged.HunkMembers[lock.ID]; !slices.Equal(got, []int{7, 9}) {
		t.Fatalf("members of the collapsed file %v, want [7 9]", got)
	}
	if got := merged.HunkMembers[fmt.Sprintf("h_%012x", 1007)]; !slices.Equal(got, []int{7}) {
		t.Fatalf("members of pr7.go %v, want [7]", got)
	}

	// A member's own fit already collapsed the file, the checkout omitted it,
	// and the other member's hunks collapse with it into one entry: it keeps
	// the omission, names both members, and its ID follows the content of
	// every hunk it stands for.
	group := func(to int) (assemble.GroupResult, bundle.Hunk) {
		first := member(7, 0, 0)
		first.Result.Bundle.Diff = append(first.Result.Bundle.Diff, bundle.Hunk{
			ID: "h_00000000aaaa", Path: "yarn.lock", Change: "modified", Role: bundle.RoleGenerated, StartLine: 10, LineCount: 400,
			Textless: true, TextlessReason: bundle.OmittedSizeReason,
		})
		merged, err := assemble.MergeGroup(context.Background(), assemble.GroupText{Name: "Group"}, []assemble.GroupMember{first, member(9, 20, to)}, nil, bundle.Caps{MaxBytes: 1 << 20, MaxDiffIndexBytes: 2048}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, hunk := range merged.Bundle.Diff {
			if hunk.Path == "yarn.lock" {
				return merged, hunk
			}
		}
		t.Fatalf("no yarn.lock entry: %+v", merged.Bundle.Diff)
		return merged, bundle.Hunk{}
	}
	merged, lockEntry := group(40)
	if lockEntry.TextlessReason != bundle.OmittedSizeReason || lockEntry.ID == "h_00000000aaaa" || !slices.Equal(merged.HunkMembers[lockEntry.ID], []int{7, 9}) {
		t.Fatalf("collapsed, omitted file %+v with members %v, want [7 9]", lockEntry, merged.HunkMembers[lockEntry.ID])
	}
	if _, changed := group(41); changed.ID == lockEntry.ID {
		t.Fatal("a group-collapsed file kept its ID although a member's hunks changed")
	}
}

// A unit's done members are marked in its body as context, not work to
// review, and the header counts them.
func TestMergeGroupMarksDoneMembers(t *testing.T) {
	member := func(number int, done string) assemble.GroupMember {
		b := bundle.Bundle{Repository: "acme/widgets", PullRequest: bundle.PullRequest{Number: number, Title: fmt.Sprint("PR ", number)}, Diff: []bundle.Hunk{
			{ID: fmt.Sprintf("h_%012x", number), Path: fmt.Sprintf("pr%d.go", number), Change: "modified", Role: bundle.RoleCode, StartLine: 1, LineCount: 1, Additions: 1},
		}, Sources: bundle.Sources{}}
		return assemble.GroupMember{Number: number, Done: done, Result: assemble.Result{Bundle: b, Head: "head", Base: "base", MergeBase: "base"}}
	}
	merged, err := assemble.MergeGroup(context.Background(), assemble.GroupText{Name: "Unit", About: "A feature."},
		[]assemble.GroupMember{member(7, "merged"), member(8, "approved"), member(9, "")}, nil, bundle.Caps{MaxBytes: 1 << 20}, nil)
	if err != nil {
		t.Fatal(err)
	}
	body := merged.Bundle.PullRequest.Body
	for _, want := range []string{
		"2 of the pull requests are done work, read as context",
		"## #7: PR 7\n\nBranch `` into ``, head head.\nDone: merged.",
		"## #8: PR 8\n\nBranch `` into ``, head head.\nDone: approved by the reader at this head.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body[strings.Index(body, "## #9"):], "Done:") {
		t.Errorf("#9 marked done:\n%s", body)
	}
}

// A previous section none of whose hunks is in the diff any more, such as
// one of a member that left the unit or one already obsolete, is not carried
// into the next version; one that keeps a hunk is.
func TestMergeGroupLeavesOutPreviousSectionsWhoseHunksAreGone(t *testing.T) {
	b := bundle.Bundle{Repository: "acme/widgets", PullRequest: bundle.PullRequest{Number: 7, Title: "PR 7"}, Diff: []bundle.Hunk{
		{ID: "h_000000000001", Path: "a.go", Change: "modified", Role: bundle.RoleCode, StartLine: 1, LineCount: 1, Additions: 1},
	}, Sources: bundle.Sources{}}
	previous := &bundle.PreviousVersion{Version: 3, Sections: []bundle.PreviousSection{
		{ID: "sec_kept", HunkContentHashes: []string{"h_000000000001", "h_00000000dead"}, Content: []byte(`{"id":"sec_kept","pull_requests":[7]}`)},
		{ID: "sec_left", HunkContentHashes: []string{"h_00000000dead"}, Content: []byte(`{"id":"sec_left"}`)},
		{ID: "sec_obsolete", Content: []byte(`{"id":"sec_obsolete","hunks":[]}`)},
	}}
	merged, err := assemble.MergeGroup(context.Background(), assemble.GroupText{Name: "Unit"},
		[]assemble.GroupMember{{Number: 7, Result: assemble.Result{Bundle: b, Head: "head", Base: "base", MergeBase: "base"}}}, previous, bundle.Caps{MaxBytes: 1 << 20}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := merged.Bundle.Previous
	if got == nil || len(got.Sections) != 1 || got.Sections[0].ID != "sec_kept" || string(got.Sections[0].Content) != `{"id":"sec_kept"}` {
		t.Fatalf("previous sections %+v", got)
	}
	if len(previous.Sections) != 3 {
		t.Fatalf("the given version changed: %+v", previous.Sections)
	}
}

// A previous section that placed a collapsed file is kept: its hunk is the
// collapsed entry's ID, or one of the hunks Fit collapsed into it.
func TestMergeGroupKeepsPreviousSectionsOfACollapsedFile(t *testing.T) {
	var diff []bundle.Hunk
	for i := range 40 {
		diff = append(diff, bundle.Hunk{
			ID: fmt.Sprintf("h_%012x", i), Path: "yarn.lock", Change: "modified", Role: bundle.RoleGenerated,
			StartLine: 10 * (i + 1), LineCount: 2, Additions: 1, Deletions: 1, DiffURL: bundle.HunkDiffURL("yarn.lock", 10*(i+1)),
		})
	}
	merge := func(previous *bundle.PreviousVersion) assemble.GroupResult {
		b := bundle.Bundle{Repository: "acme/widgets", PullRequest: bundle.PullRequest{Number: 7, Title: "7"}, Diff: slices.Clone(diff), Sources: bundle.Sources{}}
		merged, err := assemble.MergeGroup(context.Background(), assemble.GroupText{Name: "Unit"},
			[]assemble.GroupMember{{Number: 7, Result: assemble.Result{Bundle: b, Head: "head", Base: "base", MergeBase: "base"}}},
			previous, bundle.Caps{MaxBytes: 1 << 20, MaxDiffIndexBytes: 2048}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return merged
	}
	fitted := merge(nil).Bundle.Diff
	if len(fitted) != 1 || fitted[0].TextlessReason != bundle.CollapsedReason {
		t.Fatalf("yarn.lock not collapsed: %+v", fitted)
	}
	got := merge(&bundle.PreviousVersion{Version: 2, Sections: []bundle.PreviousSection{
		{ID: "sec_collapsed", HunkContentHashes: []string{fitted[0].ID}},
		{ID: "sec_hunk", HunkContentHashes: []string{"h_000000000003"}},
		{ID: "sec_gone", HunkContentHashes: []string{"h_00000000dead"}},
	}}).Bundle.Previous
	var ids []string
	for _, section := range got.Sections {
		ids = append(ids, section.ID)
	}
	if !slices.Equal(ids, []string{"sec_collapsed", "sec_hunk"}) {
		t.Fatalf("previous sections %v, want [sec_collapsed sec_hunk]", ids)
	}
}

// A large previous section of gone hunks takes no room from the version's
// evidence: it is left out before Fit measures the bundle.
func TestMergeGroupStalePreviousSectionsDoNotTrimEvidence(t *testing.T) {
	patch := "@@ -1,1 +1,200 @@\n" + strings.Repeat("+line of new code\n", 200)
	b := bundle.Bundle{Repository: "acme/widgets", PullRequest: bundle.PullRequest{Number: 7, Title: "PR 7"}, Diff: []bundle.Hunk{
		{ID: "h_000000000001", Path: "a.go", Change: "modified", Role: bundle.RoleCode, StartLine: 1, LineCount: 200, Additions: 200, Patch: patch},
	}, Sources: bundle.Sources{}}
	merge := func(previous *bundle.PreviousVersion, maxBytes int) (assemble.GroupResult, error) {
		member := b
		member.Diff = slices.Clone(b.Diff)
		return assemble.MergeGroup(context.Background(), assemble.GroupText{Name: "Unit"},
			[]assemble.GroupMember{{Number: 7, Result: assemble.Result{Bundle: member, Head: "head", Base: "base", MergeBase: "base"}}},
			previous, bundle.Caps{MaxBytes: maxBytes, MaxHunkPatchLines: 400}, nil)
	}
	alone, err := merge(nil, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	limit := len(alone.JSON) + 1024
	stale := &bundle.PreviousVersion{Version: 2, Sections: []bundle.PreviousSection{
		{ID: "sec_gone", HunkContentHashes: []string{"h_00000000dead"}, Content: []byte(`{"id":"sec_gone","details":"` + strings.Repeat("x", 4*limit) + `"}`)},
	}}
	merged, err := merge(stale, limit)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged.Bundle.Truncated) != 0 || merged.Bundle.Diff[0].Patch != patch {
		t.Fatalf("evidence trimmed for a stale section: %v", merged.Bundle.Truncated)
	}
	if merged.Bundle.Previous == nil || len(merged.Bundle.Previous.Sections) != 0 {
		t.Fatalf("previous %+v", merged.Bundle.Previous)
	}
}

// The members' images are the merged bundle's, in member order, each ID
// once, within the image limit and bundle.MaxVideos clips, and each left out
// is counted once. An image two members' sessions carry keeps both
// sessions, so it stays while either is read.
func TestMergeGroupKeepsTheMembersImages(t *testing.T) {
	image := func(n int, contentType string) bundle.Attachment {
		id := fmt.Sprintf("att_%032x", n)
		return bundle.Attachment{ID: id, Path: "attachments/" + id + ".png", ContentType: contentType, SourceURL: fmt.Sprintf("https://example.com/%d.png", n), SHA256: strings.Repeat("a", 64)}
	}
	member := func(number int, attachments ...bundle.Attachment) assemble.GroupMember {
		b := bundle.Bundle{Repository: "acme/widgets", PullRequest: bundle.PullRequest{Number: number, Title: fmt.Sprint(number)}, Diff: []bundle.Hunk{
			{ID: fmt.Sprintf("h_%012x", number), Path: fmt.Sprintf("pr%d.go", number), Change: "modified", Role: bundle.RoleCode, StartLine: 1, LineCount: 1, Additions: 1},
		}, Attachments: attachments, Sources: bundle.Sources{"attachments": len(attachments) > 0}}
		return assemble.GroupMember{Number: number, Result: assemble.Result{Bundle: b, Head: "head", Base: "base", MergeBase: "base"}}
	}
	clips := []bundle.Attachment{image(10, "video/mp4"), image(11, "video/mp4"), image(12, "video/mp4"), image(13, "video/mp4")}
	// Image 2 comes from a session of each of #7 and #8; only #8's is read.
	fromSession := func(session string) bundle.Attachment {
		a := image(2, "image/png")
		a.SourceURL, a.Origins = "", []bundle.ImageOrigin{{Session: session, Kind: "input"}}
		return a
	}
	members := []assemble.GroupMember{
		member(7, image(1, "image/png"), fromSession("gone"), clips[0], clips[1]),
		member(8, fromSession("kept"), image(3, "image/png"), image(4, "image/png"), clips[2], clips[3]),
		member(9, image(4, "image/png")),
	}
	members[1].Result.Bundle.Sessions = []bundle.Session{{RootSessionID: "kept"}}
	merged, err := assemble.MergeGroup(context.Background(), assemble.GroupText{Name: "Group", MaxImages: 3}, members, nil, bundle.Caps{MaxBytes: 1 << 20}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, a := range merged.Bundle.Attachments {
		ids = append(ids, a.ID)
	}
	want := []string{image(1, "").ID, image(2, "").ID, clips[0].ID, clips[1].ID, image(3, "").ID, clips[2].ID}
	if !slices.Equal(ids, want) || !merged.Bundle.Sources["attachments"] {
		t.Fatalf("attachments %v, want %v", ids, want)
	}
	for _, note := range []string{"1 image(s) of the members left out for the image limit", "1 clip(s) of the members left out for the clip limit"} {
		if !slices.Contains(merged.Bundle.Truncated, note) {
			t.Errorf("no note %q: %v", note, merged.Bundle.Truncated)
		}
	}
}
