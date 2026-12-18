package reviewgroups

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/discovery"
	"github.com/baum-ai/baum/internal/locallink"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewindex"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/internal/uistate"
)

type fakeRegistry []repos.Repository

func (r fakeRegistry) Repositories(context.Context) ([]repos.Repository, error) { return r, nil }

type apiFixture struct {
	store  *Store
	api    *API
	server *httptest.Server
	// mu guards changed and rescoped, which Rescope's runs after a change's
	// answer write too.
	mu      sync.Mutex
	changed int
	// rescoped are the scopers each Rescope ran.
	rescoped [][]string
	heads    map[int]string
	// closed are the pull requests Facts reads as closed unmerged.
	closed  map[int]bool
	patches []locallink.PatchRequest
	files   []locallink.FileRequest
}

func newAPI(t *testing.T) *apiFixture {
	t.Helper()
	f := &apiFixture{store: openStore(t), heads: map[int]string{}}
	f.store.Facts = func(_ context.Context, _ string, pulls []int, _, _ []string) (MemberFacts, error) {
		out := MemberFacts{Pulls: map[int]PullFacts{}}
		for _, n := range pulls {
			if f.closed[n] {
				out.Pulls[n] = PullFacts{State: "closed"}
			}
		}
		return out, nil
	}
	api := &API{
		Store:    f.store,
		Registry: fakeRegistry{{Repository: "acme/demo", Clones: []repos.Clone{{ID: "c1", Path: "/clone", Repository: "acme/demo", Available: true}}}, {Repository: "acme/other"}},
		Index: func(context.Context) (reviewindex.Snapshot, error) {
			var entries []reviewindex.Entry
			for number, head := range f.heads {
				entries = append(entries, reviewindex.Entry{PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: number, HeadSHA: head}})
			}
			return reviewindex.Snapshot{Entries: entries}, nil
		},
		Changed: func() { f.mu.Lock(); f.changed++; f.mu.Unlock() },
		Rescope: func(_ context.Context, _ string, scopers []string) {
			f.mu.Lock()
			f.rescoped = append(f.rescoped, scopers)
			f.mu.Unlock()
		},
		Patch: func(_ context.Context, request locallink.PatchRequest) (locallink.PatchResult, error) {
			f.patches = append(f.patches, request)
			if request.Head == "bbbbbbb" {
				return locallink.PatchResult{Available: true, Patch: "@@ -10,2 +12,3 @@\n a\n+b\n c\n"}, nil
			}
			return locallink.PatchResult{Available: true, Patch: "@@ -1,2 +1,3 @@\n a\n+b\n c\n"}, nil
		},
		File: func(_ context.Context, request locallink.FileRequest) (locallink.FileResult, error) {
			f.files = append(f.files, request)
			return locallink.FileResult{Available: true, Content: "package a\n"}, nil
		},
	}
	f.api = api
	t.Cleanup(api.Close)
	f.server = httptest.NewServer(api.Handler())
	t.Cleanup(f.server.Close)
	return f
}

// settle waits for the Rescope runs changes started after answering, and
// returns how often the app was told of a change and the scopers each run
// that named some ran (a run naming none only chooses again).
func (f *apiFixture) settle() (int, [][]string) {
	f.api.rescoping.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	named := [][]string{}
	for _, scopers := range f.rescoped {
		if len(scopers) > 0 {
			named = append(named, scopers)
		}
	}
	return f.changed, named
}

