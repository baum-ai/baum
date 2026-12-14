package repos

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
)

func TestSettingsCheckedTidiesTileSettings(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   *TileSettings
		want *TileSettings
		fail string
	}{
		{name: "none", in: nil},
		{name: "empty settings are none", in: &TileSettings{Types: []string{}}},
		{name: "repeats and blanks dropped", in: &TileSettings{Types: []string{"env_vars", " env_vars ", ""}}, want: &TileSettings{Types: []string{"env_vars"}}},
		{name: "not a type's name", in: &TileSettings{Types: []string{"Bad Name"}}, fail: "is not a saved tile type's name"},
		{name: "too many types", in: &TileSettings{Types: []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}}, fail: "9 tile types are saved; the most is 8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Settings{Tiles: tc.in}.Checked()
			if tc.fail != "" {
				if !errors.Is(err, ErrInvalidSettings) || !strings.Contains(err.Error(), tc.fail) {
					t.Fatalf("got %+v, %v; want a refusal containing %q", got.Tiles, err, tc.fail)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.want == nil && got.Tiles != nil:
				t.Fatalf("got %+v, want none", got.Tiles)
			case tc.want != nil && (got.Tiles == nil || !slices.Equal(got.Tiles.Types, tc.want.Types)):
				t.Fatalf("got %+v, want %+v", got.Tiles, tc.want)
			}
		})
	}
}

