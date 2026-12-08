package generate_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/agent/prompt"
	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/assemble"
	"github.com/baum-ai/baum/internal/assemble/assembletest"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/generate/generatetest"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/review"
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
// #7 (the feature branch) and #8 (the context-shift branch, which makes the
// same change to src/shift.go as #7).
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
	o.Assembler = &assemble.Assembler{GitHub: groupGitHub{7: f.repo.Evidence(), 8: shift}, Git: clone, Sessions: &assembletest.Sessions{Found: assembletest.SessionTree()}}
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

// listSection adds a section covering only src/list.go, which only #7
// changes, and writes members the host must replace.
func listSection(d map[string]any) {
	sections := d["sections"].([]any)
	first := sections[0].(map[string]any)
	first["pull_requests"] = []any{99}
	second := map[string]any{}
	for key, value := range first {
		second[key] = value
	}
	second["id"], second["title"] = "sec_list", "The list"
	second["risks"], second["evidence"] = []any{}, []any{}
	second["attention"] = nil
	delete(second, "pull_requests")
	d["sections"] = append(sections, second)
	d["stack"] = map[string]any{"title": "written by the model", "members": []any{}}
}

func TestGroupRunReviewsEveryMemberAsOneDocument(t *testing.T) {
	f := newFixture(t)
	var listHunks []string
	f.backend.RunFunc = func(_ context.Context, request agent.Request, _ int) (agent.Result, error) {
		for _, path := range []string{"members/7/head/src/list.go", "members/8/head/src/shift.go", "members/8/merge-base/src/shift.go", "members.json"} {
			if _, err := os.Stat(filepath.Join(request.Directory, path)); err != nil {
				t.Errorf("the run directory lacks %s: %v", path, err)
			}
		}
		if _, err := os.Stat(filepath.Join(request.Directory, "head")); err == nil {
			t.Error("a group run has a top-level head/ tree")
		}
		if !strings.Contains(request.Prompt, "## 7. Reviewing several pull requests") {
			t.Error("the prompt is not the unit prompt")
		}
		raw, err := os.ReadFile(filepath.Join(request.Directory, "bundle.json"))
		if err != nil {
			return agent.Result{}, err
		}
		var b struct {
			Diff []struct{ ID, Path string } `json:"diff"`
		}
		_ = json.Unmarshal(raw, &b)
		document, err := generatetest.Document(request.Directory, func(d map[string]any) {
			listSection(d)
			sections := d["sections"].([]any)
			second := sections[1].(map[string]any)
			var hunks []any
			for _, hunk := range b.Diff {
				if hunk.Path == "src/list.go" {
					hunks = append(hunks, hunk.ID)
					listHunks = append(listHunks, hunk.ID)
				}
			}
			second["hunks"] = hunks
			second["summary"] = map[string]any{"text": "The list.", "anchors": []any{map[string]any{"type": "hunk", "id": hunks[0]}}}
			second["assessment"].(map[string]any)["reasons"] = []any{map[string]any{"text": "Lists change.", "anchors": []any{map[string]any{"type": "hunk", "id": hunks[0]}}}}
		})
		return agent.Result{Document: generatetest.ForStage(request, document), Model: "stub-model", Calls: 1, Tokens: 100}, err
	}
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
	var stages []string
	for _, request := range f.backend.Requests {
		stages = append(stages, generatetest.Stage(request))
	}
	if drafts == 0 || !slices.Equal(stages, []string{agent.StageOutline, agent.StageDetails, agent.StageContext}) {
		t.Errorf("a group review is not staged with drafts: %v, %d draft(s)", stages, drafts)
	}
	var doc groupDocument
	if err := json.Unmarshal(result.Document, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Review.PullRequest != 7 || doc.Review.Head != f.repo.Head || doc.Review.Generator.PromptVersion != prompt.UnitVersion {
		t.Errorf("review block %+v", doc.Review)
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
	if paths := doc.Index.FileComparisons[1].Changes; len(paths) != 1 || paths[0].Path != "src/shift.go" {
		t.Errorf("#8 compares %+v", paths)
	}
	summary, err := groups.Summary(context.Background(), group.ID)
	if err != nil || summary.VersionCount != 1 || !slices.Equal(summary.Reviewed, want) {
		t.Fatalf("stored summary %+v %v", summary, err)
	}
	if reviewgroups.Outdated(group.Members, summary.Reviewed, map[int]string{7: f.repo.Head, 8: f.repo.ShiftHead}) {
		t.Error("a current group review reads as outdated")
	}
	f.requireClean(t)

	// #8 leaves the group: the next version carries the sections with #7
	// only.
	f.backend.RunFunc = nil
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
// it with its evidence, and reuses a member's saved section where it keeps the
// section's ID and hunks, or holds its hunks and a stacked member's changes
// to the same files under its own ID: no details are written for it.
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
	var member struct {
		Sections []struct {
			ID    string   `json:"id"`
			Hunks []string `json:"hunks"`
		} `json:"sections"`
	}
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
	var asked []string
	f.backend.RunFunc = func(_ context.Context, request agent.Request, _ int) (agent.Result, error) {
		if generatetest.Stage(request) == agent.StageOutline {
			for _, text := range []string{"Kind of work: feature.", "Ship notes", "# Evidence about the unit's other members", "Session prompt"} {
				if !strings.Contains(request.Prompt, text) {
					t.Errorf("the bundle lacks %q", text)
				}
			}
		}
		if generatetest.Stage(request) == agent.StageDetails {
			asked = append(asked, generatetest.AskedSections(request)...)
		}
		document, err := generatetest.Document(request.Directory, func(d map[string]any) {
			generatetest.TwoSections(d)
			// The unit keeps #7's first section by its ID and hunks; the rest
			// of both members is one new section.
			first := d["sections"].([]any)[0].(map[string]any)
			first["id"] = reused
			first["hunks"] = member.Sections[0].Hunks
			second := d["sections"].([]any)[1].(map[string]any)
			var rest []string
			raw, _ := os.ReadFile(filepath.Join(request.Directory, "bundle.json"))
			var b struct {
				Diff []struct{ ID string } `json:"diff"`
			}
			_ = json.Unmarshal(raw, &b)
			for _, hunk := range b.Diff {
				if !slices.Contains(member.Sections[0].Hunks, hunk.ID) {
					rest = append(rest, hunk.ID)
				}
			}
			second["hunks"] = rest
			anchor := []any{map[string]any{"type": "hunk", "id": rest[0]}}
			second["summary"] = map[string]any{"text": "The rest of the unit.", "anchors": anchor}
			second["assessment"].(map[string]any)["reasons"] = []any{map[string]any{"text": "Small.", "anchors": anchor}}
		})
		return agent.Result{Document: generatetest.ForStage(request, document), Model: "stub-model", Calls: 1, Tokens: 100}, err
	}
	o := f.groupOptions(t, generate.GroupMember{Number: 7, Head: f.repo.Head, ReviewVersion: 1}, generate.GroupMember{Number: 8, ReviewVersion: 1})
	o.Group.MemberReviews, o.Group.MemberSections = file, sections
	o.Group.About = "Kind of work: feature.\n\nIntent:\n\n" + reviewgroups.Quote("Ship notes")
	o.Group.Evidence = reviewgroups.EvidenceText([]reviewgroups.Evidence{{Member: reviewgroups.SessionRef("s1"), Title: "Session s1", Text: reviewgroups.Quote("Session prompt")}})
	result, err := generate.Run(context.Background(), o)
	if err != nil {
		t.Fatalf("unit run: %v\n%s", err, f.progress.String())
	}
	// The second section, under its own ID, holds #7's other section and
	// otherwise only #8's changes to the same files, #8 being stacked on #7
	// (its diff holds #7's hunks), so that section stands for it too.
	if len(asked) != 0 {
		t.Errorf("details asked for %v; every section must be reused", asked)
	}
	var doc struct {
		Sections []struct {
			ID      string `json:"id"`
			Summary struct {
				Text string `json:"text"`
			} `json:"summary"`
			PullRequests []int `json:"pull_requests"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(result.Document, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Sections) != 2 || doc.Sections[0].ID != reused || doc.Sections[0].Summary.Text != "Changes the first file. Details are in #7's review." ||
		doc.Sections[1].Summary.Text != "Changes the rest of the files. Details are in #7's review." || !slices.Equal(result.ReusedSections, []string{reused, "sec_rest"}) || !slices.Contains(doc.Sections[1].PullRequests, 8) {
		t.Errorf("sections %+v", doc.Sections)
	}
	f.requireClean(t)
}

// A group's or unit's saved version with a failed section is completed as a
// pull request's is: only that section's details are written again, and the
// result is the same version, stack and all.
func TestContinueCompletesAGroupVersion(t *testing.T) {
	f := newFixture(t)
	failing := true
	without := generatetest.WithoutSection("sec_rest")
	f.backend.RunFunc = generatetest.StagedReplies(func(stage string, request agent.Request) (agent.Result, error, bool) {
		if !failing {
			return agent.Result{}, nil, false
		}
		return without(stage, request)
	})
	first, err := generate.Run(context.Background(), f.groupOptions(t))
	if err != nil {
		t.Fatalf("%v\n%s", err, f.progress.String())
	}
	if !slices.Equal(first.FailedSections, []string{"sec_rest"}) {
		t.Fatalf("failed %v", first.FailedSections)
	}
	saved := store.Version{Metadata: first.Metadata, Document: first.Document}
	failing = false
	f.backend.Requests = nil
	o := f.groupOptions(t)
	o.Continue = &saved
	result, err := generate.Run(context.Background(), o)
	if err != nil {
		t.Fatalf("%v\n%s", err, f.progress.String())
	}
	if len(f.backend.Requests) != 1 || generatetest.Stage(f.backend.Requests[0]) != agent.StageDetails || !slices.Equal(generatetest.AskedSections(f.backend.Requests[0]), []string{"sec_rest"}) {
		t.Fatalf("%d request(s)", len(f.backend.Requests))
	}
	if len(result.FailedSections) != 0 || result.Metadata != saved.Metadata {
		t.Fatalf("failed %v, metadata %+v", result.FailedSections, result.Metadata)
	}
	var before, after groupDocument
	if err := json.Unmarshal(saved.Document, &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(result.Document, &after); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(before.Stack.Members, after.Stack.Members) || len(after.Stack.Members) != 2 {
		t.Errorf("stack %+v, was %+v", after.Stack.Members, before.Stack.Members)
	}
	// The job splices the section written into the saved bytes, which stay
	// a valid stored group document.
	validator, err := review.NewDocumentValidator()
	if err != nil {
		t.Fatal(err)
	}
	spliced, err := validator.SpliceSections(saved.Document, result.Document, []string{"sec_rest"})
	if err != nil {
		t.Fatal(err)
	}
	if findings := validator.ValidateStored(spliced, nil); len(findings) > 0 {
		t.Fatalf("spliced: %v", findings)
	}
	if failed, _ := generate.Gaps(spliced); len(failed) != 0 {
		t.Fatalf("still failed %v", failed)
	}
	f.requireClean(t)
}

// A continuation writes sections with the prompts the version was written
// with: a version written under other prompts stands it down before any
// model call.
func TestContinueRefusesChangedPrompts(t *testing.T) {
	f := newFixture(t)
	without := generatetest.WithoutSection("sec_rest")
	f.backend.RunFunc = generatetest.StagedReplies(without)
	first, err := generate.Run(context.Background(), f.groupOptions(t))
	if err != nil {
		t.Fatalf("%v\n%s", err, f.progress.String())
	}
	saved := store.Version{Metadata: first.Metadata, Document: first.Document}
	saved.Metadata.PromptDigest = "written-with-other-prompts"
	f.backend.Requests = nil
	o := f.groupOptions(t)
	o.Continue = &saved
	_, err = generate.Run(context.Background(), o)
	if !errors.Is(err, generate.ErrPromptsChanged) || generate.CategoryOf(err) != generate.CategoryInput {
		t.Fatalf("err %v", err)
	}
	if len(f.backend.Requests) != 0 {
		t.Fatalf("%d model request(s)", len(f.backend.Requests))
	}
}
