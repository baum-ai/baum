package decisionlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baum-ai/baum/features/areas"
	"github.com/baum-ai/baum/internal/locallink/linktest"
	"github.com/baum-ai/baum/internal/repos"
)

// The map viewed from branches: code only on an open pull request is apart
// from the gaps on the default branch and real on its branch, where paths
// can be added; elsewhere they are said to be only on that branch, and on
// no open branch once it closes unmerged, still kept. A local branch
// without a pull request is read from the clone.
func TestAreasViewedFromBranches(t *testing.T) {
	f, _, clone, _ := areaSetup(t)
	f.areas(clone)
	// Pull requests 1 and 2 merged; 3 is open on branch-3 with code main
	// lacks.
	f.exec(`UPDATE pull_request SET state='closed', merged_at=updated_at WHERE number IN (1, 2)`)
	f.pull(3, "Sync", t0, "h3", []string{"app/sync/sync.go"})
	f.feature(f.live(), "sync", 3)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["app/sync/sync.go"]' WHERE number=3`)
	f.footprints()
	if _, err := f.store.RefreshAreaMembers(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	// A fork's pull request on a branch of the same name is its own.
	f.pull(4, "Fork", t0, "h4", []string{"fork/only.go"})
	f.exec(`UPDATE pull_request SET cross_repository=1, head_ref='branch-3' WHERE number=4`)
	// A local branch with no pull request.
	linktest.Git(t, clone, "checkout", "-q", "-b", "local-x")
	if err := os.MkdirAll(filepath.Join(clone, "app/local"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone, "app/local/x.go"), []byte("package local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// An empty file is in the branch's tree too.
	if err := os.WriteFile(filepath.Join(clone, "app/local/__init__.py"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	linktest.Git(t, clone, "add", ".")
	linktest.Git(t, clone, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "local")
	linktest.Git(t, clone, "checkout", "-q", "main")

	handler := (&Timeline{Store: f.store, Login: func(context.Context) string { return "paul" },
		Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: []repos.Repository{{Repository: repo,
			Clones: []repos.Clone{{Path: clone, Repository: repo, Available: true}}}}}}).Handler()
	do := func(method, target, body string, out any) {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
		if w.Code != 200 {
			t.Fatalf("%s %s: %d %s", method, target, w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	view := func(branch string) AreasView {
		t.Helper()
		var v AreasView
		do("GET", "/api/timeline/areas?repository="+repo+"&branch="+branch, "", &v)
		return v
	}
	ids := func(list []AreaFeature) []string {
		var out []string
		for _, a := range list {
			out = append(out, a.ID)
		}
		return out
	}
	elsewhere := func(v AreasView, name string) []AreaPath {
		for _, a := range v.Areas {
			if a.Name == name {
				return a.Elsewhere
			}
		}
		t.Fatalf("no area %s", name)
		return nil
	}

	// On main, the open pull request's feature is not a gap but apart.
	main := view("")
	if main.Branch != "" || main.DefaultBranch != "main" || !slices.Equal(ids(main.NotOnBranch.Features), []string{"sync"}) ||
		slices.Contains(ids(main.Unmapped.Features), "sync") || main.NotOnBranch.Weight != 1 || main.Unmapped.Weight != 0 {
		t.Fatalf("main view %+v", main)
	}
	if !slices.Equal(main.Branches, []AreaBranch{{Name: "branch-3 (#4)", Pull: 4, Title: "Fork", Fork: true}, {Name: "branch-3", Pull: 3, Title: "Sync"}, {Name: "local-x"}}) {
		t.Fatalf("branches %+v", main.Branches)
	}
	var tree struct{ Groups []AreaGroup }
	do("GET", "/api/timeline/areas/features?repository="+repo+"&per=5", "", &tree)
	last := tree.Groups[len(tree.Groups)-1]
	if !last.NotOnBranch || last.Count != 1 || last.Features[0].ID != "sync" {
		t.Fatalf("groups %+v", tree.Groups)
	}
	// On its branch the code is real: under no area there.
	onBranch := view("branch-3")
	if onBranch.Branch != "branch-3" || !slices.Equal(ids(onBranch.Unmapped.Features), []string{"sync"}) || len(onBranch.NotOnBranch.Features) != 0 {
		t.Fatalf("branch view %+v", onBranch)
	}
	// An unknown branch is the default branch.
	if v := view("gone"); v.Branch != "" || len(v.NotOnBranch.Features) != 1 {
		t.Fatalf("unknown branch %+v", v)
	}

	// Added on its branch, the path is no unknown one; the feature follows
	// it on main too.
	inbox := f.areaID("Inbox")
	var answer struct {
		Unknown   []string   `json:"unknown_paths"`
		Elsewhere []AreaPath `json:"elsewhere"`
	}
	do("PATCH", "/api/timeline/areas/"+inbox+"?branch=branch-3", `{"add_paths":["app/sync"]}`, &answer)
	if len(answer.Unknown) != 0 || len(answer.Elsewhere) != 0 {
		t.Fatalf("answer on its branch %+v", answer)
	}
	if f.primary("sync") != inbox {
		t.Fatal("the feature did not follow its code into the area")
	}
	main = view("")
	if got := elsewhere(main, "Inbox"); !slices.EqualFunc(got, []AreaPath{{Path: "app/sync", Branches: []string{"branch-3"}}}, pathEqual) {
		t.Fatalf("elsewhere on main %+v", got)
	}
	if len(main.NotOnBranch.Features) != 0 || !slices.Contains(ids(main.Areas[slices.IndexFunc(main.Areas, func(a AreaView) bool { return a.ID == inbox })].Features), "sync") {
		t.Fatalf("main view after the edit %+v", main)
	}
	// From main, a local branch's path is said to be on it; a typo is on none.
	do("PATCH", "/api/timeline/areas/"+inbox, `{"add_paths":["app/local","nowhere"]}`, &answer)
	if !slices.Equal(answer.Unknown, []string{"nowhere"}) ||
		!slices.EqualFunc(answer.Elsewhere, []AreaPath{{Path: "app/local", Branches: []string{"local-x"}}}, pathEqual) {
		t.Fatalf("answer on main %+v", answer)
	}
	do("PATCH", "/api/timeline/areas/"+inbox+"?branch=local-x", `{"add_paths":["app/local/__init__.py"]}`, &answer)
	if len(answer.Unknown) != 0 || len(answer.Elsewhere) != 0 {
		t.Fatalf("an empty file on the local branch %+v", answer)
	}
	do("PATCH", "/api/timeline/areas/"+inbox, `{"remove_paths":["app/local/__init__.py"]}`, &answer)
	// Viewed from the local branch, its tree is read from the clone: main's
	// paths it holds are there, the pull request's are not.
	local := view("local-x")
	if got := elsewhere(local, "Inbox"); local.Branch != "local-x" ||
		!slices.EqualFunc(got, []AreaPath{{Path: "app/sync", Branches: []string{"branch-3"}}, {Path: "nowhere", Branches: []string{}}}, pathEqual) {
		t.Fatalf("local view %+v %+v", local.Branch, got)
	}

	// A pull request whose head the clone holds is its head's tree: a file
	// it deletes is not on it.
	linktest.Git(t, clone, "checkout", "-q", "-b", "branch-5", "main")
	linktest.Git(t, clone, "rm", "-q", "app/inbox/inbox.go")
	linktest.Git(t, clone, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "five")
	head5 := strings.TrimSpace(linktest.Git(t, clone, "rev-parse", "HEAD"))
	linktest.Git(t, clone, "checkout", "-q", "main")
	f.pull(5, "Five", t0, head5, nil)
	if got := elsewhere(view("branch-5"), "Inbox"); !slices.ContainsFunc(got, func(p AreaPath) bool {
		return p.Path == "app/inbox" && slices.Equal(p.Branches, []string{"main"})
	}) {
		t.Fatalf("a path the pull request deletes %+v", got)
	}
	// Merged since the clone last fetched, a pull request's files are on
	// the default branch.
	f.pull(6, "Merged", t0, "h6", []string{"app/merged/m.go"})
	f.exec(`UPDATE pull_request SET state='closed', merged_at=?, merge_commit_sha=? WHERE number=6`, f.clock.now.UnixMilli(), strings.Repeat("ab", 20))
	do("PATCH", "/api/timeline/areas/"+inbox, `{"add_paths":["app/merged"]}`, &answer)
	if len(answer.Unknown) != 0 || len(answer.Elsewhere) != 0 {
		t.Fatalf("a merged pull request's path %+v", answer)
	}
	// A local branch not committed to lately is not offered.
	linktest.Git(t, clone, "checkout", "-q", "-b", "stale", "main")
	stale := exec.Command("git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "old")
	stale.Dir, stale.Env = clone, append(os.Environ(), "GIT_COMMITTER_DATE=2020-01-01T00:00:00Z")
	if out, err := stale.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	linktest.Git(t, clone, "checkout", "-q", "main")
	if slices.ContainsFunc(view("").Branches, func(b AreaBranch) bool { return b.Name == "stale" }) {
		t.Fatal("a stale local branch offered")
	}
	// Code no branch holds, such as files since deleted, is in neither
	// group.
	nowhere, err := f.store.AreasView(context.Background(), repo, func(string) bool { return false }, func(string) bool { return false })
	if err != nil || len(nowhere.NotOnBranch.Features) != 0 || nowhere.NotOnBranch.Weight != 0 || len(nowhere.NotOnBranch.Folders) != 0 {
		t.Fatalf("code on no branch %+v %v", nowhere.NotOnBranch, err)
	}

	// Closed unmerged, the branch's paths stay, on no open branch.
	f.exec(`UPDATE pull_request SET state='closed' WHERE number=3`)
	main = view("")
	if got := elsewhere(main, "Inbox"); !slices.ContainsFunc(got, func(p AreaPath) bool { return p.Path == "app/sync" && len(p.Branches) == 0 }) {
		t.Fatalf("closed branch's path %+v", got)
	}
	if slices.ContainsFunc(main.Branches, func(b AreaBranch) bool { return b.Name == "branch-3" }) {
		t.Fatalf("closed branch offered %+v", main.Branches)
	}
}

func pathEqual(a, b AreaPath) bool { return a.Path == b.Path && slices.Equal(a.Branches, b.Branches) }

// Model passes read the default branch only: they never propose a path
// only a branch holds, never take one from an area, even a large one whose
// paths a person did not pin, and renames on main leave it be.
func TestModelPassesLeaveBranchPaths(t *testing.T) {
	f, remote, clone, _ := areaSetup(t)
	f.areas(clone)
	inbox := f.areaID("Inbox")
	f.exec(`UPDATE feature_area SET paths_json='["app/inbox","app/sync"]', pinned_json='[]' WHERE id=?`, inbox)
	has := areas.Tree([]string{"app/inbox/inbox.go", "app/reviews/review.go"})
	plan := areaPlan{has: has, weight: map[string]float64{"app/inbox": 1}, large: map[string]bool{inbox: true}, version: f.live(),
		who: AreaChange{Actor: ActorModel}, now: f.clock.now}
	err := f.store.areaEdit(context.Background(), repo, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		_, _, err := plan.apply(context.Background(), tx, repo, byID, areas.Reply{Areas: []areas.Suggested{
			{Name: "Sync", Paths: []string{"app/sync", "app/inbox"}},
			{Name: "Branch only", Paths: []string{"app/local"}},
		}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	list, _ := f.store.FeatureAreas(context.Background(), repo)
	for _, a := range list {
		switch {
		case a.ID == inbox && !slices.Equal(a.Paths, []string{"app/sync"}):
			t.Fatalf("inbox kept %v", a.Paths)
		case a.Name == "Sync" && !slices.Equal(a.Paths, []string{"app/inbox"}):
			t.Fatalf("sync took %v", a.Paths)
		case a.Name == "Branch only":
			t.Fatal("an area of branch-only paths was made")
		}
	}

	// A commit on main: rename following leaves the branch's path be.
	if err := os.WriteFile(filepath.Join(remote, "lib/more.go"), []byte("package lib\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linktest.Git(t, remote, "add", ".")
	linktest.Git(t, remote, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "more")
	linktest.Git(t, clone, "fetch", "-q", "origin")
	report := f.areas(clone)
	list, _ = f.store.FeatureAreas(context.Background(), repo)
	i := slices.IndexFunc(list, func(a FeatureArea) bool { return a.ID == inbox })
	if report.Gone != 0 || !slices.Contains(list[i].Paths, "app/sync") {
		t.Fatalf("after main moved %+v %v", report, list[i].Paths)
	}
}