func (f *apiFixture) do(t *testing.T, method, path, body string) (int, []byte) {
	t.Helper()
	request, err := http.NewRequest(method, f.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	raw, _ := io.ReadAll(response.Body)
	return response.StatusCode, raw
}

func code(raw []byte) string {
	var body struct{ Code string }
	_ = json.Unmarshal(raw, &body)
	return body.Code
}

func TestCreateRefusesCrossRepositoryAndUnpickedGroups(t *testing.T) {
	f := newAPI(t)
	status, raw := f.do(t, "POST", "/api/groups", `{"name":"Mixed","members":[{"repository":"acme/demo","number":7},{"repository":"acme/other","number":8}]}`)
	if status != http.StatusBadRequest || code(raw) != CodeCrossRepository || !strings.Contains(string(raw), "not supported yet") {
		t.Fatalf("cross repository: %d %s", status, raw)
	}
	status, raw = f.do(t, "POST", "/api/groups", `{"name":"Unpicked","members":[{"repository":"acme/nope","number":7},{"repository":"acme/nope","number":8}]}`)
	if status != http.StatusBadRequest || code(raw) != CodeNotPicked {
		t.Fatalf("unpicked: %d %s", status, raw)
	}
	status, raw = f.do(t, "POST", "/api/groups", `{"name":"Alone","members":[{"repository":"acme/demo","number":7}]}`)
	if status != http.StatusBadRequest || code(raw) != CodeInvalid {
		t.Fatalf("one member: %d %s", status, raw)
	}
	if f.changed != 0 {
		t.Fatal("a refused request published a change")
	}
}

func TestGroupLifecycleOverHTTP(t *testing.T) {
	f := newAPI(t)
	status, raw := f.do(t, "POST", "/api/groups", `{"name":"Release train","members":[{"repository":"ACME/demo","number":8},{"repository":"acme/demo","number":7}]}`)
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, raw)
	}
	var created View
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if created.Repository != "acme/demo" || len(created.Members) != 2 || created.VersionCount != 0 || created.Outdated || f.changed != 1 {
		t.Fatalf("created %+v", created)
	}
	id := created.ID
	if status, raw = f.do(t, "PATCH", "/api/groups/"+id, `{"name":"Renamed","members":[7,8,9]}`); status != http.StatusOK || !strings.Contains(string(raw), `"members":[7,8,9]`) {
		t.Fatalf("update: %d %s", status, raw)
	}
	if status, _ = f.do(t, "PATCH", "/api/groups/"+id, `{"color":"red"}`); status != http.StatusBadRequest {
		t.Fatalf("unknown field: %d", status)
	}
	if status, _ = f.do(t, "GET", "/api/groups/"+id+"/document", ""); status != http.StatusNotFound {
		t.Fatalf("a group without a review served a document: %d", status)
	}
	// A review of members 7 and 8 (before 9 joined) is outdated.
	reviewed := []ReviewedMember{{Number: 7, HeadSHA: "aaaaaaa", ReviewVersion: 1}, {Number: 8, HeadSHA: "bbbbbbb", ReviewVersion: 1}}
	version := groupReview(t, "acme/demo", 1, reviewed...)
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	clip, err := os.ReadFile("../../bundle/testdata/video/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	image, video := "att_"+strings.Repeat("ab", 16), "att_"+strings.Repeat("ef", 16)
	var doc map[string]any
	_ = json.Unmarshal(version.Document, &doc)
	doc["index"] = map[string]any{"attachments": []map[string]string{{"id": image, "content_type": "image/png"}, {"id": video, "content_type": "video/mp4"}}}
	version.Document, _ = json.Marshal(doc)
	// An image the document does not list is refused.
	version.Attachments = []store.Attachment{{ID: "att_" + strings.Repeat("cd", 16), ContentType: "image/png", Bytes: png}}
	if err := f.store.Put(context.Background(), id, 0, version); err == nil {
		t.Fatal("an unlisted image was stored")
	}
	version.Attachments = []store.Attachment{{ID: image, ContentType: "image/png", Bytes: png}, {ID: video, ContentType: "video/mp4", Bytes: clip}}
	if err := f.store.Put(context.Background(), id, 0, version); err != nil {
		t.Fatal(err)
	}
	// The version's images are served as a pull request's are, a clip from
	// its file.
	for path, want := range map[string][]byte{
		"/attachments/" + image:                        png,
		"/attachments/" + image + "?version=1":         png,
		"/attachments/" + video:                        clip,
		"/attachments/att_" + strings.Repeat("cd", 16): nil,
	} {
		status, raw := f.do(t, "GET", "/api/groups/"+id+path, "")
		if (want == nil && status != http.StatusNotFound) || (want != nil && (status != http.StatusOK || string(raw) != string(want))) {
			t.Errorf("%s: %d", path, status)
		}
	}
	var list struct {
		Available bool   `json:"available"`
		Groups    []View `json:"groups"`
	}
	_, raw = f.do(t, "GET", "/api/groups", "")
	if err := json.Unmarshal(raw, &list); err != nil || !list.Available || len(list.Groups) != 1 || !list.Groups[0].Outdated || list.Groups[0].VersionCount != 1 {
		t.Fatalf("list %s", raw)
	}
	if status, _ = f.do(t, "PATCH", "/api/groups/"+id, `{"members":[7,8]}`); status != http.StatusOK {
		t.Fatal("remove a member")
	}
	f.heads = map[int]string{7: "aaaaaaa", 8: "bbbbbbb"}
	var one View
	_, raw = f.do(t, "GET", "/api/groups/"+id, "")
	if err := json.Unmarshal(raw, &one); err != nil || one.Outdated || one.Latest == nil || one.Latest.Version != 1 {
		t.Fatalf("current group %s", raw)
	}
	f.heads[8] = "ccccccc"
	if _, raw = f.do(t, "GET", "/api/groups/"+id, ""); !strings.Contains(string(raw), `"outdated":true`) {
		t.Fatalf("a moved head is not outdated: %s", raw)
	}
	if status, raw = f.do(t, "GET", "/api/groups/"+id+"/document?version=1", ""); status != http.StatusOK || !strings.Contains(string(raw), `"stack"`) {
		t.Fatalf("document: %d %s", status, raw)
	}
	if status, raw = f.do(t, "GET", "/api/groups/"+id+"/versions", ""); status != http.StatusOK || !strings.Contains(string(raw), `"version":1`) {
		t.Fatalf("versions: %d %s", status, raw)
	}
	if status, _ = f.do(t, "DELETE", "/api/groups/"+id, ""); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	if status, _ = f.do(t, "GET", "/api/groups/"+id, ""); status != http.StatusNotFound {
		t.Fatalf("a deleted group answered %d", status)
	}
}

