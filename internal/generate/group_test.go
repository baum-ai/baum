package generate_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/agent/prompt"
	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/assemble"
	"github.com/baum-ai/baum/internal/assemble/assembletest"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/generate/generatetest"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/reviewv2"
)

// groupGitHub answers each pull request of the fixture clone with its own
// evidence.
type groupGitHub map[int]github.Evidence

func (g groupGitHub) Fetch(_ context.Context, _ github.Repository, number int, _ github.FetchOptions) (github.Evidence, error) {
	evidence, ok := g[number]
	if !ok {
		return github.Evidence{}, github.ErrNotFound
	}
	return evidence, nil
}

// groupOptions are a group run over the fixture clone's two pull requests:
// #7 (the feature branch, with a description image) and #8 (the
// context-shift branch, which makes the same change to src/shift.go as #7).
func (f *fixture) groupOptions(t *testing.T, members ...generate.GroupMember) generate.Options {
	t.Helper()
	o := f.options(t)
	shift := f.repo.ShiftEvidence()
	shift.PullRequest.Number, shift.PullRequest.Title, shift.PullRequest.HeadRef = 8, "Raise the limit", "shift-feature"
	clone, err := gitlocal.Open(context.Background(), f.repo.Dir, gitlocal.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clone.Close() })
	o.Assembler = &assemble.Assembler{GitHub: groupGitHub{7: f.repo.Evidence(), 8: shift}, Git: clone, Sessions: &assembletest.Sessions{Found: assembletest.SessionTree()},
		Images: func(context.Context, string, int64) ([]byte, error) { return assembletest.PNG, nil }}
	if members == nil {
		members = []generate.GroupMember{{Number: 7, Head: f.repo.Head, ReviewVersion: 3}, {Number: 8, ReviewVersion: 1}}
	}
	reviews, err := reviewgroups.MembersFile([]reviewgroups.MemberReview{{Number: 7, Head: f.repo.Head, Version: 3, Document: []byte(`{"review":{"head":"abc"},"summary":{"title":"Notes","text":"Keeps notes."},"sections":[{"title":"Notes","kind":"logical","summary":{"text":"Adds notes."},"risks":[{"tier":"medium","category":"data_integrity","text":"A token.","state":"active"}]}]}`)}})
	if err != nil {
		t.Fatal(err)
	}
	o.Group = &generate.Group{Name: "Release train", Members: members, MemberReviews: reviews}
	o.Budgets.MaxCalls = 16
	return o
}

type groupDocument struct {
	Schema string `json:"schema"`
	Review struct {
		PullRequest int    `json:"pull_request"`
		Head        string `json:"head"`
		Generator   struct {
			PromptVersion string `json:"prompt_version"`
		} `json:"generator"`
	} `json:"review"`
	Stack struct {
		Title   string                        `json:"title"`
		Members []reviewgroups.ReviewedMember `json:"members"`
	} `json:"stack"`
	Sections []struct {
		ID           string `json:"id"`
		PullRequests []int  `json:"pull_requests"`
	} `json:"sections"`
	Index struct {
		Hunks []struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		} `json:"hunks"`
		FileComparisons []struct {
			BaseRevision string `json:"base_revision"`
			Changes      []struct {
				Path string `json:"path"`
			} `json:"changes"`
		} `json:"file_comparisons"`
	} `json:"index"`
}

