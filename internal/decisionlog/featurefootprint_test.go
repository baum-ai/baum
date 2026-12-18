package decisionlog

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

// A footprint counts code, tests and migrations only; each pull request
// and each session on its own weighs 1 over its counted files; the same
// placements give the same rows, written once; a merge moves the merged
// feature's weight to the one it went into, and a split takes it away.
func TestFeatureFootprints(t *testing.T) {
	f := newFeatureFixture(t)
	ctx := context.Background()
	version := f.live()
	f.pull(1, "Export", t0, "h1", nil)
	f.pull(2, "Export more", t0.Add(time.Minute), "h2", nil)
	f.pull(3, "Import", t0.Add(2*time.Minute), "h3", nil)
	f.pull(4, "Docs only", t0.Add(3*time.Minute), "h4", nil)
	f.feature(version, "export", 1, 2, 4)
	f.feature(version, "import", 3)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["pkg/export.go","pkg/export_test.go","README.md","docs/export.md"]' WHERE number=1`)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["pkg/export.go"]' WHERE number=2`)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["pkg/export.go","pkg/sub/import.go"]' WHERE number=3`)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='["docs/guide.md"]' WHERE number=4`)
	f.saveSession("own", "pkg/sub/csv.go", "notes.md")
	f.exec(`INSERT INTO feature_session(version_id, repository, agent, session_id, feature_id, assigned_at) VALUES (?,?,'claude-code','own','export',0)`, version, repo)

	if n, err := f.store.RefreshFootprints(ctx, repo); err != nil || n != 2 {
		t.Fatalf("first refresh wrote %d %v", n, err)
	}
	footprint, related, err := f.store.FeatureFootprint(ctx, "export")
	if err != nil {
		t.Fatal(err)
	}
	type file struct {
		path   string
		weight float64
		pulls  []int
	}
	var got []file
	for _, each := range footprint.Files {
		got = append(got, file{each.Path, each.Weight, each.PullRequests})
	}
	want := []file{{"pkg/export.go", 1.5, []int{1, 2}}, {"pkg/sub/csv.go", 1, []int{}}, {"pkg/export_test.go", 0.5, []int{1}}}
	if !slices.EqualFunc(got, want, func(a, b file) bool {
		return a.path == b.path && a.weight == b.weight && slices.Equal(a.pulls, b.pulls)
	}) {
		t.Fatalf("files %+v, want %+v", got, want)
	}
	if footprint.Weight != 3 || footprint.FileCount != 3 {
		t.Fatalf("footprint %+v", footprint)
	}
	stored, err := f.store.footprints(ctx, version, repo, "export")
	if err != nil || !slices.Equal(stored["export"][2].Decisions, []string{"d-own"}) {
		t.Fatalf("stored %+v %v", stored, err)
	}
	// Each folder holds the files directly in it.
	type folder struct {
		path   string
		weight float64
		files  int
	}
	var folders []folder
	for _, each := range footprint.Folders {
		folders = append(folders, folder{each.Path, each.Weight, each.Files})
	}
	if want := []folder{{"pkg", 2, 2}, {"pkg/sub", 1, 1}}; !slices.Equal(folders, want) {
		t.Fatalf("folders %+v, want %+v", folders, want)
	}
	if len(related) != 1 || related[0].ID != "import" || related[0].Shared != 0.5 || related[0].Files != 1 {
		t.Fatalf("related %+v", related)
	}

	// Nothing changed: nothing is written.
	if n, err := f.store.RefreshFootprints(ctx, repo); err != nil || n != 0 {
		t.Fatalf("second refresh wrote %d %v", n, err)
	}

	// Merged: import's weight joins export's, and import keeps none.
	expected := map[string]int64{"export": int64(f.membership("export")), "import": int64(f.membership("import"))}
	if done, err := f.store.mergeFeature(ctx, version, repo, "export", "import", expected, AreaChange{}, f.clock.now); err != nil || !done {
		t.Fatalf("merge %v %v", done, err)
	}
	if n, err := f.store.RefreshFootprints(ctx, repo); err != nil || n != 2 {
		t.Fatalf("refresh after merge wrote %d %v", n, err)
	}
	footprint, related, err = f.store.FeatureFootprint(ctx, "export")
	if err != nil || footprint.Weight != 4 || footprint.Files[0].Weight != 2 || !slices.Equal(footprint.Files[0].PullRequests, []int{1, 2, 3}) || len(related) != 0 {
		t.Fatalf("merged footprint %+v related %+v %v", footprint, related, err)
	}
	if f.count(`SELECT COUNT(*) FROM feature_footprint WHERE feature_id='import'`) != 0 {
		t.Fatal("the merged feature kept its footprint")
	}

	// Split off: pull request 3 moves to a feature of its own.
	f.feature(version, "split")
	f.exec(`UPDATE feature_pull SET feature_id='split' WHERE number=3`)
	if _, err := f.store.RefreshFootprints(ctx, repo); err != nil {
		t.Fatal(err)
	}
	footprint, related, err = f.store.FeatureFootprint(ctx, "split")
	if err != nil || footprint.Weight != 1 || len(footprint.Files) != 2 || len(related) != 1 || related[0].ID != "export" {
		t.Fatalf("split footprint %+v related %+v %v", footprint, related, err)
	}
}

// The detail lists the heaviest files only, and counts them all.
func TestFootprintViewKeepsTheHeaviestFiles(t *testing.T) {
	var files []FootprintFile
	for i := range FootprintShownFiles + 50 {
		files = append(files, FootprintFile{Path: fmt.Sprintf("f%03d.go", i), Weight: float64(i), PullRequests: []int{i}})
	}
	view := footprintView(files)
	if view.FileCount != FootprintShownFiles+50 || len(view.Files) != FootprintShownFiles || view.Files[0].Path != "f149.go" ||
		len(view.Folders) != 1 || view.Folders[0].Path != "." || view.Folders[0].Files != FootprintShownFiles+50 {
		t.Fatalf("view %d files, first %+v, folders %+v", len(view.Files), view.Files[0], view.Folders)
	}
}