// The patch of a file several members change comes from the member whose
// patch holds the cited hunk's range.
// A group's file is one its review cites, read at the stack's top head; a
// path it does not cite is refused without a read.
func TestFileReadsACitedPathAtTheTopHead(t *testing.T) {
	f := newAPI(t)
	g, err := f.store.Create(context.Background(), "acme/demo", "Pair", []int{7, 8})
	if err != nil {
		t.Fatal(err)
	}
	document, _ := json.Marshal(map[string]any{
		"review":  map[string]any{"repository": "acme/demo", "pull_request": 7, "version": 1},
		"stack":   map[string]any{"title": "Pair", "members": []ReviewedMember{{Number: 7, HeadSHA: "aaaaaaa", ReviewVersion: 1}, {Number: 8, HeadSHA: "bbbbbbb", ReviewVersion: 1}}},
		"summary": map[string]any{"context": map[string]any{"area": map[string]any{"text": "x", "refs": []any{map[string]any{"path": "lib/util.go", "symbol": "Util"}}}}},
		"index":   map[string]any{"hunks": []any{map[string]any{"id": "h7", "path": "a.go", "new_range": []int{1, 3}}}},
	})
	version := groupReview(t, "acme/demo", 1)
	version.Document = document
	if err := f.store.Put(context.Background(), g.ID, 0, version); err != nil {
		t.Fatal(err)
	}
	status, raw := f.do(t, "GET", "/api/groups/"+g.ID+"/file?path=lib/util.go", "")
	if status != http.StatusOK || !strings.Contains(string(raw), `"content":"package a\n"`) {
		t.Fatalf("cited context file: %d %s", status, raw)
	}
	if last := f.files[len(f.files)-1]; last.Head != "bbbbbbb" || last.Dir != "/clone" || last.Path != "lib/util.go" {
		t.Fatalf("read %+v", last)
	}
	if status, _ = f.do(t, "GET", "/api/groups/"+g.ID+"/file?path=a.go", ""); status != http.StatusOK {
		t.Fatalf("a changed file answered %d", status)
	}
	reads := len(f.files)
	if status, _ = f.do(t, "GET", "/api/groups/"+g.ID+"/file?path=secret.env", ""); status != http.StatusNotFound || len(f.files) != reads {
		t.Fatalf("an uncited path answered %d after %d reads", status, len(f.files)-reads)
	}
}

// A changed image is read after the last member that changes it and before
// the first, by its old name there when a member renamed it.
func TestMediaReadsTheGroupsFirstAndLastSide(t *testing.T) {
	f := newAPI(t)
	var read []locallink.FileRequest
	f.api.Media = func(_ context.Context, request locallink.FileRequest) (locallink.MediaResult, error) {
		read = append(read, request)
		return locallink.MediaResult{ContentType: "image/png", Content: []byte("png"), OID: "abc"}, nil
	}
	g, err := f.store.Create(context.Background(), "acme/demo", "Trio", []int{7, 8, 9})
	if err != nil {
		t.Fatal(err)
	}
	changes := func(base, path string) any {
		return map[string]any{"base_revision": base, "changes": []any{map[string]any{"path": path}}}
	}
	document, _ := json.Marshal(map[string]any{
		"review": map[string]any{"repository": "acme/demo", "pull_request": 7, "version": 1},
		"stack":  map[string]any{"title": "Trio", "members": []ReviewedMember{{Number: 7, HeadSHA: "head7"}, {Number: 8, HeadSHA: "head8"}, {Number: 9, HeadSHA: "head9"}}},
		"index": map[string]any{
			"hunks":            []any{map[string]any{"id": "h7", "path": "new.png", "old_path": "old.png"}, map[string]any{"id": "h8", "path": "new.png"}},
			"file_comparisons": []any{changes("base7", "new.png"), changes("base8", "new.png"), changes("base9", "c.go")},
		},
	})
	version := groupReview(t, "acme/demo", 1)
	version.Document = document
	if err := f.store.Put(context.Background(), g.ID, 0, version); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ query, head, path string }{
		{"path=new.png&side=after", "head8", "new.png"},
		{"path=old.png&side=before", "base7", "old.png"},
	} {
		status, raw := f.do(t, "GET", "/api/groups/"+g.ID+"/media?"+tt.query, "")
		if status != http.StatusOK || string(raw) != "png" {
			t.Fatalf("%s: %d %s", tt.query, status, raw)
		}
		if last := read[len(read)-1]; last.Head != tt.head || last.Path != tt.path || last.Dir != "/clone" {
			t.Errorf("%s read %+v", tt.query, last)
		}
	}
	reads := len(read)
	for _, query := range []string{"path=secret.png", "path=old.png&side=after", ""} {
		if status, _ := f.do(t, "GET", "/api/groups/"+g.ID+"/media?"+query, ""); status != http.StatusNotFound || len(read) != reads {
			t.Errorf("%q answered %d after %d reads", query, status, len(read)-reads)
		}
	}
}