// groupReplies answers a group run's calls as generatetest.V2Reply does, but
// for the map, whose sections sections lists from the bundle's diff, and
// for each section, whose point cites the section's first hunk. check, when
// set, sees every request first.
func groupReplies(sections func(diff []bundle.Hunk) []map[string]any, check func(agent.Request)) func(context.Context, agent.Request, int) (agent.Result, error) {
	var mu sync.Mutex
	first := map[string]string{}
	cite := func(id string) []any { return []any{map[string]any{"type": "hunk", "id": id, "lines": nil}} }
	return func(_ context.Context, request agent.Request, _ int) (agent.Result, error) {
		if check != nil {
			check(request)
		}
		var reply []byte
		var err error
		switch {
		case request.Stage == "map":
			raw, err := os.ReadFile(filepath.Join(request.Directory, "bundle.json"))
			if err != nil {
				return agent.Result{}, err
			}
			var b bundle.Bundle
			if err := json.Unmarshal(raw, &b); err != nil {
				return agent.Result{}, err
			}
			list := sections(b.Diff)
			mu.Lock()
			for _, s := range list {
				id, hunks := s["id"].(string), s["hunks"].([]string)
				first["section-"+strings.ReplaceAll(strings.TrimPrefix(id, "sec_"), "_", "-")] = hunks[0]
				s["title"], s["kind"], s["gist"], s["scope"], s["level"] = "Part "+strings.TrimPrefix(id, "sec_"), "logical", "It changes the code.", nil, 2
				s["level_reasons"] = []any{map[string]any{"text": "It is small.", "cites": cite(hunks[0])}}
			}
			mu.Unlock()
			reply, err = json.Marshal(map[string]any{"change_kind": "feature", "sections": list, "tiles": []any{}})
			if err != nil {
				return agent.Result{}, err
			}
		case strings.HasPrefix(request.Stage, "section-"):
			mu.Lock()
			hunk := first[request.Stage]
			mu.Unlock()
			reply, err = json.Marshal(map[string]any{"keep": false, "body": []any{
				map[string]any{"type": "prose", "title": nil, "kind": nil, "text": "It changes the code.", "items": nil, "tile": nil},
				map[string]any{"type": "points", "title": nil, "kind": nil, "text": nil, "items": []any{map[string]any{"text": "It updates the code.", "more": nil, "tone": nil, "cites": cite(hunk)}}, "tile": nil},
			}, "risks": []any{}, "tiles": []any{}, "propose": nil})
		default:
			reply, err = generatetest.V2Reply(request)
		}
		return agent.Result{Document: reply, Model: "stub-model", Calls: 1, Tokens: 100}, err
	}
}

// section is a map section of hunks.
func section(id string, hunks []string) map[string]any {
	return map[string]any{"id": id, "hunks": hunks}
}

// hunksOf are the IDs of the hunks of diff at path, or of every hunk for "".
func hunksOf(diff []bundle.Hunk, path string) []string {
	var out []string
	for _, h := range diff {
		if path == "" || h.Path == path {
			out = append(out, h.ID)
		}
	}
	return out
}