// The routes save a repository's pinned tile types with the host's reason
// for a refusal, and drop the tile grid's text and pins an older app sends.
func TestTileSettingsAreSavedByTheRoutesWithTheHostsReason(t *testing.T) {
	ctx := context.Background()
	r := registry(t)
	h := r.Handler()
	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	if _, e := r.Pick(ctx, "owner/repo", nil); e != nil {
		t.Fatal(e)
	}
	const route = "/api/repositories/owner/repo/settings"
	w := do("PUT", route, `{"automatic":null,"tiles":{"types":["env_vars","env_vars"],"text":" Lead with the schema. ","pins":["schema_change"]}}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"tiles":{"types":["env_vars"]}`) {
		t.Fatal(w.Code, w.Body)
	}
	w = do("PUT", route, `{"automatic":null,"tiles":{"types":["Bad Name"]}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "is not a saved tile type's name") || strings.Contains(w.Body.String(), "invalid repository settings") {
		t.Fatal(w.Code, w.Body)
	}
	if s, _, _ := r.RepositorySettings(ctx, "owner/repo"); s.Tiles == nil || !slices.Equal(s.Tiles.Types, []string{"env_vars"}) {
		t.Errorf("a refused save changed the stored settings: %+v", s.Tiles)
	}
	if w = do("PUT", route, `{"automatic":null}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if s, _, _ := r.RepositorySettings(ctx, "owner/repo"); s.Tiles == nil {
		t.Error("leaving tiles out cleared them")
	}
	if w = do("PUT", route, `{"automatic":null,"tiles":null}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if s, _, _ := r.RepositorySettings(ctx, "owner/repo"); s.Tiles != nil {
		t.Errorf("tiles %+v", s.Tiles)
	}
	// A save through the transaction the proposals use checks too.
	_, e := r.UpdateRepositoryIf(ctx, "owner/repo", func(s Settings) (Settings, error) {
		s.Tiles = &TileSettings{Types: []string{"Bad Name"}}
		return s, nil
	})
	if !errors.Is(e, ErrInvalidSettings) {
		t.Fatal(e)
	}
	if w = do("POST", "/api/repositories", `{"repository":"owner/other","settings":{"automatic":null,"tiles":{"types":["Bad Name"]}}}`); w.Code != http.StatusBadRequest {
		t.Fatal(w.Code, w.Body)
	}
}

// A repository turns review unit scopers on as a set; a save that leaves
// it out keeps it, an older app's single scoper turns that one on, and an
// unknown one is refused.
func TestUnitScopersAreSavedByTheRoutes(t *testing.T) {
	ctx := context.Background()
	r := registry(t)
	h := r.Handler()
	do := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("PUT", "/api/repositories/owner/repo/settings", strings.NewReader(body)))
		return w
	}
	scopers := func() []string {
		s, _, _ := r.RepositorySettings(ctx, "owner/repo")
		return s.Scopers()
	}
	if _, e := r.Pick(ctx, "owner/repo", nil); e != nil {
		t.Fatal(e)
	}
	// Agent sessions and issues and projects are on by default; sprints
	// and features are not.
	if got := scopers(); !slices.Equal(got, []string{"session", "issue", "project"}) {
		t.Fatal(got)
	}
	if w := do(`{"automatic":null,"unit_scopers":["feature","session","feature"]}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"unit_scopers":["session","feature"]`) {
		t.Fatal(w.Code, w.Body)
	}
	if w := do(`{"automatic":false}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if got := scopers(); !slices.Equal(got, []string{"session", "feature"}) {
		t.Fatalf("leaving the scopers out changed them: %v", got)
	}
	// An older app's pick turns its scoper on, by its earlier name too.
	if w := do(`{"automatic":null,"unit_scoper":"linear_project"}`); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "unit_scoper\"") {
		t.Fatal(w.Code, w.Body)
	}
	if got := scopers(); !slices.Equal(got, []string{"session", "project", "feature"}) {
		t.Fatal(got)
	}
	for _, body := range []string{`{"automatic":null,"unit_scoper":"sprint"}`, `{"automatic":null,"unit_scopers":["sprint"]}`} {
		if w := do(body); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "is not a review unit scoper") {
			t.Fatal(body, w.Code, w.Body)
		}
	}
	// The default set is stored as absent, so the repository follows the
	// default, also when an older app names it by the earlier names; every
	// scoper is a set of its own.
	if w := do(`{"automatic":null,"unit_scopers":["project","issue","session"]}`); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "unit_scopers") {
		t.Fatal(w.Code, w.Body)
	}
	if w := do(`{"automatic":null,"unit_scopers":["feature","linear_project","linear_issue"]}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"unit_scopers":["issue","project","feature"]`) {
		t.Fatal(w.Code, w.Body)
	}
	if w := do(`{"automatic":null,"unit_scopers":["linear_project","linear_issue","session"]}`); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "unit_scopers") {
		t.Fatal(w.Code, w.Body)
	}
	if w := do(`{"automatic":null,"unit_scopers":["feature","time_window","project","issue","session"]}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"unit_scopers":["session","issue","project","time_window","feature"]`) {
		t.Fatal(w.Code, w.Body)
	}
	// None is a set too: only stacks and a person's groups.
	if w := do(`{"automatic":null,"unit_scopers":[]}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if got := scopers(); len(got) != 0 {
		t.Fatal(got)
	}
	// The time window's length is kept when a save leaves it out, and
	// bounded.
	if w := do(`{"automatic":null,"unit_scopers":["time_window"],"unit_window_days":7}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if w := do(`{"automatic":null}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if s, _, _ := r.RepositorySettings(ctx, "owner/repo"); !slices.Equal(s.Scopers(), []string{"time_window"}) || s.WindowDays() != 7 {
		t.Fatalf("%+v", s)
	}
	for _, days := range []string{"6", "29"} {
		if w := do(`{"automatic":null,"unit_window_days":` + days + `}`); w.Code != http.StatusBadRequest {
			t.Fatal(days, w.Code, w.Body)
		}
	}
	if (Settings{}).WindowDays() != DefaultUnitWindowDays {
		t.Fatal("no default window")
	}
}

// A repository stored with one picked scoper has it and the default set
// on; its next save keeps that and drops the pick.
func TestAPickedUnitScoperMigratesToTheDefaultSet(t *testing.T) {
	ctx := context.Background()
	r := registry(t)
	if _, e := r.Pick(ctx, "owner/repo", nil); e != nil {
		t.Fatal(e)
	}
	if _, e := r.db.ExecContext(ctx, `UPDATE repositories SET settings='{"automatic":null,"unit_scoper":"feature"}'`); e != nil {
		t.Fatal(e)
	}
	want := []string{"session", "issue", "project", "feature"}
	if s, _, _ := r.RepositorySettings(ctx, "owner/repo"); !slices.Equal(s.Scopers(), want) {
		t.Fatal(s.Scopers())
	}
	saved, e := r.UpdateRepositoryIf(ctx, "owner/repo", func(s Settings) (Settings, error) { return s, nil })
	if e != nil || saved.UnitScoper != "" || !slices.Equal(saved.UnitScopers, want) || !slices.Equal(saved.Scopers(), want) {
		t.Fatalf("%+v %v", saved, e)
	}
}

// Settings stored with the issue scopers' earlier names (RenamedUnitScopers)
// are renamed when the registry opens, once, leaving the rest as stored.
func TestOpenRenamesTheIssueScopersOfStoredSettings(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(appdbtest.TempDir(t), "baum.sqlite")
	r, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"owner/a", "owner/b", "owner/c"} {
		if _, e := r.Pick(ctx, name, nil); e != nil {
			t.Fatal(e)
		}
	}
	stored := map[string]string{
		"owner/a": `{"automatic":false,"tiles":{"types":["linear_issue"]},"unit_scopers":["session","linear_issue","linear_project","feature"],"unit_window_days":21}`,
		"owner/b": `{"automatic":null,"unit_scoper":"linear_project"}`,
		"owner/c": `{"automatic":null,"unit_scopers":["feature"]}`,
	}
	for name, settings := range stored {
		if _, e := r.db.ExecContext(ctx, `UPDATE repositories SET settings=? WHERE identity=?`, settings, name); e != nil {
			t.Fatal(e)
		}
	}
	_ = r.Close()
	want := map[string]string{
		"owner/a": `{"automatic":false,"tiles":{"types":["linear_issue"]},"unit_scopers":["session","issue","project","feature"],"unit_window_days":21}`,
		"owner/b": `{"automatic":null,"unit_scoper":"project"}`,
		"owner/c": `{"automatic":null,"unit_scopers":["feature"]}`,
	}
	// A second open finds nothing left to rename.
	for range 2 {
		r, e = Open(path)
		if e != nil {
			t.Fatal(e)
		}
		for name, settings := range want {
			var got string
			if e := r.db.QueryRowContext(ctx, `SELECT settings FROM repositories WHERE identity=?`, name).Scan(&got); e != nil || got != settings {
				t.Fatal(name, got, e)
			}
		}
		if s, _, _ := r.RepositorySettings(ctx, "owner/a"); !slices.Equal(s.Scopers(), []string{"session", "issue", "project", "feature"}) || s.WindowDays() != 21 {
			t.Fatalf("%+v", s)
		}
		if s, _, _ := r.RepositorySettings(ctx, "owner/b"); !slices.Equal(s.Scopers(), DefaultUnitScopers) {
			t.Fatalf("%+v", s)
		}
		_ = r.Close()
	}
	// Settings read before they were renamed still turn the scopers on.
	if got := (Settings{UnitScopers: []string{"linear_project"}, UnitScoper: "linear_issue"}).Scopers(); !slices.Equal(got, []string{"issue", "project"}) {
		t.Fatal(got)
	}
}