func TestPatchPicksTheMemberHoldingTheHunk(t *testing.T) {
	f := newAPI(t)
	g, err := f.store.Create(context.Background(), "acme/demo", "Pair", []int{7, 8})
	if err != nil {
		t.Fatal(err)
	}
	document, _ := json.Marshal(map[string]any{
		"review": map[string]any{"repository": "acme/demo", "pull_request": 7, "version": 1},
		"stack":  map[string]any{"title": "Pair", "members": []ReviewedMember{{Number: 7, HeadSHA: "aaaaaaa", ReviewVersion: 1}, {Number: 8, HeadSHA: "bbbbbbb", ReviewVersion: 1}}},
		"index": map[string]any{
			"hunks": []any{
				map[string]any{"id": "h7", "path": "a.go", "new_range": []int{1, 3}}, map[string]any{"id": "h8", "path": "a.go", "new_range": []int{12, 3}},
				map[string]any{"id": "hv", "path": "vendor/x.go", "role": "vendored", "new_range": []int{1, 1}},
			},
			"file_comparisons": []any{
				map[string]any{"base_revision": "base7", "changes": []any{map[string]any{"path": "a.go", "change": "modified"}, map[string]any{"path": "vendor/x.go", "change": "added"}}},
				map[string]any{"base_revision": "base8", "changes": []any{map[string]any{"path": "a.go", "change": "modified"}}},
			},
		},
	})
	version := groupReview(t, "acme/demo", 1)
	version.Document = document
	if err := f.store.Put(context.Background(), g.ID, 0, version); err != nil {
		t.Fatal(err)
	}
	status, raw := f.do(t, "GET", "/api/groups/"+g.ID+"/patch?path=a.go&hunk=h8", "")
	if status != http.StatusOK || !strings.Contains(string(raw), "+12,3") {
		t.Fatalf("patch for h8: %d %s", status, raw)
	}
	last := f.patches[len(f.patches)-1]
	if last.Head != "bbbbbbb" || last.MergeBase != "base8" || last.Dir != "/clone" || last.Repository != "acme/demo" {
		t.Fatalf("read %+v", last)
	}
	if _, raw = f.do(t, "GET", "/api/groups/"+g.ID+"/patch?path=a.go&hunk=h7", ""); !strings.Contains(string(raw), "+1,3") {
		t.Fatalf("patch for h7: %s", raw)
	}
	if status, _ = f.do(t, "GET", "/api/groups/"+g.ID+"/patch?path=b.go", ""); status != http.StatusNotFound {
		t.Fatalf("an uncited path answered %d", status)
	}
	// A vendored file is read like any other: the bundle cuts its text only
	// over budget, and the patch is masked as stored hunks are.
	reads := len(f.patches)
	if status, raw = f.do(t, "GET", "/api/groups/"+g.ID+"/patch?path=vendor/x.go&hunk=hv", ""); status != http.StatusOK || !strings.Contains(string(raw), "+1,3") || len(f.patches) != reads+1 {
		t.Fatalf("a vendored file: %d %s after %d reads", status, raw, len(f.patches)-reads)
	}
}