// A group's review is written in levels as one pull request's, over every
// member's checkout and images: one baum.review/2 document with the stack
// and each section's members, published to the group with its images.
func TestGroupRunReviewsEveryMemberAsOneDocument(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	var listHunks []string
	f.backend.RunFunc = groupReplies(func(diff []bundle.Hunk) []map[string]any {
		mu.Lock()
		listHunks = hunksOf(diff, "src/list.go")
		mu.Unlock()
		return []map[string]any{section("sec_changes", hunksOf(diff, "")), section("sec_list", hunksOf(diff, "src/list.go"))}
	}, func(request agent.Request) {
		for _, path := range []string{"members/7/head/src/list.go", "members/8/head/src/shift.go", "members/8/merge-base/src/shift.go", "members.json"} {
			if _, err := os.Stat(filepath.Join(request.Directory, path)); err != nil {
				t.Errorf("the run directory lacks %s: %v", path, err)
			}
		}
		if _, err := os.Stat(filepath.Join(request.Directory, "head")); err == nil {
			t.Error("a group run has a top-level head/ tree")
		}
		if images, _ := filepath.Glob(filepath.Join(request.Directory, "attachments", "att_*.png")); len(images) != 1 {
			t.Errorf("the run directory holds images %v", images)
		}
		if !strings.Contains(request.Prompt, "## Reviewing several pull requests") || !strings.Contains(request.Prompt, "members/<number>/head/") {
			t.Errorf("%s's prompt is not the unit prompt", request.Stage)
		}
		if request.MCP != nil {
			t.Errorf("%s ran with baum's MCP server", request.Stage)
		}
		if request.Stage == "overview" && !strings.Contains(request.Prompt, `"from":"description"`) {
			t.Error("the overview is not offered the members' images")
		}
	})
	groups, err := reviewgroups.Open(filepath.Join(appdbtest.TempDir(t), "groups.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = groups.Close() }()
	group, err := groups.Create(context.Background(), "acme/demo", "Release train", []int{7, 8})
	if err != nil {
		t.Fatal(err)
	}
	publisher := reviewgroups.Publisher{Store: groups, Group: group.ID}
	key := store.Key{Repository: "acme/demo", Number: 7}
	o := f.groupOptions(t)
	drafts := 0
	o.OnDraft = func(d generate.Draft) {
		var draft groupDocument
		if err := json.Unmarshal(d.Document, &draft); err != nil || len(draft.Stack.Members) != 2 {
			t.Errorf("a draft without the stack: %v %+v", err, draft.Stack)
		}
		drafts++
	}
	result, err := generate.Publish(context.Background(), publisher, key, o, nil)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, f.progress.String())
	}
	if drafts == 0 || result.V2 == nil || result.V2.Levels["map"].Calls != 1 {
		t.Errorf("a group review is not written in levels with drafts: %d draft(s)", drafts)
	}
	if len(result.Attachments) != 1 || !bytes.Equal(result.Attachments[0].Bytes, assembletest.PNG) {
		t.Fatalf("the members' images are not kept: %+v", result.Attachments)
	}
	var doc groupDocument
	if err := json.Unmarshal(result.Document, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != reviewv2.Name || doc.Review.PullRequest != 7 || doc.Review.Head != f.repo.Head || doc.Review.Generator.PromptVersion != prompt.V2UnitVersion {
		t.Errorf("review block %s %+v", doc.Schema, doc.Review)
	}
	var full reviewv2.Document
	if err := json.Unmarshal(result.Document, &full); err != nil {
		t.Fatal(err)
	}
	if findings := reviewv2.CheckDocument(full, nil); len(findings) > 0 {
		t.Errorf("the document is not a valid baum.review/2 one: %v", findings)
	}
	want := []reviewgroups.ReviewedMember{{Number: 7, HeadSHA: f.repo.Head, ReviewVersion: 3}, {Number: 8, HeadSHA: f.repo.ShiftHead, ReviewVersion: 1}}
	if doc.Stack.Title != "Release train" || !slices.Equal(doc.Stack.Members, want) {
		t.Errorf("stack %+v, want members %+v", doc.Stack, want)
	}
	if len(doc.Sections) != 2 || !slices.Equal(doc.Sections[0].PullRequests, []int{7, 8}) || !slices.Equal(doc.Sections[1].PullRequests, []int{7}) {
		t.Errorf("section members %+v", doc.Sections)
	}
	// The change both members make to src/shift.go is one hunk.
	shift := 0
	for _, hunk := range doc.Index.Hunks {
		if hunk.Path == "src/shift.go" {
			shift++
		}
	}
	if shift != 1 || len(listHunks) == 0 {
		t.Errorf("src/shift.go hunks: %d, src/list.go hunks: %v", shift, listHunks)
	}
	if len(doc.Index.FileComparisons) != 2 || doc.Index.FileComparisons[0].BaseRevision != f.repo.MergeBase || doc.Index.FileComparisons[1].BaseRevision != f.repo.ShiftBase {
		t.Errorf("file comparisons %+v", doc.Index.FileComparisons)
	}
	summary, err := groups.Summary(context.Background(), group.ID)
	if err != nil || summary.VersionCount != 1 || !slices.Equal(summary.Reviewed, want) {
		t.Fatalf("stored summary %+v %v", summary, err)
	}
	if image, err := groups.Attachment(context.Background(), group.ID, 1, result.Attachments[0].ID); err != nil || !bytes.Equal(image.Bytes, assembletest.PNG) {
		t.Errorf("the group's image is not stored: %v", err)
	}
	f.requireClean(t)

	// #8 leaves the group: the next version carries the sections with #7
	// only.
	f.backend.RunFunc = groupReplies(func(diff []bundle.Hunk) []map[string]any {
		return []map[string]any{section("sec_changes", hunksOf(diff, ""))}
	}, nil)
	if _, err := generate.Publish(context.Background(), publisher, key, f.groupOptions(t, generate.GroupMember{Number: 7, ReviewVersion: 3}), nil); err != nil {
		t.Fatalf("second run: %v\n%s", err, f.progress.String())
	}
	latest, err := groups.Latest(context.Background(), group.ID)
	if err != nil {
		t.Fatal(err)
	}
	doc = groupDocument{}
	if err := json.Unmarshal(latest.Document, &doc); err != nil {
		t.Fatal(err)
	}
	for _, section := range doc.Sections {
		if slices.Contains(section.PullRequests, 8) {
			t.Errorf("section %s still names #8: %v", section.ID, section.PullRequests)
		}
	}
	if latest.Metadata.Version != 2 || len(doc.Stack.Members) != 1 {
		t.Errorf("second version %d with stack %+v", latest.Metadata.Version, doc.Stack)
	}
}

// A unit's sections must hold every hunk of its open members, but a done
// member's own hunks may stay out: a map that leaves out the hunks only #7,
// merged, makes is accepted, and the same map with #7 open is not.
func TestUnitRunLeavesDoneWorkOutOfItsSections(t *testing.T) {
	f := newFixture(t)
	f.backend.RunFunc = groupReplies(func(diff []bundle.Hunk) []map[string]any {
		return []map[string]any{section("sec_shift", hunksOf(diff, "src/shift.go"))}
	}, nil)
	members := []generate.GroupMember{{Number: 7, Head: f.repo.Head, ReviewVersion: 1, Done: "merged"}, {Number: 8, ReviewVersion: 1}}
	result, err := generate.Run(context.Background(), f.groupOptions(t, members...))
	if err != nil {
		t.Fatalf("run: %v\n%s", err, f.progress.String())
	}
	var doc groupDocument
	if err := json.Unmarshal(result.Document, &doc); err != nil || len(doc.Sections) != 1 || !slices.Equal(doc.Sections[0].PullRequests, []int{7, 8}) {
		t.Fatalf("sections %+v %v", doc.Sections, err)
	}
	members[0].Done = ""
	if _, err := generate.Run(context.Background(), f.groupOptions(t, members...)); generate.CategoryOf(err) != generate.CategoryValidation || !strings.Contains(err.Error(), "in no section") {
		t.Fatalf("a map leaving out open work: %v", err)
	}
	f.requireClean(t)
}

func TestGroupRunStopsWhenAMemberHeadMoved(t *testing.T) {
	f := newFixture(t)
	_, err := generate.Run(context.Background(), f.groupOptions(t, generate.GroupMember{Number: 7, Head: f.repo.Head, ReviewVersion: 1}, generate.GroupMember{Number: 8, Head: "0123456789abcdef", ReviewVersion: 1}))
	// The job queue tells a moved head from other input failures.
	if generate.CategoryOf(err) != generate.CategoryInput || !strings.Contains(err.Error(), "#8: pull request head changed") || !errors.Is(err, generate.ErrHeadChanged) {
		t.Fatalf("moved head: %v", err)
	}
	if len(f.backend.Requests) != 0 {
		t.Fatal("a model was called for a moved head")
	}
	if _, err := generate.Run(context.Background(), f.groupOptions(t, generate.GroupMember{Number: 7, ReviewVersion: 0})); generate.CategoryOf(err) != generate.CategoryInput {
		t.Fatalf("a member without a saved review: %v", err)
	}
	f.requireClean(t)
}

// A unit's review opens its bundle with the unit's kind and intent and ends
// it with its evidence, and reuses a member's saved section where its map
// keeps the section's ID and hunks: no section call writes it.
func TestUnitRunReusesMemberSections(t *testing.T) {
	f := newFixture(t)
	// #7's own review: sec_changes covers its first hunk, sec_rest the rest.
	f.backend.RunFunc = func(_ context.Context, request agent.Request, _ int) (agent.Result, error) {
		doc, err := generatetest.V2ReplyWith(request, true)
		return agent.Result{Document: doc, Model: "stub-model", Calls: 1, Tokens: 100}, err
	}
	single := f.options(t)
	single.Budgets.MaxCalls = 16
	own, err := generate.Run(context.Background(), single)
	if err != nil {
		t.Fatalf("member review: %v\n%s", err, f.progress.String())
	}
	var member reviewv2.Document
	if err := json.Unmarshal(own.Document, &member); err != nil || len(member.Sections) != 2 {
		t.Fatalf("member review %v", err)
	}
	reviews := []reviewgroups.MemberReview{{Number: 7, Head: f.repo.Head, Version: 1, Document: own.Document}}
	file, err := reviewgroups.MembersFile(reviews)
	if err != nil {
		t.Fatal(err)
	}
	sections, err := reviewgroups.MemberSections(reviews)
	if err != nil {
		t.Fatal(err)
	}
	reused := reviewgroups.MemberSectionID(7, "sec_changes")
	if !strings.Contains(string(file), `"id": "`+reused+`"`) {
		t.Fatalf("members.json does not name the section's ID:\n%s", file)
	}

	f.backend.Requests = nil
	f.backend.RunFunc = groupReplies(func(diff []bundle.Hunk) []map[string]any {
		var rest []string
		for _, id := range hunksOf(diff, "") {
			if !slices.Contains(member.Sections[0].Hunks, id) {
				rest = append(rest, id)
			}
		}
		return []map[string]any{section(reused, member.Sections[0].Hunks), section("sec_rest", rest)}
	}, func(request agent.Request) {
		if request.Stage != "map" {
			return
		}
		for _, text := range []string{"Kind of work: feature.", "Ship notes", "# Evidence about the unit's other members", "Session prompt"} {
			if !strings.Contains(request.Prompt, text) {
				t.Errorf("the map's input lacks %q", text)
			}
		}
	})
	o := f.groupOptions(t, generate.GroupMember{Number: 7, Head: f.repo.Head, ReviewVersion: 1}, generate.GroupMember{Number: 8, ReviewVersion: 1})
	o.Group.MemberReviews, o.Group.MemberSections = file, sections
	o.Group.About = "Kind of work: feature.\n\nIntent:\n\n" + reviewgroups.Quote("Ship notes")
	o.Group.Evidence = reviewgroups.EvidenceText([]reviewgroups.Evidence{{Member: reviewgroups.SessionRef("s1"), Title: "Session s1", Text: reviewgroups.Quote("Session prompt")}})
	result, err := generate.Run(context.Background(), o)
	if err != nil {
		t.Fatalf("unit run: %v\n%s", err, f.progress.String())
	}
	for _, request := range f.backend.Requests {
		if request.Stage == "section-sec-pr7-changes" {
			t.Error("the reused section was written again")
		}
	}
	var doc reviewv2.Document
	if err := json.Unmarshal(result.Document, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Sections) != 2 || doc.Sections[0].ID != reused || len(doc.Sections[0].Body) == 0 || doc.Sections[0].Body[0].Text != member.Sections[0].Body[0].Text ||
		result.V2.Generation.Sections[reused].Status != "reused" || !slices.Equal(doc.Sections[0].PullRequests, []int{7}) {
		t.Errorf("sections %+v, calls %+v", doc.Sections, result.V2.Generation.Sections)
	}
	f.requireClean(t)
}