// A group review an earlier release stored with tiles on its sections and
// risks is served without them.
func TestDocumentIsServedWithoutStoredTiles(t *testing.T) {
	f := newAPI(t)
	g, err := f.store.Create(context.Background(), "acme/demo", "Pair", []int{7, 8})
	if err != nil {
		t.Fatal(err)
	}
	tiles := []any{map[string]any{"id": "tile_fix", "kind": "bug-fix"}, map[string]any{"id": "tile_was", "kind": "refactor"}, map[string]any{"id": "tile_preview", "kind": "ui-preview"}}
	section := func(withTiles bool) map[string]any {
		risk := map[string]any{"id": "rsk_a"}
		section := map[string]any{"id": "sec_a", "risks": []any{risk}}
		if withTiles {
			risk["tiles"], section["tiles"] = tiles, tiles
		}
		return section
	}
	document := func(withTiles bool) []byte {
		encoded, _ := json.Marshal(map[string]any{
			"review":   map[string]any{"repository": "acme/demo", "pull_request": 7, "version": 1},
			"stack":    map[string]any{"title": "Pair", "members": []ReviewedMember{{Number: 7, HeadSHA: "aaaaaaa", ReviewVersion: 1}}},
			"sections": []any{section(withTiles)},
		})
		return encoded
	}
	version := groupReview(t, "acme/demo", 1)
	version.Document = document(true)
	if err := f.store.Put(context.Background(), g.ID, 0, version); err != nil {
		t.Fatal(err)
	}
	status, raw := f.do(t, "GET", "/api/groups/"+g.ID+"/document", "")
	if status != http.StatusOK {
		t.Fatalf("document: %d %s", status, raw)
	}
	var got, want any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(document(false), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("served %s, want %s", raw, document(false))
	}
}

// A review unit's review is read through the group routes by the unit's ID:
// each version lists the members and heads it covers, and the unit reads
// outdated once a member joins or leaves, a reviewed member closes unmerged
// or an open member's head moves, not when a member merges.
func TestUnitReviewOverHTTP(t *testing.T) {
	f := newAPI(t)
	ctx := context.Background()
	member := func(n int) Member {
		return Member{Ref: PullRequestRef(n), Method: "test", Confidence: 1, Reason: "made by the session"}
	}
	save := func(id string, members ...int) string {
		t.Helper()
		u := Unit{ID: id, Title: "Ship notes"}
		for _, n := range members {
			u.Members = append(u.Members, member(n))
		}
		saved, err := f.store.ReplaceUnits(ctx, "acme/demo", "session", []Unit{u})
		if err != nil {
			t.Fatal(err)
		}
		return saved[0].ID
	}
	id := save("", 7, 8)
	reviewed := []ReviewedMember{{Number: 7, HeadSHA: "aaaaaaa", ReviewVersion: 2}, {Number: 8, HeadSHA: "bbbbbbb", ReviewVersion: 1}}
	if err := f.store.Put(ctx, id, 0, groupReview(t, "acme/demo", 1, reviewed...)); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Put(ctx, id, 1, groupReview(t, "acme/demo", 2, reviewed[:1]...)); err != nil {
		t.Fatal(err)
	}
	status, raw := f.do(t, http.MethodGet, "/api/groups/"+id+"/versions", "")
	var versions []VersionInfo
	if err := json.Unmarshal(raw, &versions); status != http.StatusOK || err != nil || len(versions) != 2 || versions[0].Version != 2 || !reflect.DeepEqual(versions[1].Members, reviewed) || !reflect.DeepEqual(versions[0].Members, reviewed[:1]) {
		t.Fatalf("versions %d %s", status, raw)
	}
	if status, _ := f.do(t, http.MethodGet, "/api/groups/"+id+"/document?version=1", ""); status != http.StatusOK {
		t.Fatalf("document %d", status)
	}
	if err := f.store.Put(ctx, id, 2, groupReview(t, "acme/demo", 3, reviewed...)); err != nil {
		t.Fatal(err)
	}
	outdated := func() bool {
		t.Helper()
		status, raw := f.do(t, http.MethodGet, "/api/groups/"+id, "")
		var v View
		if err := json.Unmarshal(raw, &v); status != http.StatusOK || err != nil || v.ID != id || v.VersionCount != 3 {
			t.Fatalf("unit %d %s", status, raw)
		}
		return v.Outdated
	}
	f.heads = map[int]string{7: "aaaaaaa", 8: "bbbbbbb"}
	if outdated() {
		t.Fatal("a current unit reads outdated")
	}
	// The list holds the unit after the groups, with its kind and intent and
	// its latest version, as the lists and its page read it.
	status, raw = f.do(t, http.MethodGet, "/api/groups", "")
	var list struct {
		Groups []View `json:"groups"`
	}
	if err := json.Unmarshal(raw, &list); status != http.StatusOK || err != nil {
		t.Fatalf("list %d %s", status, raw)
	}
	// A unit none of whose pull requests the index lists is left out.
	quiet, err := f.store.ReplaceUnits(ctx, "acme/demo", "other", []Unit{{Title: "Old work", Members: []Member{member(40), member(41)}}})
	if err != nil {
		t.Fatal(err)
	}
	status, raw = f.do(t, http.MethodGet, "/api/groups", "")
	if err := json.Unmarshal(raw, &list); status != http.StatusOK || err != nil || slices.ContainsFunc(list.Groups, func(v View) bool { return v.ID == quiet[0].ID }) {
		t.Fatalf("list with an unlisted unit %d %s", status, raw)
	}
	listed := slices.IndexFunc(list.Groups, func(v View) bool { return v.ID == id })
	if listed < 0 || list.Groups[listed].Unit == nil || list.Groups[listed].Unit.Scoper != "session" || list.Groups[listed].VersionCount != 3 || list.Groups[listed].Outdated || !reflect.DeepEqual(list.Groups[listed].Members, []int{7, 8}) {
		t.Fatalf("listed unit %s", raw)
	}
	// #8 merged: its head is no longer known.
	f.heads = map[int]string{7: "aaaaaaa"}
	if outdated() {
		t.Fatal("a merged member made the unit outdated")
	}
	// #8 closed unmerged: the review still covers it.
	f.closed = map[int]bool{8: true}
	if !outdated() {
		t.Fatal("a reviewed member closing unmerged left the unit current")
	}
	f.closed = nil
	f.heads[7] = "ccccccc"
	if !outdated() {
		t.Fatal("a push left the unit current")
	}
	f.heads = map[int]string{7: "aaaaaaa", 9: "ddddddd"}
	save(id, 7, 8, 9)
	if !outdated() {
		t.Fatal("a member joining left the unit current")
	}
	save(id, 7)
	if !outdated() {
		t.Fatal("a member leaving left the unit current")
	}
}

// A unit no longer shown, not chosen or removed, keeps its saved reviews
// readable: its page, versions and documents answer, read only, and its
// members; one without saved versions is not found.
func TestSavedReviewsOfAUnitNoLongerShownStayReadable(t *testing.T) {
	f := newAPI(t)
	ctx := context.Background()
	pulls := []Member{{Ref: PullRequestRef(7)}, {Ref: PullRequestRef(8)}}
	session, err := f.store.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "Ship notes", Members: pulls}})
	if err != nil {
		t.Fatal(err)
	}
	id := session[0].ID
	if err := f.store.Put(ctx, id, 0, groupReview(t, "acme/demo", 1, ReviewedMember{Number: 7, HeadSHA: "aaaaaaa", ReviewVersion: 1})); err != nil {
		t.Fatal(err)
	}
	units := &UnitsAPI{Store: f.store}
	readable := func(when string, want bool) {
		t.Helper()
		status, raw := f.do(t, http.MethodGet, "/api/groups/"+id, "")
		var v View
		_ = json.Unmarshal(raw, &v)
		if want && (status != http.StatusOK || !v.ReadOnly || v.Unit == nil || v.VersionCount != 1) || !want && status != http.StatusNotFound {
			t.Fatalf("%s: page %d %s", when, status, raw)
		}
		for _, path := range []string{"/versions", "/document", "/document?version=1"} {
			if status, raw := f.do(t, http.MethodGet, "/api/groups/"+id+path, ""); want != (status == http.StatusOK) {
				t.Fatalf("%s: %s %d %s", when, path, status, raw)
			}
		}
		rec := httptest.NewRecorder()
		units.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+id, nil))
		if want != (rec.Code == http.StatusOK) || want && (strings.Contains(rec.Body.String(), `"alternatives"`) || !strings.Contains(rec.Body.String(), `"Ship notes"`)) {
			t.Fatalf("%s: unit %d %s", when, rec.Code, rec.Body)
		}
	}
	// Chosen and shown: not read only.
	if status, raw := f.do(t, http.MethodGet, "/api/groups/"+id, ""); status != http.StatusOK || strings.Contains(string(raw), `"read_only"`) {
		t.Fatalf("shown %d %s", status, raw)
	}
	// An issue unit holding the same open work wins the choice.
	if _, err := f.store.ReplaceUnits(ctx, "acme/demo", "issue", []Unit{{Title: "Notes", Members: pulls}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ChooseUnits(ctx, "acme/demo", openPulls(7, 8)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Unit(ctx, id); !errors.Is(err, ErrUnitNotFound) {
		t.Fatalf("the session unit is still shown: %v", err)
	}
	readable("not chosen", true)
	// Nothing changes it from its page: approving and reviewing read shown
	// units only (Store.Unit, Reviewable).
	refused := func(when string) {
		t.Helper()
		if _, err := f.store.Unit(ctx, id); !errors.Is(err, ErrUnitNotFound) {
			t.Fatalf("%s: approval reads it: %v", when, err)
		}
		if _, _, err := f.store.Reviewable(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: a review job reads it: %v", when, err)
		}
	}
	refused("not chosen")
	// Its scoper removes it.
	if _, err := f.store.ReplaceUnits(ctx, "acme/demo", "session", nil); err != nil {
		t.Fatal(err)
	}
	readable("removed", true)
	refused("removed")
	for _, change := range []struct{ method, path, body string }{
		{http.MethodPatch, "/api/groups/" + id, `{"name":"Mine"}`},
		{http.MethodPost, "/api/groups/" + id + "/use", `{}`},
		{http.MethodPost, "/api/groups/" + id + "/split", `{"name":"Part","members":[{"type":"pull_request","id":"7"}]}`},
	} {
		if status, raw := f.do(t, change.method, change.path, change.body); status != http.StatusNotFound {
			t.Fatalf("%s %s on a removed unit: %d %s", change.method, change.path, status, raw)
		}
	}
	// A unit not shown without saved versions is not found.
	week, err := f.store.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{{Title: "Week", Members: pulls}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ChooseUnits(ctx, "acme/demo", openPulls(7, 8)); err != nil {
		t.Fatal(err)
	}
	id = week[0].ID
	readable("never saved", false)
}

// A unit combined into another leads to it, as before: its page is not
// opened read only, though it has saved versions.
func TestACombinedUnitWithSavedReviewsIsNotOpenedReadOnly(t *testing.T) {
	f := newAPI(t)
	ctx := context.Background()
	made, err := f.store.ReplaceUnits(ctx, "acme/demo", "session", []Unit{
		{Title: "A", Members: []Member{{Ref: PullRequestRef(1)}, {Ref: PullRequestRef(2)}}},
		{Title: "B", Members: []Member{{Ref: PullRequestRef(3)}, {Ref: PullRequestRef(4)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Put(ctx, made[1].ID, 0, groupReview(t, "acme/demo", 1, ReviewedMember{Number: 3, HeadSHA: "aaaaaaa", ReviewVersion: 1})); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.Combine(ctx, made[0].ID, made[1].ID); err != nil {
		t.Fatal(err)
	}
	if status, raw := f.do(t, http.MethodGet, "/api/groups/"+made[1].ID, ""); status != http.StatusNotFound {
		t.Fatalf("combined unit's page %d %s", status, raw)
	}
	rec := httptest.NewRecorder()
	(&UnitsAPI{Store: f.store}).Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+made[1].ID, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"combined_into":{"id":"`+made[0].ID) {
		t.Fatalf("combined unit %d %s", rec.Code, rec.Body)
	}
	// The unit it went into is shown no more: the combined unit's saved
	// reviews open read only, as they lead nowhere.
	if _, err := f.store.db.ExecContext(ctx, `UPDATE units SET chosen=0 WHERE id=?`, made[0].ID); err != nil {
		t.Fatal(err)
	}
	status, raw := f.do(t, http.MethodGet, "/api/groups/"+made[1].ID, "")
	var v View
	if err := json.Unmarshal(raw, &v); status != http.StatusOK || err != nil || !v.ReadOnly {
		t.Fatalf("combined into a unit not shown: %d %s", status, raw)
	}
}

// The lists, pages and approvals keep to units of two or more pull requests
// a review reads: open ones, and merged ones with a saved review. A unit a
// person's change leaves with one opens read only while it has saved
// reviews, and is no unit otherwise; it is offered as no other grouping.
func TestOnlyUnitsOfTwoPullRequestsAreListedOpenedAndApproved(t *testing.T) {
	f := newAPI(t)
	ctx := context.Background()
	f.closed = map[int]bool{11: true}
	reviewed := map[int]bool{}
	f.store.Facts = func(_ context.Context, _ string, pulls []int, _, _ []string) (MemberFacts, error) {
		out := MemberFacts{Pulls: map[int]PullFacts{}}
		for _, n := range pulls {
			switch {
			case f.closed[n]:
				out.Pulls[n] = PullFacts{State: StateClosed}
			case n == 13:
				out.Pulls[n] = PullFacts{State: StateMerged}
			default:
				out.Pulls[n] = PullFacts{State: "open"}
			}
		}
		return out, nil
	}
	f.store.Reviewed = func(context.Context, string) (map[int]bool, error) { return reviewed, nil }
	for n := 7; n <= 19; n++ {
		f.heads[n] = "aaaaaaa"
	}
	pulls := func(numbers ...int) []Member {
		out := []Member{}
		for _, n := range numbers {
			out = append(out, Member{Ref: PullRequestRef(n)})
		}
		return out
	}
	saved, err := f.store.ReplaceUnits(ctx, "acme/demo", "session", []Unit{
		{Title: "Two open", Members: pulls(7, 8)},
		{Title: "One", Members: pulls(9)},
		{Title: "One closed", Members: pulls(10, 11)},
		{Title: "One merged", Members: pulls(12, 13)},
		{Title: "Reviewed", Members: pulls(14, 15)},
		{Title: "Unreviewed", Members: pulls(16, 17)},
		{Title: "Three", Members: pulls(18, 19, 13)},
	})
	if err != nil {
		t.Fatal(err)
	}
	byTitle := map[string]string{}
	for _, u := range saved {
		byTitle[u.Title] = u.ID
	}
	// unread are the listed units' merged members without a saved review,
	// by name: the edit dialogs count neither them nor closed ones.
	unread := map[string][]int{}
	listed := func() []string {
		t.Helper()
		status, raw := f.do(t, http.MethodGet, "/api/groups", "")
		var body struct {
			Groups []View `json:"groups"`
		}
		if status != http.StatusOK || json.Unmarshal(raw, &body) != nil {
			t.Fatalf("list %d %s", status, raw)
		}
		names := []string{}
		for _, v := range body.Groups {
			names = append(names, v.Name)
			unread[v.Name] = v.Unit.Unread
		}
		slices.Sort(names)
		return names
	}
	if got := listed(); !slices.Equal(got, []string{"Reviewed", "Three", "Two open", "Unreviewed"}) || !slices.Equal(unread["Three"], []int{13}) {
		t.Fatalf("listed %v, unread %v", got, unread)
	}
	// The merged member counts once it has a saved review.
	reviewed[13] = true
	if got := listed(); !slices.Equal(got, []string{"One merged", "Reviewed", "Three", "Two open", "Unreviewed"}) || len(unread["Three"]) != 0 {
		t.Fatalf("listed with #13 reviewed %v, unread %v", got, unread)
	}
	f.api.Reviews = &uistate.Store{Path: filepath.Join(appdbtest.TempDir(t), "app.sqlite")}
	if status, raw := f.do(t, http.MethodPost, "/api/groups/"+byTitle["One"]+"/approve", `{"version":1}`); status != http.StatusNotFound {
		t.Fatalf("approving a unit of one pull request: %d %s", status, raw)
	}
	// A person's change leaves "Reviewed" and "Unreviewed" with one pull
	// request each: the first, with a saved review, opens read only; the
	// other is no unit.
	if err := f.store.Put(ctx, byTitle["Reviewed"], 0, groupReview(t, "acme/demo", 1, ReviewedMember{Number: 14, HeadSHA: "aaaaaaa", ReviewVersion: 1})); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Reviewed", "Unreviewed"} {
		if status, raw := f.do(t, http.MethodPatch, "/api/groups/"+byTitle[title], `{"members":[`+map[string]string{"Reviewed": "14", "Unreviewed": "16"}[title]+`]}`); status != http.StatusOK {
			t.Fatalf("leaving %s with one: %d %s", title, status, raw)
		}
	}
	status, raw := f.do(t, http.MethodGet, "/api/groups/"+byTitle["Reviewed"], "")
	var v View
	if status != http.StatusOK || json.Unmarshal(raw, &v) != nil || !v.ReadOnly {
		t.Fatalf("a unit left with one and saved reviews: %d %s", status, raw)
	}
	units := (&UnitsAPI{Store: f.store}).Handler()
	rec := httptest.NewRecorder()
	units.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+byTitle["Unreviewed"], nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"not_a_unit"`) {
		t.Fatalf("a unit left with one: %d %s", rec.Code, rec.Body)
	}
	if got := listed(); !slices.Equal(got, []string{"One merged", "Three", "Two open"}) {
		t.Fatalf("listed after the changes %v", got)
	}
	// Another grouping of one pull request is not offered.
	if _, err := f.store.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{{Title: "Week", Members: pulls(7, 8)}, {Title: "Day", Members: pulls(7)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ChooseUnits(ctx, "acme/demo", openPulls(7, 8)); err != nil {
		t.Fatal(err)
	}
	two, err := f.store.Unit(ctx, byTitle["Two open"])
	if err != nil {
		t.Fatal(err)
	}
	alternatives, err := f.store.Alternatives(ctx, two)
	if err != nil || len(alternatives) != 1 || alternatives[0].Title != "Week" {
		t.Fatalf("alternatives %+v %v", alternatives, err)
	}
}
